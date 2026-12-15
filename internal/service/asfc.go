package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxASFCImageBytes = 10 << 20

	asfcWebsiteBaseURL = "https://www.57fly.com"
	asfcUploadBaseURL  = "https://upload.57fly.com"
	asfcUserAgent      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

	asfcMaxJSONBytes           int64 = 1 << 20
	asfcMaxCaptchaBytes        int64 = 2 << 20
	asfcMaxUploadResponseBytes int64 = 64 << 10
	asfcMaxFieldRunes                = 500
	asfcMaxTokenBytes                = 4096
	asfcRequestTimeout               = 30 * time.Second
)

var errASFCResponseTooLarge = errors.New("ASFC response is too large")

// ASFCError carries an HTTP-ready error for the certificate relay. Reason is
// an optional, already-sanitized detail returned by the ASFC upstream.
type ASFCError struct {
	Status  int
	Code    string
	Reason  string
	Message string
}

func (e *ASFCError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Reason != "" {
		return e.Reason
	}
	return "ASFC request failed"
}

// ASFCSession is returned by a successful ASFC login.
type ASFCSession struct {
	Token       string `json:"token"`
	CircleToken string `json:"circle_token,omitempty"`
	Username    string `json:"username"`
}

// ASFCCaptcha is a raster captcha image fetched from ASFC.
type ASFCCaptcha struct {
	Content     []byte
	ContentType string
}

// ASFCCoach is one bookable ASFC coach.
type ASFCCoach struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	AgencyID   int    `json:"agency_id,omitempty"`
	AgencyName string `json:"agency_name,omitempty"`
	Level      string `json:"level,omitempty"`
}

// ASFCImageUpload is the stored ASFC image reference plus an absolute preview URL.
type ASFCImageUpload struct {
	URL        string `json:"url"`
	PreviewURL string `json:"preview_url"`
}

// ASFCApplication matches the JSON body accepted by the ASFC customerApply and
// customerUpgradeLevelApply endpoints.
type ASFCApplication struct {
	ParasailLicenseID  int    `json:"parasailLicenseId"`
	LicensePhoto       string `json:"licensePhoto"`
	FullName           string `json:"fullName"`
	Sex                string `json:"sex"`
	Birthday           string `json:"birthday"`
	Country            string `json:"country"`
	EthnicityCode      string `json:"ethnicityCode"`
	LicenseNo          string `json:"licenseNo"`
	AuditTime          string `json:"auditTime"`
	LicenseValidStart  string `json:"licenseValidStart"`
	LicenseValidEnd    string `json:"licenseValidEnd"`
	CredentialsType    string `json:"credentialsType"`
	CredentialsNumber  string `json:"credentialsNumber"`
	Mobile             string `json:"mobile"`
	Email              string `json:"email"`
	Address            string `json:"address"`
	AreaCode           string `json:"areaCode"`
	Area               string `json:"area"`
	AgencyName         string `json:"agencyName"`
	CoachID            int    `json:"coachId"`
	GroupPhoto         string `json:"groupPhoto"`
	UrgentContactName  string `json:"urgentContactName"`
	UrgentContactPhone string `json:"urgentContactPhone"`
	UrgentBloodType    string `json:"urgentBloodType"`
}

// ASFCService relays the ASFC / GoFly training endpoints used by the pilot app
// to create and upgrade paragliding certificates. Upstream hosts and paths are
// fixed; client input never controls the destination.
type ASFCService struct {
	websiteBase *url.URL
	uploadBase  *url.URL
	client      *http.Client
}

func NewASFCService() *ASFCService {
	website, _ := url.Parse(asfcWebsiteBaseURL)
	upload, _ := url.Parse(asfcUploadBaseURL)
	return &ASFCService{
		websiteBase: website,
		uploadBase:  upload,
		client:      &http.Client{Timeout: asfcRequestTimeout},
	}
}

// NewASFCServiceWithEndpoints builds a relay against custom upstream origins.
// It exists for tests; production uses NewASFCService.
func NewASFCServiceWithEndpoints(websiteBaseURL, uploadBaseURL string, client *http.Client) (*ASFCService, error) {
	website, err := parseASFCBaseURL(websiteBaseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid ASFC website endpoint: %w", err)
	}
	upload, err := parseASFCBaseURL(uploadBaseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid ASFC upload endpoint: %w", err)
	}
	if client == nil {
		client = &http.Client{Timeout: asfcRequestTimeout}
	} else {
		copied := *client
		if copied.Timeout <= 0 {
			copied.Timeout = asfcRequestTimeout
		}
		client = &copied
	}
	return &ASFCService{websiteBase: website, uploadBase: upload, client: client}, nil
}

func parseASFCBaseURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("endpoint must be an absolute HTTP(S) URL")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("endpoint must not include a query or fragment")
	}
	return parsed, nil
}

// Login exchanges ASFC credentials for an API token. When smsCode is non-nil
// the request follows the SMS login flow used by the reference app.
func (s *ASFCService) Login(ctx context.Context, username, password string, smsCode *string) (ASFCSession, error) {
	username = strings.TrimSpace(username)
	if username == "" || utf8.RuneCountInString(username) > 512 || hasASFCControl(username) {
		return ASFCSession{}, asfcFieldError("credentials_required", "Enter your username and password.")
	}
	payload := map[string]any{"username": username, "sys": "portal"}
	if smsCode != nil {
		code := strings.TrimSpace(*smsCode)
		if code == "" || len(code) > 64 || hasASFCControl(code) {
			return ASFCSession{}, asfcFieldError("credentials_required", "Enter your mobile number and SMS code.")
		}
		payload["code"] = code
		payload["loginType"] = "sms_login"
	} else {
		if password == "" || len(password) > 1024 || hasASFCControl(password) {
			return ASFCSession{}, asfcFieldError("credentials_required", "Enter your username and password.")
		}
		payload["password"] = password
	}

	status, decoded, apiErr := s.doWebsiteJSON(ctx, http.MethodPost, "/api/user/user/login", "", nil, payload, "application/json")
	if apiErr != nil {
		return ASFCSession{}, apiErr
	}
	if !asfcJSONSuccess(status, decoded) {
		return ASFCSession{}, asfcUpstreamFailure(status, decoded)
	}
	data, _ := decoded["data"].(map[string]any)
	token := asfcValueString(data["token"])
	if token == "" || len(token) > asfcMaxTokenBytes || hasASFCControl(token) {
		return ASFCSession{}, &ASFCError{Status: http.StatusBadGateway, Code: "bad_response", Message: "ASFC login response did not contain a valid token."}
	}
	circleToken := asfcValueString(data["circleToken"])
	if len(circleToken) > asfcMaxTokenBytes || hasASFCControl(circleToken) {
		circleToken = ""
	}
	return ASFCSession{Token: token, CircleToken: circleToken, Username: username}, nil
}

// Captcha loads the raster captcha image required before requesting an SMS code.
func (s *ASFCService) Captcha(ctx context.Context, mobile string) (ASFCCaptcha, error) {
	mobile = strings.TrimSpace(mobile)
	if mobile == "" || utf8.RuneCountInString(mobile) > 64 || hasASFCControl(mobile) {
		return ASFCCaptcha{}, asfcFieldError("mobile_required", "Enter your mobile number.")
	}
	query := url.Values{"mobile": {mobile}}
	request, err := s.newWebsiteRequest(ctx, http.MethodGet, "/api/files/user/imageValidateCode/loadImage", query, "", nil, "", "image/*, application/json")
	if err != nil {
		return ASFCCaptcha{}, &ASFCError{Status: http.StatusInternalServerError, Code: "internal", Message: "Unable to build the ASFC request."}
	}
	response, err := s.client.Do(request)
	if err != nil {
		return ASFCCaptcha{}, asfcTransportFailure(err)
	}
	defer response.Body.Close()
	raw, readErr := readASFCBody(response.Body, asfcMaxCaptchaBytes)
	if readErr != nil {
		return ASFCCaptcha{}, asfcReadFailure(readErr)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 || len(raw) == 0 {
		decoded := decodeASFCMap(raw)
		reason := asfcReason(decoded)
		message := reason
		if message == "" {
			message = fmt.Sprintf("Unable to load the image code (HTTP %d).", response.StatusCode)
		}
		return ASFCCaptcha{}, &ASFCError{Status: http.StatusBadRequest, Code: "captcha_failed", Reason: reason, Message: message}
	}
	contentType := asfcRasterImageType(raw)
	if contentType == "" {
		decoded := decodeASFCMap(raw)
		reason := asfcReason(decoded)
		message := reason
		if message == "" {
			message = "Unable to load the image code."
		}
		return ASFCCaptcha{}, &ASFCError{Status: http.StatusBadGateway, Code: "captcha_failed", Reason: reason, Message: message}
	}
	return ASFCCaptcha{Content: raw, ContentType: contentType}, nil
}

// SendSMSCode asks ASFC to send a login SMS code after validating the captcha.
func (s *ASFCService) SendSMSCode(ctx context.Context, mobile, captcha string) error {
	mobile = strings.TrimSpace(mobile)
	captcha = strings.TrimSpace(captcha)
	if mobile == "" || utf8.RuneCountInString(mobile) > 64 || hasASFCControl(mobile) {
		return asfcFieldError("mobile_required", "Enter your mobile number.")
	}
	if captcha == "" || utf8.RuneCountInString(captcha) > 64 || hasASFCControl(captcha) {
		return asfcFieldError("captcha_required", "Enter the image code.")
	}
	query := url.Values{
		"type":             {"login"},
		"mobile":           {mobile},
		"verificationCode": {captcha},
	}
	status, decoded, apiErr := s.doWebsiteJSON(ctx, http.MethodGet, "/api/user/smsvcode/sendSmsCode", "", query, nil, "application/json")
	if apiErr != nil {
		return apiErr
	}
	if !asfcJSONSuccess(status, decoded) {
		return asfcUpstreamFailure(status, decoded)
	}
	return nil
}

// Profile loads the signed-in pilot's ASFC profile for application prefill.
func (s *ASFCService) Profile(ctx context.Context, token string) (map[string]any, error) {
	token, apiErr := validateASFCToken(token)
	if apiErr != nil {
		return nil, apiErr
	}
	data, apiErr := s.getData(ctx, "/api/user/customeUser/onloadInfo", token)
	if apiErr != nil {
		return nil, apiErr
	}
	profile, ok := data.(map[string]any)
	if !ok {
		return nil, &ASFCError{Status: http.StatusBadGateway, Code: "bad_response", Message: "ASFC profile response was invalid."}
	}
	return profile, nil
}

// Certificate returns the pilot's current certificate application, or nil when
// no record exists yet.
func (s *ASFCService) Certificate(ctx context.Context, token string) (map[string]any, error) {
	token, apiErr := validateASFCToken(token)
	if apiErr != nil {
		return nil, apiErr
	}
	data, apiErr := s.getData(ctx, "/api/train/parasailLicense/customerInfo", token)
	if apiErr != nil {
		return nil, apiErr
	}
	if data == nil {
		return nil, nil
	}
	application, ok := data.(map[string]any)
	if !ok || len(application) == 0 {
		return nil, nil
	}
	return application, nil
}

// Coaches lists the coaches a pilot can attach to an application.
func (s *ASFCService) Coaches(ctx context.Context, token string) ([]ASFCCoach, error) {
	token, apiErr := validateASFCToken(token)
	if apiErr != nil {
		return nil, apiErr
	}
	data, apiErr := s.getData(ctx, "/api/train/parasailLicense/allCoach", token)
	if apiErr != nil {
		return nil, apiErr
	}
	items, _ := data.([]any)
	coaches := make([]ASFCCoach, 0, len(items))
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		coach := ASFCCoach{
			ID:         asfcFirstInt(entry, "id", "coachId"),
			Name:       asfcFirstString(entry, "fullName", "coachName", "name"),
			AgencyID:   asfcFirstInt(entry, "agencyId", "coachAgencyId", "agency_id"),
			AgencyName: asfcValueString(entry["agencyName"]),
			Level:      asfcValueString(entry["level"]),
		}
		if coach.ID > 0 && coach.Name != "" {
			coaches = append(coaches, coach)
		}
	}
	return coaches, nil
}

// UploadImage forwards one validated raster image to the ASFC upload host.
func (s *ASFCService) UploadImage(ctx context.Context, content []byte) (ASFCImageUpload, error) {
	if len(content) == 0 {
		return ASFCImageUpload{}, asfcFieldError("image_invalid", "Choose a JPG, PNG, WebP, GIF, or BMP image.")
	}
	if len(content) > MaxASFCImageBytes {
		return ASFCImageUpload{}, &ASFCError{Status: http.StatusRequestEntityTooLarge, Code: "image_too_large", Message: "The image is larger than 10 MB."}
	}
	contentType := asfcRasterImageType(content)
	if contentType == "" {
		return ASFCImageUpload{}, asfcFieldError("image_invalid", "Choose a JPG, PNG, WebP, GIF, or BMP image.")
	}
	extension := strings.TrimPrefix(contentType, "image/")
	if extension == "jpeg" {
		extension = "jpg"
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("filedata", "certificate."+extension)
	if err != nil {
		return ASFCImageUpload{}, &ASFCError{Status: http.StatusInternalServerError, Code: "internal", Message: "Unable to build the image upload."}
	}
	if _, err := part.Write(content); err != nil {
		return ASFCImageUpload{}, &ASFCError{Status: http.StatusInternalServerError, Code: "internal", Message: "Unable to build the image upload."}
	}
	if err := writer.Close(); err != nil {
		return ASFCImageUpload{}, &ASFCError{Status: http.StatusInternalServerError, Code: "internal", Message: "Unable to build the image upload."}
	}

	request, err := s.newUploadRequest(ctx, http.MethodPost, "/api/imageUpload/0/upload", &body, writer.FormDataContentType())
	if err != nil {
		return ASFCImageUpload{}, &ASFCError{Status: http.StatusInternalServerError, Code: "internal", Message: "Unable to build the image upload."}
	}
	response, err := s.client.Do(request)
	if err != nil {
		return ASFCImageUpload{}, asfcTransportFailure(err)
	}
	defer response.Body.Close()
	raw, readErr := readASFCBody(response.Body, asfcMaxUploadResponseBytes)
	if readErr != nil {
		return ASFCImageUpload{}, asfcReadFailure(readErr)
	}
	decoded := decodeASFCMap(raw)
	reason := asfcReason(decoded)
	if response.StatusCode < 200 || response.StatusCode >= 300 || decoded == nil {
		status := http.StatusBadGateway
		if response.StatusCode >= 400 && response.StatusCode < 500 {
			status = http.StatusBadRequest
		}
		message := reason
		if message == "" {
			message = fmt.Sprintf("ASFC rejected the image upload (HTTP %d).", response.StatusCode)
		}
		return ASFCImageUpload{}, &ASFCError{Status: status, Code: "image_upload_failed", Reason: reason, Message: message}
	}
	statusText := strings.ToLower(asfcValueString(decoded["status"]))
	if statusText != "" && statusText != "success" && statusText != "200" {
		message := reason
		if message == "" {
			message = "ASFC rejected the image upload."
		}
		return ASFCImageUpload{}, &ASFCError{Status: http.StatusBadRequest, Code: "image_upload_failed", Reason: reason, Message: message}
	}
	imageURL := asfcValueString(decoded["url"])
	if imageURL == "" {
		if data, ok := decoded["data"].(map[string]any); ok {
			imageURL = asfcValueString(data["url"])
		}
	}
	if !validASFCImageReference(imageURL) {
		return ASFCImageUpload{}, &ASFCError{Status: http.StatusBadGateway, Code: "image_upload_failed", Reason: reason, Message: "ASFC returned an invalid image URL."}
	}
	return ASFCImageUpload{URL: imageURL, PreviewURL: resolveASFCImagePreview(imageURL)}, nil
}

// Apply submits a new certificate application, or an upgrade when the existing
// certificate ID is positive.
func (s *ASFCService) Apply(ctx context.Context, token string, application ASFCApplication) error {
	token, apiErr := validateASFCToken(token)
	if apiErr != nil {
		return apiErr
	}
	application = application.normalized()
	if apiErr := application.validate(); apiErr != nil {
		return apiErr
	}
	path := "/api/train/parasailLicense/customerApply"
	if application.ParasailLicenseID > 0 {
		path = "/api/train/parasailLicense/customerUpgradeLevelApply"
	}
	status, decoded, apiErr := s.doWebsiteJSON(ctx, http.MethodPost, path, token, nil, application, "application/json")
	if apiErr != nil {
		return apiErr
	}
	if !asfcJSONSuccess(status, decoded) {
		return asfcAuthenticatedFailure(status, decoded)
	}
	return nil
}

func (a ASFCApplication) normalized() ASFCApplication {
	a.LicensePhoto = strings.TrimSpace(a.LicensePhoto)
	a.FullName = strings.TrimSpace(a.FullName)
	a.Sex = strings.TrimSpace(a.Sex)
	a.Birthday = strings.TrimSpace(a.Birthday)
	a.Country = strings.TrimSpace(a.Country)
	a.EthnicityCode = strings.TrimSpace(a.EthnicityCode)
	a.LicenseNo = strings.TrimSpace(a.LicenseNo)
	a.AuditTime = strings.TrimSpace(a.AuditTime)
	a.LicenseValidStart = strings.TrimSpace(a.LicenseValidStart)
	a.LicenseValidEnd = strings.TrimSpace(a.LicenseValidEnd)
	a.CredentialsType = strings.TrimSpace(a.CredentialsType)
	a.CredentialsNumber = strings.TrimSpace(a.CredentialsNumber)
	a.Mobile = strings.TrimSpace(a.Mobile)
	a.Email = strings.TrimSpace(a.Email)
	a.Address = strings.TrimSpace(a.Address)
	a.AreaCode = strings.TrimSpace(a.AreaCode)
	a.Area = strings.TrimSpace(a.Area)
	a.AgencyName = strings.TrimSpace(a.AgencyName)
	a.GroupPhoto = strings.TrimSpace(a.GroupPhoto)
	a.UrgentContactName = strings.TrimSpace(a.UrgentContactName)
	a.UrgentContactPhone = strings.TrimSpace(a.UrgentContactPhone)
	a.UrgentBloodType = strings.TrimSpace(a.UrgentBloodType)
	if a.CredentialsType == "" {
		a.CredentialsType = "ID_CARD"
	}
	return a
}

func (a ASFCApplication) validate() *ASFCError {
	required := []string{
		a.LicensePhoto,
		a.FullName,
		a.Sex,
		a.Birthday,
		a.Country,
		a.EthnicityCode,
		a.CredentialsNumber,
		a.Mobile,
		a.Email,
		a.Address,
		a.Area,
		a.GroupPhoto,
		a.UrgentContactName,
		a.UrgentContactPhone,
		a.UrgentBloodType,
	}
	for _, value := range required {
		if value == "" {
			return asfcFieldError("fields_required", "Complete all required application fields.")
		}
	}
	fields := []string{
		a.FullName, a.Birthday, a.Country, a.EthnicityCode, a.CredentialsNumber,
		a.Mobile, a.Email, a.Address, a.Area, a.AgencyName,
		a.UrgentContactName, a.UrgentContactPhone, a.UrgentBloodType,
		a.LicenseNo, a.AuditTime, a.LicenseValidStart, a.LicenseValidEnd, a.AreaCode,
	}
	for _, value := range fields {
		if value != "" && !validASFCField(value) {
			return asfcFieldError("invalid_request", "One or more application fields are invalid.")
		}
	}
	if a.Sex != "MAN" && a.Sex != "WOMAN" {
		return asfcFieldError("invalid_request", "Select a valid gender.")
	}
	if len(a.CredentialsType) > 64 || hasASFCControl(a.CredentialsType) {
		return asfcFieldError("invalid_request", "One or more application fields are invalid.")
	}
	if a.ParasailLicenseID < 0 || a.CoachID < 0 {
		return asfcFieldError("invalid_request", "One or more application fields are invalid.")
	}
	if !validASFCImageReference(a.LicensePhoto) || !validASFCImageReference(a.GroupPhoto) {
		return asfcFieldError("image_invalid", "Upload both certificate photos again.")
	}
	return nil
}

func (s *ASFCService) getData(ctx context.Context, path, token string) (any, *ASFCError) {
	status, decoded, apiErr := s.doWebsiteJSON(ctx, http.MethodGet, path, token, nil, nil, "application/json")
	if apiErr != nil {
		return nil, apiErr
	}
	if !asfcJSONSuccess(status, decoded) {
		return nil, asfcAuthenticatedFailure(status, decoded)
	}
	return decoded["data"], nil
}

func (s *ASFCService) doWebsiteJSON(ctx context.Context, method, path, token string, query url.Values, payload any, accept string) (int, map[string]any, *ASFCError) {
	var body io.Reader
	contentType := ""
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, &ASFCError{Status: http.StatusInternalServerError, Code: "internal", Message: "Unable to encode the ASFC request."}
		}
		body = bytes.NewReader(encoded)
		contentType = "application/json; charset=utf-8"
	}
	request, err := s.newWebsiteRequest(ctx, method, path, query, token, body, contentType, accept)
	if err != nil {
		return 0, nil, &ASFCError{Status: http.StatusInternalServerError, Code: "internal", Message: "Unable to build the ASFC request."}
	}
	response, err := s.client.Do(request)
	if err != nil {
		return 0, nil, asfcTransportFailure(err)
	}
	defer response.Body.Close()
	raw, readErr := readASFCBody(response.Body, asfcMaxJSONBytes)
	if readErr != nil {
		return 0, nil, asfcReadFailure(readErr)
	}
	return response.StatusCode, decodeASFCMap(raw), nil
}

func (s *ASFCService) newWebsiteRequest(ctx context.Context, method, path string, query url.Values, token string, body io.Reader, contentType, accept string) (*http.Request, error) {
	target := *s.websiteBase
	target.Path = strings.TrimRight(target.Path, "/") + path
	if query != nil {
		target.RawQuery = query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	if accept == "" {
		accept = "application/json"
	}
	request.Header.Set("Accept", accept)
	request.Header.Set("User-Agent", asfcUserAgent)
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		request.Header.Set("token", token)
	}
	return request, nil
}

func (s *ASFCService) newUploadRequest(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Request, error) {
	target := *s.uploadBase
	target.Path = strings.TrimRight(target.Path, "/") + path
	request, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", asfcUserAgent)
	request.Header.Set("Content-Type", contentType)
	return request, nil
}

func readASFCBody(reader io.Reader, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, errASFCResponseTooLarge
	}
	return raw, nil
}

func decodeASFCMap(raw []byte) map[string]any {
	var decoded map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return nil
	}
	return decoded
}

func asfcJSONSuccess(statusCode int, decoded map[string]any) bool {
	if statusCode < 200 || statusCode >= 300 || decoded == nil {
		return false
	}
	status := strings.ToLower(asfcValueString(decoded["status"]))
	code := asfcValueString(decoded["code"])
	return status == "success" || status == "200" || code == "200"
}

func asfcAuthenticatedFailure(statusCode int, decoded map[string]any) *ASFCError {
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden || asfcAuthRejected(decoded) {
		reason := asfcReason(decoded)
		message := reason
		if message == "" {
			message = "Your ASFC session is no longer valid."
		}
		return &ASFCError{Status: http.StatusUnauthorized, Code: "session_expired", Reason: reason, Message: message}
	}
	return asfcUpstreamFailure(statusCode, decoded)
}

func asfcAuthRejected(decoded map[string]any) bool {
	if decoded == nil {
		return false
	}
	status := strings.ToLower(asfcValueString(decoded["status"]))
	code := asfcValueString(decoded["code"])
	return status == "unauthorized" || status == "401" || code == "401"
}

func asfcUpstreamFailure(statusCode int, decoded map[string]any) *ASFCError {
	reason := asfcReason(decoded)
	status := http.StatusBadRequest
	switch {
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		status = http.StatusUnauthorized
	case statusCode == http.StatusTooManyRequests:
		status = http.StatusTooManyRequests
	case statusCode >= 500:
		status = http.StatusBadGateway
	}
	message := reason
	if message == "" {
		message = fmt.Sprintf("ASFC rejected the request (HTTP %d).", statusCode)
	}
	return &ASFCError{Status: status, Code: "upstream_rejected", Reason: reason, Message: message}
}

func asfcReason(decoded map[string]any) string {
	if decoded == nil {
		return ""
	}
	candidates := []any{decoded["message"], decoded["msg"], decoded["error"], decoded["bizStatus"]}
	if data, ok := decoded["data"].(map[string]any); ok {
		candidates = append(candidates, data["message"], data["msg"], data["error"])
	}
	for _, candidate := range candidates {
		if text, ok := candidate.(string); ok {
			text = strings.TrimSpace(text)
			if text != "" {
				if utf8.RuneCountInString(text) > 200 {
					text = string([]rune(text)[:200]) + "…"
				}
				return text
			}
		}
	}
	return ""
}

func asfcTransportFailure(err error) *ASFCError {
	if errors.Is(err, context.DeadlineExceeded) {
		return &ASFCError{Status: http.StatusGatewayTimeout, Code: "unavailable", Message: "The ASFC service timed out."}
	}
	return &ASFCError{Status: http.StatusBadGateway, Code: "unavailable", Message: "Unable to reach the ASFC service."}
}

func asfcReadFailure(err error) *ASFCError {
	if errors.Is(err, errASFCResponseTooLarge) {
		return &ASFCError{Status: http.StatusBadGateway, Code: "bad_response", Message: "The ASFC response was too large."}
	}
	return asfcTransportFailure(err)
}

func asfcFieldError(code, message string) *ASFCError {
	return &ASFCError{Status: http.StatusBadRequest, Code: code, Message: message}
}

func validateASFCToken(token string) (string, *ASFCError) {
	token = strings.TrimSpace(token)
	if token == "" || len(token) > asfcMaxTokenBytes || hasASFCControl(token) {
		return "", &ASFCError{Status: http.StatusUnauthorized, Code: "session_required", Message: "Sign in to your ASFC account first."}
	}
	return token, nil
}

func asfcValueString(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case json.Number:
		return strings.TrimSpace(typed.String())
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		return ""
	}
}

func asfcInt(value any) int {
	switch typed := value.(type) {
	case json.Number:
		if parsed, err := strconv.Atoi(typed.String()); err == nil {
			return parsed
		}
		if parsed, err := strconv.ParseFloat(typed.String(), 64); err == nil {
			return int(parsed)
		}
	case float64:
		return int(typed)
	case int:
		return typed
	case string:
		trimmed := strings.TrimSpace(typed)
		if parsed, err := strconv.Atoi(trimmed); err == nil {
			return parsed
		}
		if parsed, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return int(parsed)
		}
	}
	return 0
}

func asfcFirstString(entry map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := asfcValueString(entry[key]); value != "" {
			return value
		}
	}
	return ""
}

func asfcFirstInt(entry map[string]any, keys ...string) int {
	for _, key := range keys {
		if value := asfcInt(entry[key]); value > 0 {
			return value
		}
	}
	return 0
}

func hasASFCControl(value string) bool {
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return true
		}
	}
	return false
}

func validASFCField(value string) bool {
	if value == "" || utf8.RuneCountInString(value) > asfcMaxFieldRunes || hasASFCControl(value) {
		return false
	}
	return true
}

func asfcRasterImageType(content []byte) string {
	if len(content) == 0 {
		return ""
	}
	detected := http.DetectContentType(content)
	switch detected {
	case "image/jpeg", "image/png", "image/gif", "image/webp", "image/bmp":
		return detected
	default:
		return ""
	}
}

func validASFCImageReference(raw string) bool {
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, " \t\r\n\\") {
		return false
	}
	if strings.HasPrefix(raw, "/") {
		if strings.HasPrefix(raw, "//") {
			return false
		}
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.User != nil {
			return false
		}
		return strings.HasPrefix(parsed.Path, "/")
	}
	parsed, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || !strings.EqualFold(parsed.Host, "upload.57fly.com") || parsed.User != nil {
		return false
	}
	return parsed.Path != ""
}

func resolveASFCImagePreview(raw string) string {
	if strings.HasPrefix(raw, "/") {
		return asfcUploadBaseURL + raw
	}
	return raw
}
