package auth

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	githubAuthorizeURL = "https://github.com/login/oauth/authorize"
	githubTokenURL     = "https://github.com/login/oauth/access_token"
	githubUserURL      = "https://api.github.com/user"
)

func (h *OAuthHandlers) githubIdentity(ctx context.Context, form url.Values) (oauthIdentity, error) {
	var token struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := h.oauthJSON(ctx, http.MethodPost, githubTokenURL, form, "", &token); err != nil {
		return oauthIdentity{}, err
	}
	if token.Error != "" || strings.TrimSpace(token.AccessToken) == "" {
		return oauthIdentity{}, errInvalidOAuthResponse
	}

	var profile struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Name  string `json:"name"`
	}
	if err := h.oauthJSON(ctx, http.MethodGet, githubUserURL, nil, token.AccessToken, &profile); err != nil {
		return oauthIdentity{}, err
	}
	if profile.ID <= 0 {
		return oauthIdentity{}, errInvalidOAuthResponse
	}
	name := strings.TrimSpace(profile.Name)
	if name == "" {
		name = strings.TrimSpace(profile.Login)
	}
	return oauthIdentity{key: strconv.FormatInt(profile.ID, 10), name: name}, nil
}
