package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/config"
	"jiewai-api/common/helper"
	"jiewai-api/common/logger"
	"jiewai-api/common/message"
	"jiewai-api/middleware"
	"jiewai-api/model"
	"jiewai-api/monitor"
	"jiewai-api/relay"
	"jiewai-api/relay/adaptor/anthropic"
	"jiewai-api/relay/adaptor/gemini"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/controller"
	"jiewai-api/relay/meta"
	relaymodel "jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

func channelTestModel(models, requested string) string {
	if requested == "" {
		requested = "gpt-3.5-turbo"
	}
	var first string
	for _, name := range strings.Split(models, ",") {
		name = strings.TrimSpace(name)
		if name == requested {
			return name
		}
		if first == "" {
			first = name
		}
	}
	return first
}

func parseTestResponse(mode int, body []byte) (string, error) {
	var text strings.Builder
	switch mode {
	case relaymode.AnthropicMessages:
		var response anthropic.Response
		if err := json.Unmarshal(body, &response); err != nil {
			return "", err
		}
		for _, block := range response.Content {
			if block.Type == "text" {
				text.WriteString(block.Text)
			}
		}
	case relaymode.GeminiGenerateContent:
		var response gemini.ChatResponse
		if err := json.Unmarshal(body, &response); err != nil {
			return "", err
		}
		if len(response.Candidates) > 0 {
			for _, part := range response.Candidates[0].Content.Parts {
				if !part.Thought {
					text.WriteString(part.Text)
				}
			}
		}
	default:
		var response openai.TextResponse
		if err := json.Unmarshal(body, &response); err != nil {
			return "", err
		}
		if len(response.Choices) == 0 {
			return "", errors.New("response has no choices")
		}
		content, ok := response.Choices[0].Content.(string)
		if !ok {
			return "", errors.New("response content is not string")
		}
		return content, nil
	}
	if text.Len() == 0 {
		return "", errors.New("response has no text")
	}
	return text.String(), nil
}

type channelTestResult struct {
	log         model.Log
	message     string
	err         error
	upstreamErr *relaymodel.Error
}

func (result *channelTestResult) responseMessage() string {
	if result.err != nil {
		return result.err.Error()
	}
	return result.message
}

func (result *channelTestResult) fail(outcome, code, message string) {
	result.log.Outcome = outcome
	result.log.ErrorCode = code
	result.log.ErrorMessage = message
	result.err = errors.New(message)
}

func (result *channelTestResult) failUpstream(upstream *relaymodel.Error) {
	result.upstreamErr = upstream
	if result.log.HTTPStatus >= 200 && result.log.HTTPStatus < 300 {
		if code, _ := upstream.Code.(string); code != "" {
			switch code {
			case "read_response_body_failed", "unmarshal_response_body_failed", "invalid_anthropic_message", "incomplete_gemini_response":
				result.fail("incomplete", code, "上游未返回完整响应")
				return
			}
		}
	}
	code, reason := monitor.DescribeUpstreamError(upstream, result.log.HTTPStatus)
	result.fail("failed", code, reason)
}

func readChannelTestError(resp *http.Response) *relaymodel.Error {
	var parsed controller.GeneralErrorResponse
	if resp.Body != nil {
		defer resp.Body.Close()
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&parsed); err != nil {
			return &relaymodel.Error{}
		}
	}
	// Keep the provider's error in memory for the existing automatic disable policy.
	parsed.Error.Message = parsed.ToMessage()
	return &parsed.Error
}

func testChannel(ctx context.Context, channel *model.Channel, requestedModel, source string) channelTestResult {
	modelName := channelTestModel(channel.Models, requestedModel)
	actualModel, _ := model.ResolveMappedModelName(modelName, channel.GetModelMapping())
	return probeChannelModel(ctx, channel, modelName, actualModel, source, false)
}

func probeChannelModel(ctx context.Context, channel *model.Channel, modelName, actualModel, source string, managedProbe bool) (result channelTestResult) {
	started := time.Now()
	mode, protocol, path := relaymode.ChatCompletions, "openai_chat", "/v1/chat/completions"
	switch channel.Type {
	case channeltype.Anthropic:
		mode, protocol, path = relaymode.AnthropicMessages, "anthropic_messages", relaymode.AnthropicMessagesPath
	case channeltype.Gemini:
		mode, protocol = relaymode.GeminiGenerateContent, "gemini"
		path = relaymode.GeminiModelsPath + "/" + actualModel + ":generateContent"
	}
	result.log = model.Log{
		ChannelId:      channel.Id,
		RequestedModel: modelName,
		ModelName:      actualModel,
		Event:          "channel_test",
		Source:         source,
		Protocol:       protocol,
		Endpoint:       (&url.URL{Path: path}).EscapedPath(),
	}
	defer func() {
		result.log.ElapsedTime = helper.CalcElapsedTime(started)
		if result.log.Outcome == "" {
			result.fail("incomplete", "probe_interrupted", "渠道测试未完成")
		}
		ctxErr := ctx.Err()
		if managedProbe && ctxErr == context.DeadlineExceeded {
			result.fail("failed", "request_timeout", "模型测试超时")
			result.upstreamErr = nil
		} else if result.err != nil && ctxErr != nil {
			result.fail("canceled", "request_canceled", "渠道测试已取消")
			result.upstreamErr = nil
		}
		if result.err != nil {
			result.log.Content = fmt.Sprintf("渠道 %s 测试失败：%s", channel.Name, result.log.ErrorMessage)
		} else {
			result.log.Content = fmt.Sprintf("渠道 %s 测试成功", channel.Name)
		}
		model.RecordTestLog(ctx, &result.log)
	}()

	if ctx.Err() != nil {
		result.fail("canceled", "request_canceled", "渠道测试已取消")
		return result
	}
	if actualModel == "" {
		result.fail("failed", "missing_model", "渠道未配置测试模型")
		return result
	}
	if _, err := channel.LoadConfig(); err != nil {
		result.fail("failed", "invalid_channel_config", "渠道配置无效")
		return result
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = (&http.Request{Method: http.MethodPost, URL: &url.URL{Path: path}, Header: make(http.Header)}).WithContext(ctx)
	c.Request.Header.Set("Content-Type", "application/json")
	middleware.SetupContextForSelectedChannel(c, channel, modelName)
	m := meta.GetByContext(c)
	m.Mode = mode
	m.OriginModelName, m.ActualModelName = modelName, actualModel
	adaptor := relay.GetAdaptor(m.APIType)
	if adaptor == nil {
		result.fail("failed", "unsupported_channel_type", "渠道类型不支持测试")
		return result
	}
	adaptor.Init(m)
	if mode == relaymode.GeminiGenerateContent {
		// Use the configured Gemini version while excluding the upstream base URL and query.
		endpointMeta := *m
		endpointMeta.BaseURL = ""
		if endpoint, err := adaptor.GetRequestURL(&endpointMeta); err == nil {
			if endpointURL, err := url.Parse(endpoint); err == nil {
				result.log.Endpoint = endpointURL.EscapedPath()
			}
		}
	}
	request := &relaymodel.GeneralOpenAIRequest{
		Model:    actualModel,
		Messages: []relaymodel.Message{{Role: "user", Content: config.TestPrompt}},
	}
	prompt := ""
	if managedProbe {
		prompt = m.ForcedSystemPrompt
	}
	if prompt != "" && mode != relaymode.GeminiGenerateContent {
		request.Messages = append([]relaymodel.Message{{Role: "system", Content: prompt}}, request.Messages...)
	}
	converted, err := adaptor.ConvertRequest(c, mode, request)
	if err != nil {
		result.fail("failed", "convert_request_failed", "无法构造渠道测试请求")
		return result
	}
	switch nativeRequest := converted.(type) {
	case *anthropic.Request:
		// Anthropic also normalizes a few legacy model names when converting the request.
		m.ActualModelName, result.log.ModelName = nativeRequest.Model, nativeRequest.Model
	case *gemini.ChatRequest:
		if prompt != "" && mode == relaymode.GeminiGenerateContent {
			// Native Gemini takes a system instruction independently of its model name.
			nativeRequest.SystemInstruction = &gemini.ChatContent{Parts: []gemini.Part{{Text: prompt}}}
		}
	}
	data, err := json.Marshal(converted)
	if err != nil {
		result.fail("failed", "marshal_request_failed", "无法编码渠道测试请求")
		return result
	}
	requestBody := bytes.NewReader(data)
	c.Request.Body = io.NopCloser(bytes.NewReader(data))
	resp, err := adaptor.DoRequest(c, m, requestBody)
	if err != nil {
		result.fail("failed", "do_request_failed", "无法连接渠道上游")
		return result
	}
	if resp != nil {
		result.log.HTTPStatus = resp.StatusCode
		if resp.StatusCode != http.StatusOK {
			result.failUpstream(readChannelTestError(resp))
			return result
		}
		if resp.Body != nil {
			defer resp.Body.Close()
		}
	}
	if relaymode.IsNativeGeneration(mode) && (resp == nil || resp.Body == nil) {
		result.fail("incomplete", "missing_response_body", "上游未返回响应内容")
		return result
	}
	usage, respErr := adaptor.DoResponse(c, resp, m)
	if respErr != nil {
		result.failUpstream(&respErr.Error)
		return result
	}
	if usage == nil || usage.RequestIncomplete {
		result.fail("incomplete", "incomplete_response", "上游未返回完整响应")
		return result
	}
	result.message, err = parseTestResponse(mode, w.Body.Bytes())
	if err != nil {
		result.fail("incomplete", "invalid_response", "上游响应格式无效")
		return result
	}
	result.log.Outcome = "succeeded"
	return result
}

func TestChannel(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	channel, err := model.GetChannelById(id, true)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	result := testChannel(ctx, channel, c.Query("model"), "manual")
	milliseconds := result.log.ElapsedTime
	if result.err != nil {
		milliseconds = 0
	} else if milliseconds == 0 {
		// The list uses zero to mark failed tests.
		milliseconds = 1
	}
	if updateErr := channel.UpdateResponseTime(milliseconds); updateErr != nil {
		logger.SysError("failed to save channel test result: " + updateErr.Error())
		c.JSON(http.StatusOK, gin.H{"success": false, "message": "无法保存渠道测试结果"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":       result.err == nil,
		"message":       result.responseMessage(),
		"time":          float64(channel.ResponseTime) / 1000.0,
		"modelName":     result.log.ModelName,
		"test_time":     channel.TestTime,
		"response_time": channel.ResponseTime,
	})
}

var testAllChannelsLock sync.Mutex
var testAllChannelsRunning bool

func testChannels(ctx context.Context, notify bool, scope, source string) error {
	if config.RootUserEmail == "" {
		config.RootUserEmail = model.GetRootUserEmail()
	}
	testAllChannelsLock.Lock()
	if testAllChannelsRunning {
		testAllChannelsLock.Unlock()
		return errors.New("测试已在运行中")
	}
	channels, err := model.GetAllChannels(0, 0, scope)
	if err != nil {
		testAllChannelsLock.Unlock()
		return err
	}
	testAllChannelsRunning = true
	testAllChannelsLock.Unlock()
	disableThreshold := int64(config.ChannelDisableThreshold * 1000)
	if disableThreshold == 0 {
		disableThreshold = 10000000
	}
	go func() {
		for _, channel := range channels {
			isChannelEnabled := channel.Status == model.ChannelStatusEnabled
			result := testChannel(ctx, channel, "", source)
			milliseconds := result.log.ElapsedTime
			if isChannelEnabled && milliseconds > disableThreshold {
				reason := fmt.Sprintf("响应时间 %.2fs 超过阈值 %.2fs", float64(milliseconds)/1000.0, float64(disableThreshold)/1000.0)
				if config.AutomaticDisableChannelEnabled {
					monitor.DisableSlowChannel(ctx, channel.Id, channel.Name, reason, result.log.HTTPStatus)
				} else {
					_ = message.Notify(message.ByAll, fmt.Sprintf("渠道 %s （%d）测试超时", channel.Name, channel.Id), "", reason)
				}
			}
			if isChannelEnabled && monitor.ShouldDisableChannel(result.upstreamErr, result.log.HTTPStatus) {
				monitor.DisableChannelWithContext(ctx, channel.Id, channel.Name, result.upstreamErr, result.log.HTTPStatus)
			}
			if !isChannelEnabled && monitor.ShouldEnableChannel(result.err, result.upstreamErr) {
				monitor.EnableChannelWithContext(ctx, channel.Id, channel.Name, result.log.HTTPStatus)
			}
			if err := channel.UpdateResponseTime(milliseconds); err != nil {
				logger.SysError("failed to save channel test result: " + err.Error())
			}
			time.Sleep(config.RequestInterval)
		}
		testAllChannelsLock.Lock()
		testAllChannelsRunning = false
		testAllChannelsLock.Unlock()
		if notify {
			err := message.Notify(message.ByAll, "渠道测试完成", "", "渠道测试完成，如果没有收到禁用通知，说明所有渠道都正常")
			if err != nil {
				logger.SysError(fmt.Sprintf("failed to send email: %s", err.Error()))
			}
		}
	}()
	return nil
}

func TestChannels(c *gin.Context) {
	// The batch continues in the background after this HTTP request completes.
	ctx := helper.SetRequestID(context.Background(), helper.GetRequestID(c.Request.Context()))
	scope := c.Query("scope")
	if scope == "" {
		scope = "all"
	}
	err := testChannels(ctx, true, scope, "manual")
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func AutomaticallyTestChannels(frequency int) {
	ctx := context.Background()
	for {
		time.Sleep(time.Duration(frequency) * time.Minute)
		logger.SysLog("testing all channels")
		_ = testChannels(ctx, false, "all", "scheduled")
		logger.SysLog("channel test finished")
	}
}
