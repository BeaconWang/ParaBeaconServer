package handler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/parabeacon/server/internal/service"
)

type AirspaceService interface {
	Current(ctx context.Context) (*service.AirspaceSnapshot, error)
	List(ctx context.Context) (service.AirspaceListing, error)
	Add(ctx context.Context, filename string, source io.Reader) (*service.AirspaceFile, error)
	Select(ctx context.Context, filename string) (*service.AirspaceFile, error)
	Delete(ctx context.Context, filename string) error
	Open(ctx context.Context, filename string) (*service.AirspaceSnapshot, error)
}

type AirspaceHandler struct {
	airspace AirspaceService
}

func NewAirspaceHandler(airspace AirspaceService) *AirspaceHandler {
	return &AirspaceHandler{airspace: airspace}
}

// Download serves the current airspace file to clients. The stored file name is
// the only title clients receive, so it is always sent in Content-Disposition.
func (h *AirspaceHandler) Download(c *gin.Context) {
	snapshot, err := h.airspace.Current(c.Request.Context())
	if err != nil {
		respondAirspaceError(c, err)
		return
	}
	h.serveSnapshot(c, snapshot)
}

// DownloadFile serves one stored airspace file so administrators can inspect
// candidates before selecting one.
func (h *AirspaceHandler) DownloadFile(c *gin.Context) {
	snapshot, err := h.airspace.Open(c.Request.Context(), c.Param("filename"))
	if err != nil {
		respondAirspaceError(c, err)
		return
	}
	h.serveSnapshot(c, snapshot)
}

func (h *AirspaceHandler) serveSnapshot(c *gin.Context, snapshot *service.AirspaceSnapshot) {
	c.Header("Cache-Control", "no-cache")
	c.Header("Content-Type", "application/octet-stream")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("ETag", `"`+snapshot.SHA256+`"`)
	if disposition := mime.FormatMediaType("attachment", map[string]string{"filename": snapshot.Filename}); disposition != "" {
		c.Header("Content-Disposition", disposition)
	}
	http.ServeContent(c.Writer, c.Request, snapshot.Filename, snapshot.UpdatedAt, bytes.NewReader(snapshot.Content))
}

// Current reports the published airspace file so clients can show its name as
// the title before downloading. It is public and returns null before any file
// has been selected.
func (h *AirspaceHandler) CurrentFile(c *gin.Context) {
	snapshot, err := h.airspace.Current(c.Request.Context())
	setNoStoreHeaders(c)
	if err != nil {
		if errors.Is(err, service.ErrAirspaceNotFound) {
			c.JSON(http.StatusOK, gin.H{"airspace": nil})
			return
		}
		respondInternalError(c)
		return
	}
	file := snapshot.AirspaceFile
	file.Current = true
	file.DownloadURL = "/api/v1/airspace"
	c.JSON(http.StatusOK, gin.H{"airspace": file})
}

// List reports every stored airspace file to administrators.
func (h *AirspaceHandler) List(c *gin.Context) {
	listing, err := h.airspace.List(c.Request.Context())
	setNoStoreHeaders(c)
	if err != nil {
		respondInternalError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"current": listing.Current, "files": listing.Files})
}

// Add stores a new airspace file. Existing names are rejected, so replacing a
// dataset means deleting the old file first.
func (h *AirspaceHandler) Add(c *gin.Context) {
	contentType := strings.ToLower(strings.TrimSpace(strings.Split(c.GetHeader("Content-Type"), ";")[0]))
	if contentType != "multipart/form-data" {
		respondError(c, http.StatusUnsupportedMediaType, "multipart airspace upload required")
		return
	}
	limit := service.MaxAirspaceSizeBytes + (1 << 20)
	if c.Request.ContentLength > limit {
		respondError(c, http.StatusRequestEntityTooLarge, airspaceTooLargeMessage)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			respondError(c, http.StatusRequestEntityTooLarge, airspaceTooLargeMessage)
			return
		}
		respondError(c, http.StatusBadRequest, "invalid airspace upload")
		return
	}
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	file, header, err := c.Request.FormFile("airspace")
	if err != nil {
		respondError(c, http.StatusBadRequest, "airspace file is required")
		return
	}
	defer file.Close()
	name := ""
	if header != nil {
		name = header.Filename
	}
	added, err := h.airspace.Add(c.Request.Context(), name, file)
	if err != nil {
		respondAirspaceError(c, err)
		return
	}
	setNoStoreHeaders(c)
	c.JSON(http.StatusCreated, gin.H{"airspace": added})
}

type selectAirspaceRequest struct {
	Filename string `json:"filename"`
}

// Select publishes one stored airspace file as the current file.
func (h *AirspaceHandler) Select(c *gin.Context) {
	var request selectAirspaceRequest
	if err := c.ShouldBindJSON(&request); err != nil || strings.TrimSpace(request.Filename) == "" {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	selected, err := h.airspace.Select(c.Request.Context(), request.Filename)
	if err != nil {
		respondAirspaceError(c, err)
		return
	}
	setNoStoreHeaders(c)
	c.JSON(http.StatusOK, gin.H{"airspace": selected})
}

// Delete removes one stored airspace file.
func (h *AirspaceHandler) Delete(c *gin.Context) {
	if err := h.airspace.Delete(c.Request.Context(), c.Param("filename")); err != nil {
		respondAirspaceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

const airspaceTooLargeMessage = "airspace file exceeds the 16 MB limit"

func respondAirspaceError(c *gin.Context, err error) {
	var maxBytesError *http.MaxBytesError
	if errors.As(err, &maxBytesError) {
		respondError(c, http.StatusRequestEntityTooLarge, airspaceTooLargeMessage)
		return
	}
	switch {
	case errors.Is(err, service.ErrAirspaceNotFound):
		respondError(c, http.StatusNotFound, "airspace file not found")
	case errors.Is(err, service.ErrAirspaceExists):
		respondError(c, http.StatusConflict, "airspace file already exists")
	case errors.Is(err, service.ErrAirspaceTooLarge):
		respondError(c, http.StatusRequestEntityTooLarge, airspaceTooLargeMessage)
	case errors.Is(err, service.ErrInvalidAirspace):
		respondError(c, http.StatusBadRequest, "invalid airspace file")
	default:
		respondInternalError(c)
	}
}
