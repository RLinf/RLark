package clusteraccess

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
	auth "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// ErrInvalid indicates an unsupported credential or unapproved endpoint.
var ErrInvalid = errors.New("invalid kubeconfig or unapproved endpoint")

// ErrPermission identifies an explicit rejection by the target Kubernetes API.
var ErrPermission = errors.New("target Kubernetes access denied")

// ErrTargetUnavailable indicates that the target could not complete a check.
var ErrTargetUnavailable = errors.New("target Kubernetes API unavailable")

type kubeFile struct {
	Version     string `yaml:"apiVersion"`
	Kind        string
	Preferences struct{}
	Current     string `yaml:"current-context"`
	Contexts    []struct {
		Name    string
		Context struct{ Cluster, User, Namespace string }
	}
	Clusters []struct {
		Name    string
		Cluster struct {
			Server   string
			CA       string `yaml:"certificate-authority-data"`
			Insecure bool   `yaml:"insecure-skip-tls-verify"`
		}
	}
	Users []struct {
		Name string
		User struct {
			Token string
			Cert  string `yaml:"client-certificate-data"`
			Key   string `yaml:"client-key-data"`
		}
	}
}

// Client owns the restricted HTTP and streaming transports for one operation.
type Client struct {
	api  kubernetes.Interface
	cfg  *rest.Config
	http *http.Client
}

// Close releases idle connections after the operation.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// resolveEndpoint pins one eligible DNS answer for both REST and SPDY. Do not
// resolve a hostname unless the policy permits it.
func resolveEndpoint(ctx context.Context, host, port string, allowed []string, lookup func(context.Context, string, string) ([]netip.Addr, error)) (string, error) {
	endpoint := net.JoinHostPort(host, port)
	var wildcard bool
	var pins []netip.Addr
	for _, rule := range allowed {
		if rule == "*" {
			wildcard = true
			continue
		}
		name, ip, ok := strings.Cut(rule, "=")
		if !ok || name != endpoint {
			continue
		}
		if a, err := netip.ParseAddr(ip); err == nil && a.Zone() == "" && a.Unmap().IsGlobalUnicast() {
			pins = append(pins, a.Unmap())
		}
	}
	if !wildcard && len(pins) == 0 {
		return "", ErrInvalid
	}
	ips, err := lookup(ctx, "ip", host)
	if err != nil {
		return "", errors.Join(ErrTargetUnavailable, err)
	}
	for i := range ips {
		ips[i] = ips[i].Unmap()
	}
	for _, pin := range pins {
		if slices.Contains(ips, pin) {
			return net.JoinHostPort(pin.String(), port), nil
		}
	}
	if wildcard {
		for _, a := range ips {
			if a.IsGlobalUnicast() && a.Zone() == "" {
				return net.JoinHostPort(a.String(), port), nil
			}
		}
	}
	return "", ErrInvalid
}

// NewClient uses only the supplied kubeconfig and endpoint policy. TLS checks
// the original hostname unless this cluster explicitly opts out.
func NewClient(ctx context.Context, data []byte, allowed []string) (*Client, error) {
	var f kubeFile
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if len(data) > 1<<20 || d.Decode(&f) != nil || d.Decode(new(any)) != io.EOF || f.Version != "v1" || f.Kind != "Config" || len(f.Contexts) != 1 || len(f.Users) != 1 || len(f.Clusters) != 1 {
		return nil, ErrInvalid
	}
	x, u, k := f.Contexts[0], f.Users[0], f.Clusters[0]
	if f.Current == "" || x.Name != f.Current || u.Name == "" || k.Name == "" || x.Context.Cluster != k.Name || x.Context.User != u.Name {
		return nil, ErrInvalid
	}
	server, err := url.Parse(k.Cluster.Server)
	if err != nil || server.Scheme != "https" || server.Hostname() == "" || server.User != nil || server.RawQuery != "" || server.ForceQuery || strings.Contains(k.Cluster.Server, "#") || (server.Path != "" && server.Path != "/") {
		return nil, ErrInvalid
	}
	port := server.Port()
	if port == "" {
		port = "443"
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 || strings.HasSuffix(server.Host, ":") {
		return nil, ErrInvalid
	}
	host := server.Hostname()
	addr, err := resolveEndpoint(ctx, host, port, allowed, net.DefaultResolver.LookupNetIP)
	if err != nil {
		return nil, err
	}
	ca, e1 := base64.StdEncoding.DecodeString(k.Cluster.CA)
	cert, e2 := base64.StdEncoding.DecodeString(u.User.Cert)
	key, e3 := base64.StdEncoding.DecodeString(u.User.Key)
	if e1 != nil || e2 != nil || e3 != nil || (len(ca) > 0) == k.Cluster.Insecure || (len(cert) == 0) != (len(key) == 0) || (len(cert) > 0) == (u.User.Token != "") || strings.ContainsAny(u.User.Token, " \r\n\t") {
		return nil, ErrInvalid
	}
	cfg := &rest.Config{Host: "https://" + addr, Proxy: http.ProxyURL(nil), BearerToken: u.User.Token, TLSClientConfig: rest.TLSClientConfig{CAData: ca, CertData: cert, KeyData: key, ServerName: host, Insecure: k.Cluster.Insecure}}
	h, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, ErrInvalid
	}
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	api, err := kubernetes.NewForConfigAndClient(cfg, h)
	if err != nil {
		return nil, ErrInvalid
	}
	return &Client{api: api, cfg: cfg, http: h}, nil
}

// Test checks the required permissions without reading logs or executing a command.
func (c *Client) Test(ctx context.Context, ns string) error {
	if ns == "" {
		return ErrConflict
	}
	for _, a := range []auth.ResourceAttributes{{Verb: "get"}, {Verb: "get", Subresource: "log"}, {Verb: "create", Subresource: "exec"}} {
		a.Namespace = ns
		a.Resource = "pods"
		r, err := c.api.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &auth.SelfSubjectAccessReview{Spec: auth.SelfSubjectAccessReviewSpec{ResourceAttributes: &a}}, meta.CreateOptions{})
		if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
			return ErrPermission
		}
		if err != nil {
			return errors.Join(ErrTargetUnavailable, err)
		}
		if r.Status.EvaluationError != "" {
			return ErrTargetUnavailable
		}
		if !r.Status.Allowed || r.Status.Denied {
			return ErrPermission
		}
	}
	return nil
}
