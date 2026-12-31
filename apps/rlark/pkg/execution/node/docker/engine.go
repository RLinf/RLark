// Package docker implements local Docker effects for authorized UniversalPods.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Container is the bounded Engine observation used by the Driver.
type Container struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		Status   string `json:"Status"`
		Running  bool   `json:"Running"`
		ExitCode int32  `json:"ExitCode"`
	} `json:"State"`
}

// ContainerConfig is the deliberately small first execution subset.
type ContainerConfig struct {
	Image      string            `json:"Image"`
	Entrypoint []string          `json:"Entrypoint,omitempty"`
	Cmd        []string          `json:"Cmd,omitempty"`
	Env        []string          `json:"Env,omitempty"`
	WorkingDir string            `json:"WorkingDir,omitempty"`
	Labels     map[string]string `json:"Labels"`
}

// Engine is injected independently of node access or Task compilation.
type Engine interface {
	ListOwned(context.Context, string) ([]string, error)
	Inspect(context.Context, string) (*Container, error)
	Create(context.Context, string, ContainerConfig) (string, error)
	Start(context.Context, string) error
	Remove(context.Context, string) error
}

func (c *Client) ListOwned(ctx context.Context, owner string) ([]string, error) {
	filters, err := json.Marshal(map[string][]string{"label": {groupLabel + "=" + owner}})
	if err != nil {
		return nil, err
	}
	var containers []struct {
		ID string `json:"Id"`
	}
	if err := c.request(ctx, http.MethodGet, "/containers/json?all=true&filters="+url.QueryEscape(string(filters)), nil, &containers); err != nil {
		return nil, err
	}
	if containers == nil {
		return nil, fmt.Errorf("missing Docker inventory")
	}
	ids := make([]string, 0, len(containers))
	for _, container := range containers {
		if container.ID == "" {
			return nil, fmt.Errorf("invalid Docker inventory")
		}
		ids = append(ids, container.ID)
	}
	return ids, nil
}

// HTTPError preserves Engine failure classification without returning payloads
// that may contain environment values or other sensitive runtime data.
type HTTPError struct{ Status int }

func (e *HTTPError) Error() string { return fmt.Sprintf("Docker Engine HTTP %d", e.Status) }

// Client owns a local unix-socket transport. NewClient performs no I/O.
type Client struct {
	http      *http.Client
	transport *http.Transport
}

func NewClient(endpoint string) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "unix" || u.Host != "" || !strings.HasPrefix(u.Path, "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("docker execution requires a local unix endpoint")
	}
	t := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", u.Path)
	}}
	return &Client{http: &http.Client{Transport: t, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, transport: t}, nil
}
func (c *Client) Close() { c.transport.CloseIdleConnections() }

func (c *Client) request(ctx context.Context, method, path string, body, result any) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker/v1.41"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("docker Engine request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return &HTTPError{Status: resp.StatusCode}
	}
	if result != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(result)
	}
	return nil
}
func (c *Client) Inspect(ctx context.Context, id string) (*Container, error) {
	var out Container
	err := c.request(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", nil, &out)
	if err == nil && (out.ID == "" || out.Name == "" || out.State.Status == "") {
		return nil, fmt.Errorf("invalid Docker container observation")
	}
	return &out, err
}
func (c *Client) Create(ctx context.Context, name string, config ContainerConfig) (string, error) {
	var out struct {
		ID string `json:"Id"`
	}
	err := c.request(ctx, http.MethodPost, "/containers/create?name="+url.QueryEscape(name), config, &out)
	if err == nil && out.ID == "" {
		return "", fmt.Errorf("invalid Docker create receipt")
	}
	return out.ID, err
}
func (c *Client) Start(ctx context.Context, id string) error {
	return c.request(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil, nil)
}
func (c *Client) Remove(ctx context.Context, id string) error {
	return c.request(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id)+"?force=true&v=false", nil, nil)
}
