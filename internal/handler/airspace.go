package handler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/parabeacon/server/internal/service"
)

type AirspaceService interface {
	Current(ctx context.Context) (*service.AirspaceSnapshot, error)
	Replace(ctx context.Context, filename string, source io.Reader) (*service.AirspaceSnapshot, error)
}

type AirspaceHandler struct {
	airspace AirspaceService
}

func NewAirspaceHandler(airspace AirspaceService) *AirspaceHandler {
	return &AirspaceHandler{airspace: airspace}
}

type airspaceResponse struct {
	Filename    string    `json:"filename"`
	SizeBytes   int64     `json:"size_bytes"`
	SHA256      string    `json:"sha256"`
	UpdatedAt   time.Time `json:"updated_at"`
	DownloadURL string    `json:"download_url"`
}

func newAirspaceResponse(snapshot *service.AirspaceSnapshot) airspaceResponse {
	return airspaceResponse{
		Filename:    snapshot.Filename,
		SizeBytes:   snapshot.SizeBytes,
		SHA256:      snapshot.SHA256,
		UpdatedAt:   snapshot.UpdatedAt,
		DownloadURL: "/api/v1/airspace",
	}
}

// Download serves the current airspace file to clients. It is public because
// every installed client needs the same dataset; the response is revalidated
// with the content hash instead of being cached blindly.
func (h *AirspaceHandler) Download(c *gin.Context) {
	snapshot, err := h.airspace.Current(c.Request.Context())
	if err != nil {
		if errors.Is(err, service.ErrAirspaceNotFound) {
			respondError(c, http.StatusNotFound, "airspace file not found")
			return
		}
		respondInternalError(c)
		return
	}
	c.Header("Cache-Control", "no-cache")
	c.Header("Content-Type", "application/octet-stream")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("ETag", `"`+snapshot.SHA256+`"`)
	if disposition := mime.FormatMediaType("attachment", map[string]string{"filename": snapshot.Filename}); disposition != "" {
		c.Header("Content-Disposition", disposition)
	}
	http.ServeContent(c.Writer, c.Request, snapshot.Filename, snapshot.UpdatedAt, bytes.NewReader(snapshot.Content))
}

// Status reports the current airspace file to administrators, including when no
// file has been published yet.
func (h *AirspaceHandler) Status(c *gin.Context) {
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
	c.JSON(http.StatusOK, gin.H{"airspace": newAirspaceResponse(snapshot)})
}

// Replace publishes a new airspace file, discarding the previous one.
func (h *AirspaceHandler) Replace(c *gin.Context) {
	contentType := strings.ToLower(strings.TrimSpace(strings.Split(c.GetHeader("Content-Type"), ";")[0]))
	if contentType != "multipart/form-data" {
		respondError(c, http.StatusUnsupportedMediaType, "multipart airspace upload required")
		return
	}
	limit := service.MaxAirspaceSizeBytes + (1 << 20)
	if c.Request.ContentLength > limit {
		respondError(c, http.StatusRequestEntityTooLarge, "airspace file exceeds upload limit")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			respondError(c, http.StatusRequestEntityTooLarge, "airspace file exceeds upload limit")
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
	name := c.PostForm("filename")
	if strings.TrimSpace(name) == "" && header != nil {
		name = header.Filename
	}
	snapshot, err := h.airspace.Replace(c.Request.Context(), name, file)
	if err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			respondError(c, http.StatusRequestEntityTooLarge, "airspace file exceeds upload limit")
			return
		}
		switch {
		case errors.Is(err, service.ErrAirspaceTooLarge):
			respondError(c, http.StatusRequestEntityTooLarge, "airspace file exceeds upload limit")
		case errors.Is(err, service.ErrInvalidAirspace):
			respondError(c, http.StatusBadRequest, "invalid airspace file")
		default:
			respondInternalError(c)
		}
		return
	}
	setNoStoreHeaders(c)
	c.JSON(http.StatusOK, gin.H{"airspace": newAirspaceResponse(snapshot)})
}
