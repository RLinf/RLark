package archiveapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/pkg/resourcequery"
)

const BasePath = "/api/core/v1/snapshots"

// QueryValues encodes the resource query and privileged delegation independently.
// Scope is not an authorization grant: the Server still verifies the caller.
func QueryValues(q Query) (url.Values, error) {
	v := url.Values{"view": {q.View}, "limit": {strconv.Itoa(q.Options.Limit)}, "offset": {strconv.Itoa(q.Options.Offset)}}
	if q.Options.Namespace != "" {
		v.Set("namespace", q.Options.Namespace)
	}
	for key, value := range map[string]any{"scope": q.Scope, "fields": q.Options.FieldSelector, "labels": q.Options.LabelSelector, "tags": q.Options.TagSelector} {
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		v.Set(key, string(data))
	}
	for _, order := range q.Options.OrderBy {
		parts := strings.Fields(order)
		if len(parts) > 0 && parts[0] == "created_at" {
			parts[0] = "savedAt"
		}
		v.Add("order", strings.Join(parts, " "))
	}
	return v, nil
}

// ParseQuery accepts only declared resource filters. JSON query values preserve
// repeated predicates without inventing a delimiter-dependent filter language.
func ParseQuery(v url.Values, kind, namespace string) (Query, error) {
	q := Query{Kind: kind, View: "latest", Options: resourcequery.ListOptions{Limit: 100, Namespace: namespace}}
	for key, values := range v {
		if key != "order" && len(values) != 1 {
			return q, ErrInvalid
		}
		switch key {
		case "scope", "fields", "labels", "tags", "order", "view", "limit", "offset", "namespace", "name", "uid":
		default:
			return q, fmt.Errorf("unsupported query parameter %q: %w", key, ErrInvalid)
		}
	}
	for key, target := range map[string]any{"scope": &q.Scope, "fields": &q.Options.FieldSelector, "labels": &q.Options.LabelSelector, "tags": &q.Options.TagSelector} {
		if raw := v.Get(key); raw != "" {
			if len(raw) > 16<<10 {
				return q, ErrInvalid
			}
			d := json.NewDecoder(strings.NewReader(raw))
			d.DisallowUnknownFields()
			if err := d.Decode(target); err != nil {
				return q, ErrInvalid
			}
			if d.Decode(new(any)) != io.EOF {
				return q, ErrInvalid
			}
		}
	}
	if raw := v.Get("view"); raw != "" {
		q.View = raw
	}
	for key, target := range map[string]*int{"limit": &q.Options.Limit, "offset": &q.Options.Offset} {
		if raw := v.Get(key); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil {
				return q, ErrInvalid
			}
			*target = n
		}
	}
	if ns := v.Get("namespace"); ns != "" {
		if namespace != "" && ns != namespace {
			return q, ErrInvalid
		}
		q.Options.Namespace = ns
	}
	for key, path := range map[string]string{"name": "metadata.name", "uid": "metadata.uid"} {
		if value := v.Get(key); value != "" {
			q.Options.FieldSelector = append(q.Options.FieldSelector, resourcequery.FieldSelector{Path: path, Op: "=", Value: value})
		}
	}
	for _, order := range v["order"] {
		parts := strings.Fields(order)
		if len(parts) > 0 {
			if parts[0] == "created_at" {
				return q, ErrInvalid
			}
			if parts[0] == "savedAt" {
				parts[0] = "created_at"
			}
		}
		q.Options.OrderBy = append(q.Options.OrderBy, strings.Join(parts, " "))
	}
	return q, ValidateQuery(q)
}

// CollectionPath locates a resource collection without reserving resource names.
func CollectionPath(kind, namespace string) string {
	if namespace != "" {
		return BasePath + "/namespaces/" + url.PathEscape(namespace) + "/" + kind
	}
	return BasePath + "/" + kind
}
