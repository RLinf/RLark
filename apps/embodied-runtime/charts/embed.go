// Package charts provides the single source of Embodied Runtime chart assets.
package charts

import (
	"embed"
	"io/fs"
)

//go:embed all:embodied-runtime
var assets embed.FS

// EmbodiedRuntime returns the chart rooted at Chart.yaml, including Helm helpers.
func EmbodiedRuntime() fs.FS {
	chart, err := fs.Sub(assets, "embodied-runtime")
	if err != nil {
		panic(err)
	}
	return chart
}
