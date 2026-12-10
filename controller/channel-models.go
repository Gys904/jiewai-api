package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"jiewai-api/common/client"
	"jiewai-api/model"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/channeltype"
)

const (
	channelModelRequestLimit  = 64 << 10
	channelModelResponseLimit = 8 << 20 // Across all pages of one catalog.
	channelModelPageLimit     = 20
	channelModelCursorLimit   = 2048
	channelModelTimeout       = 15 * time.Second
)

var (
	errChannelModelInput       = errors.New("请求参数无效。")
	errChannelModelType        = errors.New("无效的渠道类型。")
	errChannelModelUnsupported = errors.New("此渠道类型不支持获取上游模型，请手动添加。")
	errChannelModelURL         = errors.New("请输入不含用户信息、查询参数或片段的有效 HTTP(S) 上游地址。")
	errChannelModelVersion     = errors.New("Gemini API 版本无效。")
	errChannelModelSaved       = errors.New("无法读取已保存的渠道。")
	errChannelModelChanged     = errors.New("渠道类型、上游地址或 API 版本已变更，请输入实际密钥。")
	errChannelModelKey         = errors.New("请输入实际密钥。")
	errChannelModelAuth        = errors.New("上游鉴权失败，请检查密钥。")
	errChannelModelUnavailable = errors.New("上游未提供可用的模型列表，请手动添加。")
	errChannelModelUpstream    = errors.New("获取上游模型失败，请检查上游配置后重试。")

	channelModelGeminiVersion = regexp.MustCompile(`^v[0-9]+((alpha|beta)[0-9]*)?$`)
)

type channelModelRequest struct {
	ID         int     `json:"id"`
	Type       int     `json:"type"`
	BaseURL    string  `json:"base_url"`
	Key        string  `json:"key"`
	APIVersion *string `json:"api_version"`
}

func FetchChannelModels(c *gin.Context) {
	fetchChannelModels(c, func(id int) (*model.Channel, error) {
		return model.GetChannelById(id, true)
	})
}

func fetchChannelModels(c *gin.Context, loadChannel func(int) (*model.Channel, error)) {
	c.Header("Cache-Control", "no-store")
	mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if len(c.Request.Header.Values("Content-Type")) != 1 || err != nil || mediaType != "application/json" {
		c.JSON(http.StatusUnsupportedMediaType, gin.H{"success": false, "message": errChannelModelInput.Error()})
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, channelModelRequestLimit)
	var input channelModelRequest
	decoder := json.NewDecoder(c.Request.Body)
	if err := decoder.Decode(&input); err != nil || input.ID < 0 || decoder.Decode(new(any)) != io.EOF {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": errChannelModelInput.Error()})
		return
	}

	endpoint, key, err := resolveChannelModelTarget(input, loadChannel)
	if err == nil {
		var models []string
		models, err = discoverChannelModels(c.Request.Context(), endpoint, input.Type, key)
		if err == nil {
			c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": models})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
}

func resolveChannelModelTarget(input channelModelRequest, loadChannel func(int) (*model.Channel, error)) (*url.URL, string, error) {
	var version string
	if input.APIVersion != nil {
		version = *input.APIVersion
	}
	endpoint, err := channelModelEndpoint(input.Type, input.BaseURL, version)
	if err != nil {
		return nil, "", err
	}

	key := firstChannelModelKey(input.Key)
	if key == "" && input.ID > 0 {
		saved, err := loadChannel(input.ID)
		if err != nil || saved == nil {
			return nil, "", errChannelModelSaved
		}
		if saved.Type != input.Type {
			return nil, "", errChannelModelChanged
		}
		var savedVersion string
		if saved.Type == channeltype.Gemini {
			cfg, err := saved.LoadConfig()
			if err != nil {
				return nil, "", errChannelModelSaved
			}
			savedVersion = cfg.APIVersion
			if savedVersion == "" && saved.Other != nil {
				savedVersion = *saved.Other
			}
			if input.APIVersion == nil {
				endpoint, err = channelModelEndpoint(input.Type, input.BaseURL, savedVersion)
				if err != nil {
					return nil, "", err
				}
			}
		}
		// Use the saved key only for the same catalog endpoint, after applying defaults.
		savedEndpoint, err := channelModelEndpoint(saved.Type, saved.GetBaseURL(), savedVersion)
		if err != nil || endpoint.String() != savedEndpoint.String() {
			return nil, "", errChannelModelChanged
		}
		key = firstChannelModelKey(saved.Key)
	}
	if key == "" && input.Type != channeltype.Ollama {
		return nil, "", errChannelModelKey
	}
	return endpoint, key, nil
}

func firstChannelModelKey(value string) string {
	value = strings.TrimSpace(value)
	if i := strings.IndexAny(value, "\r\n"); i >= 0 {
		value = strings.TrimSpace(value[:i])
	}
	return value
}

func channelModelEndpoint(channelType int, baseURL, apiVersion string) (*url.URL, error) {
	if channelType <= channeltype.Unknown || channelType >= channeltype.Dummy {
		return nil, errChannelModelType
	}

	path := "/v1/models"
	switch channelType {
	case channeltype.OpenAI, channeltype.Custom, channeltype.OpenAICompatible, channeltype.GeminiOpenAICompatible,
		channeltype.OpenRouter, channeltype.Mistral, channeltype.Groq, channeltype.SiliconFlow, channeltype.XAI,
		channeltype.Anthropic:
	case channeltype.DeepSeek:
		path = "/models"
	case channeltype.Gemini:
		version := strings.TrimSpace(apiVersion)
		if version == "" {
			version = "v1beta"
		}
		if !channelModelGeminiVersion.MatchString(version) {
			return nil, errChannelModelVersion
		}
		path = "/" + version + "/models"
	case channeltype.Ollama:
		path = "/api/tags"
	default:
		return nil, errChannelModelUnsupported
	}

	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		baseURL = channeltype.ChannelBaseURLs[channelType]
	}
	base, err := url.Parse(baseURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" ||
		base.User != nil || base.ForceQuery || base.RawQuery != "" || strings.Contains(baseURL, "#") {
		return nil, errChannelModelURL
	}

	endpoint := strings.TrimRight(base.String(), "/") + path
	switch channelType {
	case channeltype.OpenAI:
		endpoint = openai.GetFullRequestURL(base.String(), path, channeltype.OpenAI)
	case channeltype.OpenAICompatible, channeltype.GeminiOpenAICompatible:
		// These channel types already include the API prefix in the base URL.
		endpoint = openai.GetFullRequestURL(base.String(), path, channeltype.OpenAICompatible)
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return nil, errChannelModelURL
	}
	return parsed, nil
}

func discoverChannelModels(ctx context.Context, endpoint *url.URL, channelType int, key string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, channelModelTimeout)
	defer cancel()

	httpClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if shared := client.HTTPClient; shared != nil {
		httpClient.Transport = shared.Transport
		httpClient.Timeout = shared.Timeout
	}

	var cursorParam string
	switch channelType {
	case channeltype.Anthropic:
		cursorParam = "after_id"
	case channeltype.Gemini:
		cursorParam = "pageToken"
	}
	remaining := int64(channelModelResponseLimit)
	models := make([]string, 0)
	seen := make(map[string]struct{})
	cursors := make(map[string]struct{})
	nextURL := *endpoint
	for page := 0; page < channelModelPageLimit; page++ {
		body, err := requestChannelModelPage(ctx, httpClient, nextURL.String(), channelType, key, remaining)
		if err != nil {
			return nil, err
		}
		remaining -= int64(len(body))
		ids, nextCursor, err := readChannelModelPage(body, channelType)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if channelType == channeltype.Gemini {
				id = strings.TrimPrefix(id, "models/")
			}
			// An upstream can reflect its Authorization header in an otherwise valid catalog.
			if id == "" || (key != "" && strings.Contains(id, key)) {
				continue
			}
			if _, ok := seen[id]; !ok {
				models = append(models, id)
				seen[id] = struct{}{}
			}
		}
		if nextCursor == "" {
			return models, nil
		}
		if _, repeated := cursors[nextCursor]; repeated || len(nextCursor) > channelModelCursorLimit || remaining == 0 {
			return nil, errChannelModelUpstream
		}
		cursors[nextCursor] = struct{}{}
		nextURL.RawQuery = url.Values{cursorParam: {nextCursor}}.Encode()
	}
	return nil, errChannelModelUpstream
}

func requestChannelModelPage(ctx context.Context, httpClient *http.Client, endpoint string, channelType int, key string, remaining int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errChannelModelUpstream
	}
	req.Header.Set("Accept", "application/json")
	switch channelType {
	case channeltype.Anthropic:
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	case channeltype.Gemini:
		req.Header.Set("x-goog-api-key", key)
	default:
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, errChannelModelUpstream
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, errChannelModelAuth
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return nil, errChannelModelUnavailable
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errChannelModelUpstream
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, remaining+1))
	if err != nil || int64(len(body)) > remaining {
		return nil, errChannelModelUpstream
	}
	return body, nil
}

func readChannelModelPage(body []byte, channelType int) ([]string, string, error) {
	switch channelType {
	case channeltype.Gemini, channeltype.Ollama:
		var result struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			return nil, "", errChannelModelUpstream
		}
		if result.Models == nil {
			return nil, "", errChannelModelUnavailable
		}
		ids := make([]string, 0, len(result.Models))
		for _, m := range result.Models {
			ids = append(ids, m.Name)
		}
		if channelType == channeltype.Gemini {
			return ids, result.NextPageToken, nil
		}
		return ids, "", nil
	default:
		var result struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			return nil, "", errChannelModelUpstream
		}
		if result.Data == nil {
			return nil, "", errChannelModelUnavailable
		}
		ids := make([]string, 0, len(result.Data))
		for _, m := range result.Data {
			ids = append(ids, m.ID)
		}
		if channelType == channeltype.Anthropic && result.HasMore {
			if result.LastID == "" {
				return nil, "", errChannelModelUpstream
			}
			return ids, result.LastID, nil
		}
		return ids, "", nil
	}
}
