package nodemetadata

import (
	"encoding/json"
	"os"
	"testing"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func TestSharedRevisionFixtures(t *testing.T) {
	data, err := os.ReadFile("testdata/revisions.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Name     string
		Map      map[string]string
		Revision string
	}
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range fixtures {
		t.Run(fixture.Name, func(t *testing.T) {
			if got := v1alpha1.NodeLabelsRevision(fixture.Map); got != fixture.Revision {
				t.Fatalf("revision = %s, want %s", got, fixture.Revision)
			}
			if got := v1alpha1.NodeAnnotationsRevision(fixture.Map); got != fixture.Revision {
				t.Fatalf("annotation revision = %s, want %s", got, fixture.Revision)
			}
		})
	}
}
