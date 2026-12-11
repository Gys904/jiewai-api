package controller

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"jiewai-api/common"
	"jiewai-api/common/client"
	"jiewai-api/model"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/meta"
	relaymodel "jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

func RelayAudioHelper(c *gin.Context, relayMode int) (relayErr *relaymodel.ErrorWithStatusCode) {
	ctx := c.Request.Context()
	meta := meta.GetByContext(c)
	speech := relayMode == relaymode.AudioSpeech
	input, relayErr := prepareAudioRequest(c, meta, speech)
	if relayErr != nil {
		return relayErr
	}
	model.NoteRelayModel(ctx, meta.ActualModelName, false)

	rates, _ := model.GetModelPriceRates(meta.ActualModelName, meta.ChannelType)
	rate, unit, quantity := rates.TranscriptionPrice, "request", int64(1)
	if speech {
		rate, unit, quantity = rates.SpeechPrice, "million_characters", input.characters
	}
	charge, relayErr := reserveUnitCharge(ctx, meta, rate, rates.Version(), unit, quantity)
	if relayErr != nil {
		return relayErr
	}
	defer finishRelayCharge(c, c.Request, charge.Reservation, &relayErr)

	fullRequestURL := openai.GetFullRequestURL(meta.BaseURL, meta.RequestURLPath, meta.ChannelType)
	azureDeployment := meta.ChannelType == channeltype.Azure && (relayMode == relaymode.AudioTranscription || speech)
	if azureDeployment {
		action := "transcriptions"
		if speech {
			action = "speech"
		}
		fullRequestURL = fmt.Sprintf("%s/openai/deployments/%s/audio/%s?api-version=%s", meta.BaseURL,
			url.PathEscape(meta.ActualModelName), action, url.QueryEscape(meta.Config.APIVersion))
	}
	req, err := http.NewRequestWithContext(ctx, c.Request.Method, fullRequestURL, bytes.NewReader(input.body))
	if err != nil {
		return openai.ErrorWrapper(err, "new_request_failed", http.StatusInternalServerError)
	}
	if azureDeployment {
		req.Header.Set("api-key", meta.APIKey)
	} else {
		req.Header.Set("Authorization", c.Request.Header.Get("Authorization"))
	}
	req.Header.Set("Content-Type", input.contentType)
	req.Header.Set("Accept", c.Request.Header.Get("Accept"))

	if relayErr := dispatchCharge(c, meta, charge.Reservation); relayErr != nil {
		return relayErr
	}
	resp, err := client.HTTPClient.Do(req.WithContext(c.Request.Context()))
	if err != nil {
		return openai.ErrorWrapper(err, "do_request_failed", http.StatusInternalServerError)
	}
	if !speech {
		if relayErr := validateAudioTextResponse(resp, input.responseFormat); relayErr != nil {
			return relayErr
		}
	}
	if resp.StatusCode != http.StatusOK {
		return RelayErrorHandler(resp)
	}
	for k, v := range resp.Header {
		c.Writer.Header().Set(k, v[0])
	}
	c.Writer.WriteHeader(resp.StatusCode)
	_, err = io.Copy(c.Writer, resp.Body)
	closeErr := resp.Body.Close()
	if err != nil {
		return openai.ErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
	}
	if closeErr != nil {
		return openai.ErrorWrapper(closeErr, "close_response_body_failed", http.StatusInternalServerError)
	}
	charge.settle(ctx, meta)
	return nil
}

type audioRequest struct {
	body           []byte
	contentType    string
	responseFormat string
	characters     int64
}

func prepareAudioRequest(c *gin.Context, meta *meta.Meta, speech bool) (audioRequest, *relaymodel.ErrorWithStatusCode) {
	body, err := common.GetRequestBody(c)
	if err != nil {
		return audioRequest{}, openai.ErrorWrapper(err, "new_request_body_failed", http.StatusInternalServerError)
	}
	request := audioRequest{body: body, contentType: c.GetHeader("Content-Type"), responseFormat: "json"}
	mediaType, params, err := mime.ParseMediaType(request.contentType)
	if err != nil {
		return audioRequest{}, openai.ErrorWrapper(err, "invalid_audio_request", http.StatusBadRequest)
	}
	errorCode := "invalid_audio_request"
	switch mediaType {
	case "application/json":
		errorCode = "invalid_json"
		err = request.rewriteJSON(meta, speech)
	case "multipart/form-data":
		err = request.rewriteMultipart(meta, speech, params)
	case "application/x-www-form-urlencoded":
		err = request.rewriteForm(meta, speech)
	default:
		err = fmt.Errorf("unsupported audio content type %q", mediaType)
	}
	if err != nil {
		return audioRequest{}, openai.ErrorWrapper(err, errorCode, http.StatusBadRequest)
	}
	if request.characters > 4096 {
		return audioRequest{}, openai.ErrorWrapper(errors.New("input is too long (over 4096 characters)"), "text_too_long", http.StatusBadRequest)
	}
	return request, nil
}

func setAudioModel(meta *meta.Meta, requested string, speech bool) {
	if meta.OriginModelName == "" {
		meta.OriginModelName = requested
	}
	if meta.OriginModelName == "" && !speech {
		meta.OriginModelName = "whisper-1"
	}
	meta.ActualModelName, _ = model.ResolveMappedModelName(meta.OriginModelName, meta.ModelMapping)
}

func (request *audioRequest) rewriteJSON(meta *meta.Meta, speech bool) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(request.body, &fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("expected a JSON request object")
	}
	var requestedModel, input string
	if speech {
		var tts openai.TextToSpeechRequest
		if err := json.Unmarshal(request.body, &tts); err != nil {
			return err
		}
		requestedModel, input = tts.Model, tts.Input
		request.characters = int64(utf8.RuneCountInString(input))
	} else {
		var audio struct {
			Model          string `json:"model"`
			ResponseFormat string `json:"response_format"`
		}
		if err := json.Unmarshal(request.body, &audio); err != nil {
			return err
		}
		requestedModel = audio.Model
		if audio.ResponseFormat != "" {
			request.responseFormat = audio.ResponseFormat
		}
	}
	setAudioModel(meta, requestedModel, speech)

	// Keep one model and one metered input even if the client uses case aliases.
	var hasInput bool
	for field := range fields {
		switch {
		case strings.EqualFold(field, "model"):
			delete(fields, field)
		case speech && strings.EqualFold(field, "input"):
			delete(fields, field)
			hasInput = true
		}
	}
	fields["model"], _ = json.Marshal(meta.ActualModelName)
	if hasInput {
		fields["input"], _ = json.Marshal(input)
	}
	var err error
	request.body, err = json.Marshal(fields)
	return err
}

func (request *audioRequest) rewriteMultipart(meta *meta.Meta, speech bool, params map[string]string) error {
	reader := multipart.NewReader(bytes.NewReader(request.body), params["boundary"])
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	var requestedModel string
	var hasModel, hasInput, hasResponseFormat bool
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		disposition := part.Header.Values("Content-Disposition")
		if len(disposition) != 1 {
			return errors.New("expected one content disposition per audio form part")
		}
		partType, attributes, err := mime.ParseMediaType(disposition[0])
		name := attributes["name"]
		if err != nil || partType != "form-data" || name == "" {
			return errors.New("invalid content disposition for audio form part")
		}
		switch {
		case strings.EqualFold(name, "model"):
			if hasModel || part.FileName() != "" {
				return errors.New("expected a single model form field")
			}
			requestedModel, err = readAudioPart(part.Header, part)
			if err != nil {
				return err
			}
			hasModel = true
		case speech && strings.EqualFold(name, "input"):
			if hasInput || part.FileName() != "" {
				return errors.New("expected a single input form field")
			}
			input, err := readAudioPart(part.Header, part)
			if err != nil {
				return err
			}
			request.characters, hasInput = int64(utf8.RuneCountInString(input)), true
			if err := writer.WriteField("input", input); err != nil {
				return err
			}
		default:
			out, err := writer.CreatePart(part.Header)
			if err != nil {
				return err
			}
			if !speech && !hasResponseFormat && name == "response_format" && part.FileName() == "" {
				request.responseFormat, err = readAudioPart(part.Header, io.TeeReader(part, out))
				hasResponseFormat = true
			} else {
				_, err = io.Copy(out, part)
			}
			if err != nil {
				return err
			}
		}
	}
	setAudioModel(meta, requestedModel, speech)
	if err := writer.WriteField("model", meta.ActualModelName); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	params["boundary"] = writer.Boundary()
	request.body = body.Bytes()
	request.contentType = mime.FormatMediaType("multipart/form-data", params)
	return nil
}

func readAudioPart(header textproto.MIMEHeader, value io.Reader) (string, error) {
	if strings.EqualFold(header.Get("Content-Transfer-Encoding"), "quoted-printable") {
		value = quotedprintable.NewReader(value)
	}
	data, err := io.ReadAll(value)
	return string(data), err
}

func (request *audioRequest) rewriteForm(meta *meta.Meta, speech bool) error {
	fields, err := url.ParseQuery(string(request.body))
	if err != nil {
		return err
	}
	setAudioModel(meta, fields.Get("model"), speech)
	if fields.Has("response_format") {
		request.responseFormat = fields.Get("response_format")
	}
	var input []string
	for field, values := range fields {
		switch {
		case strings.EqualFold(field, "model"):
			delete(fields, field)
		case speech && strings.EqualFold(field, "input"):
			if len(input) != 0 || len(values) != 1 {
				return errors.New("expected a single input form field")
			}
			input = values
			delete(fields, field)
		}
	}
	if len(input) != 0 {
		request.characters = int64(utf8.RuneCountInString(input[0]))
		fields.Set("input", input[0])
	}
	fields.Set("model", meta.ActualModelName)
	request.body = []byte(fields.Encode())
	return nil
}

func validateAudioTextResponse(resp *http.Response, format string) *relaymodel.ErrorWithStatusCode {
	body, err := io.ReadAll(resp.Body)
	closeErr := resp.Body.Close()
	if err != nil {
		return openai.ErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	if closeErr != nil {
		return openai.ErrorWrapper(closeErr, "close_response_body_failed", http.StatusInternalServerError)
	}

	var openAIErr openai.SlimTextResponse
	if json.Unmarshal(body, &openAIErr) == nil && openAIErr.Error.Message != "" {
		return openai.ErrorWrapper(fmt.Errorf("type %s, code %v, message %s", openAIErr.Error.Type, openAIErr.Error.Code, openAIErr.Error.Message), "request_error", http.StatusInternalServerError)
	}
	switch format {
	case "json":
		err = json.Unmarshal(body, new(openai.WhisperJSONResponse))
	case "verbose_json":
		err = json.Unmarshal(body, new(openai.WhisperVerboseJSONResponse))
	case "srt", "vtt":
		scanner := bufio.NewScanner(bytes.NewReader(body))
		for scanner.Scan() {
		}
		err = scanner.Err()
	case "text":
	default:
		return openai.ErrorWrapper(errors.New("unexpected_response_format"), "unexpected_response_format", http.StatusInternalServerError)
	}
	if err != nil {
		if format == "json" || format == "verbose_json" {
			err = fmt.Errorf("unmarshal_response_body_failed err :%w", err)
		}
		return openai.ErrorWrapper(err, "get_text_from_body_err", http.StatusInternalServerError)
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return nil
}
