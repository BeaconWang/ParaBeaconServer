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
	current    *service.AirspaceSnapshot
	files      []service.AirspaceFile
	added      string
	addedBody  string
	selected   string
	deleted    string
	downloaded string
}

func (s *airspaceHandlerTestService) Current(context.Context) (*service.AirspaceSnapshot, error) {
	if s.current == nil {
		return nil, service.ErrAirspaceNotFound
	}
	return s.current, nil
}

func (s *airspaceHandlerTestService) List(context.Context) (service.AirspaceListing, error) {
	listing := service.AirspaceListing{Files: s.files}
	if s.current != nil {
		file := s.current.AirspaceFile
		file.Current = true
		listing.Current = &file
	}
	return listing, nil
}

func (s *airspaceHandlerTestService) Add(_ context.Context, filename string, source io.Reader) (*service.AirspaceFile, error) {
	content, err := io.ReadAll(source)
	if err != nil {
		return nil, err
	}
	s.added, s.addedBody = filename, string(content)
	return &service.AirspaceFile{Filename: filename, SizeBytes: int64(len(content)), Current: true}, nil
}

func (s *airspaceHandlerTestService) Select(_ context.Context, filename string) (*service.AirspaceFile, error) {
	if filename != "known.txt" {
		return nil, service.ErrAirspaceNotFound
	}
	s.selected = filename
	return &service.AirspaceFile{Filename: filename, Current: true}, nil
}

func (s *airspaceHandlerTestService) Delete(_ context.Context, filename string) error {
	if filename != "known.txt" {
		return service.ErrAirspaceNotFound
	}
	s.deleted = filename
	return nil
}

func (s *airspaceHandlerTestService) Open(_ context.Context, filename string) (*service.AirspaceSnapshot, error) {
	if filename != "known.txt" {
		return nil, service.ErrAirspaceNotFound
	}
	s.downloaded = filename
	snapshot := testAirspaceSnapshot()
	snapshot.Filename = filename
	return snapshot, nil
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

func newAirspaceTestEngine(fake *airspaceHandlerTestService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	handler := NewAirspaceHandler(fake)
	engine := gin.New()
	engine.GET("/api/v1/airspace", handler.Download)
	engine.GET("/api/v1/airspace/current", handler.CurrentFile)
	engine.GET("/api/v1/airspace/files/:filename", handler.DownloadFile)
	engine.GET("/api/v1/admin/airspace", handler.List)
	engine.POST("/api/v1/admin/airspace", handler.Add)
	engine.PUT("/api/v1/admin/airspace/current", handler.Select)
	engine.DELETE("/api/v1/admin/airspace/:filename", handler.Delete)
	return engine
}

func TestAirspaceDownloadServesFileWithVerificationHeaders(t *testing.T) {
	snapshot := testAirspaceSnapshot()
	engine := newAirspaceTestEngine(&airspaceHandlerTestService{current: snapshot})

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
	snapshot := testAirspaceSnapshot()
	engine := newAirspaceTestEngine(&airspaceHandlerTestService{current: snapshot})

	request := httptest.NewRequest(http.MethodGet, "/api/v1/airspace", nil)
	request.Header.Set("If-None-Match", `"`+snapshot.SHA256+`"`)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304", response.Code)
	}
}

func TestAirspaceDownloadReturnsNotFoundWithoutFile(t *testing.T) {
	engine := newAirspaceTestEngine(&airspaceHandlerTestService{})
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/airspace", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d", response.Code)
	}
}

func TestAirspaceCurrentReportsFilenameAsTitle(t *testing.T) {
	snapshot := testAirspaceSnapshot()
	engine := newAirspaceTestEngine(&airspaceHandlerTestService{current: snapshot})

	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/airspace/current", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	if !strings.Contains(body, `"filename":"airspace.txt"`) || !strings.Contains(body, `"download_url":"/api/v1/airspace"`) || !strings.Contains(body, `"current":true`) {
		t.Fatalf("body = %s", body)
	}

	empty := httptest.NewRecorder()
	newAirspaceTestEngine(&airspaceHandlerTestService{}).ServeHTTP(empty, httptest.NewRequest(http.MethodGet, "/api/v1/airspace/current", nil))
	if got := strings.TrimSpace(empty.Body.String()); got != `{"airspace":null}` {
		t.Fatalf("empty body = %q", got)
	}
}

func TestAirspaceListReportsFilesAndCurrent(t *testing.T) {
	fake := &airspaceHandlerTestService{
		current: testAirspaceSnapshot(),
		files:   []service.AirspaceFile{{Filename: "airspace.txt", SizeBytes: 10, Current: true}, {Filename: "other.txt", SizeBytes: 20}},
	}
	response := httptest.NewRecorder()
	newAirspaceTestEngine(fake).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/admin/airspace", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	if !strings.Contains(body, `"current":{`) || !strings.Contains(body, `"other.txt"`) {
		t.Fatalf("body = %s", body)
	}
}

func TestAirspaceAddAcceptsMultipartUploadAndUsesFilename(t *testing.T) {
	fake := &airspaceHandlerTestService{}
	engine := newAirspaceTestEngine(fake)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("airspace", "China 2026.txt")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	content := "AC R\nAN UPLOADED\n"
	if _, err := part.Write([]byte(content)); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/airspace", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", response.Code, response.Body.String())
	}
	if fake.added != "China 2026.txt" || fake.addedBody != content {
		t.Fatalf("service received filename = %q, content = %q", fake.added, fake.addedBody)
	}
	if !strings.Contains(response.Body.String(), `"airspace"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
}

func TestAirspaceAddRequiresMultipartUpload(t *testing.T) {
	engine := newAirspaceTestEngine(&airspaceHandlerTestService{})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/admin/airspace", strings.NewReader("{}"))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d", response.Code)
	}
}

func TestAirspaceSelectAndDelete(t *testing.T) {
	fake := &airspaceHandlerTestService{}
	engine := newAirspaceTestEngine(fake)

	selectRequest := httptest.NewRequest(http.MethodPut, "/api/v1/admin/airspace/current", strings.NewReader(`{"filename":"known.txt"}`))
	selectRequest.Header.Set("Content-Type", "application/json")
	selectResponse := httptest.NewRecorder()
	engine.ServeHTTP(selectResponse, selectRequest)
	if selectResponse.Code != http.StatusOK || fake.selected != "known.txt" {
		t.Fatalf("select status = %d, body = %s", selectResponse.Code, selectResponse.Body.String())
	}

	missingRequest := httptest.NewRequest(http.MethodPut, "/api/v1/admin/airspace/current", strings.NewReader(`{"filename":"missing.txt"}`))
	missingRequest.Header.Set("Content-Type", "application/json")
	missingResponse := httptest.NewRecorder()
	engine.ServeHTTP(missingResponse, missingRequest)
	if missingResponse.Code != http.StatusNotFound {
		t.Fatalf("missing select status = %d", missingResponse.Code)
	}

	deleteResponse := httptest.NewRecorder()
	engine.ServeHTTP(deleteResponse, httptest.NewRequest(http.MethodDelete, "/api/v1/admin/airspace/known.txt", nil))
	if deleteResponse.Code != http.StatusNoContent || fake.deleted != "known.txt" {
		t.Fatalf("delete status = %d, body = %s", deleteResponse.Code, deleteResponse.Body.String())
	}
}

func TestAirspaceDownloadFileServesStoredFile(t *testing.T) {
	fake := &airspaceHandlerTestService{}
	response := httptest.NewRecorder()
	newAirspaceTestEngine(fake).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/airspace/files/known.txt", nil))
	if response.Code != http.StatusOK || fake.downloaded != "known.txt" {
		t.Fatalf("status = %d, downloaded = %q", response.Code, fake.downloaded)
	}
	if got := response.Header().Get("Content-Disposition"); !strings.Contains(got, "known.txt") {
		t.Fatalf("Content-Disposition = %q", got)
	}
}
