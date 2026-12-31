// Package coreclient is Gateway's typed core archive transport.
package coreclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/resourcequery"
	"github.com/rlinf/rlark/apps/rlark/pkg/telemetry"
)

type Client struct {
	address string
	client  http.Client
}

func New(address string, transport *http.Transport) *Client {
	return &Client{address: address, client: http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type Error struct{ Status int }

func (e *Error) Error() string { return fmt.Sprintf("core archive returned HTTP %d", e.Status) }
func (c *Client) call(ctx context.Context, method, path string, query url.Values, input, output any) error {
	base, err := url.Parse(c.address)
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return fmt.Errorf("core archive address unavailable")
	}
	base.Path = path
	base.RawQuery = query.Encode()
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if input == nil {
		data = nil
	}
	req, err := http.NewRequestWithContext(ctx, method, base.String(), bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	telemetry.InjectTraceContext(ctx, req)
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &Error{Status: resp.StatusCode}
	}
	if output == nil && resp.StatusCode == http.StatusNoContent {
		return nil
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024+1))
	if err != nil {
		return err
	}
	if len(data) > 32*1024*1024 {
		return fmt.Errorf("core archive response too large")
	}
	return json.Unmarshal(data, output)
}
func (c *Client) List(ctx context.Context, q archiveapi.Query) (*archiveapi.Page, error) {
	var result archiveapi.Page
	v, err := archiveapi.QueryValues(q)
	if err != nil {
		return nil, err
	}
	err = c.call(ctx, http.MethodGet, archiveapi.CollectionPath(q.Kind, q.Options.Namespace), v, nil, &result)
	return &result, err
}
func (c *Client) Get(ctx context.Context, q archiveapi.Lookup) (*archiveapi.Snapshot, error) {
	var result archiveapi.Snapshot
	if err := archiveapi.ValidateRef(q.Ref, q.Ref.UID != ""); err != nil {
		return nil, &Error{Status: http.StatusBadRequest}
	}
	if (q.Ref.Kind == "tasks" || q.Ref.Kind == "nodes") && q.Ref.Namespace == "" {
		page, err := c.List(ctx, archiveapi.Query{Scope: q.Scope, Kind: q.Ref.Kind, View: "latest", Options: resourcequery.ListOptions{Limit: 2, FieldSelector: []resourcequery.FieldSelector{{Path: "metadata.name", Op: "=", Value: q.Ref.Name}}}})
		if err != nil {
			return nil, err
		}
		if len(page.Items) == 0 {
			return nil, &Error{Status: 404}
		}
		if page.Total != 1 {
			return nil, &Error{Status: 409}
		}
		return &page.Items[0], nil
	}
	v := scopeValues(q.Scope)
	path := archiveapi.CollectionPath(q.Ref.Kind, q.Ref.Namespace) + "/resources/" + url.PathEscape(q.Ref.Name) + "/latest"
	if q.Ref.UID != "" {
		path = archiveapi.CollectionPath(q.Ref.Kind, q.Ref.Namespace) + "/resources/" + url.PathEscape(q.Ref.Name) + "/instances/" + url.PathEscape(q.Ref.UID)
	}
	err := c.call(ctx, http.MethodGet, path, v, nil, &result)
	return &result, err
}
func (c *Client) Tags(ctx context.Context, q archiveapi.Query) ([]archiveapi.Tag, error) {
	var result struct {
		Items []archiveapi.Tag `json:"items"`
	}
	v, err := archiveapi.QueryValues(q)
	if err != nil {
		return nil, err
	}
	err = c.call(ctx, http.MethodGet, archiveapi.BasePath+"/jobs/tag-values", v, nil, &result)
	return result.Items, err
}

// DeleteJobSnapshot soft-deletes the approved latest snapshot without restoring a Job.
func (c *Client) DeleteJobSnapshot(ctx context.Context, req archiveapi.DeleteJobRequest, name string) error {
	return c.call(ctx, http.MethodDelete, archiveapi.BasePath+"/jobs/resources/"+url.PathEscape(name)+"/latest", nil, req, nil)
}

func (c *Client) RestoreJob(ctx context.Context, req archiveapi.RestoreRequest, name string) (*api.Job, error) {
	var result api.Job
	err := c.call(ctx, http.MethodPost, archiveapi.BasePath+"/jobs/resources/"+url.PathEscape(name)+"/restore", nil, req, &result)
	return &result, err
}

func scopeValues(scope archiveapi.Scope) url.Values {
	data, _ := json.Marshal(scope)
	return url.Values{"scope": {string(data)}}
}
