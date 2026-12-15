package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

type asfcUpstreamRecorder struct {
	mu          sync.Mutex
	method      string
	path        string
	query       url.Values
	token       string
	body        []byte
	contentType string
	called      bool
}

func (r *asfcUpstreamRecorder) record(request *http.Request) []byte {
	body, _ := io.ReadAll(request.Body)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.called = true
	r.method = request.Method
	r.path = request.URL.Path
	r.query = request.URL.Query()
	r.token = request.Header.Get("token")
	r.body = body
	r.contentType = request.Header.Get("Content-Type")
	return body
}

func newASFCTestService(t *testing.T, website, upload http.Handler) *ASFCService {
	t.Helper()
	websiteServer := httptest.NewServer(website)
	t.Cleanup(websiteServer.Close)
	uploadServer := httptest.NewServer(upload)
	t.Cleanup(uploadServer.Close)
	svc, err := NewASFCServiceWithEndpoints(websiteServer.URL, uploadServer.URL, websiteServer.Client())
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	return svc
}

func asfcJSONResponse(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func asfcTestApplication() ASFCApplication {
	return ASFCApplication{
		LicensePhoto:       "/upload/license.jpg",
		FullName:           "Pilot One",
		Sex:                "MAN",
		Birthday:           "1990-01-02",
		Country:            "China",
		EthnicityCode:      "01",
		CredentialsNumber:  "110101199001020011",
		Mobile:             "13800000000",
		Email:              "pilot@example.com",
		Address:            "Test road 1",
		Area:               "Beijing",
		AgencyName:         "Sky Club",
		CoachID:            8,
		GroupPhoto:         "https://upload.57fly.com/upload/group.jpg",
		UrgentContactName:  "Contact",
		UrgentContactPhone: "13900000000",
		UrgentBloodType:    "O",
	}
}

func asfcRequireError(t *testing.T, err error, status int, code string) *ASFCError {
	t.Helper()
	var apiErr *ASFCError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want *ASFCError", err)
	}
	if apiErr.Status != status || apiErr.Code != code {
		t.Fatalf("error = %#v, want status %d code %q", apiErr, status, code)
	}
	return apiErr
}

func TestASFCServiceLoginPasswordAndSMS(t *testing.T) {
	recorder := &asfcUpstreamRecorder{}
	mode := "password"
	website := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := recorder.record(r)
		if r.Method != http.MethodPost || r.URL.Path != "/api/user/user/login" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		if !strings.HasPrefix(recorder.contentType, "application/json") {
			t.Fatalf("content type = %q", recorder.contentType)
		}
		if recorder.token != "" {
			t.Fatalf("login sent token header %q", recorder.token)
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode login payload: %v", err)
		}
		if payload["username"] != "pilot" || payload["sys"] != "portal" {
			t.Fatalf("payload = %#v", payload)
		}
		if mode == "password" {
			if payload["password"] != "secret" {
				t.Fatalf("password payload = %#v", payload)
			}
			if _, ok := payload["code"]; ok {
				t.Fatalf("password login unexpectedly sent SMS code: %#v", payload)
			}
			asfcJSONResponse(w, http.StatusOK, `{"status":"success","data":{"token":" token-1 ","circleToken":"circle-1"}}`)
			return
		}
		if payload["code"] != "123456" || payload["loginType"] != "sms_login" {
			t.Fatalf("SMS payload = %#v", payload)
		}
		if _, ok := payload["password"]; ok {
			t.Fatalf("SMS login unexpectedly sent password: %#v", payload)
		}
		asfcJSONResponse(w, http.StatusOK, `{"code":"200","data":{"token":"token-2"}}`)
	})
	svc := newASFCTestService(t, website, http.NotFoundHandler())
	ctx := context.Background()

	session, err := svc.Login(ctx, " pilot ", "secret", nil)
	if err != nil {
		t.Fatalf("password login: %v", err)
	}
	if session.Token != "token-1" || session.CircleToken != "circle-1" || session.Username != "pilot" {
		t.Fatalf("session = %#v", session)
	}

	mode = "sms"
	code := " 123456 "
	session, err = svc.Login(ctx, "pilot", "", &code)
	if err != nil {
		t.Fatalf("SMS login: %v", err)
	}
	if session.Token != "token-2" || session.CircleToken != "" {
		t.Fatalf("SMS session = %#v", session)
	}

	if _, err := svc.Login(ctx, "", "secret", nil); err == nil {
		t.Fatal("expected error for missing username")
	} else {
		asfcRequireError(t, err, http.StatusBadRequest, "credentials_required")
	}
	if _, err := svc.Login(ctx, "pilot", "", nil); err == nil {
		t.Fatal("expected error for missing password")
	} else {
		asfcRequireError(t, err, http.StatusBadRequest, "credentials_required")
	}
	emptyCode := " "
	if _, err := svc.Login(ctx, "pilot", "", &emptyCode); err == nil {
		t.Fatal("expected error for missing SMS code")
	} else {
		asfcRequireError(t, err, http.StatusBadRequest, "credentials_required")
	}
}

func TestASFCServiceLoginRejectsFailedOrMalformedResponses(t *testing.T) {
	response := asfcJSONResponse
	status := http.StatusBadRequest
	body := `{"status":"fail","message":"  wrong password  "}`
	svc := newASFCTestService(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response(w, status, body)
	}), http.NotFoundHandler())

	_, err := svc.Login(context.Background(), "pilot", "secret", nil)
	apiErr := asfcRequireError(t, err, http.StatusBadRequest, "upstream_rejected")
	if apiErr.Reason != "wrong password" {
		t.Fatalf("reason = %q", apiErr.Reason)
	}

	status = http.StatusOK
	body = `{"status":"success","data":{"token":""}}`
	_, err = svc.Login(context.Background(), "pilot", "secret", nil)
	asfcRequireError(t, err, http.StatusBadGateway, "bad_response")

	status = http.StatusTooManyRequests
	body = `{"status":"fail","message":"slow down"}`
	_, err = svc.Login(context.Background(), "pilot", "secret", nil)
	asfcRequireError(t, err, http.StatusTooManyRequests, "upstream_rejected")
}

func TestASFCServiceCaptchaAndSMSCode(t *testing.T) {
	recorder := &asfcUpstreamRecorder{}
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	captchaBody := png
	website := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.record(r)
		switch r.URL.Path {
		case "/api/files/user/imageValidateCode/loadImage":
			if r.Method != http.MethodGet || r.URL.Query().Get("mobile") != "13800000000" {
				t.Fatalf("captcha request = %s %s", r.Method, r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(captchaBody)
		case "/api/user/smsvcode/sendSmsCode":
			if r.Method != http.MethodGet || r.URL.Query().Get("type") != "login" ||
				r.URL.Query().Get("mobile") != "13800000000" || r.URL.Query().Get("verificationCode") != "ABCD" {
				t.Fatalf("SMS query = %s", r.URL.RawQuery)
			}
			asfcJSONResponse(w, http.StatusOK, `{"status":"success"}`)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	svc := newASFCTestService(t, website, http.NotFoundHandler())
	ctx := context.Background()

	captcha, err := svc.Captcha(ctx, " 13800000000 ")
	if err != nil {
		t.Fatalf("captcha: %v", err)
	}
	if captcha.ContentType != "image/png" || !bytes.Equal(captcha.Content, png) {
		t.Fatalf("captcha = %#v", captcha)
	}

	captchaBody = []byte(`{"status":"fail","message":"invalid mobile"}`)
	if _, err := svc.Captcha(ctx, "13800000000"); err == nil {
		t.Fatal("expected non-image captcha to fail")
	} else {
		apiErr := asfcRequireError(t, err, http.StatusBadGateway, "captcha_failed")
		if apiErr.Reason != "invalid mobile" {
			t.Fatalf("captcha reason = %q", apiErr.Reason)
		}
	}

	if err := svc.SendSMSCode(ctx, "13800000000", " ABCD "); err != nil {
		t.Fatalf("send SMS code: %v", err)
	}
	if err := svc.SendSMSCode(ctx, "", "ABCD"); err == nil {
		t.Fatal("expected missing mobile to fail")
	} else {
		asfcRequireError(t, err, http.StatusBadRequest, "mobile_required")
	}
	if err := svc.SendSMSCode(ctx, "13800000000", ""); err == nil {
		t.Fatal("expected missing captcha to fail")
	} else {
		asfcRequireError(t, err, http.StatusBadRequest, "captcha_required")
	}
}

func TestASFCServiceProfileCertificateAndCoaches(t *testing.T) {
	recorder := &asfcUpstreamRecorder{}
	certificatePayload := `{"status":"success","data":{"id":12,"fullName":"Pilot One","auditStatus":"ADOPT"}}`
	website := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.record(r)
		if r.Header.Get("token") != "asfc-token" {
			t.Fatalf("token header = %q", r.Header.Get("token"))
		}
		switch r.URL.Path {
		case "/api/user/customeUser/onloadInfo":
			asfcJSONResponse(w, http.StatusOK, `{"status":"success","data":{"user":{"realName":"Pilot One"}}}`)
		case "/api/train/parasailLicense/customerInfo":
			asfcJSONResponse(w, http.StatusOK, certificatePayload)
		case "/api/train/parasailLicense/allCoach":
			asfcJSONResponse(w, http.StatusOK, `{"status":"success","data":[
				{"id":7,"fullName":"Coach A","agencyId":3,"agencyName":"Club","level":"L2"},
				{"id":0,"name":"Skipped"},
				{"coachId":"8","coachName":"Coach B"}
			]}`)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	svc := newASFCTestService(t, website, http.NotFoundHandler())
	ctx := context.Background()

	profile, err := svc.Profile(ctx, " asfc-token ")
	if err != nil {
		t.Fatalf("profile: %v", err)
	}
	user, _ := profile["user"].(map[string]any)
	if user["realName"] != "Pilot One" {
		t.Fatalf("profile = %#v", profile)
	}

	application, err := svc.Certificate(ctx, "asfc-token")
	if err != nil {
		t.Fatalf("certificate: %v", err)
	}
	if application == nil || asfcInt(application["id"]) != 12 || application["auditStatus"] != "ADOPT" {
		t.Fatalf("application = %#v", application)
	}

	certificatePayload = `{"status":"success","data":null}`
	application, err = svc.Certificate(ctx, "asfc-token")
	if err != nil {
		t.Fatalf("certificate null: %v", err)
	}
	if application != nil {
		t.Fatalf("application = %#v, want nil", application)
	}

	coaches, err := svc.Coaches(ctx, "asfc-token")
	if err != nil {
		t.Fatalf("coaches: %v", err)
	}
	if len(coaches) != 2 {
		t.Fatalf("coaches = %#v", coaches)
	}
	if coaches[0].ID != 7 || coaches[0].Name != "Coach A" || coaches[0].AgencyID != 3 || coaches[0].AgencyName != "Club" || coaches[0].Level != "L2" {
		t.Fatalf("coach[0] = %#v", coaches[0])
	}
	if coaches[1].ID != 8 || coaches[1].Name != "Coach B" {
		t.Fatalf("coach[1] = %#v", coaches[1])
	}

	if _, err := svc.Profile(ctx, ""); err == nil {
		t.Fatal("expected missing token to fail")
	} else {
		asfcRequireError(t, err, http.StatusUnauthorized, "session_required")
	}
}

func TestASFCServiceMapsExpiredSession(t *testing.T) {
	website := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asfcJSONResponse(w, http.StatusOK, `{"status":"unauthorized","message":"session expired"}`)
	})
	svc := newASFCTestService(t, website, http.NotFoundHandler())
	_, err := svc.Profile(context.Background(), "token")
	apiErr := asfcRequireError(t, err, http.StatusUnauthorized, "session_expired")
	if apiErr.Reason != "session expired" {
		t.Fatalf("reason = %q", apiErr.Reason)
	}
}

func TestASFCServiceUploadImage(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	uploadResponse := `{"url":"/upload/certificate.png"}`
	upload := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/imageUpload/0/upload" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		file, header, err := r.FormFile("filedata")
		if err != nil {
			t.Fatalf("form file: %v", err)
		}
		defer file.Close()
		content, _ := io.ReadAll(file)
		if header.Filename != "certificate.png" || !bytes.Equal(content, png) {
			t.Fatalf("uploaded file = %q %v", header.Filename, content)
		}
		asfcJSONResponse(w, http.StatusOK, uploadResponse)
	})
	svc := newASFCTestService(t, http.NotFoundHandler(), upload)
	ctx := context.Background()

	uploaded, err := svc.UploadImage(ctx, png)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if uploaded.URL != "/upload/certificate.png" || uploaded.PreviewURL != "https://upload.57fly.com/upload/certificate.png" {
		t.Fatalf("uploaded = %#v", uploaded)
	}

	uploadResponse = `{"status":"success","data":{"url":"https://upload.57fly.com/upload/photo.jpg"}}`
	uploaded, err = svc.UploadImage(ctx, png)
	if err != nil {
		t.Fatalf("absolute upload: %v", err)
	}
	if uploaded.URL != "https://upload.57fly.com/upload/photo.jpg" || uploaded.PreviewURL != uploaded.URL {
		t.Fatalf("absolute uploaded = %#v", uploaded)
	}

	uploadResponse = `{"url":"https://evil.example/upload/photo.jpg"}`
	if _, err := svc.UploadImage(ctx, png); err == nil {
		t.Fatal("expected untrusted upload URL to fail")
	} else {
		asfcRequireError(t, err, http.StatusBadGateway, "image_upload_failed")
	}

	if _, err := svc.UploadImage(ctx, []byte("not an image")); err == nil {
		t.Fatal("expected non-image to fail")
	} else {
		asfcRequireError(t, err, http.StatusBadRequest, "image_invalid")
	}
	if _, err := svc.UploadImage(ctx, nil); err == nil {
		t.Fatal("expected empty image to fail")
	} else {
		asfcRequireError(t, err, http.StatusBadRequest, "image_invalid")
	}
	tooLarge := append(append([]byte{}, png...), make([]byte, MaxASFCImageBytes)...)
	if _, err := svc.UploadImage(ctx, tooLarge); err == nil {
		t.Fatal("expected oversized image to fail")
	} else {
		asfcRequireError(t, err, http.StatusRequestEntityTooLarge, "image_too_large")
	}
}

func TestASFCServiceUploadImageRejectsMalformedMultipartResponse(t *testing.T) {
	upload := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asfcJSONResponse(w, http.StatusOK, `{"status":"fail","message":"too big"}`)
	})
	svc := newASFCTestService(t, http.NotFoundHandler(), upload)
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	_, err := svc.UploadImage(context.Background(), png)
	apiErr := asfcRequireError(t, err, http.StatusBadRequest, "image_upload_failed")
	if apiErr.Reason != "too big" {
		t.Fatalf("reason = %q", apiErr.Reason)
	}
}

func TestASFCServiceApplyNewAndUpgrade(t *testing.T) {
	recorder := &asfcUpstreamRecorder{}
	website := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := recorder.record(r)
		if r.Method != http.MethodPost || r.Header.Get("token") != "asfc-token" {
			t.Fatalf("request = %s token %q", r.Method, r.Header.Get("token"))
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		if payload["fullName"] != "Pilot One" || payload["licensePhoto"] != "/upload/license.jpg" {
			t.Fatalf("payload = %#v", payload)
		}
		if r.URL.Path == "/api/train/parasailLicense/customerApply" {
			if asfcInt(payload["parasailLicenseId"]) != 0 || payload["credentialsType"] != "ID_CARD" {
				t.Fatalf("new application payload = %#v", payload)
			}
		} else if r.URL.Path == "/api/train/parasailLicense/customerUpgradeLevelApply" {
			if asfcInt(payload["parasailLicenseId"]) != 12 {
				t.Fatalf("upgrade payload = %#v", payload)
			}
		} else {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		asfcJSONResponse(w, http.StatusOK, `{"status":"success"}`)
	})
	svc := newASFCTestService(t, website, http.NotFoundHandler())
	ctx := context.Background()

	application := asfcTestApplication()
	if err := svc.Apply(ctx, "asfc-token", application); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if recorder.path != "/api/train/parasailLicense/customerApply" {
		t.Fatalf("path = %q", recorder.path)
	}

	application.ParasailLicenseID = 12
	application.CredentialsType = "PASSPORT"
	if err := svc.Apply(ctx, "asfc-token", application); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if recorder.path != "/api/train/parasailLicense/customerUpgradeLevelApply" {
		t.Fatalf("upgrade path = %q", recorder.path)
	}

	invalid := asfcTestApplication()
	invalid.FullName = ""
	if err := svc.Apply(ctx, "asfc-token", invalid); err == nil {
		t.Fatal("expected missing field to fail")
	} else {
		asfcRequireError(t, err, http.StatusBadRequest, "fields_required")
	}

	invalid = asfcTestApplication()
	invalid.Sex = "OTHER"
	if err := svc.Apply(ctx, "asfc-token", invalid); err == nil {
		t.Fatal("expected invalid sex to fail")
	} else {
		asfcRequireError(t, err, http.StatusBadRequest, "invalid_request")
	}

	invalid = asfcTestApplication()
	invalid.GroupPhoto = "http://upload.57fly.com/upload/group.jpg"
	if err := svc.Apply(ctx, "asfc-token", invalid); err == nil {
		t.Fatal("expected invalid image reference to fail")
	} else {
		asfcRequireError(t, err, http.StatusBadRequest, "image_invalid")
	}

	if err := svc.Apply(ctx, "", asfcTestApplication()); err == nil {
		t.Fatal("expected missing token to fail")
	} else {
		asfcRequireError(t, err, http.StatusUnauthorized, "session_required")
	}
}

func TestASFCServiceMapsApplySessionExpiredAndEndpointValidation(t *testing.T) {
	website := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asfcJSONResponse(w, http.StatusUnauthorized, `{"message":"token invalid"}`)
	})
	svc := newASFCTestService(t, website, http.NotFoundHandler())
	err := svc.Apply(context.Background(), "asfc-token", asfcTestApplication())
	apiErr := asfcRequireError(t, err, http.StatusUnauthorized, "session_expired")
	if apiErr.Reason != "token invalid" {
		t.Fatalf("reason = %q", apiErr.Reason)
	}

	for _, raw := range []string{"", "ftp://example.com", "https://example.com/path?x=1", "https://user:pass@example.com"} {
		if _, err := NewASFCServiceWithEndpoints(raw, "https://upload.example.com", nil); err == nil {
			t.Errorf("website endpoint %q was accepted", raw)
		}
		if _, err := NewASFCServiceWithEndpoints("https://www.example.com", raw, nil); err == nil {
			t.Errorf("upload endpoint %q was accepted", raw)
		}
	}
}

func TestASFCServiceUploadImageUsesMultipartContentType(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	var contentType string
	upload := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		asfcJSONResponse(w, http.StatusOK, `{"url":"/upload/a.png"}`)
	})
	svc := newASFCTestService(t, http.NotFoundHandler(), upload)
	if _, err := svc.UploadImage(context.Background(), png); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if !strings.HasPrefix(contentType, "multipart/form-data; boundary=") {
		t.Fatalf("content type = %q", contentType)
	}
}
