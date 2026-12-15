package testutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// TestImageWorkflowMatrices ensures PR builds exercise every released image
// and source moves cannot leave CI pointing at missing Dockerfiles.
func TestImageWorkflowMatrices(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate source tree")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../.."))
	type image struct {
		Image      string `json:"image"`
		Dockerfile string `json:"dockerfile"`
	}
	type job struct {
		Uses     string `json:"uses"`
		Strategy struct {
			Matrix struct {
				Include []image `json:"include"`
			} `json:"matrix"`
		} `json:"strategy"`
		With struct {
			Publish   bool   `json:"publish"`
			Platforms string `json:"platforms"`
		} `json:"with"`
	}
	expected := []image{
		{"rlark", "apps/rlark/Dockerfile"},
		{"rlark-gateway", "apps/rlark-gateway/Dockerfile"},
		{"rlarkadm", "apps/rlarkadm/Dockerfile"},
		{"rlark-ui", "apps/rlark-ui/Dockerfile"},
		{"embodied-runtime", "apps/embodied-runtime/Dockerfile"},
	}
	for _, tc := range []struct {
		file    string
		job     string
		publish bool
	}{
		{"docker-build.yml", "build-images", false},
		{"release.yml", "build-push-images", true},
	} {
		t.Run(tc.file, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(root, ".github/workflows", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			var workflow struct {
				Jobs map[string]job `json:"jobs"`
			}
			if err := yaml.Unmarshal(data, &workflow); err != nil {
				t.Fatal(err)
			}
			build := workflow.Jobs[tc.job]
			if build.Uses != "./.github/workflows/docker-image.yml" {
				t.Fatalf("image job must use shared build logic, got %s", build.Uses)
			}
			if !reflect.DeepEqual(build.Strategy.Matrix.Include, expected) {
				t.Fatalf("image matrix = %v, want %v", build.Strategy.Matrix.Include, expected)
			}
			if build.With.Publish != tc.publish {
				t.Fatal("publish policy changed")
			}
			if tc.publish && build.With.Platforms != "linux/amd64,linux/arm64" {
				t.Fatal("release architecture matrix changed")
			}
			for _, entry := range build.Strategy.Matrix.Include {
				if _, err := os.Stat(filepath.Join(root, entry.Dockerfile)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestReleaseMetadataSurvivesApplicationExtraction(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate source tree")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../.."))
	read := func(path string) string {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, path := range []string{"apps/rlark/Dockerfile", "apps/rlark-gateway/Dockerfile", "apps/rlarkadm/Dockerfile"} {
		data := read(path)
		for _, required := range []string{"ARG VERSION=dev", "ARG COMMIT=unknown", "ARG BUILD_TIME=unknown", "pkg/version.Version=${VERSION}", "pkg/version.Commit=${COMMIT}", "pkg/version.BuildTime=${BUILD_TIME}", "-ldflags="} {
			if !strings.Contains(data, required) {
				t.Errorf("%s lacks %s", path, required)
			}
		}
	}
	for _, path := range []string{"apps/rlark/Makefile", "apps/rlark-gateway/Makefile", "apps/rlarkadm/Makefile"} {
		for _, variable := range []string{"VERSION", "COMMIT", "BUILD_TIME"} {
			if !strings.Contains(read(path), "--build-arg "+variable+"=$("+variable+")") {
				t.Errorf("%s does not pass %s", path, variable)
			}
		}
	}
	workflow := read(".github/workflows/release.yml")
	for _, required := range []string{"image-prefix: ${{ needs.prepare.outputs.image_prefix }}", "prerelease: ${{ needs.prepare.outputs.is_prerelease == 'true' }}", "build-time: ${{ needs.prepare.outputs.build_time }}", "pattern: binaries-*", "dist/checksums.txt", "body_path: ${{ steps.release_notes.outputs.notes_file }}", "continue-on-error: true"} {
		if !strings.Contains(workflow, required) {
			t.Errorf("release workflow lacks %s", required)
		}
	}
	if strings.Contains(workflow, "name: ${{ github.ref_name }}") {
		t.Fatal("release overwrites hand-written title")
	}
	shared := read(".github/workflows/docker-image.yml")
	for _, required := range []string{"inputs.prerelease && format('ghcr.io/{0}/{1}:{2}'", "inputs.image-prefix", "VERSION=${{ github.ref_name }}", "COMMIT=${{ github.sha }}", "BUILD_TIME=${{ inputs.build-time }}"} {
		if !strings.Contains(shared, required) {
			t.Errorf("shared image workflow lacks %s", required)
		}
	}
}

func TestGitLabImageApplicationCoverage(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate source tree")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "../../../.."))
	data, err := os.ReadFile(filepath.Join(root, ".gitlab-ci.yml"))
	if errors.Is(err, fs.ErrNotExist) {
		// The GitLab pipeline is not part of the published distribution, so this
		// coverage check only applies where the file is present.
		t.Skip("no .gitlab-ci.yml in this distribution")
	}
	if err != nil {
		t.Fatal(err)
	}
	// GitLab !reference tags require GitLab's template resolver; check local
	// job blocks without pretending to validate the private included templates.
	text := string(data)
	for _, image := range []string{"rlark", "rlark-gateway", "rlarkadm", "rlark-ui", "embodied-runtime"} {
		for _, kind := range []string{"dev", "rel"} {
			name := "build-" + image + "-image-" + kind + ":"
			start := strings.Index(text, "\n"+name)
			if start < 0 {
				t.Errorf("GitLab lacks %s", name)
				continue
			}
			block := text[start+1:]
			if end := strings.Index(block, "\n\nbuild-"); end >= 0 {
				block = block[:end]
			}
			if !strings.Contains(block, "TARGET: docker-push-"+image) {
				t.Errorf("%s has incorrect build target", name)
			}
		}
	}
	for _, required := range []string{`VERSION="${CI_COMMIT_TAG:-$IMAGE_VERSION}"`, `COMMIT="$CI_COMMIT_SHA"`, `BUILD_TIME="$CI_PIPELINE_CREATED_AT"`} {
		if !strings.Contains(text, required) {
			t.Errorf("GitLab lacks metadata %s", required)
		}
	}
	if strings.Contains(text, "TARGET: docker-push-rlark-upgrade") {
		t.Fatal("GitLab builds a separate worker image")
	}
}
