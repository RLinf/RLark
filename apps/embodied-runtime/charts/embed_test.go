package charts

import (
	"io/fs"
	"testing"
)

func TestChartIncludesHelpers(t *testing.T) {
	for _, name := range []string{"Chart.yaml", "values.yaml", "templates/_helpers.tpl"} {
		if _, err := fs.ReadFile(EmbodiedRuntime(), name); err != nil {
			t.Fatal(err)
		}
	}
}
