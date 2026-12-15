package httpapi

import (
	"net/http"

	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/proxy"
)

func rewriteTensorBoardResponse(resp *http.Response, prefix string) error {
	return proxy.RewriteTensorBoardResponse(resp, prefix)
}
