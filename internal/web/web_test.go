package web

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlerDisablesCaching(t *testing.T) {
	request := httptest.NewRequest("GET", "/", nil)
	response := httptest.NewRecorder()
	Handler().ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d", response.Code)
	}
	for header, want := range map[string]string{
		"Cache-Control": "no-store, no-cache, must-revalidate",
		"Pragma":        "no-cache",
		"Expires":       "0",
	} {
		if got := response.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestReleasePageSupportsBeaconAccountPublishing(t *testing.T) {
	request := httptest.NewRequest("GET", "/release", nil)
	response := httptest.NewRecorder()
	Handler().ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d", response.Code)
	}
	for _, marker := range []string{"data-auth-widget", "beaconAuthHint", "fullAccess", "/api/v1/admin/app/releases", "ParaBeaconAuth.authHeaders"} {
		if !strings.Contains(response.Body.String(), marker) {
			t.Errorf("release page does not contain %q", marker)
		}
	}
}

func TestGroupsHandlerServesAccountGroupsPageWithSecurityPolicy(t *testing.T) {
	request := httptest.NewRequest("GET", "/groups", nil)
	response := httptest.NewRecorder()
	GroupsHandler().ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d", response.Code)
	}
	if got := response.Header().Get("Content-Security-Policy"); got == "" {
		t.Fatal("groups page has no content security policy")
	}
	for _, marker := range []string{"Account groups", "apk_management", "xc_route_customization", "/api/v1/admin/account-groups"} {
		if !strings.Contains(response.Body.String(), marker) {
			t.Errorf("groups page does not contain %q", marker)
		}
	}
}

func TestClientsHandlerServesInstalledClientPageWithSecurityPolicy(t *testing.T) {
	request := httptest.NewRequest("GET", "/clients", nil)
	response := httptest.NewRecorder()
	ClientsHandler().ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d", response.Code)
	}
	if got := response.Header().Get("Content-Security-Policy"); got == "" {
		t.Fatal("clients page has no content security policy")
	}
	for _, marker := range []string{"Installed clients", "/api/v1/admin/clients", "event_limit", "ParaBeaconAuth.authHeaders"} {
		if !strings.Contains(response.Body.String(), marker) {
			t.Errorf("clients page does not contain %q", marker)
		}
	}
}

func TestFilesHandlerServesSharedFileManagerWithSecurityPolicy(t *testing.T) {
	request := httptest.NewRequest("GET", "/files", nil)
	response := httptest.NewRecorder()
	FilesHandler().ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d", response.Code)
	}
	if got := response.Header().Get("Content-Security-Policy"); got == "" {
		t.Fatal("files page has no content security policy")
	}
	for _, marker := range []string{"ParaBeacon Files", "/api/v1/files", "/api/v1/files/download", "/api/v1/files/directories"} {
		if !strings.Contains(response.Body.String(), marker) {
			t.Errorf("files page does not contain %q", marker)
		}
	}
}

func TestAirspaceHandlerServesAirspaceConsoleWithSecurityPolicy(t *testing.T) {
	request := httptest.NewRequest("GET", "/airspace", nil)
	response := httptest.NewRecorder()
	AirspaceHandler().ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d", response.Code)
	}
	if got := response.Header().Get("Content-Security-Policy"); got == "" {
		t.Fatal("airspace page has no content security policy")
	}
	for _, marker := range []string{"Airspace file", "/api/v1/admin/airspace", "/api/v1/airspace", "ParaBeaconAuth.authHeaders"} {
		if !strings.Contains(response.Body.String(), marker) {
			t.Errorf("airspace page does not contain %q", marker)
		}
	}
}

func TestReleaseHandlerServesReleaseConsoleWithSecurityPolicy(t *testing.T) {
	request := httptest.NewRequest("GET", "/release", nil)
	response := httptest.NewRecorder()
	Handler().ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d", response.Code)
	}
	if got := response.Header().Get("Content-Security-Policy"); got == "" {
		t.Fatal("release page has no content security policy")
	}
	if !strings.Contains(response.Body.String(), "Release management") {
		t.Fatal("release page does not contain its title")
	}
}

func TestLiveHandlerServesLiveMapWithSecurityPolicy(t *testing.T) {
	request := httptest.NewRequest("GET", "/live", nil)
	response := httptest.NewRecorder()
	LiveHandler().ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d", response.Code)
	}
	if got := response.Header().Get("Content-Security-Policy"); got == "" {
		t.Fatal("live page has no content security policy")
	}
	if !strings.Contains(response.Body.String(), "Public live tracking") {
		t.Fatal("live page does not contain its title")
	}
}

func TestI18nScriptHandlerServesJavaScript(t *testing.T) {
	request := httptest.NewRequest("GET", "/assets/i18n.js", nil)
	response := httptest.NewRecorder()
	I18nScriptHandler().ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d", response.Code)
	}
	if got := response.Header().Get("Content-Type"); got != "application/javascript; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}
	if !strings.Contains(response.Body.String(), "parabeacon-language") {
		t.Fatal("i18n script does not persist the language preference")
	}
}

func TestAuthScriptHandlerServesJavaScript(t *testing.T) {
	request := httptest.NewRequest("GET", "/assets/auth.js", nil)
	response := httptest.NewRecorder()
	AuthScriptHandler().ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d", response.Code)
	}
	if got := response.Header().Get("Content-Type"); got != "application/javascript; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}
	if !strings.Contains(response.Body.String(), "ParaBeaconAuth") {
		t.Fatal("auth script does not expose the shared auth API")
	}
}

func TestHomeHandlerServesGuideWithSecurityPolicy(t *testing.T) {
	request := httptest.NewRequest("GET", "/", nil)
	response := httptest.NewRecorder()
	HomeHandler().ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d", response.Code)
	}
	if got := response.Header().Get("Content-Security-Policy"); got == "" {
		t.Fatal("home page has no content security policy")
	}
	for _, marker := range []string{"ParaBeacon", "homePanelTitle", "homeFeatureOneTitle", "homeToolsTitle", `href="/files"`, `href="/airspace"`} {
		if !strings.Contains(response.Body.String(), marker) {
			t.Errorf("home page does not contain %q", marker)
		}
	}
}

func TestI18nScriptTranslatesWorkspaceEntrances(t *testing.T) {
	request := httptest.NewRequest("GET", "/assets/i18n.js", nil)
	response := httptest.NewRecorder()
	I18nScriptHandler().ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d", response.Code)
	}
	for _, marker := range []string{`airspaceFile: "Airspace file"`, `filesPage: "Shared files"`, `homeFilesAction`, `homeAirspaceAction`} {
		if !strings.Contains(response.Body.String(), marker) {
			t.Errorf("i18n script does not contain %q", marker)
		}
	}
}
