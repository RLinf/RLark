package testutil

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestApplicationDependencyBoundaries prevents extraction from becoming a
// directory-only change with reverse dependencies on application assembly.
func TestApplicationDependencyBoundaries(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate source tree")
	}
	apps := filepath.Clean(filepath.Join(filepath.Dir(source), "../../.."))
	const prefix = "github.com/rlinf/rlark/apps/"
	for _, boundary := range []struct {
		app       string
		forbidden []string
	}{
		{app: "rlark", forbidden: []string{"rlark-gateway", "rlarkadm"}},
		{app: "rlark-gateway", forbidden: []string{"rlarkadm"}},
		{app: "rlarkadm", forbidden: []string{"rlark-gateway"}},
	} {
		t.Run(boundary.app, func(t *testing.T) {
			for _, tree := range []string{"cmd", "pkg"} {
				err := filepath.WalkDir(filepath.Join(apps, boundary.app, tree), func(path string, entry fs.DirEntry, err error) error {
					if err != nil {
						return err
					}
					if entry.IsDir() || !strings.HasSuffix(path, ".go") {
						return nil
					}
					file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
					if err != nil {
						return err
					}
					for _, imported := range file.Imports {
						value, err := strconv.Unquote(imported.Path.Value)
						if err != nil {
							return err
						}
						for _, app := range boundary.forbidden {
							blocked := prefix + app
							if value == blocked || strings.HasPrefix(value, blocked+"/") {
								t.Errorf("%s imports application implementation %s", path, value)
							}
						}
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// TestApplicationPackageBoundaries protects the direction below app assembly.
func TestApplicationPackageBoundaries(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate source tree")
	}
	apps := filepath.Clean(filepath.Join(filepath.Dir(source), "../../.."))
	for _, boundary := range []struct {
		app      string
		packages map[string][]string
	}{
		{"rlark-gateway", map[string][]string{
			"gateway":         {"httpapi", "access", "proxy", "appdata", "tenantstore"},
			"httpapi":         {"access", "clusteraccess", "resources", "storage", "proxy", "appdata", "coreclient", "tenant"},
			"clusteraccess":   {},
			"coreclient":      {},
			"appdata":         {"access", "clusteraccess", "directoryschema"},
			"directoryschema": {"tenant"},
			"tenant":          {},
			"tenantstore":     {"tenant", "directoryschema"},
			"access":          {"tenant", "directoryschema"}, "resources": {}, "storage": {}, "restore": {}, "proxy": {},
		}},
		{"rlarkadm", map[string][]string{
			"administration":  {"certificate", "component", "deployment"},
			"component":       {"component", "health", "deployment/context"},
			"certificate":     {"component/types"},
			"deployment":      {"deployment", "component", "certificate", "health"},
			"health":          {"component/constants", "component/types", "deployment/context"},
			"upgradeexecutor": {"administration", "component/types"},
			"servercli":       {},
		}},
	} {
		t.Run(boundary.app, func(t *testing.T) {
			root := filepath.Join(apps, boundary.app, "pkg")
			prefix := "github.com/rlinf/rlark/apps/" + boundary.app + "/pkg/"
			err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if entry.IsDir() || !strings.HasSuffix(path, ".go") {
					return nil
				}
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				for _, segment := range strings.Split(filepath.ToSlash(rel), "/") {
					if segment == "internal" {
						t.Errorf("%s introduces an internal implementation directory", path)
					}
				}
				owner := strings.Split(filepath.ToSlash(rel), "/")[0]
				allowed, ok := boundary.packages[owner]
				if !ok {
					t.Errorf("%s is outside the supported pkg layout", path)
				}
				file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
				if err != nil {
					return err
				}
				for _, imported := range file.Imports {
					value, err := strconv.Unquote(imported.Path.Value)
					if err != nil {
						return err
					}
					if boundary.app == "rlark-gateway" && owner == "appdata" {
						for _, blocked := range []string{"github.com/rlinf/rlark/apps/rlark/pkg/db", "github.com/rlinf/rlark/apps/rlark/pkg/persistence"} {
							if value == blocked || strings.HasPrefix(value, blocked+"/") {
								t.Errorf("%s imports core storage implementation %s", path, value)
							}
						}
					}
					if boundary.app == "rlark-gateway" && !strings.HasSuffix(path, "_test.go") {
						// Provider tests use the real schema. Runtime account access never runs DDL.
						if owner == "access" && value == prefix+"directoryschema" {
							t.Errorf("%s imports schema initialization in runtime access code", path)
						}
						for _, blocked := range []string{"github.com/rlinf/rlark/apps/rlark/pkg/db", "github.com/rlinf/rlark/apps/rlark/pkg/persistence", "github.com/rlinf/rlark/apps/rlark/pkg/archive"} {
							if value == blocked || strings.HasPrefix(value, blocked+"/") {
								t.Errorf("%s imports core storage implementation %s", path, value)
							}
						}
					}
					if !strings.HasPrefix(value, prefix) {
						continue
					}
					target := strings.TrimPrefix(value, prefix)
					permitted := false
					for _, pkg := range allowed {
						if target == pkg || strings.HasPrefix(target, pkg+"/") {
							permitted = true
							break
						}
					}
					if !permitted {
						t.Errorf("%s imports forbidden package %s", path, value)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
