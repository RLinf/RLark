package httpapi

import (
	"slices"
	"testing"

	"github.com/spf13/pflag"
)

func TestClusterAccessEndpointFlags(t *testing.T) {
	const flag = "--cluster-access-endpoints="
	const pin = "api.example.com:6443=192.0.2.10"
	for _, tc := range []struct{ args, want []string }{
		{nil, []string{"*"}},
		{[]string{flag}, nil},
		{[]string{flag + pin}, []string{pin}},
		{[]string{flag + pin, flag + "*"}, []string{pin, "*"}},
	} {
		cfg := DefaultConfig()
		fs := pflag.NewFlagSet("gateway", pflag.ContinueOnError)
		cfg.SetupFlags(fs)
		if err := fs.Parse(tc.args); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(cfg.ClusterAccessEndpoints, tc.want) {
			t.Fatalf("args %v: got %v, want %v", tc.args, cfg.ClusterAccessEndpoints, tc.want)
		}
	}
}
