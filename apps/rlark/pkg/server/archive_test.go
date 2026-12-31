package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/archive"
)

func TestArchiveRequiresAdminPermissionAtEveryEntry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, handler := range []func(*Server) gin.HandlerFunc{
		func(s *Server) gin.HandlerFunc { return s.snapshotList("jobs") }, func(s *Server) gin.HandlerFunc { return s.snapshotGet("jobs", false) },
		func(s *Server) gin.HandlerFunc { return s.snapshotTags }, func(s *Server) gin.HandlerFunc { return s.snapshotRestore },
		func(s *Server) gin.HandlerFunc { return s.snapshotDeleteJob },
		func(s *Server) gin.HandlerFunc { return s.snapshotInstances("jobs") },
	} {
		for _, allowed := range []bool{false, true} {
			s := NewServer(DefaultConfig())
			s.archiveStore = &archive.Postgres{}
			r := gin.New()
			r.Use(func(c *gin.Context) {
				meta := map[string]string{apis.MetaCertRole: "admin"}
				if allowed {
					meta[apis.MetaPermissionAdmin] = "true"
				}
				c.Set(ContextKeyCertMeta, meta)
			})
			r.POST("/probe", handler(s))
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/probe?scope=invalid", strings.NewReader("invalid JSON"))
			r.ServeHTTP(w, req)
			want := http.StatusForbidden
			if allowed {
				want = http.StatusBadRequest
			}
			if w.Code != want {
				t.Fatalf("permission=%v status=%d", allowed, w.Code)
			}
		}
	}
}
