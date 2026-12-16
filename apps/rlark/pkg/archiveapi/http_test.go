package archiveapi

import (
	"net/url"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/resourcequery"
)

func TestResourceQueryRoundTripAndBoundaries(t *testing.T) {
	q := Query{Kind: "tasks", View: "instances", Scope: Scope{Tenants: []string{"team-a"}}, Options: resourcequery.ListOptions{Limit: 20, Offset: 3, Namespace: "agent-a", OrderBy: []string{"created_at desc"}, FieldSelector: []resourcequery.FieldSelector{{Path: "metadata.name", Op: "=", Value: "worker"}}}}
	v, err := QueryValues(q)
	if err != nil {
		t.Fatal(err)
	}
	if v.Get("order") != "savedAt desc" {
		t.Fatal("storage field exposed")
	}
	parsed, err := ParseQuery(v, "tasks", "agent-a")
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Options.Limit != 20 || parsed.Options.Namespace != "agent-a" || parsed.Options.OrderBy[0] != "created_at desc" || parsed.Scope.Tenants[0] != "team-a" {
		t.Fatalf("lost query: %#v", parsed)
	}
	for _, bad := range []url.Values{
		{"scope": {`{"all":true}`}, "order": {"created_at"}},
		{"scope": {`{"all":true}`}, "namespace": {"other"}},
		{"scope": {`{"all":true} {}`}},
		{"scope": {`{"all":true,"extra":true}`}},
		{"scope": {`{"all":true}`}, "fields": {`[{"path":"spec.domain","op":"=","value":"d"}]`}},
		{"scope": {`{"all":true}`}, "limit": {"501"}},
		{"scope": {`{"all":true}`}, "unknown": {"x"}},
		{"scope": {`{"all":true}`}, "name": {"a", "b"}},
	} {
		if _, err := ParseQuery(bad, "tasks", "agent-a"); err == nil {
			t.Fatalf("accepted invalid query: %v", bad)
		}
	}
}
