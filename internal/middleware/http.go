package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// allowsLargeBody lists the upload endpoints that enforce their own, larger
// body limits. The global 1 MiB cap must not wrap their bodies first, or a
// larger upload fails with a body-read error before the handler can apply its
// own limit.
func allowsLargeBody(method, path string) bool {
	switch method {
	case http.MethodPost:
		switch path {
		case "/api/v1/admin/app/releases",
			"/api/v1/admin/airspace",
			"/api/v1/asfc/uploads",
			"/api/v1/chat/media",
			"/api/v1/files",
			"/api/v1/user/profile-image",
			"/api/v1/dashboard-layouts",
			"/api/v1/flight-logs":
			return true
		}
	case http.MethodPut:
		if path == "/api/v1/flight-logs/sync" {
			return true
		}
		return strings.HasPrefix(path, "/api/v1/flight-logs/syncs/")
	}
	return false
}

func HTTPHardening(allowedOrigins []string) gin.HandlerFunc {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		allowed[origin] = struct{}{}
	}

	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("Cache-Control", "no-store")
		if !allowsLargeBody(c.Request.Method, c.Request.URL.Path) {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		}

		origin := c.GetHeader("Origin")
		if _, ok := allowed[origin]; ok && origin != "" {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Vary", "Origin")
			c.Header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-APK-Version, X-APK-Version-Code")
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}
