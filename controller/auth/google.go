package auth

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"time"

	"google.golang.org/api/idtoken"
	"google.golang.org/api/option"
)

const (
	googleAuthorizeURL = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL     = "https://oauth2.googleapis.com/token"
	googleKeysURL      = "https://www.googleapis.com/oauth2/v3/certs"
)

type googleKeysTransport struct{ transport http.RoundTripper }

func (t googleKeysTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Only Google's OIDC signing keys are valid for this flow.
	if req.Method != http.MethodGet || req.URL.String() != googleKeysURL {
		return nil, errInvalidOAuthResponse
	}
	res, err := t.transport.RoundTrip(req)
	if err != nil || res.StatusCode != http.StatusOK {
		return res, err
	}
	body, err := readOAuthBody(res.Body)
	res.Body.Close()
	if err != nil {
		return nil, err
	}
	res.Body = io.NopCloser(bytes.NewReader(body))
	return res, nil
}

func googleTokenValidator(transport http.RoundTripper) *idtoken.Validator {
	client := newOAuthHTTPClient(googleKeysTransport{transport: transport})
	validator, err := idtoken.NewValidator(context.Background(), option.WithHTTPClient(client))
	if err != nil {
		return nil
	}
	return validator
}

func (h *OAuthHandlers) googleIdentity(ctx context.Context, form url.Values, clientID, nonce string) (oauthIdentity, error) {
	var token struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
	}
	if err := h.oauthJSON(ctx, http.MethodPost, googleTokenURL, form, "", &token); err != nil {
		return oauthIdentity{}, err
	}
	if token.Error != "" || token.IDToken == "" || h.googleValidator == nil {
		return oauthIdentity{}, errInvalidOAuthResponse
	}
	claims, err := h.googleValidator.Validate(ctx, token.IDToken, clientID)
	if err != nil {
		return oauthIdentity{}, errInvalidOAuthResponse
	}
	if claims.Issuer != "https://accounts.google.com" && claims.Issuer != "accounts.google.com" {
		return oauthIdentity{}, errInvalidOAuthResponse
	}
	now := time.Now()
	if claims.Expires <= now.Unix() || claims.IssuedAt <= 0 || claims.IssuedAt > now.Add(time.Minute).Unix() {
		return oauthIdentity{}, errInvalidOAuthResponse
	}
	if actual, ok := claims.Claims["nonce"].(string); !ok || actual != nonce {
		return oauthIdentity{}, errInvalidOAuthResponse
	}
	if azp, ok := claims.Claims["azp"]; ok && azp != clientID {
		return oauthIdentity{}, errInvalidOAuthResponse
	}
	if len(claims.Subject) == 0 || len(claims.Subject) > 255 {
		return oauthIdentity{}, errInvalidOAuthResponse
	}
	for _, ch := range []byte(claims.Subject) {
		if ch < '!' || ch > '~' {
			return oauthIdentity{}, errInvalidOAuthResponse
		}
	}
	name, _ := claims.Claims["name"].(string)
	return oauthIdentity{key: oauthDigest(claims.Subject), name: name}, nil
}
