package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealthCheckCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	cmd := newAgentCommand()
	cmd.SetArgs([]string{"healthcheck", "--url", server.URL + "/readyz"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("healthy endpoint failed: %v", err)
	}

	cmd = newAgentCommand()
	cmd.SetArgs([]string{"healthcheck", "--url", server.URL + "/not-ready"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("unready endpoint accepted")
	}

	cmd = newAgentCommand()
	cmd.SetArgs([]string{"healthcheck", "--url", "file:///tmp/ready"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("unsupported healthcheck URL accepted")
	}
}

func TestLocalDiagnosticsDoNotConnect(t *testing.T) {
	for _, diagnostic := range []string{"check-config", "print-config"} {
		t.Run(diagnostic, func(t *testing.T) {
			t.Setenv("KUBECONFIG", "")
			cmd := newAgentCommand()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{diagnostic, "--client-cert=/nonexistent/cert", "--client-key=secret-value", "--image=trusted/tools:v1", "--server-address=https://127.0.0.1:1"})
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), "secret-value") {
				t.Fatal("diagnostic leaked private input")
			}
			if diagnostic == "print-config" && !strings.Contains(out.String(), `"sources"`) {
				t.Fatal("missing sources")
			}
			if diagnostic == "check-config" && out.Len() != 0 {
				t.Fatal("check-config must not print configuration")
			}
		})
	}
}

func TestCLIParsingErrorsAreRedacted(t *testing.T) {
	cmd := newAgentCommand()
	var out bytes.Buffer
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--kube-qps=secret-value"})
	err := cmd.Execute()
	if err == nil || strings.Contains(err.Error()+out.String(), "secret-value") {
		t.Fatal("invalid CLI leaked input or was accepted")
	}
}

func TestDiagnosticSubcommandsShareFlagsAndRejectLegacyFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--mode=node", "check-config", "--node-name=node-a", "--client-cert=cert", "--client-key=key"},
		{"print-config", "--mode=node", "--node-name=node-a", "--client-cert=cert", "--client-key=key"},
	} {
		cmd := newAgentCommand()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), `"mode":"cluster"`) {
			t.Fatal("inherited override lost")
		}
	}
	for _, flag := range []string{"--check-config", "--print-config"} {
		cmd := newAgentCommand()
		var out bytes.Buffer
		cmd.SetErr(&out)
		cmd.SetArgs([]string{flag})
		if err := cmd.Execute(); err == nil {
			t.Fatalf("legacy flag %s accepted", flag)
		}
	}
}
