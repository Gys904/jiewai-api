package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"jiewai-api/common/config"
	"jiewai-api/middleware"
	"jiewai-api/model"
)

const oauthFixtureOrigin = "https://jiewai.example.test"

type oauthTransport func(*http.Request) (*http.Response, error)

func (f oauthTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type oauthFixture struct {
	db     *gorm.DB
	server *gin.Engine
}

type oauthEnvelope struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func newOAuthFixture(t *testing.T, transport http.RoundTripper) oauthFixture {
	t.Helper()
	file := filepath.ToSlash(filepath.Join(t.TempDir(), "oauth.db"))
	db, err := gorm.Open(sqlite.Open(file+"?_busy_timeout=5000"), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&model.User{}, &model.OAuthAttempt{}, &model.Option{}, &model.Log{}, &model.AuditLog{}); err != nil {
		t.Fatal(err)
	}
	options := []model.Option{
		{Key: "ServerAddress", Value: oauthFixtureOrigin},
		{Key: "GitHubOAuthEnabled", Value: "true"},
		{Key: "GitHubClientId", Value: "fixture-github-client"},
		{Key: "GitHubClientSecret", Value: "fixture-github-secret"},
		{Key: "GoogleOAuthEnabled", Value: "true"},
		{Key: "GoogleClientId", Value: "fixture-google-client"},
		{Key: "GoogleClientSecret", Value: "fixture-google-secret"},
	}
	if err := db.Create(&options).Error; err != nil {
		t.Fatal(err)
	}
	oldDB, oldLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	config.OptionMapRWMutex.Lock()
	oldRegister, oldSignup := config.RegisterEnabled, config.SignupBonus
	config.RegisterEnabled, config.SignupBonus = true, 25_000_000
	config.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		config.OptionMapRWMutex.Lock()
		config.RegisterEnabled, config.SignupBonus = oldRegister, oldSignup
		config.OptionMapRWMutex.Unlock()
	})

	h := newOAuthHandlers(transport)
	server := gin.New()
	server.Use(middleware.Recovery(), middleware.RequestId(), sessions.Sessions("session", cookie.NewStore([]byte("isolated-oauth-fixture-session-key"))))
	api := server.Group("/api", middleware.Audit())
	for _, name := range []string{"github", "google"} {
		api.POST("/oauth/"+name+"/start", h.Start(name))
		api.POST("/oauth/"+name, h.Complete(name))
	}
	return oauthFixture{db: db, server: server}
}

func (f oauthFixture) post(t *testing.T, path string, input map[string]string, cookies ...*http.Cookie) (*httptest.ResponseRecorder, oauthEnvelope) {
	t.Helper()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(data)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", oauthFixtureOrigin)
	for _, cookie := range cookies {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	f.server.ServeHTTP(response, request)
	var result oauthEnvelope
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("%s returned an invalid API envelope (HTTP %d)", path, response.Code)
	}
	return response, result
}

func (f oauthFixture) start(t *testing.T, provider, intent string, cookies ...*http.Cookie) (url.Values, *http.Cookie) {
	t.Helper()
	response, result := f.post(t, "/api/oauth/"+provider+"/start", map[string]string{"intent": intent}, cookies...)
	issued := response.Result().Cookies()
	var authorization string
	if !result.Success || json.Unmarshal(result.Data, &authorization) != nil || len(issued) != 1 {
		t.Fatalf("could not start %s %s (HTTP %d): %s", provider, intent, response.Code, result.Message)
	}
	redirect, err := url.Parse(authorization)
	if err != nil {
		t.Fatal(err)
	}
	params := redirect.Query()
	proof := issued[0]
	if params.Get("redirect_uri") != oauthFixtureOrigin+"/oauth/"+provider || params.Get("code_challenge_method") != "S256" || params.Get("client_secret") != "" ||
		!validOAuthToken(params.Get("state")) || !validOAuthToken(params.Get("code_challenge")) ||
		proof.Name != oauthProofName(oauthDigest(params.Get("state"))) || !proof.HttpOnly || !proof.Secure || proof.MaxAge <= 0 {
		t.Fatal("authorization URL or browser proof is invalid")
	}
	return params, proof
}

func oauthJSONResponse(value any) (*http.Response, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Cache-Control": {"max-age=60"}},
		Body:       io.NopCloser(strings.NewReader(string(data))),
	}, nil
}

func authenticatedOAuthSession(t *testing.T, response *httptest.ResponseRecorder, result oauthEnvelope) (int, *http.Cookie) {
	t.Helper()
	var user struct{ ID int }
	if !result.Success || json.Unmarshal(result.Data, &user) != nil || user.ID <= 0 {
		t.Fatalf("expected an authenticated account (HTTP %d): %s", response.Code, result.Message)
	}
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == "session" {
			return user.ID, cookie
		}
	}
	t.Fatal("OAuth login did not issue a session cookie")
	return 0, nil
}

func TestGitHubOAuthStableIdentityAndOneUse(t *testing.T) {
	var challenge string
	exchanges := 0
	handle := "original-handle"
	f := newOAuthFixture(t, oauthTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case githubTokenURL:
			exchanges++
			if r.Method != http.MethodPost || r.ParseForm() != nil || r.PostForm.Get("redirect_uri") != oauthFixtureOrigin+"/oauth/github" {
				return nil, errors.New("invalid GitHub exchange request")
			}
			pkceHash := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(pkceHash[:]) != challenge {
				return nil, errors.New("exchange did not use the original PKCE verifier")
			}
			return oauthJSONResponse(map[string]string{"access_token": "fixture-access"})
		case githubUserURL:
			if r.Header.Get("Authorization") != "Bearer fixture-access" {
				return nil, errors.New("missing fixture access token")
			}
			return oauthJSONResponse(map[string]any{"id": 123456, "login": handle, "email": "fixture@example.test"})
		default:
			return nil, errors.New("unexpected OAuth fixture request")
		}
	}))
	existing := model.User{Username: "existinguser", Email: "fixture@example.test", AffCode: "existing"}
	if err := f.db.Create(&existing).Error; err != nil {
		t.Fatal(err)
	}
	first, firstProof := f.start(t, "github", "login")
	second, secondProof := f.start(t, "github", "login")
	if firstProof.Name == secondProof.Name {
		t.Fatal("separate OAuth starts shared the same proof cookie")
	}

	challenge = first.Get("code_challenge")
	payload := map[string]string{"state": first.Get("state"), "code": "fixture-code-one"}
	response, result := f.post(t, "/api/oauth/github", payload, firstProof)
	id, session := authenticatedOAuthSession(t, response, result)
	if id == existing.Id {
		t.Fatal("provider profile email was used to link a local account")
	}
	if replay, answer := f.post(t, "/api/oauth/github", payload, firstProof); replay.Code != http.StatusForbidden || answer.Success || exchanges != 1 {
		t.Fatal("authorization attempt was not consumed exactly once")
	}

	challenge = second.Get("code_challenge")
	payload = map[string]string{"state": second.Get("state"), "code": "fixture-code-two"}
	if changed, answer := f.post(t, "/api/oauth/github", payload, secondProof, session); changed.Code != http.StatusForbidden || answer.Success || exchanges != 1 {
		t.Fatal("login completion accepted a session that was not present at initiation")
	}
	handle = "renamed-handle"
	response, result = f.post(t, "/api/oauth/github", payload, secondProof)
	if current, _ := authenticatedOAuthSession(t, response, result); current != id || exchanges != 2 {
		t.Fatal("changing the GitHub handle did not preserve the local account")
	}
	user, err := model.FindOAuthUser(context.Background(), "github", "123456")
	if err != nil || user.Id != id || user.Email != "" || user.Balance != 25_000_000 {
		t.Fatal("OAuth account should have a stable identity, no recovery email, and one signup grant")
	}
}

func signGoogleFixture(t *testing.T, key *rsa.PrivateKey, nonce, subject, audience string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","kid":"fixture-key"}`))
	now := time.Now()
	body, err := json.Marshal(map[string]any{
		"iss": "https://accounts.google.com", "aud": audience, "sub": subject,
		"iat": now.Unix(), "exp": now.Add(time.Minute).Unix(), "nonce": nonce,
		"name": "Fixture User", "email": "ignored@example.test", "email_verified": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	encoded := header + "." + base64.RawURLEncoding.EncodeToString(body)
	digest := sha256.Sum256([]byte(encoded))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return encoded + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func TestGoogleOAuthVerifiedIdentityAndBinding(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var token string
	f := newOAuthFixture(t, oauthTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case googleKeysURL:
			return oauthJSONResponse(map[string]any{"keys": []map[string]string{{
				"kid": "fixture-key", "kty": "RSA", "alg": "RS256", "use": "sig",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
			}}})
		case googleTokenURL:
			if r.Method != http.MethodPost || r.ParseForm() != nil || r.PostForm.Get("redirect_uri") != oauthFixtureOrigin+"/oauth/google" || r.PostForm.Get("code_verifier") == "" {
				return nil, errors.New("invalid Google exchange request")
			}
			return oauthJSONResponse(map[string]string{"id_token": token})
		default:
			return nil, errors.New("unexpected OAuth fixture request")
		}
	}))
	for _, test := range []struct{ name, audience, nonce string }{
		{name: "wrong audience", audience: "other-fixture-client"},
		{name: "wrong nonce", audience: "fixture-google-client", nonce: "other-fixture-nonce"},
	} {
		t.Run(test.name, func(t *testing.T) {
			params, proof := f.start(t, "google", "login")
			nonce := params.Get("nonce")
			if test.nonce != "" {
				nonce = test.nonce
			}
			token = signGoogleFixture(t, key, nonce, "unused-subject", test.audience)
			request := map[string]string{"state": params.Get("state"), "code": "fixture-google-code"}
			if response, result := f.post(t, "/api/oauth/google", request, proof); response.Code != http.StatusBadGateway || result.Success {
				t.Fatal("Google identity proof with invalid claims was accepted")
			}
		})
	}

	params, proof := f.start(t, "google", "login")
	token = signGoogleFixture(t, key, params.Get("nonce"), "subject-one", "fixture-google-client")
	response, result := f.post(t, "/api/oauth/google", map[string]string{"state": params.Get("state"), "code": "fixture-google-code"}, proof)
	id, session := authenticatedOAuthSession(t, response, result)
	var count int64
	if err := f.db.Model(&model.User{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatal("only the verified Google identity may create an account")
	}
	user, err := model.FindOAuthUser(context.Background(), "google", oauthDigest("subject-one"))
	if err != nil || user.Id != id || user.Email != "" {
		t.Fatal("Google account must be keyed by verified subject, not provider email")
	}

	params, proof = f.start(t, "google", "bind", session)
	if err := f.db.Model(&model.User{}).Where("id = ?", id).Update("display_name", "Edited locally").Error; err != nil {
		t.Fatal(err)
	}
	token = signGoogleFixture(t, key, params.Get("nonce"), "subject-two", "fixture-google-client")
	response, result = f.post(t, "/api/oauth/google", map[string]string{"state": params.Get("state"), "code": "fixture-binding-code"}, proof, session)
	if !result.Success || result.Message != "bind" || response.Code != http.StatusOK {
		t.Fatalf("expected explicit Google binding (HTTP %d): %s", response.Code, result.Message)
	}
	user, err = model.FindOAuthUser(context.Background(), "google", oauthDigest("subject-two"))
	if err != nil || user.Id != id || user.DisplayName != "Edited locally" || user.Balance != 25_000_000 {
		t.Fatal("binding must update only the provider identity on the initiating account")
	}
	var audit model.AuditLog
	if err := f.db.Where("action = ? AND owner_id = ?", "google_bind", id).Take(&audit).Error; err != nil || audit.Result != model.AuditResultSuccess {
		t.Fatal("completed binding should be audited as the validated binding action")
	}
}
