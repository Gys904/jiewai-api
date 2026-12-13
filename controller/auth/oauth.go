package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"google.golang.org/api/idtoken"
	"gorm.io/gorm"

	"jiewai-api/common/config"
	"jiewai-api/common/random"
	"jiewai-api/controller"
	"jiewai-api/middleware"
	"jiewai-api/model"
)

const (
	oauthTTL           = 10 * time.Minute
	oauthRequestLimit  = 8 << 10
	oauthResponseLimit = 128 << 10
	oauthRandomSize    = 32
	oauthTokenLength   = 43 // A 256-bit token encoded without base64 padding.

	oauthStateError     = "授权会话无效或已过期，请重新发起授权"
	oauthStartError     = "无法启动授权，请重试。"
	oauthCompleteError  = "无法完成授权，请重新发起授权"
	oauthDisabledError  = "站点尚未配置该第三方登录。"
	oauthOriginError    = "请从系统配置的站点地址发起授权。"
	oauthBindTakenError = "该第三方账号已绑定其他账户。"
)

var errInvalidOAuthResponse = errors.New("invalid OAuth provider response")

type oauthIdentity struct {
	key  string
	name string
}

type OAuthHandlers struct {
	httpClient      *http.Client
	googleValidator *idtoken.Validator
}

func NewOAuthHandlers() *OAuthHandlers {
	return newOAuthHandlers(http.DefaultTransport)
}

func newOAuthHandlers(transport http.RoundTripper) *OAuthHandlers {
	return &OAuthHandlers{
		httpClient:      newOAuthHTTPClient(transport),
		googleValidator: googleTokenValidator(transport),
	}
}

func newOAuthHTTPClient(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport: transport,
		Timeout:   5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (h *OAuthHandlers) Start(provider string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var request struct {
			Intent string `json:"intent"`
		}
		if !decodeOAuthRequest(c, &request) || (request.Intent != "login" && request.Intent != "bind") {
			rejectOAuth(c, http.StatusBadRequest, oauthStartError)
			return
		}
		settings, ok := requestOAuthSettings(c, provider)
		if !ok {
			return
		}
		userID, sessionID := oauthSession(c)
		if (request.Intent == "login" && userID != 0) || (request.Intent == "bind" && (userID <= 0 || sessionID == "")) {
			rejectOAuth(c, http.StatusForbidden, oauthStateError)
			return
		}

		ctx := c.Request.Context()
		var previous string
		if request.Intent == "bind" {
			var err error
			previous, err = model.OAuthBinding(ctx, userID, provider)
			if err != nil {
				rejectOAuth(c, http.StatusForbidden, oauthStateError)
				return
			}
		}

		// Each attempt has its own proof cookie, so starting in another tab
		// does not replace the browser proof for this authorization.
		var entropy [4 * oauthRandomSize]byte
		if _, err := rand.Read(entropy[:]); err != nil {
			rejectOAuth(c, http.StatusInternalServerError, oauthStartError)
			return
		}
		state := base64.RawURLEncoding.EncodeToString(entropy[:oauthRandomSize])
		proof := base64.RawURLEncoding.EncodeToString(entropy[oauthRandomSize : 2*oauthRandomSize])
		attempt := model.OAuthAttempt{
			StateHash:        oauthDigest(state),
			BrowserHash:      oauthDigest(proof),
			Provider:         provider,
			Intent:           request.Intent,
			UserID:           userID,
			SessionID:        sessionID,
			ConfigHash:       oauthConfigHash(settings),
			PreviousIdentity: previous,
			PKCEVerifier:     base64.RawURLEncoding.EncodeToString(entropy[2*oauthRandomSize : 3*oauthRandomSize]),
			ExpiresAt:        time.Now().Add(oauthTTL).Unix(),
		}
		if provider == "google" {
			attempt.Nonce = base64.RawURLEncoding.EncodeToString(entropy[3*oauthRandomSize:])
		}
		if err := model.StoreOAuthAttempt(ctx, &attempt); err != nil {
			rejectOAuth(c, http.StatusInternalServerError, oauthStartError)
			return
		}
		setOAuthProof(c, settings, provider, attempt.StateHash, proof, int(oauthTTL.Seconds()))
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": oauthAuthorizationURL(attempt, settings, state)})
	}
}

func (h *OAuthHandlers) Complete(provider string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var request struct {
			Code  string `json:"code"`
			State string `json:"state"`
		}
		if !decodeOAuthRequest(c, &request) || strings.TrimSpace(request.Code) == "" || len(request.Code) > 4096 || !validOAuthToken(request.State) {
			rejectOAuth(c, http.StatusForbidden, oauthStateError)
			return
		}
		settings, ok := requestOAuthSettings(c, provider)
		if !ok {
			return
		}

		stateHash := oauthDigest(request.State)
		cookie, err := c.Request.Cookie(oauthProofName(stateHash))
		if err != nil || !validOAuthToken(cookie.Value) {
			rejectOAuth(c, http.StatusForbidden, oauthStateError)
			return
		}
		userID, sessionID := oauthSession(c)
		ctx := c.Request.Context()
		attempt, err := model.ConsumeOAuthAttempt(ctx, model.OAuthAttempt{
			StateHash:   stateHash,
			BrowserHash: oauthDigest(cookie.Value),
			Provider:    provider,
			UserID:      userID,
			SessionID:   sessionID,
			ConfigHash:  oauthConfigHash(settings),
		}, time.Now())
		if errors.Is(err, model.ErrOAuthAttemptInvalid) {
			rejectOAuth(c, http.StatusForbidden, oauthStateError)
			return
		}
		if err != nil {
			rejectOAuth(c, http.StatusInternalServerError, oauthCompleteError)
			return
		}
		setOAuthProof(c, settings, provider, stateHash, "", -1)
		if attempt.Intent == "bind" {
			middleware.NoteOAuthAuditBind(c)
		}

		form := url.Values{
			"grant_type":    {"authorization_code"},
			"client_id":     {settings.ClientID},
			"client_secret": {settings.ClientSecret},
			"redirect_uri":  {settings.RedirectURI},
			"code":          {request.Code},
			"code_verifier": {attempt.PKCEVerifier},
		}
		providerCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var identity oauthIdentity
		if provider == "google" {
			identity, err = h.googleIdentity(providerCtx, form, settings.ClientID, attempt.Nonce)
		} else {
			identity, err = h.githubIdentity(providerCtx, form)
		}
		if err != nil {
			rejectOAuth(c, http.StatusBadGateway, oauthCompleteError)
			return
		}
		if attempt.Intent == "bind" {
			err = model.BindOAuthIdentity(ctx, attempt.UserID, provider, attempt.PreviousIdentity, identity.key)
			switch {
			case errors.Is(err, model.ErrOAuthIdentityTaken):
				rejectOAuth(c, http.StatusOK, oauthBindTakenError)
			case errors.Is(err, model.ErrOAuthBindingChanged):
				rejectOAuth(c, http.StatusForbidden, oauthStateError)
			case err != nil:
				rejectOAuth(c, http.StatusInternalServerError, oauthCompleteError)
			default:
				c.JSON(http.StatusOK, gin.H{"success": true, "message": "bind"})
			}
			return
		}
		loginOAuthUser(c, provider, identity)
	}
}

func loginOAuthUser(c *gin.Context, provider string, identity oauthIdentity) {
	ctx := c.Request.Context()
	user, err := model.FindOAuthUser(ctx, provider, identity.key)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		config.OptionMapRWMutex.RLock()
		registerEnabled := config.RegisterEnabled
		config.OptionMapRWMutex.RUnlock()
		if !registerEnabled {
			rejectOAuth(c, http.StatusOK, "管理员关闭了新用户注册")
			return
		}
		name := []rune(strings.TrimSpace(identity.name))
		if len(name) == 0 {
			name = []rune("GitHub User")
			if provider == "google" {
				name = []rune("Google User")
			}
		} else if len(name) > 20 {
			name = name[:20]
		}
		user = &model.User{
			Username:    random.GetUUID()[:12],
			DisplayName: string(name),
			Role:        model.RoleCommonUser,
			Status:      model.UserStatusEnabled,
		}
		if provider == "google" {
			user.GoogleId = &identity.key
		} else {
			user.GitHubId = &identity.key
		}
		err = user.Insert(ctx, 0)
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			// Another registration may have claimed the same identity first.
			user, err = model.FindOAuthUser(ctx, provider, identity.key)
		}
	}
	if err != nil {
		rejectOAuth(c, http.StatusInternalServerError, oauthCompleteError)
		return
	}
	middleware.NoteOAuthAuditUser(c, user)
	if user.Status != model.UserStatusEnabled {
		rejectOAuth(c, http.StatusOK, "用户已被封禁")
		return
	}
	controller.SetupLogin(user, c)
}

func oauthSession(c *gin.Context) (int, string) {
	session := sessions.Default(c)
	id, _ := session.Get("id").(int)
	generation, _ := session.Get("login_id").(string)
	return id, generation
}

func requestOAuthSettings(c *gin.Context, provider string) (model.OAuthSettings, bool) {
	settings, err := model.LoadOAuthSettings(c.Request.Context(), provider)
	if err != nil {
		rejectOAuth(c, http.StatusInternalServerError, oauthCompleteError)
		return settings, false
	}
	if !settings.Ready() {
		rejectOAuth(c, http.StatusOK, oauthDisabledError)
		return settings, false
	}
	if c.GetHeader("Origin") != settings.Origin {
		rejectOAuth(c, http.StatusForbidden, oauthOriginError)
		return settings, false
	}
	return settings, true
}

func oauthConfigHash(settings model.OAuthSettings) string {
	return oauthDigest(fmt.Sprintf("%q %q %q", settings.ClientID, settings.ClientSecret, settings.RedirectURI))
}

func oauthAuthorizationURL(attempt model.OAuthAttempt, settings model.OAuthSettings, state string) string {
	challenge := sha256.Sum256([]byte(attempt.PKCEVerifier))
	query := url.Values{
		"client_id":             {settings.ClientID},
		"redirect_uri":          {settings.RedirectURI},
		"response_type":         {"code"},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}
	if attempt.Provider == "google" {
		query.Set("scope", "openid profile")
		query.Set("nonce", attempt.Nonce)
		return googleAuthorizeURL + "?" + query.Encode()
	}
	return githubAuthorizeURL + "?" + query.Encode()
}

func validOAuthToken(value string) bool {
	if len(value) != oauthTokenLength {
		return false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(value)
	return err == nil && len(decoded) == oauthRandomSize
}

func oauthDigest(value string) string {
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:])
}

func oauthProofName(stateHash string) string {
	return "oauth_" + stateHash
}

func setOAuthProof(c *gin.Context, settings model.OAuthSettings, provider, stateHash, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     oauthProofName(stateHash),
		Value:    value,
		Path:     "/api/oauth/" + provider,
		MaxAge:   maxAge,
		Secure:   strings.HasPrefix(settings.Origin, "https://"),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func decodeOAuthRequest(c *gin.Context, target any) bool {
	if c.ContentType() != "application/json" {
		return false
	}
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, oauthRequestLimit))
	return err == nil && json.Unmarshal(data, target) == nil
}

func rejectOAuth(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"success": false, "message": message})
}

func (h *OAuthHandlers) oauthJSON(ctx context.Context, method, endpoint string, form url.Values, token string, result any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := h.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errInvalidOAuthResponse
	}
	data, err := readOAuthBody(res.Body)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}

func readOAuthBody(body io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, oauthResponseLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > oauthResponseLimit {
		return nil, errInvalidOAuthResponse
	}
	return data, nil
}
