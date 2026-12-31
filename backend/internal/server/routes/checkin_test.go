//go:build unit

package routes

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCheckinRouteBoundaries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	h := &handler.Handlers{Checkin: handler.NewCheckinHandler(nil), Admin: &handler.AdminHandlers{Checkin: admin.NewCheckinHandler(nil, nil)}}
	auth := func(c *gin.Context) {
		if role := c.GetHeader("Test-Role"); role != "" {
			c.Set(string(middleware.ContextKeyUserRole), role)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 123})
		} else {
			c.AbortWithStatus(401)
			return
		}
		c.Next()
	}
	audit := func(c *gin.Context) { c.Header("Test-Audit", "true"); c.Next() }
	group := router.Group("/api/v1")
	RegisterUserRoutes(group, h, middleware.JWTAuthMiddleware(auth), nil, middleware.AuditLogMiddleware(audit), nil, nil)
	RegisterAdminRoutes(group, h, middleware.AdminAuthMiddleware(auth), middleware.AuditLogMiddleware(audit), middleware.StepUpAuthMiddleware(auth), nil, nil)
	const mine = "/api/v1/user/checkin"
	const cfg = "/api/v1/admin/tiers/1/checkin"
	const master = "/api/v1/admin/tiers/checkin-switch"
	for _, tc := range []struct {
		method, path, role, body string
		status                   int
	}{
		{"GET", mine, "", "", 401}, {"POST", mine, "", "", 401}, {"POST", mine + "/claim", "", "", 401},
		{"POST", mine, "user", "{}", 400}, {"GET", cfg, "user", "", 403}, {"PUT", cfg, "user", "{}", 403},
		{"GET", cfg, "", "", 401}, {"PUT", cfg, "admin", `{"enabled":null}`, 400},
		{"GET", master, "", "", 401}, {"PUT", master, "", "", 401},
		{"GET", master, "user", "", 403}, {"PUT", master, "user", `{"enabled":true}`, 403},
		{"PUT", master, "admin", "{}", 400}, {"PUT", master, "admin", `{"enabled":null}`, 400},
		{"PUT", master, "admin", `{"enabled":"true"}`, 400},
		{"PUT", cfg, "admin", `{"enabled":true,"min_cents":0.3}`, 400},
		{"PUT", cfg, "admin", `{"enabled":true}`, 400}, {"PUT", cfg, "admin", `{"enabled":false,"min_cents":200}`, 400},
	} {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Test-Role", tc.role)
		router.ServeHTTP(res, req)
		require.Equal(t, tc.status, res.Code, tc.path)
		if tc.role != "" {
			require.Equal(t, "true", res.Header().Get("Test-Audit"))
		}
	}
}
