package archiveapi

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeRejectsUnknownTrailingAndOversizedInput(t *testing.T) {
	for _, body := range []string{`{"kind":"jobs","unknown":true}`, `{} {}`, strings.Repeat(" ", 1024*1024) + `{}`} {
		var q Query
		r := httptest.NewRequest("POST", "/query", strings.NewReader(body))
		if DecodeRequest(httptest.NewRecorder(), r, &q) == nil {
			t.Fatal("invalid contract accepted")
		}
	}
}
