package server

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"
)

// TestProbeSemantics verifies the liveness/readiness separation contract:
//   - livez and healthz always return 200 — they are pure process-liveness signals
//     that external dependency faults cannot fix by restarting.
//   - readyz only fails when the process has not completed its startup milestone
//     (peerBroadcasted=false). A runtime DB outage does NOT flip ready to false
//     because Server can still proxy API traffic and relay SSH tunnels — the
//     DB-dependent certificate-sign and archive handlers return 503 at their own
//     layer rather than taking the whole Server out of service.
func TestProbeSemantics(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("livez_is_pure_process_check", func(t *testing.T) {
		s := NewServer(DefaultConfig())
		s.peerBroadcasted.Store(false) // 未完成启动
		sqlDB := sql.OpenDB(pgdriver.NewConnector())
		if err := sqlDB.Close(); err != nil {
			t.Fatal(err)
		}
		s.dbClient = &db.DB{DB: bun.NewDB(sqlDB, pgdialect.New())}
		r := gin.New()
		s.registerUnsafeHTTPHandlers(r)

		// livez 始终 OK，无论启动状态和 DB 状态如何。
		for _, path := range []string{"/livez", "/healthz"} {
			response := httptest.NewRecorder()
			r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
			if response.Code != http.StatusOK {
				t.Fatalf("%s = %d, want 200", path, response.Code)
			}
		}
	})

	t.Run("readyz_depends_on_peer_broadcast", func(t *testing.T) {
		s := NewServer(DefaultConfig())
		r := gin.New()
		s.registerUnsafeHTTPHandlers(r)

		response := httptest.NewRecorder()
		r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("pre-broadcast readyz = %d, want 503", response.Code)
		}

		s.peerBroadcasted.Store(true)
		response = httptest.NewRecorder()
		r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("post-broadcast readyz = %d, want 200", response.Code)
		}
	})

	t.Run("readyz_does_not_fail_on_db_outage", func(t *testing.T) {
		s := NewServer(DefaultConfig())
		s.peerBroadcasted.Store(true)
		sqlDB := sql.OpenDB(pgdriver.NewConnector())
		if err := sqlDB.Close(); err != nil {
			t.Fatal(err)
		}
		s.dbClient = &db.DB{DB: bun.NewDB(sqlDB, pgdialect.New())}
		r := gin.New()
		s.registerUnsafeHTTPHandlers(r)

		response := httptest.NewRecorder()
		r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("DB-outage readyz = %d, want 200 (graceful degradation)", response.Code)
		}
	})

	t.Run("readyz_ok_without_db_configured", func(t *testing.T) {
		s := NewServer(DefaultConfig())
		s.peerBroadcasted.Store(true)
		s.dbClient = nil
		r := gin.New()
		s.registerUnsafeHTTPHandlers(r)

		response := httptest.NewRecorder()
		r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("database-free readyz = %d, want 200", response.Code)
		}
	})
}
