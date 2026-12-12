package middleware

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"jiewai-api/common"
	"jiewai-api/common/ctxkey"
	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/common/render"
	"jiewai-api/model"
	"jiewai-api/relay/relaymode"
)

func abortWithMessage(c *gin.Context, statusCode int, message string) {
	mode := relaymode.GetByPath(c.Request.URL.Path)
	if relaymode.IsNativeGeneration(mode) {
		render.NativeError(c, mode, statusCode, message)
		message = render.RedactNativeCredentials(c, message)
	} else {
		c.JSON(statusCode, gin.H{
			"error": gin.H{
				"message": helper.MessageWithRequestId(message, c.GetString(helper.RequestIdKey)),
				"type":    "jiewai_api_error",
			},
		})
	}
	c.Abort()
	logger.Error(c.Request.Context(), message)
}

func getRequestModel(c *gin.Context) (string, error) {
	path := c.Request.URL.Path
	if relaymode.IsGeminiModelsPath(path) {
		model, _, ok := relaymode.ParseGeminiPath(path)
		if !ok {
			return "", errors.New("invalid Gemini model or generation action")
		}
		return model, nil
	}
	if path == relaymode.AnthropicMessagesPath {
		return readAnthropicModel(c)
	}
	mode := relaymode.GetByPath(path)
	switch mode {
	case relaymode.AudioSpeech:
		return readAudioModel(c)
	case relaymode.AudioTranscription, relaymode.AudioTranslation:
		name, err := readAudioModel(c)
		if err == nil && name == "" {
			name = "whisper-1"
		}
		return name, err
	}
	var modelRequest ModelRequest
	err := common.UnmarshalBodyReusable(c, &modelRequest)
	if err != nil {
		return "", fmt.Errorf("common.UnmarshalBodyReusable failed: %w", err)
	}
	if mode == relaymode.ChatCompletions && len(modelRequest.ReasoningEffort) > 0 {
		// Leave type errors to the ordinary Chat validator. Omission and null
		// do not opt a request into capability-aware routing.
		var effort *string
		if json.Unmarshal(modelRequest.ReasoningEffort, &effort) == nil && effort != nil {
			c.Set(ctxkey.ChatReasoning, &model.ChatReasoningRequest{Effort: *effort})
		}
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/moderations") {
		if modelRequest.Model == "" {
			modelRequest.Model = "text-moderation-stable"
		}
	}
	if strings.HasSuffix(c.Request.URL.Path, "embeddings") {
		if modelRequest.Model == "" {
			modelRequest.Model = c.Param("model")
		}
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/images/generations") {
		if modelRequest.Model == "" {
			modelRequest.Model = "dall-e-2"
		}
	}
	return modelRequest.Model, nil
}

func readAudioModel(c *gin.Context) (string, error) {
	mediaType, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil {
		return "", err
	}
	if mediaType != "application/json" && mediaType != "multipart/form-data" && mediaType != "application/x-www-form-urlencoded" {
		return "", fmt.Errorf("unsupported audio content type %q", mediaType)
	}
	body, err := common.GetRequestBody(c)
	if err != nil {
		return "", err
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	switch mediaType {
	case "application/json":
		var request ModelRequest
		err := json.Unmarshal(body, &request)
		return request.Model, err
	case "application/x-www-form-urlencoded":
		fields, err := url.ParseQuery(string(body))
		return fields.Get("model"), err
	}

	// Inspect the model without materializing a parsed form or consuming the reusable upload.
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var name string
	var found bool
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			return name, nil
		}
		if err != nil {
			return "", err
		}
		if !strings.EqualFold(part.FormName(), "model") {
			continue
		}
		if found || part.FileName() != "" {
			return "", errors.New("expected a single model form field")
		}
		value, err := io.ReadAll(part)
		if err != nil {
			return "", err
		}
		name, found = string(value), true
	}
}

func readAnthropicModel(c *gin.Context) (string, error) {
	body, err := common.GetRequestBody(c)
	if err != nil {
		return "", errors.New("unable to read request body")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return "", errors.New("expected a JSON request object")
	}
	var model string
	if err := json.Unmarshal(fields["model"], &model); err != nil || strings.TrimSpace(model) == "" {
		return "", errors.New("model is required")
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	return model, nil
}

func inCommaSeparatedList(value, list string) bool {
	for _, entry := range strings.Split(list, ",") {
		if value == entry {
			return true
		}
	}
	return false
}
