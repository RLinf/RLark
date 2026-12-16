package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

const testIndex = `releases:
  v1.34.1:
    envtest-v1.34.1-linux-amd64.tar.gz:
      hash: original-checksum
      selfLink: https://github.com/kubernetes-sigs/controller-tools/releases/download/envtest-v1.34.1/envtest-v1.34.1-linux-amd64.tar.gz
`

func TestRewriteIndexPreservesChecksum(t *testing.T) {
	prefix, err := proxyPrefix("https://proxy.example/prefix/")
	require.NoError(t, err)
	data, err := rewriteIndex([]byte(testIndex), prefix)
	require.NoError(t, err)
	var original, rewritten map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(testIndex), &original))
	require.NoError(t, yaml.Unmarshal(data, &rewritten))
	asset := rewritten["releases"].(map[string]any)["v1.34.1"].(map[string]any)["envtest-v1.34.1-linux-amd64.tar.gz"].(map[string]any)
	require.Equal(t, "original-checksum", asset["hash"])
	require.True(t, strings.HasPrefix(asset["selfLink"].(string), prefix+"https://github.com/"))
	asset["selfLink"] = strings.TrimPrefix(asset["selfLink"].(string), prefix)
	require.Equal(t, original, rewritten)
}

func TestProxyAndIndexRejectInvalidInput(t *testing.T) {
	for _, input := range []string{"", "http://proxy.example", "https://user:secret@proxy.example", "https://proxy.example?q=1", "https://proxy.example/#x"} {
		_, err := proxyPrefix(input)
		require.Error(t, err, input)
	}
	for _, input := range []string{"<html>error</html>", "releases: {}", "[broken", strings.ReplaceAll(testIndex, "https://github.com/", "https://unexpected.example/")} {
		_, err := rewriteIndex([]byte(input), "https://proxy.example/")
		require.Error(t, err, input)
	}
}

func TestDownloadFailureAndRecovery(t *testing.T) {
	status := http.StatusBadGateway
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(testIndex))
	}))
	defer server.Close()
	_, err := downloadIndex(context.Background(), server.Client(), server.URL, "https://proxy.example/")
	require.ErrorContains(t, err, "HTTP 502")
	status = http.StatusOK
	data, err := downloadIndex(context.Background(), server.Client(), server.URL, "https://proxy.example/")
	require.NoError(t, err)
	require.Contains(t, string(data), "https://proxy.example/https://github.com/")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = downloadIndex(ctx, server.Client(), server.URL, "https://proxy.example/")
	require.ErrorIs(t, err, context.Canceled)
}

func TestCachedAssetsNeedNoNetwork(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	path := filepath.Join(t.TempDir(), "setup-envtest")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nfor arg do case \"$arg\" in -i) printf '/cached/assets\\n'; exit 0;; esac; done\nexit 1\n"), 0700))
	var stdout, stderr bytes.Buffer
	require.NoError(t, run(context.Background(), path, "1.34.1", t.TempDir(), "https://unreachable.invalid", &stdout, &stderr))
	require.Equal(t, "/cached/assets\n", stdout.String())
	require.Empty(t, stderr.String())
}
