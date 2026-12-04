package handler

import (
	"errors"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/parabeacon/server/internal/service"
)

type FileManagerHandler struct {
	files *service.FileManager
}

func NewFileManagerHandler(files *service.FileManager) *FileManagerHandler {
	return &FileManagerHandler{files: files}
}

func (h *FileManagerHandler) List(c *gin.Context) {
	listing, err := h.files.List(c.Request.Context(), c.Query("dir"))
	if err != nil {
		respondFileManagerError(c, err)
		return
	}
	c.JSON(http.StatusOK, listing)
}

type createDirectoryRequest struct {
	Path string `json:"path"`
}

func (h *FileManagerHandler) CreateDirectory(c *gin.Context) {
	var request createDirectoryRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respondError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	entry, err := h.files.CreateDirectory(c.Request.Context(), request.Path)
	if err != nil {
		respondFileManagerError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"entry": entry})
}

func (h *FileManagerHandler) Upload(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.MaxFileManagerUploadBytes+(1<<20))
	if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			respondError(c, http.StatusRequestEntityTooLarge, "file is too large")
			return
		}
		respondError(c, http.StatusBadRequest, "invalid file upload")
		return
	}
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		respondError(c, http.StatusBadRequest, "file is required")
		return
	}
	defer file.Close()
	name := strings.TrimSpace(c.PostForm("name"))
	if name == "" {
		name = path.Base(strings.ReplaceAll(header.Filename, "\\", "/"))
	}
	entry, err := h.files.Upload(c.Request.Context(), c.Query("dir"), name, file)
	if err != nil {
		respondFileManagerError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"entry": entry})
}

func (h *FileManagerHandler) Download(c *gin.Context) {
	target := c.Query("path")
	file, info, err := h.files.Open(c.Request.Context(), target)
	if err != nil {
		respondFileManagerError(c, err)
		return
	}
	defer file.Close()
	name := path.Base(strings.TrimPrefix(strings.TrimSpace(target), "/"))
	if disposition := mime.FormatMediaType("attachment", map[string]string{"filename": name}); disposition != "" {
		c.Header("Content-Disposition", disposition)
	}
	c.Header("Content-Type", "application/octet-stream")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "no-store")
	http.ServeContent(c.Writer, c.Request, name, info.ModTime(), file)
}

func (h *FileManagerHandler) Delete(c *gin.Context) {
	if err := h.files.Delete(c.Request.Context(), c.Query("path")); err != nil {
		respondFileManagerError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func respondFileManagerError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrFileManagerInvalidPath):
		respondError(c, http.StatusBadRequest, "invalid path")
	case errors.Is(err, service.ErrFileManagerNotFound), errors.Is(err, os.ErrNotExist):
		respondError(c, http.StatusNotFound, "file not found")
	case errors.Is(err, service.ErrFileManagerConflict):
		respondError(c, http.StatusConflict, "name already in use")
	case errors.Is(err, service.ErrFileManagerTooLarge):
		respondError(c, http.StatusRequestEntityTooLarge, "file is too large")
	default:
		respondInternalError(c)
	}
}
