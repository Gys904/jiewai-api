package gemini

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"jiewai-api/common/config"
	"jiewai-api/common/ctxkey"
	"jiewai-api/common/helper"
	channelhelper "jiewai-api/relay/adaptor"
	"jiewai-api/relay/meta"
	"jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

type Adaptor struct {
}

func (a *Adaptor) Init(meta *meta.Meta) {
}

func (a *Adaptor) GetRequestURL(meta *meta.Meta) (string, error) {
	if meta.Mode == relaymode.GeminiGenerateContent {
		version := helper.AssignOrDefault(meta.Config.APIVersion, "v1beta")
		action := "generateContent"
		if meta.IsStream {
			action = "streamGenerateContent?alt=sse"
		}
		// The colon separates the model ID from the REST method.
		modelName := strings.ReplaceAll(url.PathEscape(meta.ActualModelName), ":", "%3A")
		return fmt.Sprintf("%s/%s/models/%s:%s", strings.TrimRight(meta.BaseURL, "/"), url.PathEscape(version), modelName, action), nil
	}

	defaultVersion := config.GeminiVersion
	if strings.Contains(meta.ActualModelName, "gemini-2.0") ||
		strings.Contains(meta.ActualModelName, "gemini-1.5") {
		defaultVersion = "v1beta"
	}

	version := helper.AssignOrDefault(meta.Config.APIVersion, defaultVersion)
	action := ""
	switch meta.Mode {
	case relaymode.Embeddings:
		action = "batchEmbedContents"
	default:
		action = "generateContent"
	}

	if meta.IsStream {
		action = "streamGenerateContent?alt=sse"
	}

	return fmt.Sprintf("%s/%s/models/%s:%s", meta.BaseURL, version, meta.ActualModelName, action), nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Request, meta *meta.Meta) error {
	channelhelper.SetupCommonRequestHeader(c, req, meta)
	req.Header.Set("x-goog-api-key", meta.APIKey)
	if meta.Mode == relaymode.GeminiGenerateContent {
		req.Header.Set("Content-Type", "application/json")
		if meta.IsStream {
			req.Header.Set("Accept", "text/event-stream")
		}
	}
	return nil
}

func (a *Adaptor) ConvertRequest(c *gin.Context, relayMode int, request *model.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	switch relayMode {
	case relaymode.Embeddings:
		geminiEmbeddingRequest := ConvertEmbeddingRequest(*request)
		return geminiEmbeddingRequest, nil
	default:
		geminiRequest := ConvertRequest(*request)
		if relayMode == relaymode.ChatCompletions {
			if level := c.GetString(ctxkey.GeminiChatThinkingLevel); level != "" {
				geminiRequest.GenerationConfig.ThinkingConfig = &thinkingConfig{ThinkingLevel: level}
			}
		}
		return geminiRequest, nil
	}
}

func (a *Adaptor) ConvertImageRequest(request *model.ImageRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	return request, nil
}

func (a *Adaptor) DoRequest(c *gin.Context, meta *meta.Meta, requestBody io.Reader) (*http.Response, error) {
	return channelhelper.DoRequestHelper(a, c, meta, requestBody)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, meta *meta.Meta) (usage *model.Usage, err *model.ErrorWithStatusCode) {
	if meta.Mode == relaymode.GeminiGenerateContent {
		if resp == nil || resp.Body == nil {
			return nil, geminiError(http.StatusBadGateway, "bad_response", "Gemini returned no response body")
		}
		if meta.IsStream && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return streamNativeGenerateContent(c, resp, meta)
		}
		return handleNativeGenerateContent(c, resp, meta)
	}
	if meta.IsStream {
		err, usage = StreamHandler(c, resp, meta.PromptTokens, meta.ActualModelName, StreamIncludesUsage(c))
	} else {
		switch meta.Mode {
		case relaymode.Embeddings:
			err, usage = EmbeddingHandler(c, resp, meta.PromptTokens)
		default:
			err, usage = Handler(c, resp, meta.PromptTokens, meta.ActualModelName)
		}
	}
	return
}

// StreamIncludesUsage reads the original request cached by the relay controller.
func StreamIncludesUsage(c *gin.Context) bool {
	cached, _ := c.Get(ctxkey.KeyRequestBody)
	body, ok := cached.([]byte)
	if !ok {
		return false
	}
	var request struct {
		StreamOptions model.StreamOptions `json:"stream_options"`
	}
	return json.Unmarshal(body, &request) == nil && request.StreamOptions.IncludeUsage
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return "google gemini"
}
