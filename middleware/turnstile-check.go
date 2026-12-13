package middleware

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/config"
	"jiewai-api/common/logger"
)

const (
	turnstileTokenHeader   = "X-Turnstile-Token"
	turnstileSiteverifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
	turnstileTokenLimit    = 2048
	turnstileResponseLimit = 16 << 10

	turnstileRejectedMessage    = "人机验证失败，请重新验证。"
	turnstileConfigMessage      = "站点人机验证未正确配置，请联系管理员。"
	turnstileUnavailableMessage = "人机验证服务暂不可用，请稍后重试。"
)

type turnstileCheckResponse struct {
	Success    *bool    `json:"success"`
	ErrorCodes []string `json:"error-codes"`
}

func TurnstileCheck() gin.HandlerFunc {
	return turnstileCheck(config.TurnstileOptions, nil, 5*time.Second)
}

func turnstileCheck(options func() (bool, string, string), transport http.RoundTripper, timeout time.Duration) gin.HandlerFunc {
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return func(c *gin.Context) {
		// These actions must not reuse a cached response for a new request.
		c.Header("Cache-Control", "no-store")
		token := strings.TrimSpace(c.GetHeader(turnstileTokenHeader))
		c.Request.Header.Del(turnstileTokenHeader)
		enabled, siteKey, secretKey := options()
		if !enabled {
			c.Next()
			return
		}
		secretKey = strings.TrimSpace(secretKey)
		if strings.TrimSpace(siteKey) == "" || secretKey == "" {
			abortTurnstile(c, turnstileConfigMessage)
			return
		}

		if token == "" {
			abortTurnstile(c, "请先完成人机验证。")
			return
		}
		if len(token) > turnstileTokenLimit {
			abortTurnstile(c, turnstileRejectedMessage)
			return
		}
		form := url.Values{"secret": {secretKey}, "response": {token}}
		if ip := c.ClientIP(); ip != "" {
			form.Set("remoteip", ip)
		}

		if failure := verifyTurnstile(c.Request.Context(), client, timeout, form); failure != "" {
			if failure == turnstileUnavailableMessage && c.Request.Context().Err() == nil {
				logger.Error(c.Request.Context(), "Turnstile Siteverify did not return a usable result")
			}
			abortTurnstile(c, failure)
			return
		}
		c.Next()
	}
}

func abortTurnstile(c *gin.Context, message string) {
	c.AbortWithStatusJSON(http.StatusOK, gin.H{
		"success": false,
		"code":    "turnstile_error",
		"message": message,
	})
}

func verifyTurnstile(ctx context.Context, client *http.Client, timeout time.Duration, form url.Values) string {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if ctx.Err() != nil {
		return turnstileUnavailableMessage
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, turnstileSiteverifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return turnstileUnavailableMessage
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := client.Do(req)
	if err != nil {
		return turnstileUnavailableMessage
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return turnstileUnavailableMessage
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, turnstileResponseLimit+1))
	if err != nil || len(body) > turnstileResponseLimit {
		return turnstileUnavailableMessage
	}
	var result turnstileCheckResponse
	if err := json.Unmarshal(body, &result); err != nil || result.Success == nil || ctx.Err() != nil {
		return turnstileUnavailableMessage
	}
	if *result.Success {
		if len(result.ErrorCodes) != 0 {
			return turnstileUnavailableMessage
		}
		return ""
	}
	for _, code := range result.ErrorCodes {
		switch code {
		case "missing-input-secret", "invalid-input-secret":
			return turnstileConfigMessage
		case "internal-error":
			return turnstileUnavailableMessage
		}
	}
	return turnstileRejectedMessage
}
