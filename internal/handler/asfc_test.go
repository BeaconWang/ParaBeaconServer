package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/parabeacon/server/internal/service"
)

type asfcHandlerTestService struct {
	loginSession  service.ASFCSession
	loginErr      error
	loginUsername string
	loginPassword string
	loginCode     *string

	captcha    service.ASFCCaptcha
	captchaErr error
	captchaMob string

	smsErr     error
	smsMobile  string
	smsCaptcha string

	profileResult map[string]any
	profileErr    error
	profileToken  string

	certificateResult map[string]any
	certificateErr    error
	certificateToken  string

	coachesResult []service.ASFCCoach
	coachesErr    error
	coachesToken  string

	uploadResult  service.ASFCImageUpload
	uploadErr     error
	uploadToken   string
	uploadContent []byte
	uploadCalled  bool

	applyErr         error
	applyToken       string
	applyApplication service.ASFCApplication
	applyCalled      bool
}

func (s *asfcHandlerTestService) Login(_ context.Context, username, password string, smsCode *string) (service.ASFCSession, error) {
	s.loginUsername, s.loginPassword = username, password
	if smsCode != nil {
		code := *smsCode
		s.loginCode = &code
	} else {
		s.loginCode = nil
	}
	return s.loginSession, s.loginErr
}

func (s *asfcHandlerTestService) Captcha(_ context.Context, mobile string) (service.ASFCCaptcha, error) {
	s.captchaMob = mobile
	return s.captcha, s.captchaErr
}

func (s *asfcHandlerTestService) SendSMSCode(_ context.Context, mobile, captcha string) error {
	s.smsMobile, s.smsCaptcha = mobile, captcha
	return s.smsErr
}

func (s *asfcHandlerTestService) Profile(_ context.Context, token string) (map[string]any, error) {
	s.profileToken = token
	return s.profileResult, s.profileErr
}

func (s *asfcHandlerTestService) Certificate(_ context.Context, token string) (map[string]any, error) {
	s.certificateToken = token
	return s.certificateResult, s.certificateErr
}

func (s *asfcHandlerTestService) Coaches(_ context.Context, token string) ([]service.ASFCCoach, error) {
	s.coachesToken = token
	return s.coachesResult, s.coachesErr
}

func (s *asfcHandlerTestService) UploadImage(_ context.Context, content []byte) (service.ASFCImageUpload, error) {
	s.uploadCalled = true
	s.uploadContent = append([]byte(nil), content...)
	return s.uploadResult, s.uploadErr
}

func (s *asfcHandlerTestService) Apply(_ context.Context, token string, application service.ASFCApplication) error {
	s.applyCalled = true
	s.applyToken = token
	s.applyApplication = application
	return s.applyErr
}

func newASFCHandlerTestEngine(fake *asfcHandlerTestService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	handler := NewASFCHandler(fake)
	engine := gin.New()
	engine.POST("/api/v1/asfc/login", handler.Login)
	engine.GET("/api/v1/asfc/captcha", handler.Captcha)
	engine.POST("/api/v1/asfc/sms-code", handler.SendSMSCode)
	engine.GET("/api/v1/asfc/profile", handler.Profile)
	engine.GET("/api/v1/asfc/certificate", handler.Certificate)
	engine.POST("/api/v1/asfc/certificate", handler.ApplyCertificate)
	engine.GET("/api/v1/asfc/coaches", handler.Coaches)
	engine.POST("/api/v1/asfc/uploads", handler.UploadImage)
	return engine
}

func performASFCRequest(engine *gin.Engine, method, target, body, contentType string, headers map[string]string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, target, reader)
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func TestASFCHandlerLoginPasswordAndSMS(t *testing.T) {
	fake := &asfcHandlerTestService{loginSession: service.ASFCSession{Token: "asfc-token", CircleToken: "circle", Username: "pilot"}}
	engine := newASFCHandlerTestEngine(fake)

	response := performASFCRequest(engine, http.MethodPost, "/api/v1/asfc/login", `{"username":"pilot","password":"secret"}`, "application/json", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", response.Code, response.Body.String())
	}
	if fake.loginUsername != "pilot" || fake.loginPassword != "secret" || fake.loginCode != nil {
		t.Fatalf("login args = %q %q %v", fake.loginUsername, fake.loginPassword, fake.loginCode)
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["token"] != "asfc-token" || body["circle_token"] != "circle" || body["username"] != "pilot" {
		t.Fatalf("response = %#v", body)
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store, no-cache, must-revalidate" {
		t.Fatalf("cache control = %q", got)
	}

	response = performASFCRequest(engine, http.MethodPost, "/api/v1/asfc/login", `{"username":"13800000000","code":"123456"}`, "application/json", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("SMS login status = %d: %s", response.Code, response.Body.String())
	}
	if fake.loginCode == nil || *fake.loginCode != "123456" || fake.loginPassword != "" {
		t.Fatalf("SMS login args = %q %v", fake.loginPassword, fake.loginCode)
	}

	response = performASFCRequest(engine, http.MethodPost, "/api/v1/asfc/login", `{"username":`, "application/json", nil)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("malformed login status = %d", response.Code)
	}
}

func TestASFCHandlerRequiresASFCTokenHeaderOnly(t *testing.T) {
	fake := &asfcHandlerTestService{profileResult: map[string]any{"user": map[string]any{"realName": "Pilot"}}}
	engine := newASFCHandlerTestEngine(fake)

	response := performASFCRequest(engine, http.MethodGet, "/api/v1/asfc/profile?token=query-token", "", "", nil)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status without header = %d: %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"code":"session_required"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
	if fake.profileToken != "" {
		t.Fatalf("query token reached service: %q", fake.profileToken)
	}

	response = performASFCRequest(engine, http.MethodGet, "/api/v1/asfc/profile", "", "", map[string]string{"X-ASFC-Token": " header-token "})
	if response.Code != http.StatusOK {
		t.Fatalf("status with header = %d: %s", response.Code, response.Body.String())
	}
	if fake.profileToken != "header-token" {
		t.Fatalf("profile token = %q", fake.profileToken)
	}
	if !strings.Contains(response.Body.String(), `"realName":"Pilot"`) {
		t.Fatalf("profile body = %s", response.Body.String())
	}
}

func TestASFCHandlerCertificateAndCoachesResponses(t *testing.T) {
	fake := &asfcHandlerTestService{}
	engine := newASFCHandlerTestEngine(fake)
	headers := map[string]string{"X-ASFC-Token": "asfc-token"}

	response := performASFCRequest(engine, http.MethodGet, "/api/v1/asfc/certificate", "", "", headers)
	if response.Code != http.StatusOK {
		t.Fatalf("certificate status = %d: %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"application":null`) {
		t.Fatalf("certificate body = %s", response.Body.String())
	}

	response = performASFCRequest(engine, http.MethodGet, "/api/v1/asfc/coaches", "", "", headers)
	if response.Code != http.StatusOK {
		t.Fatalf("coaches status = %d: %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"coaches":[]`) {
		t.Fatalf("coaches body = %s", response.Body.String())
	}
}

func TestASFCHandlerCaptchaAndSMSCode(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	fake := &asfcHandlerTestService{captcha: service.ASFCCaptcha{Content: png, ContentType: "image/png"}}
	engine := newASFCHandlerTestEngine(fake)

	response := performASFCRequest(engine, http.MethodGet, "/api/v1/asfc/captcha?mobile=13800000000", "", "", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("captcha status = %d: %s", response.Code, response.Body.String())
	}
	if fake.captchaMob != "13800000000" || !bytes.Equal(response.Body.Bytes(), png) {
		t.Fatalf("captcha mobile = %q body = %v", fake.captchaMob, response.Body.Bytes())
	}
	if got := response.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("content type = %q", got)
	}
	if got := response.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
	}

	response = performASFCRequest(engine, http.MethodPost, "/api/v1/asfc/sms-code", `{"mobile":"13800000000","captcha":"ABCD"}`, "application/json", nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"sent":true`) {
		t.Fatalf("sms status = %d body = %s", response.Code, response.Body.String())
	}
	if fake.smsMobile != "13800000000" || fake.smsCaptcha != "ABCD" {
		t.Fatalf("sms args = %q %q", fake.smsMobile, fake.smsCaptcha)
	}
}

func TestASFCHandlerUploadImage(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	fake := &asfcHandlerTestService{uploadResult: service.ASFCImageUpload{URL: "/upload/a.png", PreviewURL: "https://upload.57fly.com/upload/a.png"}}
	engine := newASFCHandlerTestEngine(fake)

	buildMultipart := func(field string, content []byte) (string, string) {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, err := writer.CreateFormFile(field, "photo.png")
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		if _, err := part.Write(content); err != nil {
			t.Fatalf("write file: %v", err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close multipart: %v", err)
		}
		return body.String(), writer.FormDataContentType()
	}

	body, contentType := buildMultipart("image", png)
	response := performASFCRequest(engine, http.MethodPost, "/api/v1/asfc/uploads", body, contentType, map[string]string{"X-ASFC-Token": "asfc-token"})
	if response.Code != http.StatusOK {
		t.Fatalf("upload status = %d: %s", response.Code, response.Body.String())
	}
	if !fake.uploadCalled || !bytes.Equal(fake.uploadContent, png) {
		t.Fatalf("uploaded content = %v called = %v", fake.uploadContent, fake.uploadCalled)
	}
	if !strings.Contains(response.Body.String(), `"preview_url":"https://upload.57fly.com/upload/a.png"`) {
		t.Fatalf("upload body = %s", response.Body.String())
	}

	fake.uploadCalled = false
	response = performASFCRequest(engine, http.MethodPost, "/api/v1/asfc/uploads", body, contentType, nil)
	if response.Code != http.StatusUnauthorized || fake.uploadCalled {
		t.Fatalf("upload without token = %d called %v", response.Code, fake.uploadCalled)
	}

	body, contentType = buildMultipart("file", png)
	response = performASFCRequest(engine, http.MethodPost, "/api/v1/asfc/uploads", body, contentType, map[string]string{"X-ASFC-Token": "asfc-token"})
	if response.Code != http.StatusBadRequest || fake.uploadCalled {
		t.Fatalf("upload with wrong field = %d called %v", response.Code, fake.uploadCalled)
	}

	largeBody, largeType := buildMultipart("image", bytes.Repeat([]byte("a"), service.MaxASFCImageBytes+1))
	response = performASFCRequest(engine, http.MethodPost, "/api/v1/asfc/uploads", largeBody, largeType, map[string]string{"X-ASFC-Token": "asfc-token"})
	if response.Code != http.StatusRequestEntityTooLarge || fake.uploadCalled {
		t.Fatalf("oversized upload = %d called %v body %s", response.Code, fake.uploadCalled, response.Body.String())
	}
}

func TestASFCHandlerApplyCertificate(t *testing.T) {
	fake := &asfcHandlerTestService{}
	engine := newASFCHandlerTestEngine(fake)
	headers := map[string]string{"X-ASFC-Token": "asfc-token"}

	payload := `{"parasailLicenseId":12,"licensePhoto":"/upload/license.jpg","fullName":"Pilot One","sex":"MAN","birthday":"1990-01-02","country":"China","ethnicityCode":"01","credentialsType":"ID_CARD","credentialsNumber":"110101199001020011","mobile":"13800000000","email":"pilot@example.com","address":"Test road 1","area":"Beijing","agencyName":"Sky Club","coachId":8,"groupPhoto":"https://upload.57fly.com/upload/group.jpg","urgentContactName":"Contact","urgentContactPhone":"13900000000","urgentBloodType":"O"}`
	response := performASFCRequest(engine, http.MethodPost, "/api/v1/asfc/certificate", payload, "application/json", headers)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"ok":true`) {
		t.Fatalf("apply status = %d body = %s", response.Code, response.Body.String())
	}
	if !fake.applyCalled || fake.applyToken != "asfc-token" || fake.applyApplication.ParasailLicenseID != 12 ||
		fake.applyApplication.FullName != "Pilot One" || fake.applyApplication.CoachID != 8 {
		t.Fatalf("apply args = %#v token %q called %v", fake.applyApplication, fake.applyToken, fake.applyCalled)
	}

	response = performASFCRequest(engine, http.MethodPost, "/api/v1/asfc/certificate", payload, "application/json", nil)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("apply without token status = %d", response.Code)
	}

	response = performASFCRequest(engine, http.MethodPost, "/api/v1/asfc/certificate", `{`, "application/json", headers)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("malformed apply status = %d", response.Code)
	}
}

func TestASFCHandlerMapsServiceErrors(t *testing.T) {
	fake := &asfcHandlerTestService{
		profileErr: &service.ASFCError{Status: http.StatusUnauthorized, Code: "session_expired", Reason: "expired", Message: "Your ASFC session is no longer valid."},
	}
	engine := newASFCHandlerTestEngine(fake)

	response := performASFCRequest(engine, http.MethodGet, "/api/v1/asfc/profile", "", "", map[string]string{"X-ASFC-Token": "asfc-token"})
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", response.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["code"] != "session_expired" || body["reason"] != "expired" || body["error"] != "Your ASFC session is no longer valid." {
		t.Fatalf("error body = %#v", body)
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store, no-cache, must-revalidate" {
		t.Fatalf("cache control = %q", got)
	}

	fake.applyErr = &service.ASFCError{Status: http.StatusBadRequest, Code: "fields_required", Message: "Complete all required application fields."}
	response = performASFCRequest(engine, http.MethodPost, "/api/v1/asfc/certificate", `{}`, "application/json", map[string]string{"X-ASFC-Token": "asfc-token"})
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"fields_required"`) {
		t.Fatalf("apply error status = %d body = %s", response.Code, response.Body.String())
	}
}
