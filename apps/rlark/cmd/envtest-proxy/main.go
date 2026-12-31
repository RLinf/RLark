// envtest-proxy adapts a GitHub URL-prefix proxy to setup-envtest's index API.
// The normal, unproxied Makefile path does not invoke this tool.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"
)

const upstreamIndex = "https://raw.githubusercontent.com/kubernetes-sigs/controller-tools/HEAD/envtest-releases.yaml"

func proxyPrefix(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", fmt.Errorf("proxy must be an HTTPS URL prefix without credentials, query or fragment")
	}
	return strings.TrimRight(u.String(), "/") + "/", nil
}

// Rewrite only release links, preserving checksums and other index fields.
// Unexpected origins fail closed rather than downloading outside the proxy.
func rewriteIndex(data []byte, prefix string) ([]byte, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, fmt.Errorf("parse envtest index: %w", err)
	}
	links := 0
	var walk func(*yaml.Node) error
	walk = func(n *yaml.Node) error {
		if n.Kind == yaml.MappingNode {
			for i := 0; i < len(n.Content); i += 2 {
				key, value := n.Content[i], n.Content[i+1]
				if key.Value == "selfLink" {
					if value.Kind != yaml.ScalarNode || !strings.HasPrefix(value.Value, "https://github.com/kubernetes-sigs/controller-tools/releases/download/") {
						return fmt.Errorf("unexpected envtest release URL")
					}
					value.Value = prefix + value.Value
					links++
				}
			}
		}
		for _, child := range n.Content {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(&document); err != nil {
		return nil, err
	}
	if links == 0 {
		return nil, fmt.Errorf("envtest index contains no release links")
	}
	return yaml.Marshal(&document)
}

func downloadIndex(ctx context.Context, client *http.Client, endpoint, prefix string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download proxied envtest index: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("proxied index returned HTTP %d", resp.StatusCode)
	}
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read envtest index: %w", err)
	}
	if len(data) > limit {
		return nil, fmt.Errorf("envtest index exceeds size limit")
	}
	return rewriteIndex(data, prefix)
}

func run(ctx context.Context, tool, version, binDir, rawProxy string, stdout, stderr io.Writer) error {
	prefix, err := proxyPrefix(rawProxy)
	if err != nil {
		return err
	}
	args := []string{"use", version, "--bin-dir", binDir, "-p", "path"}
	// Installed assets require neither proxy availability nor an index fetch.
	local := exec.CommandContext(ctx, tool, append(args, "-i")...)
	local.Stdout = stdout
	if err := local.Run(); err == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	client := &http.Client{Timeout: 60 * time.Second}
	index, err := downloadIndex(ctx, client, prefix+upstreamIndex, prefix)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen for temporary envtest index: %w", err)
	}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/index.yaml" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(index)
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	defer func() {
		_ = server.Close()
		if err := <-done; err != nil && err != http.ErrServerClosed {
			_, _ = fmt.Fprintf(stderr, "local index server: %v\n", err)
		}
	}()
	// Only the temporary index uses loopback HTTP. Remote downloads retain TLS
	// and setup-envtest's default checksum verification; never pass --verify=false.
	cmd := exec.CommandContext(ctx, tool, append(args, "--index", "http://"+listener.Addr().String()+"/index.yaml")...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("setup-envtest via proxy: %w", err)
	}
	return nil
}

func main() {
	proxy := flag.String("proxy", "", "trusted HTTPS GitHub URL-prefix proxy")
	tool := flag.String("tool", "", "setup-envtest executable")
	version := flag.String("version", "1.34.1", "Kubernetes asset version")
	binDir := flag.String("bin-dir", "bin", "asset storage directory")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx, timeoutCancel := context.WithTimeout(ctx, 5*time.Minute)
	defer timeoutCancel()
	if err := run(ctx, *tool, *version, *binDir, *proxy, os.Stdout, os.Stderr); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
