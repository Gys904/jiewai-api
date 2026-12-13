package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/common/logger"
	"jiewai-api/common/render"
	dbmodel "jiewai-api/model"
	"jiewai-api/relay"
	"jiewai-api/relay/adaptor"
	"jiewai-api/relay/adaptor/aws"
	awsclaude "jiewai-api/relay/adaptor/aws/claude"
	"jiewai-api/relay/adaptor/deepl"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/adaptor/vertexai"
	vertexclaude "jiewai-api/relay/adaptor/vertexai/claude"
	vertexgemini "jiewai-api/relay/adaptor/vertexai/gemini"
	"jiewai-api/relay/apitype"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/meta"
	"jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

func RelayTextHelper(c *gin.Context) (relayErr *model.ErrorWithStatusCode) {
	ctx := c.Request.Context()
	meta := meta.GetByContext(c)
	var textRequest *model.GeneralOpenAIRequest
	var responses *responsesRequest
	var nativeFields map[string]any
	var err error
	native := relaymode.IsNativeGeneration(meta.Mode)
	switch {
	case meta.Mode == relaymode.Responses:
		if !channeltype.SupportsResponses(meta.ChannelType) {
			return openai.ErrorWrapper(fmt.Errorf("channel does not support Responses"), "unsupported_channel", http.StatusBadRequest)
		}
		responses, err = readResponsesRequest(c)
		if err == nil {
			textRequest = &model.GeneralOpenAIRequest{Model: responses.Model, Stream: responses.Stream, MaxTokens: responses.MaxOutputTokens}
		}
	case native:
		if !channeltype.SupportsRelayMode(meta.Mode, meta.ChannelType) {
			return openai.ErrorWrapper(fmt.Errorf("channel does not support this protocol"), "unsupported_channel", http.StatusBadRequest)
		}
		textRequest, nativeFields, err = readNativeTextRequest(c, meta)
	default:
		textRequest, err = getAndValidateTextRequest(c, meta.Mode)
	}
	if err != nil {
		if !meta.WebChat {
			logger.Errorf(ctx, "getAndValidateTextRequest failed: %s", err.Error())
		}
		return openai.ErrorWrapper(err, "invalid_text_request", http.StatusBadRequest)
	}
	meta.IsStream = textRequest.Stream
	if meta.WebChat && (!meta.IsStream || meta.Mode != relaymode.ChatCompletions) {
		return openai.ErrorWrapper(fmt.Errorf("web chat requires a streaming text request"), "invalid_text_request", http.StatusBadRequest)
	}

	selectedModel := meta.OriginModelName
	meta.OriginModelName = textRequest.Model
	textRequest.Model, _ = dbmodel.ResolveMappedModelName(textRequest.Model, meta.ModelMapping)
	meta.ActualModelName = textRequest.Model
	dbmodel.NoteRelayModel(ctx, meta.ActualModelName, meta.IsStream)
	var filteredBody []byte
	var systemPromptReset bool
	if native || responses != nil {
		systemPromptReset = meta.ForcedSystemPrompt != ""
	} else {
		systemPromptReset = setSystemPrompt(ctx, textRequest, meta.ForcedSystemPrompt)
	}
	if !native {
		filteredBody, err = prepareFastRequest(c, meta, textRequest)
		if err != nil {
			return openai.ErrorWrapper(err, "invalid_text_request", http.StatusBadRequest)
		}
	}
	if meta.ChannelType == channeltype.DeepL {
		return relayTranslation(c, meta, textRequest)
	}
	priceModel := meta.ActualModelName
	if meta.Mode == relaymode.Moderations && selectedModel != "" && selectedModel != meta.OriginModelName {
		// With no requested model, moderation routing and the upstream body use different defaults.
		priceModel, _ = dbmodel.ResolveMappedModelName(selectedModel, meta.ModelMapping)
	}
	var units dbmodel.ModelPriceRates
	if meta.WebChat {
		units, err = dbmodel.GetWebChatModelPriceRates(ctx, priceModel, meta.ChannelType)
		if err != nil {
			return modelPriceError(err)
		}
	} else {
		units, _ = dbmodel.GetModelPriceRates(priceModel, meta.ChannelType)
	}
	price, err := newTextPrice(meta, priceModel, units)
	if err != nil {
		return modelPriceError(err)
	}

	var promptTokens int
	switch {
	case native:
		promptTokens, err = nativePromptTokens(nativeFields, meta)
	case responses != nil:
		promptTokens = responses.promptTokens(meta)
	default:
		promptTokens = getPromptTokens(textRequest, meta.Mode)
	}
	if err != nil {
		return openai.ErrorWrapper(err, "invalid_text_request", http.StatusBadRequest)
	}
	meta.PromptTokens = promptTokens

	converterRequest := textRequest
	maxOutputTokens := textRequest.MaxTokens
	if limit, ok := convertedChatOutputLimit(textRequest, meta); ok {
		maxOutputTokens = limit
		cappedRequest := *textRequest
		cappedRequest.MaxTokens = limit
		converterRequest = &cappedRequest
	} else if limit := textRequest.MaxCompletionTokens; price.requestRate == nil && limit != nil && *limit > maxOutputTokens {
		maxOutputTokens = *limit
	}
	reserve, err := price.reservation(promptTokens, maxOutputTokens, meta.Mode)
	if err != nil {
		return openai.ErrorWrapper(err, "quota_out_of_range", http.StatusBadRequest)
	}
	reservation, relayErr := reserveCharge(ctx, meta, reserve)
	if relayErr != nil {
		return relayErr
	}
	defer finishRelayCharge(c, c.Request, reservation, &relayErr)

	adaptor := relay.GetAdaptor(meta.APIType)
	if adaptor == nil {
		return openai.ErrorWrapper(fmt.Errorf("invalid api type: %d", meta.APIType), "invalid_api_type", http.StatusBadRequest)
	}
	adaptor.Init(meta)

	// get request body
	var requestBody io.Reader
	switch {
	case native:
		if meta.Mode == relaymode.AnthropicMessages {
			nativeFields["model"] = meta.ActualModelName
		}
		var body []byte
		body, err = json.Marshal(nativeFields)
		requestBody = bytes.NewReader(body)
	case responses != nil:
		var body []byte
		body, err = responses.upstreamBody(meta, filteredBody)
		requestBody = bytes.NewReader(body)
	default:
		requestBody, err = getRequestBody(c, meta, converterRequest, adaptor, filteredBody)
	}
	if err != nil {
		return openai.ErrorWrapper(err, "convert_request_failed", http.StatusInternalServerError)
	}

	if relayErr := dispatchCharge(c, meta, reservation); relayErr != nil {
		return relayErr
	}
	resp, err := adaptor.DoRequest(c, meta, requestBody)
	if err != nil {
		if meta.WebChat {
			return openai.ErrorWrapper(fmt.Errorf("upstream request failed"), "do_request_failed", http.StatusBadGateway)
		}
		if native {
			logger.Errorf(ctx, "DoRequest failed: %s", render.RedactNativeCredentials(c, err.Error()))
			return openai.ErrorWrapper(fmt.Errorf("upstream request failed"), "do_request_failed", http.StatusBadGateway)
		}
		logger.Errorf(ctx, "DoRequest failed: %s", err.Error())
		return openai.ErrorWrapper(err, "do_request_failed", http.StatusInternalServerError)
	}
	if meta.WebChat {
		contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if resp.StatusCode != http.StatusOK || contentType != "text/event-stream" {
			// An upstream error body can repeat the user's prompt or credentials.
			_ = resp.Body.Close()
			status := http.StatusBadGateway
			if resp.StatusCode == http.StatusTooManyRequests {
				status = http.StatusTooManyRequests
			}
			return openai.ErrorWrapper(fmt.Errorf("upstream did not return a chat stream"), "bad_response_status_code", status)
		}
	} else if isErrorHappened(meta, resp) {
		return RelayErrorHandler(resp)
	}

	usage, respErr := adaptor.DoResponse(c, resp, meta)
	if respErr != nil {
		if !native && !meta.WebChat {
			logger.Errorf(ctx, "relay response failed: %+v", respErr)
		}
		return respErr
	}
	if usage == nil {
		return openai.ErrorWrapper(fmt.Errorf("missing response usage"), "missing_response_usage", http.StatusBadGateway)
	}
	if !meta.WebChat && (native || price.requestRate != nil || meta.OutboundFast) && ctx.Err() != nil {
		return nil // Release the hold through the deferred refund.
	}
	if capture := dbmodel.RelayLogFromContext(ctx); capture != nil && usage.RequestIncomplete {
		capture.Attempt.Outcome = "incomplete"
	}
	settleTextCharge(ctx, usage, meta, price, reservation, systemPromptReset)
	if meta.WebChat {
		if usage.RequestIncomplete {
			return openai.ErrorWrapper(fmt.Errorf("upstream chat stream was incomplete"), "stream_interrupted", http.StatusBadGateway)
		}
		// The browser can close immediately after DONE. Record the billing
		// decision before acknowledging completion of the stream.
		if ctx.Err() == nil {
			render.Done(c)
		}
	}
	return nil
}

// convertedChatOutputLimit resolves the stricter positive cap for chat converters
// that only read MaxTokens. A missing cap leaves their defaults untouched.
func convertedChatOutputLimit(request *model.GeneralOpenAIRequest, meta *meta.Meta) (int, bool) {
	if meta.Mode != relaymode.ChatCompletions {
		return 0, false
	}
	limit := request.MaxTokens
	if completionLimit := request.MaxCompletionTokens; completionLimit != nil && *completionLimit > 0 && (limit <= 0 || *completionLimit < limit) {
		limit = *completionLimit
	}
	if limit <= 0 {
		return 0, false
	}

	switch meta.APIType {
	case apitype.Anthropic, apitype.Gemini:
		return limit, true
	case apitype.VertexAI:
		switch vertexai.GetAdaptor(meta.ActualModelName).(type) {
		case *vertexclaude.Adaptor, *vertexgemini.Adaptor:
			return limit, true
		}
	case apitype.AwsClaude:
		if _, ok := aws.GetAdaptor(meta.ActualModelName).(*awsclaude.Adaptor); ok {
			return limit, true
		}
	}
	return 0, false
}

func relayTranslation(c *gin.Context, meta *meta.Meta, request *model.GeneralOpenAIRequest) (relayErr *model.ErrorWithStatusCode) {
	ctx := c.Request.Context()
	prices, _ := dbmodel.GetModelPriceRates(meta.ActualModelName, meta.ChannelType)
	upstream, text := deepl.ConvertRequest(*request)
	charge, relayErr := reserveUnitCharge(ctx, meta, prices.TranslationPrice, prices.Version(), "million_characters", int64(utf8.RuneCountInString(text)))
	if relayErr != nil {
		return relayErr
	}
	defer finishRelayCharge(c, c.Request, charge.Reservation, &relayErr)

	body, err := json.Marshal(upstream)
	if err != nil {
		return openai.ErrorWrapper(err, "convert_request_failed", http.StatusInternalServerError)
	}
	adapter := &deepl.Adaptor{}
	if relayErr := dispatchCharge(c, meta, charge.Reservation); relayErr != nil {
		return relayErr
	}
	resp, err := adapter.DoRequest(c, meta, bytes.NewReader(body))
	if err != nil {
		return openai.ErrorWrapper(err, "do_request_failed", http.StatusInternalServerError)
	}
	if isErrorHappened(meta, resp) {
		return RelayErrorHandler(resp)
	}
	if _, bizErr := adapter.DoResponse(c, resp, meta); bizErr != nil {
		return bizErr
	}
	charge.settle(ctx, meta)
	return nil
}

func getRequestBody(c *gin.Context, meta *meta.Meta, textRequest *model.GeneralOpenAIRequest, adaptor adaptor.Adaptor, filteredBody []byte) (io.Reader, error) {
	if !config.EnforceIncludeUsage &&
		meta.APIType == apitype.OpenAI &&
		meta.OriginModelName == meta.ActualModelName &&
		meta.ChannelType != channeltype.Baichuan &&
		meta.ForcedSystemPrompt == "" {
		if filteredBody != nil {
			return bytes.NewReader(filteredBody), nil
		}
		// no need to convert request for openai
		return c.Request.Body, nil
	}

	// get request body
	var requestBody io.Reader
	convertedRequest, err := adaptor.ConvertRequest(c, meta.Mode, textRequest)
	if err != nil {
		if !meta.WebChat {
			logger.Debugf(c.Request.Context(), "converted request failed: %s\n", err.Error())
		}
		return nil, err
	}
	jsonData, err := json.Marshal(convertedRequest)
	if err != nil {
		if !meta.WebChat {
			logger.Debugf(c.Request.Context(), "converted request json_marshal_failed: %s\n", err.Error())
		}
		return nil, err
	}
	if !meta.WebChat {
		logger.Debugf(c.Request.Context(), "converted request: \n%s", string(jsonData))
	}
	requestBody = bytes.NewBuffer(jsonData)
	return requestBody, nil
}

func prepareFastRequest(c *gin.Context, meta *meta.Meta, request *model.GeneralOpenAIRequest) ([]byte, error) {
	body, err := common.GetRequestBody(c)
	if err != nil {
		return nil, err
	}
	allow := meta.Config.AllowFast && channeltype.SupportsFastPricing(meta.ChannelType)
	allowOpenAI := allow && meta.APIType == apitype.OpenAI && (meta.Mode == relaymode.ChatCompletions || meta.Mode == relaymode.Responses)
	allowClaude := allow && meta.APIType == apitype.Anthropic && meta.Mode == relaymode.ChatCompletions
	filtered, requested, outbound, err := filterFastFields(body, allowOpenAI, allowClaude)
	meta.FastRequested, meta.OutboundFast = requested, outbound

	// The raw path uses the filtered bytes. The existing converted OpenAI path
	// marshals this separate typed request instead.
	if allowOpenAI && outbound {
		priority := "priority"
		request.ServiceTier = &priority
	} else if request.ServiceTier != nil && model.IsFastServiceTier(*request.ServiceTier) {
		request.ServiceTier = nil
	}
	return filtered, err
}

// filterFastFields applies the same last-key-wins rule as request decoding for
// case-insensitive aliases. Every shadowed Fast field is stripped as well, so
// differences in upstream JSON decoders cannot enable unaccounted Fast usage.
// A nil body means no change is needed. Edits preserve other members verbatim.
func filterFastFields(body []byte, allowOpenAI, allowClaude bool) ([]byte, bool, bool, error) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 || body[0] != '{' {
		return nil, false, false, nil
	}
	type member struct {
		raw  []byte
		tier bool
		fast bool
	}
	var members []member
	var tierFast, speedFast, hasFastField bool
	decoder := json.NewDecoder(bytes.NewReader(body))
	if _, err := decoder.Token(); err != nil {
		return nil, false, false, err
	}
	var rawValue json.RawMessage
	for decoder.More() {
		start := decoder.InputOffset()
		token, err := decoder.Token()
		if err != nil {
			return nil, false, false, err
		}
		if err := decoder.Decode(&rawValue); err != nil {
			return nil, false, false, err
		}
		field := member{raw: bytes.TrimLeft(body[start:decoder.InputOffset()], " \t\r\n,")}
		key := token.(string)
		switch {
		case strings.EqualFold(key, "service_tier"):
			var value string
			field.fast = json.Unmarshal(rawValue, &value) == nil && model.IsFastServiceTier(value)
			field.tier, tierFast = true, field.fast
		case strings.EqualFold(key, "speed"):
			var value string
			field.fast = json.Unmarshal(rawValue, &value) == nil && strings.EqualFold(strings.TrimSpace(value), "fast")
			speedFast = field.fast
		}
		hasFastField = hasFastField || field.fast
		members = append(members, field)
	}
	if _, err := decoder.Token(); err != nil {
		return nil, false, false, err
	}
	if len(bytes.TrimSpace(body[decoder.InputOffset():])) != 0 {
		return nil, false, false, fmt.Errorf("unexpected content after JSON request object")
	}
	if !hasFastField {
		return nil, false, false, nil
	}

	requested := tierFast || speedFast
	outbound := (allowOpenAI && tierFast) || (allowClaude && requested)
	filtered := append(make([]byte, 0, len(body)), '{')
	for _, field := range members {
		if field.fast || (field.tier && tierFast) {
			continue
		}
		if len(filtered) > 1 {
			filtered = append(filtered, ',')
		}
		filtered = append(filtered, field.raw...)
	}
	if allowOpenAI && outbound {
		if len(filtered) > 1 {
			filtered = append(filtered, ',')
		}
		filtered = append(filtered, `"service_tier":"priority"`...)
	}
	return append(filtered, '}'), requested, outbound, nil
}
