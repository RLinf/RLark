package servercli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestCommandContract(t *testing.T) {
	for _, tc := range []struct {
		command *cobra.Command
		use     string
		flags   map[string]string
	}{
		{SignCommand(), "sign", map[string]string{"role": "agent", "client-id": "example-client-id", "output": ""}},
		{RevokeCommand(), "revoke", map[string]string{"cert-type": "", "serial-number": "", "subject-key-id": "", "reason": ""}},
		{ProxyCurlCommand(), "proxy-curl [URL]", nil},
	} {
		t.Run(tc.use, func(t *testing.T) {
			if tc.command.Use != tc.use {
				t.Fatalf("command use = %q, want %q", tc.command.Use, tc.use)
			}
			for name, want := range tc.flags {
				flag := tc.command.Flags().Lookup(name)
				if flag == nil || flag.DefValue != want {
					t.Fatalf("flag %s = %v, want default %q", name, flag, want)
				}
			}
		})
	}
}

func TestRevokeRejectsInvalidInputBeforeConnecting(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "cert-type, serial-number, and subject-key-id are required"},
		{[]string{"--cert-type=invalid", "--serial-number=123", "--subject-key-id=id"}, "invalid cert-type: invalid"},
	} {
		command := RevokeCommand()
		command.SilenceUsage = true
		command.SilenceErrors = true
		command.SetArgs(tc.args)
		if err := command.Execute(); err == nil || err.Error() != tc.want {
			t.Fatalf("error = %v, want %q", err, tc.want)
		}
	}
}

func TestProxyWithoutURLShowsHelp(t *testing.T) {
	command := ProxyCurlCommand()
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetArgs([]string{})
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "proxy-curl [URL]") {
		t.Fatalf("missing command help: %s", output.String())
	}
}
