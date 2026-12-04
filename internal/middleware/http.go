package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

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
		// Multipart upload endpoints enforce their own, larger body limits, so the
		// global 1 MiB cap must not apply to them.
		isLargeUpload := c.Request.Method == http.MethodPost &&
			(c.Request.URL.Path == "/api/v1/admin/app/releases" ||
				c.Request.URL.Path == "/api/v1/admin/airspace" ||
				c.Request.URL.Path == "/api/v1/chat/media" ||
				c.Request.URL.Path == "/api/v1/files")
		if !isLargeUpload {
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
