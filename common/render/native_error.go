package render

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/helper"
	"jiewai-api/relay/relaymode"
)

const (
	nativeClientKeyContextKey   = "native-relay-client-key"
	nativeStreamErrorContextKey = "native-relay-stream-error"
)

// SetNativeClientKey retains the token portion for error redaction after the
// distributor replaces Authorization with the selected channel key.
func SetNativeClientKey(c *gin.Context, key string) {
	c.Set(nativeClientKeyContextKey, key)
}

func RedactNativeCredentials(c *gin.Context, message string) string {
	keys := [...]string{
		strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer "),
		c.GetHeader("X-Api-Key"),
		c.GetHeader("X-Goog-Api-Key"),
		c.GetString(nativeClientKeyContextKey),
	}
	for _, key := range keys {
		if key = strings.TrimSpace(key); key != "" {
			message = strings.ReplaceAll(message, key, "[redacted]")
		}
	}
	return message
}

// NativeError sends a provider-shaped JSON error or a single error frame if an
// SSE response is already committed.
func NativeError(c *gin.Context, mode, status int, message string) {
	if !relaymode.IsNativeGeneration(mode) || c.Request.Context().Err() != nil {
		return
	}
	stream := c.Writer.Written()
	if stream && (c.GetBool(nativeStreamErrorContextKey) || !strings.HasPrefix(c.Writer.Header().Get("Content-Type"), "text/event-stream")) {
		return
	}
	if status < 400 || status >= 600 {
		status = http.StatusBadGateway
	}
	if message == "" {
		message = http.StatusText(status)
		if message == "" {
			message = "Request failed"
		}
	}
	message = RedactNativeCredentials(c, message)
	requestID := c.GetString(helper.RequestIdKey)
	if requestID != "" {
		message = helper.MessageWithRequestId(message, requestID)
	}

	var payload gin.H
	if mode == relaymode.AnthropicMessages {
		payload = gin.H{
			"type": "error",
			"error": gin.H{
				"type":    anthropicErrorType(status),
				"message": message,
			},
			"request_id": nil,
		}
		if requestID != "" {
			payload["request_id"] = requestID
		}
	} else {
		payload = gin.H{"error": gin.H{
			"code":    status,
			"message": message,
			"status":  geminiErrorStatus(status),
		}}
	}
	if stream {
		c.Set(nativeStreamErrorContextKey, true)
		if mode == relaymode.AnthropicMessages {
			if _, err := c.Writer.WriteString("event: error\n"); err != nil {
				return
			}
		}
		_ = ObjectData(c, payload)
		return
	}
	c.Writer.Header().Del("Transfer-Encoding")
	c.Writer.Header().Del("Content-Length")
	c.Header("Content-Type", "application/json; charset=utf-8")
	c.JSON(status, payload)
}

func anthropicErrorType(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusPaymentRequired:
		return "billing_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusConflict:
		return "conflict_error"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return "timeout_error"
	case http.StatusServiceUnavailable, 529:
		return "overloaded_error"
	default:
		if status < 500 {
			return "invalid_request_error"
		}
		return "api_error"
	}
}

func geminiErrorStatus(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return "UNIMPLEMENTED"
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return "DEADLINE_EXCEEDED"
	case http.StatusConflict:
		return "ABORTED"
	case http.StatusPreconditionFailed:
		return "FAILED_PRECONDITION"
	case http.StatusPaymentRequired, http.StatusRequestEntityTooLarge, http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusRequestedRangeNotSatisfiable:
		return "OUT_OF_RANGE"
	case 499:
		return "CANCELLED"
	case http.StatusBadGateway, http.StatusServiceUnavailable, 529:
		return "UNAVAILABLE"
	default:
		if status < 500 {
			return "INVALID_ARGUMENT"
		}
		return "INTERNAL"
	}
}
