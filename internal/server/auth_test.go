package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	authTestUsername    = "admin"
	authTestPassword    = "OldPassword-123"
	authTestNewPassword = "NewPassword-456"
)

func startAuthTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	return s, server.URL
}

func authCookieClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 15 * time.Second}
}

func authDo(t *testing.T, client *http.Client, method, address string, body any) (*http.Response, object) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequest(method, address, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	payload := object{}
	_ = json.Unmarshal(data, &payload)
	return response, payload
}

func authSetupTestAccount(t *testing.T, client *http.Client, base string) *http.Response {
	t.Helper()
	response, payload := authDo(t, client, "POST", base+"/api/auth/setup", object{
		"username": authTestUsername, "password": authTestPassword,
	})
	if response.StatusCode != 200 || payload["success"] != true {
		t.Fatalf("setup failed: %d %v", response.StatusCode, payload)
	}
	return response
}

func TestAuthSetupProtectsAPIAndPreservesExistingData(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Simulate configuration that existed before this version had login support.
	request := httptest.NewRequest("PUT", "/api/config/system", strings.NewReader(`{"log_level":"debug"}`))
	request.Header.Set("Content-Type", "application/json")
	request = request.WithContext(withInternalAdminAuth(request.Context()))
	recorder := httptest.NewRecorder()
	s.ServeHTTP(recorder, request)
	if recorder.Code != 200 {
		t.Fatalf("prepare existing config: %d %s", recorder.Code, recorder.Body.String())
	}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	base := server.URL

	anonymous := authCookieClient()
	response, status := authDo(t, anonymous, "GET", base+"/api/auth/status", nil)
	if response.StatusCode != 200 || status["has_account"] != false || status["authenticated"] != false {
		t.Fatalf("initial auth status: %d %v", response.StatusCode, status)
	}
	if version, _ := status["version"].(string); version == "" {
		t.Fatalf("missing version in status: %v", status)
	}
	response, payload := authDo(t, anonymous, "GET", base+"/api/config/system", nil)
	if response.StatusCode != 401 || payload["error"] != "setup_required" {
		t.Fatalf("API before setup: %d %v", response.StatusCode, payload)
	}
	protected := s.ProtectWeb(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte("app"))
	}))
	recorder = httptest.NewRecorder()
	protected.ServeHTTP(recorder, httptest.NewRequest("GET", "/", nil))
	if recorder.Code != http.StatusFound || recorder.Header().Get("Location") != "/login" {
		t.Fatalf("unauthenticated page was not redirected: %d %s", recorder.Code, recorder.Header().Get("Location"))
	}

	response, payload = authDo(t, anonymous, "POST", base+"/api/auth/setup", object{
		"username": authTestUsername, "password": "short",
	})
	if response.StatusCode != 400 || payload["error"] != "invalid_password" {
		t.Fatalf("short password accepted: %d %v", response.StatusCode, payload)
	}

	client := authCookieClient()
	setupResponse := authSetupTestAccount(t, client, base)
	cookies := setupResponse.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("setup returned %d cookies", len(cookies))
	}
	cookie := cookies[0]
	if cookie.Name != authCookieName || !cookie.HttpOnly || cookie.Path != "/" || cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != 0 || !cookie.Expires.IsZero() {
		t.Fatalf("unexpected session cookie: %+v", cookie)
	}
	authFile := filepath.Join(filepath.Dir(s.statePath), authFileName)
	data, err := os.ReadFile(authFile)
	if err != nil {
		t.Fatalf("read auth file: %v", err)
	}
	if strings.Contains(string(data), authTestPassword) || strings.Contains(string(data), authTestNewPassword) {
		t.Fatal("auth file contains a plaintext password")
	}
	if !strings.Contains(string(data), "password_hash") || !strings.Contains(string(data), "session_secret") {
		t.Fatalf("auth file is missing expected fields: %s", data)
	}

	response, status = authDo(t, client, "GET", base+"/api/auth/status", nil)
	if response.StatusCode != 200 || status["has_account"] != true || status["authenticated"] != true || status["username"] != authTestUsername {
		t.Fatalf("authenticated status: %d %v", response.StatusCode, status)
	}
	response, payload = authDo(t, client, "GET", base+"/api/config/system", nil)
	if response.StatusCode != 200 || payload["log_level"] != "debug" {
		t.Fatalf("existing config lost after setup: %d %v", response.StatusCode, payload)
	}
	// A valid session passes the page gate.
	pageRequest := httptest.NewRequest("GET", "/", nil)
	pageRequest.AddCookie(cookie)
	recorder = httptest.NewRecorder()
	protected.ServeHTTP(recorder, pageRequest)
	if recorder.Code != 200 || recorder.Body.String() != "app" {
		t.Fatalf("authenticated page was blocked: %d %s", recorder.Code, recorder.Body.String())
	}

	anonymousAgain := authCookieClient()
	response, status = authDo(t, anonymousAgain, "GET", base+"/api/auth/status", nil)
	if status["has_account"] != true || status["authenticated"] != false {
		t.Fatalf("second client status: %d %v", response.StatusCode, status)
	}
	if _, exists := status["username"]; exists {
		t.Fatalf("anonymous status exposes username: %v", status)
	}
	response, payload = authDo(t, anonymousAgain, "GET", base+"/api/config/system", nil)
	if response.StatusCode != 401 || payload["error"] != "unauthorized" {
		t.Fatalf("anonymous API access: %d %v", response.StatusCode, payload)
	}
	response, payload = authDo(t, anonymousAgain, "POST", base+"/api/auth/setup", object{
		"username": "second", "password": authTestNewPassword,
	})
	if response.StatusCode != 409 || payload["error"] != "account_exists" {
		t.Fatalf("second setup: %d %v", response.StatusCode, payload)
	}

	response, payload = authDo(t, client, "POST", base+"/api/auth/logout", nil)
	if response.StatusCode != 200 {
		t.Fatalf("logout failed: %d %v", response.StatusCode, payload)
	}
	response, payload = authDo(t, client, "GET", base+"/api/config/system", nil)
	if response.StatusCode != 401 || payload["error"] != "unauthorized" {
		t.Fatalf("API after logout: %d %v", response.StatusCode, payload)
	}
}

func TestAuthLoginRememberAndPasswordChange(t *testing.T) {
	_, base := startAuthTestServer(t)
	client := authCookieClient()
	setupResponse := authSetupTestAccount(t, client, base)
	setupCookies := setupResponse.Cookies()
	baseURL, _ := url.Parse(base)

	oldSessionClient := authCookieClient()
	oldSessionClient.Jar.SetCookies(baseURL, setupCookies)

	anonymous := authCookieClient()
	response, payload := authDo(t, anonymous, "POST", base+"/api/auth/login", object{
		"username": authTestUsername, "password": "WrongPassword-000",
	})
	if response.StatusCode != 401 || payload["error"] != "invalid_credentials" {
		t.Fatalf("wrong password: %d %v", response.StatusCode, payload)
	}

	response, payload = authDo(t, client, "POST", base+"/api/auth/login", object{
		"username": authTestUsername, "password": authTestPassword, "remember": false,
	})
	if response.StatusCode != 200 {
		t.Fatalf("login without remember: %d %v", response.StatusCode, payload)
	}
	cookies := response.Cookies()
	if len(cookies) != 1 || cookies[0].MaxAge != 0 || !cookies[0].Expires.IsZero() {
		t.Fatalf("session login cookie: %+v", cookies)
	}
	response, payload = authDo(t, client, "POST", base+"/api/auth/login", object{
		"username": authTestUsername, "password": authTestPassword, "remember": true,
	})
	if response.StatusCode != 200 {
		t.Fatalf("login with remember: %d %v", response.StatusCode, payload)
	}
	cookies = response.Cookies()
	if len(cookies) != 1 || cookies[0].MaxAge <= 0 || cookies[0].Expires.IsZero() || cookies[0].MaxAge != int(authRememberDuration/time.Second) {
		t.Fatalf("remember login cookie: %+v", cookies)
	}
	response, payload = authDo(t, client, "GET", base+"/api/config/system", nil)
	if response.StatusCode != 200 {
		t.Fatalf("remembered session was rejected: %d %v", response.StatusCode, payload)
	}

	response, payload = authDo(t, client, "POST", base+"/api/auth/password", object{
		"current_password": "WrongPassword-000", "new_password": authTestNewPassword,
	})
	if response.StatusCode != 403 || payload["error"] != "wrong_password" {
		t.Fatalf("wrong current password: %d %v", response.StatusCode, payload)
	}
	response, payload = authDo(t, client, "POST", base+"/api/auth/password", object{
		"current_password": authTestPassword, "new_password": "short",
	})
	if response.StatusCode != 400 || payload["error"] != "invalid_password" {
		t.Fatalf("short new password: %d %v", response.StatusCode, payload)
	}
	response, payload = authDo(t, client, "POST", base+"/api/auth/password", object{
		"current_password": authTestPassword, "new_password": authTestNewPassword,
	})
	if response.StatusCode != 200 {
		t.Fatalf("password change failed: %d %v", response.StatusCode, payload)
	}
	cookies = response.Cookies()
	if len(cookies) != 1 || cookies[0].MaxAge <= 0 {
		t.Fatalf("password change did not refresh remembered session: %+v", cookies)
	}
	response, payload = authDo(t, client, "GET", base+"/api/config/system", nil)
	if response.StatusCode != 200 {
		t.Fatalf("current session lost after password change: %d %v", response.StatusCode, payload)
	}
	response, payload = authDo(t, oldSessionClient, "GET", base+"/api/config/system", nil)
	if response.StatusCode != 401 || payload["error"] != "unauthorized" {
		t.Fatalf("old session survived password change: %d %v", response.StatusCode, payload)
	}

	oldLogin := authCookieClient()
	response, payload = authDo(t, oldLogin, "POST", base+"/api/auth/login", object{
		"username": authTestUsername, "password": authTestPassword,
	})
	if response.StatusCode != 401 {
		t.Fatalf("old password still works: %d %v", response.StatusCode, payload)
	}
	newLogin := authCookieClient()
	response, payload = authDo(t, newLogin, "POST", base+"/api/auth/login", object{
		"username": authTestUsername, "password": authTestNewPassword,
	})
	if response.StatusCode != 200 {
		t.Fatalf("new password login failed: %d %v", response.StatusCode, payload)
	}
	response, payload = authDo(t, newLogin, "GET", base+"/api/config/system", nil)
	if response.StatusCode != 200 {
		t.Fatalf("new session rejected: %d %v", response.StatusCode, payload)
	}
}

func TestAuthSessionTokenValidation(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Now()
	token, err := newAuthSessionToken(secret, now, time.Hour, true)
	if err != nil {
		t.Fatal(err)
	}
	session, ok := parseAuthSessionToken(secret, token, now)
	if !ok || !session.Remember || !session.Expires.After(now) {
		t.Fatalf("fresh token rejected: %+v", session)
	}
	if _, ok := parseAuthSessionToken(secret, token+"x", now); ok {
		t.Fatal("tampered token accepted")
	}
	if _, ok := parseAuthSessionToken([]byte("another-secret-0123456789abcdef"), token, now); ok {
		t.Fatal("token accepted with wrong secret")
	}
	expired, err := newAuthSessionToken(secret, now.Add(-2*time.Hour), time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := parseAuthSessionToken(secret, expired, now); ok {
		t.Fatal("expired token accepted")
	}
}

func TestAuthRefusesCorruptAccountFile(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, authFileName), []byte(`{"username":"broken"}`), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	client := authCookieClient()
	response, payload := authDo(t, client, "GET", server.URL+"/api/auth/status", nil)
	if response.StatusCode != 500 || payload["error"] != "auth_unavailable" {
		t.Fatalf("corrupt auth file status: %d %v", response.StatusCode, payload)
	}
	response, payload = authDo(t, client, "GET", server.URL+"/api/config/system", nil)
	if response.StatusCode != 500 {
		t.Fatalf("corrupt auth file did not block API: %d %v", response.StatusCode, payload)
	}
	response, payload = authDo(t, client, "POST", server.URL+"/api/auth/setup", object{
		"username": authTestUsername, "password": authTestPassword,
	})
	if response.StatusCode != 500 || payload["error"] != "auth_unavailable" {
		t.Fatalf("corrupt auth file allowed a new account: %d %v", response.StatusCode, payload)
	}
}

func TestMCPWorksWithoutWebAccount(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(object{"enabled": true, "token": testMCPToken, "allow_write": false})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("PUT", "/api/config/mcp", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request = request.WithContext(withInternalAdminAuth(request.Context()))
	recorder := httptest.NewRecorder()
	s.ServeHTTP(recorder, request)
	if recorder.Code != 200 {
		t.Fatalf("configure MCP without Web account: %d %s", recorder.Code, recorder.Body.String())
	}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)

	client := authCookieClient()
	response, status := authDo(t, client, "GET", server.URL+"/api/auth/status", nil)
	if response.StatusCode != 200 || status["has_account"] != false {
		t.Fatalf("MCP test unexpectedly has a Web account: %d %v", response.StatusCode, status)
	}
	session := mcpTestConnectURL(t, server.URL, testMCPToken)
	payload, _ := mcpCallJSON(t, session, "mdc_get_overview", nil)
	if version, _ := payload["version"].(string); version == "" {
		t.Fatalf("MCP tool failed before Web account setup: %v", payload)
	}
}

func TestAuthPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	first, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(first)
	client := authCookieClient()
	setup := authSetupTestAccount(t, client, server.URL)
	cookies := setup.Cookies()
	server.Close()

	second, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	server2 := httptest.NewServer(second)
	t.Cleanup(server2.Close)
	restartedClient := authCookieClient()
	baseURL, _ := url.Parse(server2.URL)
	restartedClient.Jar.SetCookies(baseURL, cookies)
	response, status := authDo(t, restartedClient, "GET", server2.URL+"/api/auth/status", nil)
	if response.StatusCode != 200 || status["authenticated"] != true || status["username"] != authTestUsername {
		t.Fatalf("session did not survive restart: %d %v", response.StatusCode, status)
	}
	response, payload := authDo(t, restartedClient, "GET", server2.URL+"/api/config/system", nil)
	if response.StatusCode != 200 {
		t.Fatalf("API after restart: %d %v", response.StatusCode, payload)
	}
}
