package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/parabeacon/server/internal/service"
)

const asfcTokenHeader = "X-ASFC-Token"

type ASFCService interface {
	Login(ctx context.Context, username, password string, smsCode *string) (service.ASFCSession, error)
	Captcha(ctx context.Context, mobile string) (service.ASFCCaptcha, error)
	SendSMSCode(ctx context.Context, mobile, captcha string) error
	Profile(ctx context.Context, token string) (map[string]any, error)
	Certificate(ctx context.Context, token string) (map[string]any, error)
	Coaches(ctx context.Context, token string) ([]service.ASFCCoach, error)
	UploadImage(ctx context.Context, content []byte) (service.ASFCImageUpload, error)
	Apply(ctx context.Context, token string, application service.ASFCApplication) error
}

type ASFCHandler struct {
	asfc ASFCService
}

func NewASFCHandler(asfc ASFCService) *ASFCHandler {
	return &ASFCHandler{asfc: asfc}
}

type asfcLoginRequest struct {
	Username string  `json:"username"`
	Password string  `json:"password"`
	Code     *string `json:"code"`
}

func (h *ASFCHandler) Login(c *gin.Context) {
	var request asfcLoginRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respondASFCError(c, asfcInvalidRequest("invalid login request"))
		return
	}
	session, err := h.asfc.Login(c.Request.Context(), request.Username, request.Password, request.Code)
	if err != nil {
		respondASFCError(c, err)
		return
	}
	setNoStoreHeaders(c)
	c.JSON(http.StatusOK, gin.H{
		"token":        session.Token,
		"circle_token": session.CircleToken,
		"username":     session.Username,
	})
}

func (h *ASFCHandler) Captcha(c *gin.Context) {
	captcha, err := h.asfc.Captcha(c.Request.Context(), c.Query("mobile"))
	if err != nil {
		respondASFCError(c, err)
		return
	}
	setNoStoreHeaders(c)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, captcha.ContentType, captcha.Content)
}

type asfcSMSCodeRequest struct {
	Mobile  string `json:"mobile"`
	Captcha string `json:"captcha"`
}

func (h *ASFCHandler) SendSMSCode(c *gin.Context) {
	var request asfcSMSCodeRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respondASFCError(c, asfcInvalidRequest("invalid SMS code request"))
		return
	}
	if err := h.asfc.SendSMSCode(c.Request.Context(), request.Mobile, request.Captcha); err != nil {
		respondASFCError(c, err)
		return
	}
	setNoStoreHeaders(c)
	c.JSON(http.StatusOK, gin.H{"sent": true})
}

func (h *ASFCHandler) Profile(c *gin.Context) {
	token, ok := requireASFCToken(c)
	if !ok {
		return
	}
	profile, err := h.asfc.Profile(c.Request.Context(), token)
	if err != nil {
		respondASFCError(c, err)
		return
	}
	setNoStoreHeaders(c)
	c.JSON(http.StatusOK, gin.H{"profile": profile})
}

func (h *ASFCHandler) Certificate(c *gin.Context) {
	token, ok := requireASFCToken(c)
	if !ok {
		return
	}
	application, err := h.asfc.Certificate(c.Request.Context(), token)
	if err != nil {
		respondASFCError(c, err)
		return
	}
	setNoStoreHeaders(c)
	c.JSON(http.StatusOK, gin.H{"application": application})
}

func (h *ASFCHandler) Coaches(c *gin.Context) {
	token, ok := requireASFCToken(c)
	if !ok {
		return
	}
	coaches, err := h.asfc.Coaches(c.Request.Context(), token)
	if err != nil {
		respondASFCError(c, err)
		return
	}
	if coaches == nil {
		coaches = []service.ASFCCoach{}
	}
	setNoStoreHeaders(c)
	c.JSON(http.StatusOK, gin.H{"coaches": coaches})
}

func (h *ASFCHandler) UploadImage(c *gin.Context) {
	if _, ok := requireASFCToken(c); !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.MaxASFCImageBytes+(1<<20))
	if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			respondASFCError(c, &service.ASFCError{Status: http.StatusRequestEntityTooLarge, Code: "image_too_large", Message: "The image is larger than 10 MB."})
			return
		}
		respondASFCError(c, asfcInvalidRequest("invalid image upload"))
		return
	}
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	file, header, err := c.Request.FormFile("image")
	if err != nil {
		respondASFCError(c, asfcInvalidRequest("image is required"))
		return
	}
	defer file.Close()
	if header != nil && header.Size > service.MaxASFCImageBytes {
		respondASFCError(c, &service.ASFCError{Status: http.StatusRequestEntityTooLarge, Code: "image_too_large", Message: "The image is larger than 10 MB."})
		return
	}
	content, err := io.ReadAll(io.LimitReader(file, service.MaxASFCImageBytes+1))
	if err != nil {
		respondASFCError(c, asfcInvalidRequest("invalid image upload"))
		return
	}
	if len(content) > service.MaxASFCImageBytes {
		respondASFCError(c, &service.ASFCError{Status: http.StatusRequestEntityTooLarge, Code: "image_too_large", Message: "The image is larger than 10 MB."})
		return
	}
	uploaded, err := h.asfc.UploadImage(c.Request.Context(), content)
	if err != nil {
		respondASFCError(c, err)
		return
	}
	setNoStoreHeaders(c)
	c.JSON(http.StatusOK, gin.H{"url": uploaded.URL, "preview_url": uploaded.PreviewURL})
}

func (h *ASFCHandler) ApplyCertificate(c *gin.Context) {
	token, ok := requireASFCToken(c)
	if !ok {
		return
	}
	var application service.ASFCApplication
	if err := c.ShouldBindJSON(&application); err != nil {
		respondASFCError(c, asfcInvalidRequest("invalid application request"))
		return
	}
	if err := h.asfc.Apply(c.Request.Context(), token, application); err != nil {
		respondASFCError(c, err)
		return
	}
	setNoStoreHeaders(c)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func requireASFCToken(c *gin.Context) (string, bool) {
	token := strings.TrimSpace(c.GetHeader(asfcTokenHeader))
	if token == "" {
		respondASFCError(c, &service.ASFCError{Status: http.StatusUnauthorized, Code: "session_required", Message: "Sign in to your ASFC account first."})
		return "", false
	}
	return token, true
}

func asfcInvalidRequest(message string) *service.ASFCError {
	return &service.ASFCError{Status: http.StatusBadRequest, Code: "invalid_request", Message: message}
}

func respondASFCError(c *gin.Context, err error) {
	var apiErr *service.ASFCError
	if errors.As(err, &apiErr) {
		status := apiErr.Status
		if status < 100 || status > 599 {
			status = http.StatusBadGateway
		}
		message := apiErr.Message
		if message == "" {
			message = apiErr.Reason
		}
		if message == "" {
			message = "ASFC request failed."
		}
		body := gin.H{"error": message, "code": apiErr.Code}
		if apiErr.Reason != "" {
			body["reason"] = apiErr.Reason
		}
		setNoStoreHeaders(c)
		c.JSON(status, body)
		return
	}
	respondInternalError(c)
}
