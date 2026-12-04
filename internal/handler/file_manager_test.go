package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/parabeacon/server/internal/service"
)

func newTestFileManagerEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	manager, err := service.NewFileManager(filepath.Join(t.TempDir(), "files"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	handler := NewFileManagerHandler(manager)
	engine := gin.New()
	engine.GET("/api/v1/files", handler.List)
	engine.POST("/api/v1/files", handler.Upload)
	engine.DELETE("/api/v1/files", handler.Delete)
	engine.POST("/api/v1/files/directories", handler.CreateDirectory)
	engine.GET("/api/v1/files/download", handler.Download)
	return engine
}

func TestFileManagerHandlerRoundTrip(t *testing.T) {
	engine := newTestFileManagerEngine(t)

	createBody := strings.NewReader(`{"path":"/docs"}`)
	createRequest := httptest.NewRequest(http.MethodPost, "/api/v1/files/directories", createBody)
	createRequest.Header.Set("Content-Type", "application/json")
	createResponse := httptest.NewRecorder()
	engine.ServeHTTP(createResponse, createRequest)
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("create directory status = %d: %s", createResponse.Code, createResponse.Body.String())
	}

	var payload bytes.Buffer
	writer := multipart.NewWriter(&payload)
	part, err := writer.CreateFormFile("file", "report.txt")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write([]byte("flight report")); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	uploadRequest := httptest.NewRequest(http.MethodPost, "/api/v1/files?dir=/docs", &payload)
	uploadRequest.Header.Set("Content-Type", writer.FormDataContentType())
	uploadResponse := httptest.NewRecorder()
	engine.ServeHTTP(uploadResponse, uploadRequest)
	if uploadResponse.Code != http.StatusCreated {
		t.Fatalf("upload status = %d: %s", uploadResponse.Code, uploadResponse.Body.String())
	}

	listResponse := httptest.NewRecorder()
	engine.ServeHTTP(listResponse, httptest.NewRequest(http.MethodGet, "/api/v1/files?dir=/docs", nil))
	if listResponse.Code != http.StatusOK {
		t.Fatalf("list status = %d: %s", listResponse.Code, listResponse.Body.String())
	}
	var listing service.FileManagerListing
	if err := json.Unmarshal(listResponse.Body.Bytes(), &listing); err != nil {
		t.Fatalf("decode listing: %v", err)
	}
	if listing.Path != "/docs" || len(listing.Entries) != 1 || listing.Entries[0].Name != "report.txt" {
		t.Fatalf("listing = %#v", listing)
	}

	downloadResponse := httptest.NewRecorder()
	engine.ServeHTTP(downloadResponse, httptest.NewRequest(http.MethodGet, "/api/v1/files/download?path=/docs/report.txt", nil))
	if downloadResponse.Code != http.StatusOK {
		t.Fatalf("download status = %d: %s", downloadResponse.Code, downloadResponse.Body.String())
	}
	if got := downloadResponse.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment") {
		t.Fatalf("content disposition = %q", got)
	}
	content, _ := io.ReadAll(downloadResponse.Body)
	if string(content) != "flight report" {
		t.Fatalf("downloaded content = %q", string(content))
	}

	deleteResponse := httptest.NewRecorder()
	engine.ServeHTTP(deleteResponse, httptest.NewRequest(http.MethodDelete, "/api/v1/files?path=/docs/report.txt", nil))
	if deleteResponse.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d: %s", deleteResponse.Code, deleteResponse.Body.String())
	}

	missingResponse := httptest.NewRecorder()
	engine.ServeHTTP(missingResponse, httptest.NewRequest(http.MethodGet, "/api/v1/files/download?path=/docs/report.txt", nil))
	if missingResponse.Code != http.StatusNotFound {
		t.Fatalf("missing download status = %d: %s", missingResponse.Code, missingResponse.Body.String())
	}
}

func TestFileManagerHandlerRejectsEscapingPaths(t *testing.T) {
	engine := newTestFileManagerEngine(t)

	for _, target := range []string{"/api/v1/files?path=/../etc/passwd", "/api/v1/files/download?path=/../etc/passwd"} {
		response := httptest.NewRecorder()
		method := http.MethodDelete
		if strings.Contains(target, "download") {
			method = http.MethodGet
		}
		engine.ServeHTTP(response, httptest.NewRequest(method, target, nil))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s %s status = %d: %s", method, target, response.Code, response.Body.String())
		}
	}

	response := httptest.NewRecorder()
	createRequest := httptest.NewRequest(http.MethodPost, "/api/v1/files/directories", strings.NewReader(`{"path":"../../escape"}`))
	createRequest.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(response, createRequest)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("escaping directory status = %d: %s", response.Code, response.Body.String())
	}
}
