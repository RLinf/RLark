package nodeaccessshim

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/distributed"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// AccessFactory authenticates each request and constructs session-bound access.
// It must not accept request payloads as identity or action grants. Deployment
// adapters reuse node-service certificates, current Lease and trusted policy.
type AccessFactory interface {
	ForRequest(*http.Request) (*Access, error)
}

// AccessFactoryFunc adapts an explicitly injected request authenticator.
type AccessFactoryFunc func(*http.Request) (*Access, error)

func (f AccessFactoryFunc) ForRequest(r *http.Request) (*Access, error) { return f(r) }

// Target preserves the opaque CAS token across the wire without exposing Store
// mutation APIs. Assignment.ResourceVersion is excluded from stored JSON.
type Target struct {
	Assignment      distributed.Assignment `json:"assignment"`
	ResourceVersion string                 `json:"resourceVersion"`
}

type checkRequest struct {
	Key           string `json:"key"`
	AssignmentUID string `json:"assignmentUID"`
	Version       int64  `json:"version"`
	Cleanup       bool   `json:"cleanup"`
}

type wireError struct {
	Code fault.Code `json:"code"`
}

// Handler implements the private v1 node-access protocol beneath an explicitly
// mounted URL prefix. It does not install routes in production Server assembly.
type Handler struct{ factory AccessFactory }

func NewHandler(factory AccessFactory) (*Handler, error) {
	if factory == nil {
		return nil, fmt.Errorf("node access HTTP requires an authenticated access factory")
	}
	return &Handler{factory: factory}, nil
}

const maxProtocolBody int64 = 1 << 20

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	access, err := h.factory.ForRequest(r)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	if access == nil {
		writeProtocolError(w, fault.New(fault.Internal, "authentication returned no access"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/targets":
		records, err := access.List(r.Context())
		if err != nil {
			writeProtocolError(w, err)
			return
		}
		targets := make([]Target, 0, len(records))
		for _, record := range records {
			targets = append(targets, Target{Assignment: record, ResourceVersion: record.ResourceVersion})
		}
		writeProtocolJSON(w, http.StatusOK, targets)
	case r.Method == http.MethodGet && r.URL.Path == "/v1/target":
		key := r.URL.Query().Get("key")
		if key == "" {
			writeProtocolError(w, fault.New(fault.InvalidArgument, "target key required"))
			return
		}
		record, err := access.Get(r.Context(), key)
		if err != nil {
			writeProtocolError(w, err)
			return
		}
		writeProtocolJSON(w, http.StatusOK, Target{Assignment: record, ResourceVersion: record.ResourceVersion})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/check":
		var request checkRequest
		if err := decodeProtocolBody(w, r, &request); err != nil {
			writeProtocolError(w, err)
			return
		}
		record, err := access.Get(r.Context(), request.Key)
		if err != nil {
			writeProtocolError(w, err)
			return
		}
		if record.Ref.UID != request.AssignmentUID || record.Version != request.Version {
			writeProtocolError(w, fault.New(fault.Conflict, "authorization target changed"))
			return
		}
		if err := access.Check(r.Context(), record, request.Cleanup); err != nil {
			writeProtocolError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut && r.URL.Path == "/v1/observation":
		var publication distributed.ObservationPublication
		if err := decodeProtocolBody(w, r, &publication); err != nil {
			writeProtocolError(w, err)
			return
		}
		if err := access.Publish(r.Context(), publication); err != nil {
			writeProtocolError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeProtocolError(w, fault.New(fault.NotFound, "unknown node access route"))
	}
}

func decodeProtocolBody(w http.ResponseWriter, r *http.Request, value any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxProtocolBody))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return fault.Wrap(fault.InvalidArgument, "decode node access request", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fault.New(fault.InvalidArgument, "expected one request object")
	}
	return nil
}

func writeProtocolJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeProtocolError(w http.ResponseWriter, err error) {
	code, status := fault.Unavailable, http.StatusServiceUnavailable
	switch {
	case fault.Is(err, fault.InvalidArgument):
		code, status = fault.InvalidArgument, http.StatusBadRequest
	case fault.Is(err, fault.PermissionDenied), apierrors.IsForbidden(err), apierrors.IsUnauthorized(err):
		code, status = fault.PermissionDenied, http.StatusForbidden
	case fault.Is(err, fault.NotFound), apierrors.IsNotFound(err):
		code, status = fault.NotFound, http.StatusNotFound
	case fault.Is(err, fault.Conflict), apierrors.IsConflict(err):
		code, status = fault.Conflict, http.StatusConflict
	case fault.Is(err, fault.FailedPrecondition):
		code, status = fault.FailedPrecondition, http.StatusUnprocessableEntity
	case fault.Is(err, fault.Internal):
		code, status = fault.Internal, http.StatusInternalServerError
	}
	// Never expose credential, storage or backend error strings over the wire.
	writeProtocolJSON(w, status, wireError{Code: code})
}

// HTTPDoer owns authentication, TLS and request timeouts. The access client does
// not hold Store credentials or add identity/grants to request payloads.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type Client struct {
	base string
	http HTTPDoer
}

func NewClient(base string, client HTTPDoer) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("parse node access URL: %w", err)
	}
	if client == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("node access client requires HTTP transport and absolute URL without credentials, query or fragment")
	}
	return &Client{base: strings.TrimRight(base, "/"), http: client}, nil
}

func (c *Client) request(ctx context.Context, method, path string, body, result any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fault.Wrap(fault.InvalidArgument, "encode node access request", err)
		}
		if int64(len(data)) > maxProtocolBody {
			return fault.New(fault.InvalidArgument, "node access request too large")
		}
		reader = strings.NewReader(string(data))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return fmt.Errorf("create node access request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(req)
	if err != nil {
		return fault.Wrap(fault.Unavailable, "node access transport", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusNoContent {
		var remote wireError
		if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&remote); err != nil {
			return fault.Wrap(fault.Unavailable, "decode node access error", err)
		}
		switch remote.Code {
		case fault.InvalidArgument, fault.PermissionDenied, fault.NotFound, fault.Conflict, fault.FailedPrecondition, fault.Unavailable, fault.Internal:
			return fault.New(remote.Code, "node access request rejected")
		default:
			return fault.New(fault.Unavailable, "unknown node access error")
		}
	}
	if result == nil {
		if response.StatusCode != http.StatusNoContent {
			return fault.New(fault.Unavailable, "unexpected node access response")
		}
		return nil
	}
	if response.StatusCode != http.StatusOK {
		return fault.New(fault.Unavailable, "missing node access response")
	}
	d := json.NewDecoder(response.Body)
	if err := d.Decode(result); err != nil {
		return fault.Wrap(fault.Unavailable, "decode node access response", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fault.New(fault.Unavailable, "unexpected trailing node access response")
	}
	return nil
}

func decodeTarget(target Target) (distributed.Assignment, error) {
	record := target.Assignment
	record.ResourceVersion = target.ResourceVersion
	if record.ResourceVersion == "" {
		return distributed.Assignment{}, fault.New(fault.FailedPrecondition, "target CAS identity missing")
	}
	if err := record.Validate(); err != nil {
		return distributed.Assignment{}, fault.Wrap(fault.FailedPrecondition, "validate remote target", err)
	}
	return record, nil
}

func (c *Client) List(ctx context.Context) ([]distributed.Assignment, error) {
	var targets []Target
	if err := c.request(ctx, http.MethodGet, "/v1/targets", nil, &targets); err != nil {
		return nil, err
	}
	records := make([]distributed.Assignment, 0, len(targets))
	for _, target := range targets {
		record, err := decodeTarget(target)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

func (c *Client) Get(ctx context.Context, key string) (distributed.Assignment, error) {
	var target Target
	if err := c.request(ctx, http.MethodGet, "/v1/target?key="+url.QueryEscape(key), nil, &target); err != nil {
		return distributed.Assignment{}, err
	}
	record, err := decodeTarget(target)
	if err == nil && record.Key != key {
		return distributed.Assignment{}, fault.New(fault.Conflict, "remote target key changed")
	}
	return record, err
}

func (c *Client) Publish(ctx context.Context, publication distributed.ObservationPublication) error {
	return c.request(ctx, http.MethodPut, "/v1/observation", publication, nil)
}

func (c *Client) Check(ctx context.Context, record distributed.Assignment, cleanup bool) error {
	return c.request(ctx, http.MethodPost, "/v1/check", checkRequest{Key: record.Key, AssignmentUID: record.Ref.UID, Version: record.Version, Cleanup: cleanup}, nil)
}

var _ distributed.NodeAccess = (*Client)(nil)
var _ distributed.Authority = (*Client)(nil)
