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
	userID      uuid.UUID
	clientID    string
	owner       string
	liked       bool
	applied     bool
	likeCount   int64
	likedByMe   bool
	name        string
	bundle      json.RawMessage
	summaries   []service.DashboardLayoutSummary
	detail      *service.DashboardLayoutDetail
	deleted     bool
	listOptions service.DashboardLayoutListOptions
}

func (s *dashboardLayoutHandlerTestService) List(_ context.Context, userID uuid.UUID, options service.DashboardLayoutListOptions) ([]service.DashboardLayoutSummary, error) {
	s.userID = userID
	s.listOptions = options
	return s.summaries, nil
}

func (s *dashboardLayoutHandlerTestService) Get(_ context.Context, userID uuid.UUID, clientID, owner string) (*service.DashboardLayoutDetail, error) {
	s.userID, s.clientID, s.owner = userID, clientID, owner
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

func (s *dashboardLayoutHandlerTestService) SetLike(_ context.Context, userID uuid.UUID, clientID, owner string, liked bool) (*service.DashboardLayoutSummary, error) {
	s.userID, s.clientID, s.owner, s.liked = userID, clientID, owner, liked
	if s.detail == nil {
		return nil, nil
	}
	if s.likeCount == 0 {
		s.likeCount = s.detail.LikeCount
	}
	if liked && !s.likedByMe {
		s.likeCount++
		s.likedByMe = true
	} else if !liked && s.likedByMe {
		s.likeCount--
		s.likedByMe = false
	}
	summary := s.detail.DashboardLayoutSummary
	summary.LikeCount = s.likeCount
	summary.LikedByMe = s.likedByMe
	return &summary, nil
}

func (s *dashboardLayoutHandlerTestService) IncrementApply(_ context.Context, userID uuid.UUID, clientID, owner string) (*service.DashboardLayoutSummary, error) {
	s.userID, s.clientID, s.owner = userID, clientID, owner
	s.applied = true
	if s.detail == nil {
		return nil, nil
	}
	summary := s.detail.DashboardLayoutSummary
	summary.ApplyCount++
	return &summary, nil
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
	engine.POST("/dashboard-layouts/:layout_id/like", func(c *gin.Context) { bind(c); layoutHandler.Like(c) })
	engine.DELETE("/dashboard-layouts/:layout_id/like", func(c *gin.Context) { bind(c); layoutHandler.Unlike(c) })
	engine.POST("/dashboard-layouts/:layout_id/apply", func(c *gin.Context) { bind(c); layoutHandler.Apply(c) })
	return engine
}

// newDashboardLayoutAnonymousTestEngine wires the public routes without an
// authenticated user, mirroring a signed-out client.
func newDashboardLayoutAnonymousTestEngine(svc *dashboardLayoutHandlerTestService) *gin.Engine {
	engine := gin.New()
	layoutHandler := NewDashboardLayoutHandler(svc)
	engine.GET("/dashboard-layouts", layoutHandler.List)
	engine.GET("/dashboard-layouts/:layout_id", layoutHandler.Get)
	engine.POST("/dashboard-layouts", layoutHandler.Save)
	engine.POST("/dashboard-layouts/:layout_id/like", layoutHandler.Like)
	engine.POST("/dashboard-layouts/:layout_id/apply", layoutHandler.Apply)
	return engine
}

func TestDashboardLayoutListScopesAndFilters(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userID := uuid.New()
	svc := &dashboardLayoutHandlerTestService{
		summaries: []service.DashboardLayoutSummary{
			{ID: "layout_1", Name: "Mine", Owner: "sky_rider", IsMine: true},
			{ID: "layout_2", Name: "Theirs", Owner: "cloud_nine"},
		},
	}
	engine := newDashboardLayoutTestEngine(svc, userID)

	response := httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(http.MethodGet, "/dashboard-layouts?scope=all&q=climb", nil),
	)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !svc.listOptions.AllUsers || svc.listOptions.Query != "climb" {
		t.Fatalf("options = %#v", svc.listOptions)
	}
	var decoded struct {
		Layouts []service.DashboardLayoutSummary `json:"layouts"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(decoded.Layouts) != 2 || decoded.Layouts[1].Owner != "cloud_nine" {
		t.Fatalf("layouts = %#v", decoded.Layouts)
	}

	// The default scope only lists the caller's own layouts.
	response = httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(http.MethodGet, "/dashboard-layouts", nil),
	)
	if response.Code != http.StatusOK || svc.listOptions.AllUsers {
		t.Fatalf("default scope status = %d options = %#v", response.Code, svc.listOptions)
	}

	// Unknown scopes are rejected instead of silently widening the listing.
	response = httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(http.MethodGet, "/dashboard-layouts?scope=everyone", nil),
	)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid scope status = %d", response.Code)
	}
}

func TestDashboardLayoutGetForwardsOwner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &dashboardLayoutHandlerTestService{
		detail: &service.DashboardLayoutDetail{
			DashboardLayoutSummary: service.DashboardLayoutSummary{
				ID:    "layout_1",
				Name:  "Shared",
				Owner: "cloud_nine",
			},
			Bundle: json.RawMessage(`{"format":"parabeacon.dashboard","version":1}`),
		},
	}
	engine := newDashboardLayoutTestEngine(svc, uuid.New())

	response := httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(
			http.MethodGet,
			"/dashboard-layouts/layout_1?owner=cloud_nine",
			nil,
		),
	)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if svc.clientID != "layout_1" || svc.owner != "cloud_nine" {
		t.Fatalf("id = %s owner = %s", svc.clientID, svc.owner)
	}
}

// Signed-out clients browse the published layouts read-only: the listing widens
// to every account, downloads need an explicit owner, and writes stay rejected.
func TestDashboardLayoutAnonymousReadOnlyAccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &dashboardLayoutHandlerTestService{
		summaries: []service.DashboardLayoutSummary{
			{ID: "layout_1", Name: "Shared", Owner: "cloud_nine"},
		},
		detail: &service.DashboardLayoutDetail{
			DashboardLayoutSummary: service.DashboardLayoutSummary{
				ID:    "layout_1",
				Name:  "Shared",
				Owner: "cloud_nine",
			},
			Bundle: json.RawMessage(`{"format":"parabeacon.dashboard","version":1}`),
		},
	}
	engine := newDashboardLayoutAnonymousTestEngine(svc)

	response := httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(http.MethodGet, "/dashboard-layouts", nil),
	)
	if response.Code != http.StatusOK {
		t.Fatalf("anonymous list status = %d, body = %s", response.Code, response.Body.String())
	}
	if !svc.listOptions.AllUsers || svc.userID != uuid.Nil {
		t.Fatalf("anonymous list options = %#v user = %s", svc.listOptions, svc.userID)
	}

	// Uploads and likes still require an account.
	response = httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(http.MethodPost, "/dashboard-layouts", strings.NewReader(`{}`)),
	)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous upload status = %d", response.Code)
	}

	response = httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(http.MethodPost, "/dashboard-layouts/layout_1/like", nil),
	)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous like status = %d", response.Code)
	}

	// Downloads are public but need the owner: a signed-out reader owns nothing.
	response = httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(http.MethodGet, "/dashboard-layouts/layout_1", nil),
	)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("ownerless download status = %d", response.Code)
	}

	response = httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(
			http.MethodGet,
			"/dashboard-layouts/layout_1?owner=cloud_nine",
			nil,
		),
	)
	if response.Code != http.StatusOK {
		t.Fatalf("anonymous download status = %d, body = %s", response.Code, response.Body.String())
	}
	if svc.userID != uuid.Nil || svc.owner != "cloud_nine" || svc.clientID != "layout_1" {
		t.Fatalf("anonymous download user = %s owner = %s id = %s", svc.userID, svc.owner, svc.clientID)
	}

	// Applies are recorded for signed-out readers too, but they must name the
	// layout's owner to address it.
	response = httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(http.MethodPost, "/dashboard-layouts/layout_1/apply", nil),
	)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("ownerless anonymous apply status = %d", response.Code)
	}

	response = httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(
			http.MethodPost,
			"/dashboard-layouts/layout_1/apply?owner=cloud_nine",
			nil,
		),
	)
	if response.Code != http.StatusOK {
		t.Fatalf("anonymous apply status = %d, body = %s", response.Code, response.Body.String())
	}
	if !svc.applied || svc.userID != uuid.Nil || svc.owner != "cloud_nine" || svc.clientID != "layout_1" {
		t.Fatalf("anonymous apply user = %s owner = %s id = %s", svc.userID, svc.owner, svc.clientID)
	}
}

func TestDashboardLayoutApplyIncrementsCount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userID := uuid.New()
	svc := &dashboardLayoutHandlerTestService{
		detail: &service.DashboardLayoutDetail{
			DashboardLayoutSummary: service.DashboardLayoutSummary{
				ID:         "layout_1",
				Name:       "Shared",
				Owner:      "cloud_nine",
				LikeCount:  4,
				ApplyCount: 3,
			},
		},
	}
	engine := newDashboardLayoutTestEngine(svc, userID)

	response := httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(
			http.MethodPost,
			"/dashboard-layouts/layout_1/apply?owner=cloud_nine",
			nil,
		),
	)
	if response.Code != http.StatusOK {
		t.Fatalf("apply status = %d, body = %s", response.Code, response.Body.String())
	}
	if !svc.applied || svc.userID != userID || svc.owner != "cloud_nine" || svc.clientID != "layout_1" {
		t.Fatalf("apply call = applied:%v user:%s owner:%s id:%s", svc.applied, svc.userID, svc.owner, svc.clientID)
	}
	var decoded struct {
		Layout service.DashboardLayoutSummary `json:"layout"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.Layout.ApplyCount != 4 || decoded.Layout.LikeCount != 4 {
		t.Fatalf("layout = %#v", decoded.Layout)
	}

	svc.detail = nil
	response = httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(http.MethodPost, "/dashboard-layouts/layout_missing/apply", nil),
	)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing apply status = %d", response.Code)
	}
}

func TestDashboardLayoutLikeAndUnlike(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userID := uuid.New()
	svc := &dashboardLayoutHandlerTestService{
		detail: &service.DashboardLayoutDetail{
			DashboardLayoutSummary: service.DashboardLayoutSummary{
				ID:        "layout_1",
				Name:      "Shared",
				Owner:     "cloud_nine",
				LikeCount: 4,
			},
		},
	}
	engine := newDashboardLayoutTestEngine(svc, userID)

	response := httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(
			http.MethodPost,
			"/dashboard-layouts/layout_1/like?owner=cloud_nine",
			nil,
		),
	)
	if response.Code != http.StatusOK {
		t.Fatalf("like status = %d, body = %s", response.Code, response.Body.String())
	}
	if !svc.liked || svc.owner != "cloud_nine" || svc.clientID != "layout_1" {
		t.Fatalf("like call = liked:%v owner:%s id:%s", svc.liked, svc.owner, svc.clientID)
	}
	var decoded struct {
		Layout service.DashboardLayoutSummary `json:"layout"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.Layout.LikeCount != 5 || !decoded.Layout.LikedByMe {
		t.Fatalf("layout = %#v", decoded.Layout)
	}

	response = httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(
			http.MethodDelete,
			"/dashboard-layouts/layout_1/like?owner=cloud_nine",
			nil,
		),
	)
	if response.Code != http.StatusOK || svc.liked {
		t.Fatalf("unlike status = %d liked = %v", response.Code, svc.liked)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.Layout.LikeCount != 4 || decoded.Layout.LikedByMe {
		t.Fatalf("layout after unlike = %#v", decoded.Layout)
	}

	svc.detail = nil
	response = httptest.NewRecorder()
	engine.ServeHTTP(
		response,
		httptest.NewRequest(http.MethodPost, "/dashboard-layouts/layout_missing/like", nil),
	)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing like status = %d", response.Code)
	}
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
