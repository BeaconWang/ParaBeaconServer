package middleware

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func newHardenedEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(HTTPHardening(nil))
	readBody := func(c *gin.Context) {
		if _, err := io.ReadAll(c.Request.Body); err != nil {
			c.Status(http.StatusRequestEntityTooLarge)
			return
		}
		c.Status(http.StatusOK)
	}
	engine.POST("/api/v1/admin/airspace", readBody)
	engine.POST("/api/v1/asfc/uploads", readBody)
	engine.POST("/api/v1/admin/app/releases", readBody)
	engine.POST("/api/v1/files", readBody)
	engine.POST("/api/v1/user/profile-image", readBody)
	engine.POST("/api/v1/dashboard-layouts", readBody)
	engine.POST("/api/v1/flight-logs", readBody)
	engine.PUT("/api/v1/flight-logs/sync", readBody)
	engine.PUT("/api/v1/flight-logs/syncs/:sync_id/batches/:batch_index", readBody)
	engine.PUT("/api/v1/flight-logs/syncs/:sync_id/flights/:flight_index", readBody)
	engine.POST("/api/v1/admin/account-groups", readBody)
	return engine
}

func TestHTTPHardeningAllowsLargeAirspaceUpload(t *testing.T) {
	engine := newHardenedEngine()
	body := bytes.Repeat([]byte("A"), 2<<20)

	for _, path := range []string{"/api/v1/admin/airspace", "/api/v1/admin/app/releases", "/api/v1/files", "/api/v1/asfc/uploads"} {
		request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Errorf("%s status = %d, want 200", path, response.Code)
		}
	}
}

func TestHTTPHardeningAllowsLargeUploadRoutesWithOwnLimits(t *testing.T) {
	engine := newHardenedEngine()
	body := bytes.Repeat([]byte("A"), 2<<20)

	tests := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/user/profile-image"},
		{http.MethodPost, "/api/v1/dashboard-layouts"},
		{http.MethodPost, "/api/v1/flight-logs"},
		{http.MethodPut, "/api/v1/flight-logs/sync"},
		{http.MethodPut, "/api/v1/flight-logs/syncs/7b8752b8-b790-4c49-960f-5d98d44b73ea/batches/0"},
		{http.MethodPut, "/api/v1/flight-logs/syncs/7b8752b8-b790-4c49-960f-5d98d44b73ea/flights/1"},
	}
	for _, test := range tests {
		request := httptest.NewRequest(test.method, test.path, bytes.NewReader(body))
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Errorf("%s %s status = %d, want 200", test.method, test.path, response.Code)
		}
	}
}

func TestHTTPHardeningStillCapsSmallJSONEndpoints(t *testing.T) {
	engine := newHardenedEngine()
	body := bytes.Repeat([]byte("A"), 2<<20)

	request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/account-groups", bytes.NewReader(body))
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", response.Code)
	}
}
