package anthropic

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"jiewai-api/relay/adaptor"
	"jiewai-api/relay/meta"
	"jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

type Adaptor struct {
	outboundFast bool
}

func (a *Adaptor) Init(meta *meta.Meta) {
	a.outboundFast = meta.OutboundFast
}

func (a *Adaptor) GetRequestURL(meta *meta.Meta) (string, error) {
	return fmt.Sprintf("%s/v1/messages", meta.BaseURL), nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Request, meta *meta.Meta) error {
	adaptor.SetupCommonRequestHeader(c, req, meta)
	if meta.Mode == relaymode.AnthropicMessages {
		req.Header.Set("Content-Type", "application/json")
		if meta.IsStream {
			req.Header.Set("Accept", "text/event-stream")
		}
	}
	req.Header.Set("x-api-key", meta.APIKey)
	anthropicVersion := c.Request.Header.Get("anthropic-version")
	if anthropicVersion == "" {
		anthropicVersion = "2023-06-01"
	}
	req.Header.Set("anthropic-version", anthropicVersion)
	req.Header.Set("anthropic-beta", "messages-2023-12-15")

	// https://x.com/alexalbert__/status/1812921642143900036
	// claude-3-5-sonnet can support 8k context
	if strings.HasPrefix(meta.ActualModelName, "claude-3-5-sonnet") {
		req.Header.Set("anthropic-beta", "max-tokens-3-5-sonnet-2024-07-15")
	}
	// The Opus 5 research preview requires the beta. Generally available Fast
	// models use the request field without it.
	if meta.OutboundFast && meta.ActualModelName == "claude-opus-5" {
		req.Header.Set("anthropic-beta", req.Header.Get("anthropic-beta")+",fast-mode-2026-02-01")
	}

	return nil
}

func (a *Adaptor) ConvertRequest(c *gin.Context, relayMode int, request *model.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	converted := ConvertRequest(*request)
	if a.outboundFast {
		converted.Speed = "fast"
	}
	return converted, nil
}

func (a *Adaptor) ConvertImageRequest(request *model.ImageRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	return request, nil
}

func (a *Adaptor) DoRequest(c *gin.Context, meta *meta.Meta, requestBody io.Reader) (*http.Response, error) {
	return adaptor.DoRequestHelper(a, c, meta, requestBody)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, meta *meta.Meta) (usage *model.Usage, err *model.ErrorWithStatusCode) {
	if meta.Mode == relaymode.AnthropicMessages {
		if meta.IsStream {
			return handleNativeStream(c, resp, meta)
		}
		return handleNativeMessage(c, resp, meta)
	}
	if meta.IsStream {
		err, usage = StreamHandler(c, resp, meta.PromptTokens)
	} else {
		err, usage = Handler(c, resp, meta.PromptTokens, meta.ActualModelName)
	}
	return
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return "anthropic"
}
