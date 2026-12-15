package distributed

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestNeutralPackagesDoNotImportPeripheralShims(t *testing.T) {
	for _, name := range []string{"distributed", "host", "coordination", "coordination/coordinator", "runtime", "binding", "environment", "plan"} {
		files, err := filepath.Glob(filepath.Join("..", name, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, spec := range file.Imports {
				importPath, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(importPath, "/execution/") && strings.HasSuffix(importPath, "shim") {
					t.Errorf("neutral package %s imports peripheral shim %s", path, importPath)
				}
			}
		}
	}
}
