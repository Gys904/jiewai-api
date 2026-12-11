package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"jiewai-api/common"
	"jiewai-api/common/logger"
	"jiewai-api/model"
	"jiewai-api/relay"
	"jiewai-api/relay/adaptor/openai"
	billingratio "jiewai-api/relay/billing/ratio"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/meta"
	relaymodel "jiewai-api/relay/model"
)

func getImageRequest(c *gin.Context) (*relaymodel.ImageRequest, error) {
	imageRequest := &relaymodel.ImageRequest{}
	err := common.UnmarshalBodyReusable(c, imageRequest)
	if err != nil {
		return nil, err
	}
	if imageRequest.N == 0 {
		imageRequest.N = 1
	}
	if imageRequest.Size == "" {
		imageRequest.Size = "1024x1024"
	}
	if imageRequest.Model == "" {
		imageRequest.Model = "dall-e-2"
	}
	return imageRequest, nil
}

func validateImageRequest(request *relaymodel.ImageRequest, channelType int) *relaymodel.ErrorWithStatusCode {
	if request.Prompt == "" {
		return openai.ErrorWrapper(errors.New("prompt is required"), "prompt_missing", http.StatusBadRequest)
	}
	if sizes := billingratio.ImageSizes[request.Model]; sizes != nil && !slices.Contains(sizes, request.Size) {
		return openai.ErrorWrapper(errors.New("size not supported for this image model"), "size_not_supported", http.StatusBadRequest)
	}
	if max, ok := billingratio.ImagePromptLengthLimitations[request.Model]; ok && len(request.Prompt) > max {
		return openai.ErrorWrapper(errors.New("prompt is too long"), "prompt_too_long", http.StatusBadRequest)
	}
	if channelType == channeltype.Zhipu && request.N > 1 {
		return openai.ErrorWrapper(errors.New("Zhipu image generation supports only n=1"), "n_not_within_range", http.StatusBadRequest)
	}
	amounts, limited := billingratio.ImageGenerationAmounts[request.Model]
	if request.N < 1 || (limited && (request.N < amounts[0] || request.N > amounts[1])) {
		return openai.ErrorWrapper(errors.New("invalid value of n"), "n_not_within_range", http.StatusBadRequest)
	}
	return nil
}

func RelayImageHelper(c *gin.Context, _ int) (relayErr *relaymodel.ErrorWithStatusCode) {
	ctx := c.Request.Context()
	meta := meta.GetByContext(c)
	imageRequest, err := getImageRequest(c)
	if err != nil {
		logger.Errorf(ctx, "getImageRequest failed: %s", err.Error())
		return openai.ErrorWrapper(err, "invalid_image_request", http.StatusBadRequest)
	}

	meta.OriginModelName = imageRequest.Model
	mappedModel, isModelMapped := model.ResolveMappedModelName(imageRequest.Model, meta.ModelMapping)
	imageRequest.Model, meta.ActualModelName = mappedModel, mappedModel
	model.NoteRelayModel(ctx, mappedModel, false)
	if relayErr := validateImageRequest(imageRequest, meta.ChannelType); relayErr != nil {
		return relayErr
	}

	rates, _ := model.GetModelPriceRates(mappedModel, meta.ChannelType)
	quantity := int64(imageRequest.N)
	if meta.ChannelType == channeltype.Replicate {
		quantity = 1 // The Replicate adapter requests one image.
	}
	charge, relayErr := reserveUnitCharge(ctx, meta, rates.ImagePrice, rates.Version(), "image", quantity)
	if relayErr != nil {
		return relayErr
	}
	defer finishRelayCharge(c, c.Request, charge.Reservation, &relayErr)

	imageRequest.Model, _ = model.ResolveMappedModelName(mappedModel, billingratio.ImageOriginModelName)
	c.Set("response_format", imageRequest.ResponseFormat)

	adaptor := relay.GetAdaptor(meta.APIType)
	if adaptor == nil {
		return openai.ErrorWrapper(fmt.Errorf("invalid api type: %d", meta.APIType), "invalid_api_type", http.StatusBadRequest)
	}
	adaptor.Init(meta)

	var converted any
	switch meta.ChannelType {
	case channeltype.Zhipu, channeltype.Ali, channeltype.Replicate, channeltype.Baidu:
		converted, err = adaptor.ConvertImageRequest(imageRequest)
		if err != nil {
			return openai.ErrorWrapper(err, "convert_image_request_failed", http.StatusInternalServerError)
		}
	default:
		fillDefaults := isModelMapped || meta.ChannelType == channeltype.Azure
		if strings.HasPrefix(c.GetHeader("Content-Type"), "application/json") {
			converted, err = imageJSONFields(c, imageRequest, fillDefaults)
			if err != nil {
				return openai.ErrorWrapper(err, "invalid_image_request", http.StatusBadRequest)
			}
		} else if fillDefaults {
			converted = imageRequest
		}
	}
	var requestBody io.Reader = c.Request.Body
	if converted != nil {
		body, err := json.Marshal(converted)
		if err != nil {
			return openai.ErrorWrapper(err, "marshal_image_request_failed", http.StatusInternalServerError)
		}
		requestBody = bytes.NewReader(body)
	}

	if relayErr := dispatchCharge(c, meta, charge.Reservation); relayErr != nil {
		return relayErr
	}
	resp, err := adaptor.DoRequest(c, meta, requestBody)
	if err != nil {
		logger.Errorf(ctx, "DoRequest failed: %s", err.Error())
		return openai.ErrorWrapper(err, "do_request_failed", http.StatusInternalServerError)
	}
	if resp == nil || isErrorHappened(meta, resp) {
		return RelayErrorHandler(resp)
	}
	defer resp.Body.Close()
	responseErrors := len(c.Errors)
	if _, respErr := adaptor.DoResponse(c, resp, meta); respErr != nil {
		return respErr
	}
	if len(c.Errors) > responseErrors {
		return openai.ErrorWrapper(c.Errors[responseErrors].Err, "copy_response_body_failed", http.StatusInternalServerError)
	}
	charge.settle(ctx, meta)
	return nil
}

func imageJSONFields(c *gin.Context, request *relaymodel.ImageRequest, fillDefaults bool) (map[string]json.RawMessage, error) {
	body, err := common.GetRequestBody(c)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("expected a JSON request object")
	}

	// Forward the same model and count used for pricing, including when model was omitted.
	includeCount, includeSize := fillDefaults, fillDefaults
	for field := range fields {
		switch {
		case strings.EqualFold(field, "model"), strings.EqualFold(field, "prompt"):
			delete(fields, field)
		case strings.EqualFold(field, "n"):
			delete(fields, field)
			includeCount = true
		case strings.EqualFold(field, "size"):
			delete(fields, field)
			includeSize = true
		}
	}
	fields["model"], _ = json.Marshal(request.Model)
	fields["prompt"], _ = json.Marshal(request.Prompt)
	if includeCount {
		fields["n"], _ = json.Marshal(request.N)
	}
	if includeSize {
		fields["size"], _ = json.Marshal(request.Size)
	}
	return fields, nil
}
