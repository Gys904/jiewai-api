package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"

	"jiewai-api/common/blacklist"
	"jiewai-api/common/ctxkey"
	"jiewai-api/model"
)

const (
	webChatMaxBodyBytes    = 256 << 10
	webChatMaxMessageBytes = 16 << 10
	webChatMaxMessages     = 64
	webChatMaxOutputTokens = 2048
	webChatTimeout         = 2 * time.Minute
	webChatReadTimeout     = 15 * time.Second
)

var webChatInProgress sync.Map // signed-in user ID -> active generation on this node

// WebChatDeadline bounds relay work without buffering the stream. The transport
// deadlines also bound a blocked body read or a write to a slow client.
func WebChatDeadline(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), webChatTimeout)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	deadline, _ := ctx.Deadline()
	response := http.NewResponseController(c.Writer)
	if c.Request.Body != nil && c.Request.Body != http.NoBody {
		readDeadline := time.Now().Add(webChatReadTimeout)
		if deadline.Before(readDeadline) {
			readDeadline = deadline
		}
		_ = response.SetReadDeadline(readDeadline)
	}
	_ = response.SetWriteDeadline(deadline.Add(5 * time.Second)) // allow time to report cancellation
	c.Next()
}

// WebChatAuth never uses the UserAuth/TokenAuth credential fallbacks or the
// user-group cache. Only the signed login cookie identifies the requester.
func WebChatAuth(c *gin.Context) {
	value, _ := c.Get(sessions.DefaultKey)
	session, ok := value.(sessions.Session)
	if !ok {
		webChatError(c, http.StatusUnauthorized, "请先登录后再使用站内聊天。")
		return
	}
	userID, ok := session.Get(ctxkey.Id).(int)
	if !ok || userID <= 0 {
		webChatError(c, http.StatusUnauthorized, "请先登录后再使用站内聊天。")
		return
	}
	for _, key := range []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key", "Proxy-Authorization"} {
		if len(c.Request.Header.Values(key)) != 0 {
			webChatError(c, http.StatusBadRequest, "站内聊天不接受 API 密钥或访问令牌。")
			return
		}
	}
	if c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		webChatError(c, http.StatusBadRequest, "站内聊天不接受查询参数。")
		return
	}
	if !checkWebChatOrigin(c) {
		return
	}

	ctx := c.Request.Context()
	if model.DB == nil {
		webChatError(c, http.StatusServiceUnavailable, "暂时无法验证当前账号，请重试。")
		return
	}
	var user model.User
	lookup := model.DB.WithContext(ctx).Select("status", "group").Where("id = ?", userID).Find(&user)
	if lookup.Error != nil {
		webChatError(c, http.StatusServiceUnavailable, "暂时无法验证当前账号，请重试。")
		return
	}
	if lookup.RowsAffected == 0 {
		webChatError(c, http.StatusUnauthorized, "请先登录后再使用站内聊天。")
		return
	}
	if user.Status != model.UserStatusEnabled || blacklist.IsUserBanned(userID) {
		webChatError(c, http.StatusForbidden, "当前账号已停用或被封禁。")
		return
	}
	if user.Group == "" || strings.TrimSpace(user.Group) != user.Group {
		webChatError(c, http.StatusForbidden, "当前账号没有可用的分组。")
		return
	}
	c.Set(ctxkey.Id, userID)
	c.Set(ctxkey.Group, user.Group)
	c.Set(ctxkey.WebChat, true)
	c.Next()
}

func checkWebChatOrigin(c *gin.Context) bool {
	origins := c.Request.Header.Values("Origin")
	if c.Request.Method == http.MethodGet && len(origins) == 0 {
		return true // A same-origin browser GET normally omits Origin.
	}
	if len(origins) != 1 || origins[0] == "" {
		webChatError(c, http.StatusForbidden, "站内聊天仅允许从本站发起。")
		return false
	}
	origin, err := model.LoadWebChatOrigin(c.Request.Context())
	if err != nil {
		webChatError(c, http.StatusServiceUnavailable, "暂时无法读取站点设置，请重试。")
		return false
	}
	if origin == "" {
		webChatError(c, http.StatusServiceUnavailable, "请联系站长在站点设置中配置有效的外部访问地址。")
		return false
	}
	if origins[0] != origin {
		webChatError(c, http.StatusForbidden, "站内聊天仅允许从本站发起。")
		return false
	}
	return true
}

// WebChatRequest validates and replaces the browser request before the relay
// reads either the reusable body or the raw body, including on channel retries.
func WebChatRequest(c *gin.Context) {
	userID := c.GetInt(ctxkey.Id)
	if !c.GetBool(ctxkey.WebChat) || userID <= 0 {
		webChatError(c, http.StatusUnauthorized, "请先登录后再使用站内聊天。")
		return
	}
	if !isWebChatJSON(c.Request.Header) {
		webChatError(c, http.StatusUnsupportedMediaType, "请使用未压缩的 UTF-8 JSON 请求。")
		return
	}
	if c.Request.ContentLength > webChatMaxBodyBytes {
		webChatBodyTooLarge(c)
		return
	}
	if _, busy := webChatInProgress.LoadOrStore(userID, struct{}{}); busy {
		webChatError(c, http.StatusTooManyRequests, "当前账号已有一条回复正在生成。")
		return
	}
	defer webChatInProgress.Delete(userID)

	const invalidBody = "请提供有效的模型和非空纯文本消息，最后一条消息必须来自用户。"
	if c.Request.Body == nil {
		webChatError(c, http.StatusBadRequest, invalidBody)
		return
	}
	body := http.MaxBytesReader(c.Writer, c.Request.Body, webChatMaxBodyBytes)
	data, err := io.ReadAll(body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			webChatBodyTooLarge(c)
		case errors.Is(err, os.ErrDeadlineExceeded):
			webChatError(c, http.StatusRequestTimeout, "读取聊天请求超时，请重试。")
		default:
			webChatError(c, http.StatusBadRequest, invalidBody)
		}
		return
	}
	_ = body.Close()
	_ = http.NewResponseController(c.Writer).SetReadDeadline(time.Time{})

	payload, valid := decodeWebChatRequest(data)
	if !valid {
		webChatError(c, http.StatusBadRequest, invalidBody)
		return
	}
	trustedBody, err := json.Marshal(payload)
	if err != nil {
		webChatError(c, http.StatusInternalServerError, "暂时无法处理聊天请求，请重试。")
		return
	}
	c.Set(ctxkey.RequestModel, payload.Model)
	c.Set(ctxkey.KeyRequestBody, trustedBody)

	browserRequest := c.Request
	relayRequest := browserRequest.WithContext(browserRequest.Context())
	relayRequest.Body = io.NopCloser(bytes.NewReader(trustedBody))
	relayRequest.GetBody = nil
	relayRequest.ContentLength = int64(len(trustedBody))
	relayRequest.TransferEncoding = nil
	relayRequest.Trailer = nil
	// The relay receives no browser cookies, keys or provider-specific headers.
	// Keep the original request for outer access middleware (e.g. client IP).
	relayRequest.Header = http.Header{"Content-Type": {"application/json"}, "Accept": {"text/event-stream"}}
	c.Request = relayRequest
	defer func() { c.Request = browserRequest }()
	c.Next()
}

func isWebChatJSON(header http.Header) bool {
	types := header.Values("Content-Type")
	if len(types) != 1 || len(header.Values("Content-Encoding")) != 0 {
		return false
	}
	mediaType, params, err := mime.ParseMediaType(types[0])
	return err == nil && mediaType == "application/json" &&
		(len(params) == 0 || len(params) == 1 && strings.EqualFold(params["charset"], "utf-8"))
}

type webChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type webChatRelayRequest struct {
	Model     string           `json:"model"`
	Messages  []webChatMessage `json:"messages"`
	Stream    bool             `json:"stream"`
	MaxTokens int              `json:"max_tokens"`
}

func decodeWebChatRequest(data []byte) (webChatRelayRequest, bool) {
	request := webChatRelayRequest{Stream: true, MaxTokens: webChatMaxOutputTokens}
	dec := json.NewDecoder(bytes.NewReader(data))
	valid := utf8.Valid(data) && decodeWebChatObject(dec, map[string]func() bool{
		"model":    func() bool { return dec.Decode(&request.Model) == nil },
		"messages": func() bool { return decodeWebChatMessages(dec, &request.Messages) },
	})
	if !valid || !model.IsWebChatModelAlias(request.Model) || len(request.Messages) == 0 || request.Messages[len(request.Messages)-1].Role != "user" {
		return request, false
	}
	_, err := dec.Token()
	return request, err == io.EOF
}

func decodeWebChatMessages(dec *json.Decoder, messages *[]webChatMessage) bool {
	if !readWebChatDelimiter(dec, '[') {
		return false
	}
	for dec.More() {
		if len(*messages) >= webChatMaxMessages {
			return false
		}
		var message webChatMessage
		valid := decodeWebChatObject(dec, map[string]func() bool{
			"role":    func() bool { return dec.Decode(&message.Role) == nil },
			"content": func() bool { return dec.Decode(&message.Content) == nil },
		})
		if !valid || (message.Role != "user" && message.Role != "assistant") ||
			len(message.Content) > webChatMaxMessageBytes || strings.TrimSpace(message.Content) == "" {
			return false
		}
		*messages = append(*messages, message)
	}
	return readWebChatDelimiter(dec, ']')
}

// Each exact field must occur once; encoding/json's struct decoder otherwise
// accepts duplicate and case-insensitive names even with DisallowUnknownFields.
func decodeWebChatObject(dec *json.Decoder, fields map[string]func() bool) bool {
	if !readWebChatDelimiter(dec, '{') {
		return false
	}
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		decode := fields[name]
		if err != nil || !ok || decode == nil || !decode() {
			return false
		}
		delete(fields, name)
	}
	return len(fields) == 0 && readWebChatDelimiter(dec, '}')
}

func readWebChatDelimiter(dec *json.Decoder, expected json.Delim) bool {
	token, err := dec.Token()
	return err == nil && token == expected
}

func webChatBodyTooLarge(c *gin.Context) {
	c.Header("Connection", "close") // do not drain more of an oversized HTTP/1 body
	webChatError(c, http.StatusRequestEntityTooLarge, "聊天请求过大，请缩短消息或清空部分对话。")
}

func webChatError(c *gin.Context, status int, message string) {
	c.AbortWithStatusJSON(status, gin.H{
		"success": false,
		"message": message,
		"error":   gin.H{"type": "jiewai_api_error", "message": message},
	})
}
