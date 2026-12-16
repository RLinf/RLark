package component

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// chartPath locates the control-plane chart from this module directory.
const chartPath = "../../../../charts/rlark-control-plane"

func renderChart(t *testing.T, args ...string) string {
	t.Helper()
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is not installed")
	}
	abs, err := filepath.Abs(chartPath)
	if err != nil {
		t.Fatalf("resolve chart path: %v", err)
	}
	out, err := exec.Command(helm, append([]string{"template", "rlark", abs, "-f", "testdata/database-values.yaml"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm template failed: %v\n%s", err, out)
	}
	return string(out)
}

// Gateway and Controller Manager sign and proxy through the Server deployed by
// the same release. Without an explicit address they fall back to the built-in
// default namespace and reach a different installation.
func TestChartRendersServerAddressFromReleaseNamespace(t *testing.T) {
	rendered := renderChart(t, "--namespace", "rlark-custom")
	want := "--server-address=https://rlark-server.rlark-custom.svc:8443"
	if got := strings.Count(rendered, want); got != 2 {
		t.Fatalf("expected %q in both gateway and controller-manager args, found %d occurrences in:\n%s", want, got, rendered)
	}
}

func TestChartServerAddressOverride(t *testing.T) {
	rendered := renderChart(t, "--namespace", "rlark-custom", "--set", "serverAddress=https://rlark.example.com:9443")
	want := "--server-address=https://rlark.example.com:9443"
	if got := strings.Count(rendered, want); got != 2 {
		t.Fatalf("expected %q in both gateway and controller-manager args, found %d occurrences in:\n%s", want, got, rendered)
	}
	if strings.Contains(rendered, "rlark-server.rlark-custom.svc:8443") {
		t.Fatalf("override must replace the namespace-derived address:\n%s", rendered)
	}
}
