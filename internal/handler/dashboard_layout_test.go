package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/parabeacon/server/internal/middleware"
	"github.com/parabeacon/server/internal/service"
)

type dashboardLayoutHandlerTestService struct {
	userID    uuid.UUID
	clientID  string
	name      string
	bundle    json.RawMessage
	summaries []service.DashboardLayoutSummary
	detail    *service.DashboardLayoutDetail
	deleted   bool
}

func (s *dashboardLayoutHandlerTestService) List(_ context.Context, userID uuid.UUID) ([]service.DashboardLayoutSummary, error) {
	s.userID = userID
	return s.summaries, nil
}

func (s *dashboardLayoutHandlerTestService) Get(_ context.Context, userID uuid.UUID, clientID string) (*service.DashboardLayoutDetail, error) {
	s.userID, s.clientID = userID, clientID
	return s.detail, nil
}

func (s *dashboardLayoutHandlerTestService) Save(_ context.Context, userID uuid.UUID, clientID, name string, bundle json.RawMessage, _ time.Time) (service.DashboardLayoutSummary, error) {
	s.userID, s.clientID, s.name, s.bundle = userID, clientID, name, bundle
	return service.DashboardLayoutSummary{ID: clientID, Name: name, PageCount: 1}, nil
}

func (s *dashboardLayoutHandlerTestService) Rename(_ context.Context, userID uuid.UUID, clientID, name string) (*service.DashboardLayoutSummary, error) {
	s.userID, s.clientID, s.name = userID, clientID, name
	return &service.DashboardLayoutSummary{ID: clientID, Name: name}, nil
}

func (s *dashboardLayoutHandlerTestService) Delete(_ context.Context, userID uuid.UUID, clientID string) (bool, error) {
	s.userID, s.clientID = userID, clientID
	return s.deleted, nil
}

func newDashboardLayoutTestEngine(svc *dashboardLayoutHandlerTestService, userID uuid.UUID) *gin.Engine {
	engine := gin.New()
	layoutHandler := NewDashboardLayoutHandler(svc)
	bind := func(c *gin.Context) { c.Set(middleware.AuthenticatedUserIDKey, userID) }
	engine.GET("/dashboard-layouts", func(c *gin.Context) { bind(c); layoutHandler.List(c) })
	engine.GET("/dashboard-layouts/:layout_id", func(c *gin.Context) { bind(c); layoutHandler.Get(c) })
	engine.POST("/dashboard-layouts", func(c *gin.Context) { bind(c); layoutHandler.Save(c) })
	engine.PATCH("/dashboard-layouts/:layout_id", func(c *gin.Context) { bind(c); layoutHandler.Rename(c) })
	engine.DELETE("/dashboard-layouts/:layout_id", func(c *gin.Context) { bind(c); layoutHandler.Delete(c) })
	return engine
}

func TestDashboardLayoutUploadUsesAuthenticatedUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userID := uuid.New()
	svc := &dashboardLayoutHandlerTestService{}
	engine := newDashboardLayoutTestEngine(svc, userID)

	body := `{"id":"layout_ab12","name":"XC machine","bundle":{"format":"parabeacon.dashboard","version":1,"gridSize":32,"pages":[]}}`
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/dashboard-layouts", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("upload status = %d, body = %s", response.Code, response.Body.String())
	}
	if svc.userID != userID || svc.clientID != "layout_ab12" || svc.name != "XC machine" {
		t.Fatalf("saved user=%s id=%s name=%s", svc.userID, svc.clientID, svc.name)
	}
	var decoded struct {
		Layout service.DashboardLayoutSummary `json:"layout"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil || decoded.Layout.ID != "layout_ab12" {
		t.Fatalf("response = %s (%v)", response.Body.String(), err)
	}
}

func TestDashboardLayoutUploadRejectsUnknownFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &dashboardLayoutHandlerTestService{}
	engine := newDashboardLayoutTestEngine(svc, uuid.New())

	for _, body := range []string{
		`{"id":"layout_1","name":"Layout","bundle":{},"user_id":"00000000-0000-0000-0000-000000000000"}`,
		`{"id":"layout_1","name":"Layout","bundle":{}} trailing`,
	} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/dashboard-layouts", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		engine.ServeHTTP(response, request)
		if response.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want %d", response.Code, http.StatusBadRequest)
		}
	}
}

func TestDashboardLayoutGetRenameAndDelete(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userID := uuid.New()
	svc := &dashboardLayoutHandlerTestService{
		detail: &service.DashboardLayoutDetail{
			DashboardLayoutSummary: service.DashboardLayoutSummary{ID: "layout_1", Name: "Stored", PageCount: 1},
			Bundle:                 json.RawMessage(`{"format":"parabeacon.dashboard","version":1}`),
		},
	}
	engine := newDashboardLayoutTestEngine(svc, userID)

	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/dashboard-layouts/layout_1", nil))
	if response.Code != http.StatusOK || svc.clientID != "layout_1" || svc.userID != userID {
		t.Fatalf("get status = %d id = %s user = %s", response.Code, svc.clientID, svc.userID)
	}

	response = httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPatch, "/dashboard-layouts/layout_1", strings.NewReader(`{"name":"Renamed"}`))
	request.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusOK || svc.name != "Renamed" {
		t.Fatalf("rename status = %d name = %s body = %s", response.Code, svc.name, response.Body.String())
	}

	svc.deleted = true
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodDelete, "/dashboard-layouts/layout_1", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d", response.Code)
	}

	svc.deleted = false
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodDelete, "/dashboard-layouts/layout_1", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing delete status = %d", response.Code)
	}

	svc.detail = nil
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/dashboard-layouts/layout_missing", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing get status = %d", response.Code)
	}
}
