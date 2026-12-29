package server

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type internalAuthKey struct{}

// withInternalAdminAuth marks requests created by in-process MCP tools. Those requests
// have already passed MCP bearer authentication and must keep working before Web setup.
func withInternalAdminAuth(ctx context.Context) context.Context {
	return context.WithValue(ctx, internalAuthKey{}, true)
}

func hasInternalAdminAuth(ctx context.Context) bool {
	private, _ := ctx.Value(internalAuthKey{}).(bool)
	return private
}

const (
	authFileName                  = "auth.json"
	authCookieName                = "mdc_session"
	authPasswordIterations        = 600000
	authPasswordSaltBytes         = 16
	authPasswordKeyBytes          = 32
	authSessionSecretBytes        = 32
	authSessionNonceBytes         = 24
	authSessionDuration           = 12 * time.Hour
	authRememberDuration          = 30 * 24 * time.Hour
	authMinPasswordRunes          = 8
	authMaxUsernameRunes          = 32
	authMaxPasswordBytes          = 1024
	authMaxStoredIterations       = 10000000
	authMaxBodyBytes        int64 = 16 << 10
)

var (
	errAuthAccountExists      = errors.New("auth account already exists")
	errAuthNoAccount          = errors.New("auth account does not exist")
	errAuthInvalidUsername    = errors.New("invalid auth username")
	errAuthInvalidPassword    = errors.New("invalid auth password")
	errAuthInvalidCredentials = errors.New("invalid auth credentials")
	errAuthWrongPassword      = errors.New("wrong current auth password")
)

// authAccount is the only account allowed to sign in to the Web UI.
type authAccount struct {
	Username           string    `json:"username"`
	PasswordHash       []byte    `json:"password_hash"`
	PasswordSalt       []byte    `json:"password_salt"`
	PasswordIterations int       `json:"password_iterations"`
	SessionSecret      []byte    `json:"session_secret"`
	CreatedAt          time.Time `json:"created_at"`
}

type authSession struct {
	Expires  time.Time
	Remember bool
}

// authManager keeps auth.json cached in memory. The account is immutable once loaded;
// password changes or account creation replace the cached pointer.
type authManager struct {
	mu      sync.RWMutex
	path    string
	loaded  bool
	account *authAccount
	loadErr error
}

func newAuthManager(dataDir string) *authManager {
	return &authManager{path: filepath.Join(dataDir, authFileName)}
}

func validateAuthUsername(username string) error {
	if username == "" || utf8.RuneCountInString(username) > authMaxUsernameRunes {
		return errAuthInvalidUsername
	}
	for _, r := range username {
		if unicode.IsControl(r) {
			return errAuthInvalidUsername
		}
	}
	return nil
}

func validateAuthPassword(password string) error {
	if utf8.RuneCountInString(password) < authMinPasswordRunes || len(password) > authMaxPasswordBytes {
		return errAuthInvalidPassword
	}
	return nil
}

func validateStoredAuthAccount(account *authAccount) error {
	if err := validateAuthUsername(account.Username); err != nil {
		return err
	}
	if len(account.PasswordSalt) < 8 || len(account.PasswordHash) != authPasswordKeyBytes {
		return errors.New("invalid stored password data")
	}
	if account.PasswordIterations < 1 || account.PasswordIterations > authMaxStoredIterations {
		return errors.New("invalid stored password iterations")
	}
	if len(account.SessionSecret) != authSessionSecretBytes {
		return errors.New("invalid stored session secret")
	}
	return nil
}

func randomAuthBytes(size int) ([]byte, error) {
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		return nil, err
	}
	return data, nil
}

func deriveAuthPassword(password string, salt []byte, iterations, keyLength int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, iterations, keyLength)
}

func createAuthPassword(password string) (hash, salt []byte, err error) {
	salt, err = randomAuthBytes(authPasswordSaltBytes)
	if err != nil {
		return nil, nil, err
	}
	hash, err = deriveAuthPassword(password, salt, authPasswordIterations, authPasswordKeyBytes)
	if err != nil {
		return nil, nil, err
	}
	return hash, salt, nil
}

// loadLocked must be called with a.mu held. It caches both a missing file and read errors.
func (a *authManager) loadLocked() {
	a.loaded = true
	data, err := os.ReadFile(a.path)
	if errors.Is(err, os.ErrNotExist) {
		a.account = nil
		a.loadErr = nil
		return
	}
	if err != nil {
		a.account = nil
		a.loadErr = err
		return
	}
	var account authAccount
	if err := json.Unmarshal(data, &account); err != nil {
		a.account = nil
		a.loadErr = err
		return
	}
	if err := validateStoredAuthAccount(&account); err != nil {
		a.account = nil
		a.loadErr = err
		return
	}
	a.account = &account
	a.loadErr = nil
}

func (a *authManager) get() (*authAccount, error) {
	a.mu.RLock()
	if a.loaded {
		account, err := a.account, a.loadErr
		a.mu.RUnlock()
		return account, err
	}
	a.mu.RUnlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loaded {
		a.loadLocked()
	}
	return a.account, a.loadErr
}

func (a *authManager) persistLocked(account *authAccount) error {
	data, err := json.MarshalIndent(account, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, 10)
	if err := writeFileAtomic(a.path, data); err != nil {
		return err
	}
	_ = os.Chmod(a.path, 0600)
	a.account = account
	a.loaded = true
	a.loadErr = nil
	return nil
}

func (a *authManager) create(username, password string) (*authAccount, error) {
	account, err := a.get()
	if err != nil {
		return nil, err
	}
	if account != nil {
		return nil, errAuthAccountExists
	}
	username = strings.TrimSpace(username)
	if err := validateAuthUsername(username); err != nil {
		return nil, err
	}
	if err := validateAuthPassword(password); err != nil {
		return nil, err
	}
	hash, salt, err := createAuthPassword(password)
	if err != nil {
		return nil, err
	}
	secret, err := randomAuthBytes(authSessionSecretBytes)
	if err != nil {
		return nil, err
	}
	account = &authAccount{
		Username:           username,
		PasswordHash:       hash,
		PasswordSalt:       salt,
		PasswordIterations: authPasswordIterations,
		SessionSecret:      secret,
		CreatedAt:          time.Now().UTC(),
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loaded {
		a.loadLocked()
	}
	if a.loadErr != nil {
		return nil, a.loadErr
	}
	if a.account != nil {
		return nil, errAuthAccountExists
	}
	if err := a.persistLocked(account); err != nil {
		return nil, err
	}
	return account, nil
}

func (a *authManager) verify(username, password string) (*authAccount, error) {
	account, err := a.get()
	if err != nil {
		return nil, err
	}
	if account == nil {
		return nil, errAuthNoAccount
	}
	derived, err := deriveAuthPassword(password, account.PasswordSalt, account.PasswordIterations, len(account.PasswordHash))
	if err != nil {
		return nil, err
	}
	usernameOK := subtle.ConstantTimeCompare([]byte(strings.TrimSpace(username)), []byte(account.Username)) == 1
	passwordOK := subtle.ConstantTimeCompare(derived, account.PasswordHash) == 1
	if !usernameOK || !passwordOK {
		return nil, errAuthInvalidCredentials
	}
	return account, nil
}

func (a *authManager) changePassword(currentPassword, newPassword string) (*authAccount, error) {
	if err := validateAuthPassword(newPassword); err != nil {
		return nil, err
	}
	account, err := a.get()
	if err != nil {
		return nil, err
	}
	if account == nil {
		return nil, errAuthNoAccount
	}
	check, err := deriveAuthPassword(currentPassword, account.PasswordSalt, account.PasswordIterations, len(account.PasswordHash))
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(check, account.PasswordHash) != 1 {
		return nil, errAuthWrongPassword
	}
	hash, salt, err := createAuthPassword(newPassword)
	if err != nil {
		return nil, err
	}
	secret, err := randomAuthBytes(authSessionSecretBytes)
	if err != nil {
		return nil, err
	}
	updated := *account
	updated.PasswordHash = hash
	updated.PasswordSalt = salt
	updated.PasswordIterations = authPasswordIterations
	updated.SessionSecret = secret
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loaded {
		a.loadLocked()
	}
	if a.loadErr != nil {
		return nil, a.loadErr
	}
	if a.account == nil {
		return nil, errAuthNoAccount
	}
	if subtle.ConstantTimeCompare(a.account.PasswordHash, account.PasswordHash) != 1 {
		return nil, errAuthInvalidCredentials
	}
	if err := a.persistLocked(&updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

func newAuthSessionToken(secret []byte, now time.Time, ttl time.Duration, remember bool) (string, error) {
	nonce, err := randomAuthBytes(authSessionNonceBytes)
	if err != nil {
		return "", err
	}
	flag := "0"
	if remember {
		flag = "1"
	}
	payload := base64.RawURLEncoding.EncodeToString(nonce) + "." + strconv.FormatInt(now.Add(ttl).Unix(), 10) + "." + flag
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(payload))
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + signature, nil
}

func parseAuthSessionToken(secret []byte, token string, now time.Time) (authSession, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 4 {
		return authSession{}, false
	}
	nonce, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(nonce) != authSessionNonceBytes {
		return authSession{}, false
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil || len(signature) != sha256.Size {
		return authSession{}, false
	}
	payload := parts[0] + "." + parts[1] + "." + parts[2]
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(payload))
	if subtle.ConstantTimeCompare(signature, mac.Sum(nil)) != 1 {
		return authSession{}, false
	}
	expiresUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || expiresUnix <= now.Unix() {
		return authSession{}, false
	}
	remember := false
	switch parts[2] {
	case "0":
	case "1":
		remember = true
	default:
		return authSession{}, false
	}
	return authSession{Expires: time.Unix(expiresUnix, 0), Remember: remember}, true
}

func requestUsesHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if index := strings.IndexByte(proto, ','); index >= 0 {
		proto = proto[:index]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

func setAuthCookie(w http.ResponseWriter, r *http.Request, token string, ttl time.Duration, remember bool) {
	cookie := &http.Cookie{
		Name:     authCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   requestUsesHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	}
	if remember {
		cookie.MaxAge = int(ttl / time.Second)
		cookie.Expires = time.Now().Add(ttl)
	}
	http.SetCookie(w, cookie)
}

func clearAuthCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		Secure:   requestUsesHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) issueAuthSession(w http.ResponseWriter, r *http.Request, account *authAccount, remember bool) error {
	ttl := authSessionDuration
	if remember {
		ttl = authRememberDuration
	}
	token, err := newAuthSessionToken(account.SessionSecret, time.Now(), ttl, remember)
	if err != nil {
		return err
	}
	setAuthCookie(w, r, token, ttl, remember)
	return nil
}

func (s *Server) authSessionForRequest(r *http.Request) (*authAccount, authSession, bool, error) {
	account, err := s.auth.get()
	if err != nil {
		return nil, authSession{}, false, err
	}
	if account == nil {
		return nil, authSession{}, false, nil
	}
	cookie, err := r.Cookie(authCookieName)
	if err != nil {
		return account, authSession{}, false, nil
	}
	session, ok := parseAuthSessionToken(account.SessionSecret, cookie.Value, time.Now())
	return account, session, ok, nil
}

func (s *Server) authorizeAPI(w http.ResponseWriter, r *http.Request) bool {
	account, _, ok, err := s.authSessionForRequest(r)
	if err != nil {
		slog.Error("[auth] 读取账户失败", "error", err)
		fail(w, 500, "auth_unavailable", "读取登录账户失败")
		return false
	}
	if account == nil {
		fail(w, 401, "setup_required", "请先创建管理员账户")
		return false
	}
	if !ok {
		fail(w, 401, "unauthorized", "请先登录")
		return false
	}
	return true
}

// ProtectWeb redirects unauthenticated browser page requests to the login page.
// Static assets and the login page itself remain public; API routes are protected separately.
func (s *Server) ProtectWeb(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			_, _, ok, err := s.authSessionForRequest(r)
			if err != nil || !ok {
				http.Redirect(w, r, "/login", http.StatusFound)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func decodeAuthBody(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, authMaxBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		fail(w, 400, "invalid_body", "请求格式错误或内容过长")
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		fail(w, 400, "invalid_body", "请求必须是一个 JSON 对象")
		return false
	}
	return true
}

func (s *Server) authStatus(w http.ResponseWriter, r *http.Request) {
	account, _, authenticated, err := s.authSessionForRequest(r)
	if err != nil {
		slog.Error("[auth] 读取账户失败", "error", err)
		fail(w, 500, "auth_unavailable", "读取登录账户失败")
		return
	}
	response := object{
		"has_account":   account != nil,
		"authenticated": authenticated,
		"version":       Version,
	}
	if authenticated {
		response["username"] = account.Username
	}
	writeJSON(w, 200, response)
}

func (s *Server) authSetup(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decodeAuthBody(w, r, &input) {
		return
	}
	account, err := s.auth.create(input.Username, input.Password)
	switch {
	case errors.Is(err, errAuthAccountExists):
		fail(w, 409, "account_exists", "管理员账户已存在，请直接登录")
		return
	case errors.Is(err, errAuthInvalidUsername):
		fail(w, 400, "invalid_username", "用户名须为 1～32 个字符，且不能包含控制字符")
		return
	case errors.Is(err, errAuthInvalidPassword):
		fail(w, 400, "invalid_password", "密码至少需要 8 个字符，且不能超过 1024 字节")
		return
	case err != nil:
		slog.Error("[auth] 创建账户失败", "error", err)
		fail(w, 500, "auth_unavailable", "创建管理员账户失败")
		return
	}
	if err := s.issueAuthSession(w, r, account, false); err != nil {
		slog.Error("[auth] 创建登录会话失败", "error", err)
		fail(w, 500, "auth_unavailable", "创建登录会话失败")
		return
	}
	slog.Info("[auth] 管理员账户已创建", "username", account.Username)
	writeJSON(w, 200, object{"success": true, "username": account.Username})
}

func (s *Server) authLogin(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Remember bool   `json:"remember"`
	}
	if !decodeAuthBody(w, r, &input) {
		return
	}
	account, err := s.auth.verify(input.Username, input.Password)
	switch {
	case errors.Is(err, errAuthNoAccount):
		fail(w, 409, "setup_required", "当前还没有管理员账户，请先创建账户")
		return
	case errors.Is(err, errAuthInvalidCredentials):
		fail(w, 401, "invalid_credentials", "用户名或密码不正确")
		return
	case err != nil:
		slog.Error("[auth] 登录失败", "error", err)
		fail(w, 500, "auth_unavailable", "登录失败")
		return
	}
	if err := s.issueAuthSession(w, r, account, input.Remember); err != nil {
		slog.Error("[auth] 创建登录会话失败", "error", err)
		fail(w, 500, "auth_unavailable", "登录失败")
		return
	}
	writeJSON(w, 200, object{"success": true, "username": account.Username})
}

func (s *Server) authLogout(w http.ResponseWriter, r *http.Request) {
	clearAuthCookie(w, r)
	writeJSON(w, 200, object{"success": true})
}

func (s *Server) authPassword(w http.ResponseWriter, r *http.Request) {
	account, session, ok, err := s.authSessionForRequest(r)
	if err != nil {
		slog.Error("[auth] 读取账户失败", "error", err)
		fail(w, 500, "auth_unavailable", "读取登录账户失败")
		return
	}
	if account == nil {
		fail(w, 401, "setup_required", "请先创建管理员账户")
		return
	}
	if !ok {
		fail(w, 401, "unauthorized", "请先登录")
		return
	}
	var input struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !decodeAuthBody(w, r, &input) {
		return
	}
	updated, err := s.auth.changePassword(input.CurrentPassword, input.NewPassword)
	switch {
	case errors.Is(err, errAuthInvalidCredentials):
		fail(w, 403, "wrong_password", "当前密码不正确")
		return
	case errors.Is(err, errAuthWrongPassword):
		fail(w, 403, "wrong_password", "当前密码不正确")
		return
	case errors.Is(err, errAuthInvalidPassword):
		fail(w, 400, "invalid_password", "密码至少需要 8 个字符，且不能超过 1024 字节")
		return
	case errors.Is(err, errAuthNoAccount):
		fail(w, 401, "setup_required", "请先创建管理员账户")
		return
	case err != nil:
		slog.Error("[auth] 修改密码失败", "error", err)
		fail(w, 500, "auth_unavailable", "修改密码失败")
		return
	}
	if err := s.issueAuthSession(w, r, updated, session.Remember); err != nil {
		slog.Error("[auth] 更新登录会话失败", "error", err)
		fail(w, 500, "auth_unavailable", "修改密码成功，但更新登录会话失败")
		return
	}
	writeJSON(w, 200, object{"success": true})
}
