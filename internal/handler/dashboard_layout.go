package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/parabeacon/server/internal/middleware"
	"github.com/parabeacon/server/internal/service"
)

// maxDashboardLayoutRequestBytes leaves room for the id/name envelope on top of
// the largest accepted bundle.
const maxDashboardLayoutRequestBytes = service.MaxDashboardBundleBytes + (64 << 10)

type DashboardLayoutService interface {
	List(ctx context.Context, userID uuid.UUID, options service.DashboardLayoutListOptions) ([]service.DashboardLayoutSummary, error)
	Get(ctx context.Context, userID uuid.UUID, clientID, owner string) (*service.DashboardLayoutDetail, error)
	Save(ctx context.Context, userID uuid.UUID, clientID, name string, bundle json.RawMessage, now time.Time) (service.DashboardLayoutSummary, error)
	Rename(ctx context.Context, userID uuid.UUID, clientID, name string) (*service.DashboardLayoutSummary, error)
	Delete(ctx context.Context, userID uuid.UUID, clientID string) (bool, error)
	SetLike(ctx context.Context, userID uuid.UUID, clientID, owner string, liked bool) (*service.DashboardLayoutSummary, error)
	IncrementApply(ctx context.Context, userID uuid.UUID, clientID, owner string) (*service.DashboardLayoutSummary, error)
}

type DashboardLayoutHandler struct {
	layouts DashboardLayoutService
}

func NewDashboardLayoutHandler(layouts DashboardLayoutService) *DashboardLayoutHandler {
	return &DashboardLayoutHandler{layouts: layouts}
}

// List returns layout metadata (including the page list and the owner's
// username). By default only the signed-in account's layouts are returned;
// `?scope=all` lists every account's layouts with the caller's own layouts
// first, and `?q=` filters on owner, layout name and page text.
//
// The published listing is public: signed-out clients browse every pilot's
// layouts read-only, so anonymous requests always get `scope=all`.
func (h *DashboardLayoutHandler) List(c *gin.Context) {
	userID, signedIn := dashboardLayoutUserID(c)
	options := service.DashboardLayoutListOptions{}
	switch strings.TrimSpace(c.Query("scope")) {
	case "", "mine":
	case "all":
		options.AllUsers = true
	default:
		respondError(c, http.StatusBadRequest, "invalid scope")
		return
	}
	if !signedIn {
		options.AllUsers = true
	}
	options.Query = c.Query("q")
	summaries, err := h.layouts.List(c.Request.Context(), userID, options)
	if errors.Is(err, service.ErrInvalidDashboardLayout) {
		respondError(c, http.StatusBadRequest, "invalid layout listing query")
		return
	}
	if err != nil {
		respondInternalError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"layouts": summaries})
}

// Get returns one layout including its portable dashboard bundle. Pass
// `?owner=<username>` to read a layout published by another pilot.
//
// Downloads are public: a signed-out client may read any published layout, but
// it has no layouts of its own, so `?owner=` is required without an account.
func (h *DashboardLayoutHandler) Get(c *gin.Context) {
	userID, signedIn := dashboardLayoutUserID(c)
	owner := strings.TrimSpace(c.Query("owner"))
	if !signedIn && owner == "" {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	layout, err := h.layouts.Get(c.Request.Context(), userID, c.Param("layout_id"), owner)
	if errors.Is(err, service.ErrInvalidDashboardLayout) {
		respondError(c, http.StatusBadRequest, "invalid layout id")
		return
	}
	if err != nil {
		respondInternalError(c)
		return
	}
	if layout == nil {
		respondError(c, http.StatusNotFound, "layout not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"layout": layout})
}

// Like adds the caller's like to a layout (idempotent) and returns the updated
// summary with the new like count.
func (h *DashboardLayoutHandler) Like(c *gin.Context) {
	h.setLike(c, true)
}

// Unlike removes the caller's like from a layout and returns the updated
// summary with the new like count.
func (h *DashboardLayoutHandler) Unlike(c *gin.Context) {
	h.setLike(c, false)
}

func (h *DashboardLayoutHandler) setLike(c *gin.Context, liked bool) {
	userID, ok := dashboardLayoutUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	summary, err := h.layouts.SetLike(
		c.Request.Context(),
		userID,
		c.Param("layout_id"),
		strings.TrimSpace(c.Query("owner")),
		liked,
	)
	if errors.Is(err, service.ErrInvalidDashboardLayout) {
		respondError(c, http.StatusBadRequest, "invalid layout id")
		return
	}
	if err != nil {
		respondInternalError(c)
		return
	}
	if summary == nil {
		respondError(c, http.StatusNotFound, "layout not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"layout": summary})
}

// Apply records that the caller applied a published layout to their dashboard
// and returns the updated summary with the new apply count. Pass
// `?owner=<username>` to address another pilot's layout. Signed-out clients
// may record applies as long as they name the layout's owner, mirroring
// downloads.
func (h *DashboardLayoutHandler) Apply(c *gin.Context) {
	userID, signedIn := dashboardLayoutUserID(c)
	owner := strings.TrimSpace(c.Query("owner"))
	if !signedIn && owner == "" {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	summary, err := h.layouts.IncrementApply(
		c.Request.Context(),
		userID,
		c.Param("layout_id"),
		owner,
	)
	if errors.Is(err, service.ErrInvalidDashboardLayout) {
		respondError(c, http.StatusBadRequest, "invalid layout id")
		return
	}
	if err != nil {
		respondInternalError(c)
		return
	}
	if summary == nil {
		respondError(c, http.StatusNotFound, "layout not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"layout": summary})
}

// Save uploads a local layout. Re-uploading the same id replaces the stored
// name and bundle (the client owns the id).
func (h *DashboardLayoutHandler) Save(c *gin.Context) {
	userID, ok := dashboardLayoutUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxDashboardLayoutRequestBytes)
	var request struct {
		ID     string          `json:"id"`
		Name   string          `json:"name"`
		Bundle json.RawMessage `json:"bundle"`
	}
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	summary, err := h.layouts.Save(c.Request.Context(), userID, request.ID, request.Name, request.Bundle, time.Now())
	if errors.Is(err, service.ErrInvalidDashboardLayout) {
		respondError(c, http.StatusBadRequest, "invalid dashboard layout")
		return
	}
	if errors.Is(err, service.ErrDashboardLayoutLimit) {
		respondError(c, http.StatusConflict, "dashboard layout limit reached")
		return
	}
	if err != nil {
		respondInternalError(c)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"layout": summary})
}

// Rename changes the display name of a stored layout.
func (h *DashboardLayoutHandler) Rename(c *gin.Context) {
	userID, ok := dashboardLayoutUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	var request struct {
		Name string `json:"name"`
	}
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	summary, err := h.layouts.Rename(c.Request.Context(), userID, c.Param("layout_id"), request.Name)
	if errors.Is(err, service.ErrInvalidDashboardLayout) {
		respondError(c, http.StatusBadRequest, "invalid dashboard layout")
		return
	}
	if err != nil {
		respondInternalError(c)
		return
	}
	if summary == nil {
		respondError(c, http.StatusNotFound, "layout not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"layout": summary})
}

// Delete removes a stored layout.
func (h *DashboardLayoutHandler) Delete(c *gin.Context) {
	userID, ok := dashboardLayoutUserID(c)
	if !ok {
		respondError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	deleted, err := h.layouts.Delete(c.Request.Context(), userID, c.Param("layout_id"))
	if errors.Is(err, service.ErrInvalidDashboardLayout) {
		respondError(c, http.StatusBadRequest, "invalid layout id")
		return
	}
	if err != nil {
		respondInternalError(c)
		return
	}
	if !deleted {
		respondError(c, http.StatusNotFound, "layout not found")
		return
	}
	c.Status(http.StatusNoContent)
}

func dashboardLayoutUserID(c *gin.Context) (uuid.UUID, bool) {
	value, ok := c.Get(middleware.AuthenticatedUserIDKey)
	if !ok {
		return uuid.Nil, false
	}
	userID, ok := value.(uuid.UUID)
	return userID, ok && userID != uuid.Nil
}
