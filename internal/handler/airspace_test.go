package handler

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/parabeacon/server/internal/service"
)

type airspaceHandlerTestService struct {
	current  *service.AirspaceSnapshot
	filename string
	content  string
}

func (s *airspaceHandlerTestService) Current(context.Context) (*service.AirspaceSnapshot, error) {
	if s.current == nil {
		return nil, service.ErrAirspaceNotFound
	}
	return s.current, nil
}

func (s *airspaceHandlerTestService) Replace(_ context.Context, filename string, source io.Reader) (*service.AirspaceSnapshot, error) {
	content, err := io.ReadAll(source)
	if err != nil {
		return nil, err
	}
	s.filename, s.content = filename, string(content)
	return s.current, nil
}

func testAirspaceSnapshot() *service.AirspaceSnapshot {
	content := []byte("AC R\nAN CTR TEST\nAL SFC\nAH 3500ft\n")
	return &service.AirspaceSnapshot{
		AirspaceFile: service.AirspaceFile{
			Filename:  "airspace.txt",
			SizeBytes: int64(len(content)),
			SHA256:    strings.Repeat("a", 64),
			UpdatedAt: time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC),
		},
		Content: content,
	}
}

func TestAirspaceDownloadServesFileWithVerificationHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	snapshot := testAirspaceSnapshot()
	engine := gin.New()
	engine.GET("/api/v1/airspace", NewAirspaceHandler(&airspaceHandlerTestService{current: snapshot}).Download)

	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/airspace", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body.String())
	}
	if got := response.Body.String(); got != string(snapshot.Content) {
		t.Fatalf("body = %q", got)
	}
	for header, want := range map[string]string{
		"Content-Type":           "application/octet-stream",
		"X-Content-Type-Options": "nosniff",
		"Cache-Control":          "no-cache",
		"ETag":                   `"` + snapshot.SHA256 + `"`,
	} {
		if got := response.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if got := response.Header().Get("Content-Disposition"); !strings.Contains(got, "airspace.txt") {
		t.Errorf("Content-Disposition = %q", got)
	}
}

func TestAirspaceDownloadSupportsConditionalRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	snapshot := testAirspaceSnapshot()
	engine := gin.New()
	engine.GET("/api/v1/airspace", NewAirspaceHandler(&airspaceHandlerTestService{current: snapshot}).Download)

	request := httptest.NewRequest(http.MethodGet, "/api/v1/airspace", nil)
	request.Header.Set("If-None-Match", `"`+snapshot.SHA256+`"`)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304", response.Code)
	}
}

func TestAirspaceDownloadReturnsNotFoundWithoutFile(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/api/v1/airspace", NewAirspaceHandler(&airspaceHandlerTestService{}).Download)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/airspace", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d", response.Code)
	}
}

func TestAirspaceStatusReportsMissingFileAsNull(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/api/v1/admin/airspace", NewAirspaceHandler(&airspaceHandlerTestService{}).Status)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/admin/airspace", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d", response.Code)
	}
	if got := strings.TrimSpace(response.Body.String()); got != `{"airspace":null}` {
		t.Fatalf("body = %q", got)
	}
}

func TestAirspaceReplaceAcceptsMultipartUpload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fake := &airspaceHandlerTestService{current: testAirspaceSnapshot()}
	engine := gin.New()
	engine.PUT("/api/v1/admin/airspace", NewAirspaceHandler(fake).Replace)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("airspace", "china.txt")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	content := "AC R\nAN UPLOADED\n"
	if _, err := part.Write([]byte(content)); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.WriteField("filename", "China 2026.txt"); err != nil {
		t.Fatalf("write field: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}

	request := httptest.NewRequest(http.MethodPut, "/api/v1/admin/airspace", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body.String())
	}
	if fake.filename != "China 2026.txt" || fake.content != content {
		t.Fatalf("service received filename = %q, content = %q", fake.filename, fake.content)
	}
	if !strings.Contains(response.Body.String(), `"airspace"`) || !strings.Contains(response.Body.String(), `"download_url":"/api/v1/airspace"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
}

func TestAirspaceReplaceRequiresMultipartUpload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.PUT("/api/v1/admin/airspace", NewAirspaceHandler(&airspaceHandlerTestService{current: testAirspaceSnapshot()}).Replace)
	request := httptest.NewRequest(http.MethodPut, "/api/v1/admin/airspace", strings.NewReader("{}"))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d", response.Code)
	}
}
