package controller

import (
	"fmt"
	"github.com/gin-gonic/gin"
	"jiewai-api/common/config"
	"jiewai-api/common/ctxkey"
	"jiewai-api/common/logger"
	"jiewai-api/model"
	relay "jiewai-api/relay"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/apitype"
	"jiewai-api/relay/channeltype"
	"jiewai-api/relay/meta"
	relaymodel "jiewai-api/relay/model"
	"net/http"
	"slices"
	"strings"
)

// https://platform.openai.com/docs/api-reference/models/list

type OpenAIModelPermission struct {
	Id                 string  `json:"id"`
	Object             string  `json:"object"`
	Created            int     `json:"created"`
	AllowCreateEngine  bool    `json:"allow_create_engine"`
	AllowSampling      bool    `json:"allow_sampling"`
	AllowLogprobs      bool    `json:"allow_logprobs"`
	AllowSearchIndices bool    `json:"allow_search_indices"`
	AllowView          bool    `json:"allow_view"`
	AllowFineTuning    bool    `json:"allow_fine_tuning"`
	Organization       string  `json:"organization"`
	Group              *string `json:"group"`
	IsBlocking         bool    `json:"is_blocking"`
}

type OpenAIModels struct {
	Id         string                  `json:"id"`
	Object     string                  `json:"object"`
	Created    int                     `json:"created"`
	OwnedBy    string                  `json:"owned_by"`
	Permission []OpenAIModelPermission `json:"permission"`
	Root       string                  `json:"root"`
	Parent     *string                 `json:"parent"`
}

var models []OpenAIModels
var modelsMap map[string]OpenAIModels
var channelId2Models map[int][]string

func init() {
	var permission []OpenAIModelPermission
	permission = append(permission, OpenAIModelPermission{
		Id:                 "modelperm-LwHkVFn8AcMItP432fKKDIKJ",
		Object:             "model_permission",
		Created:            1626777600,
		AllowCreateEngine:  true,
		AllowSampling:      true,
		AllowLogprobs:      true,
		AllowSearchIndices: false,
		AllowView:          true,
		AllowFineTuning:    false,
		Organization:       "*",
		Group:              nil,
		IsBlocking:         false,
	})
	// https://platform.openai.com/docs/models/model-endpoint-compatibility
	for i := 0; i < apitype.Dummy; i++ {
		if i == apitype.AIProxyLibrary {
			continue
		}
		adaptor := relay.GetAdaptor(i)
		channelName := adaptor.GetChannelName()
		modelNames := adaptor.GetModelList()
		for _, modelName := range modelNames {
			models = append(models, OpenAIModels{
				Id:         modelName,
				Object:     "model",
				Created:    1626777600,
				OwnedBy:    channelName,
				Permission: permission,
				Root:       modelName,
				Parent:     nil,
			})
		}
	}
	for _, channelType := range openai.CompatibleChannels {
		if channelType == channeltype.Azure {
			continue
		}
		channelName, channelModelList := openai.GetCompatibleChannelMeta(channelType)
		for _, modelName := range channelModelList {
			models = append(models, OpenAIModels{
				Id:         modelName,
				Object:     "model",
				Created:    1626777600,
				OwnedBy:    channelName,
				Permission: permission,
				Root:       modelName,
				Parent:     nil,
			})
		}
	}
	modelsMap = make(map[string]OpenAIModels)
	for _, model := range models {
		modelsMap[model.Id] = model
	}
	channelId2Models = make(map[int][]string)
	for i := 1; i < channeltype.Dummy; i++ {
		if !channeltype.IsValid(i) {
			continue
		}
		adaptor := relay.GetAdaptor(channeltype.ToAPIType(i))
		meta := &meta.Meta{
			ChannelType: i,
		}
		adaptor.Init(meta)
		channelId2Models[i] = adaptor.GetModelList()
	}
}

func GetModelCatalog(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	groups, err := model.ListModelCatalog(c.Request.Context())
	if err != nil {
		logger.Error(c.Request.Context(), "failed to load public model catalog")
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "无法加载模型广场，请稍后重试。"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true, "message": "",
		"data": gin.H{"currency": config.DisplayCurrencyLabel(), "groups": groups},
	})
}

func DashboardListModels(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    channelId2Models,
	})
}

func ListAllModels(c *gin.Context) {
	c.JSON(200, gin.H{
		"object": "list",
		"data":   models,
	})
}

func relayModelNames(c *gin.Context) []string {
	group, err := model.CacheGetUserGroup(c.GetInt(ctxkey.Id))
	if err != nil {
		return nil
	}
	names, _ := model.CacheGetGroupModels(c.Request.Context(), group)
	allowed := c.GetString(ctxkey.AvailableModels)
	if allowed == "" {
		return names
	}
	allowedNames := make(map[string]bool)
	for _, name := range strings.Split(allowed, ",") {
		allowedNames[name] = true
	}
	available := make([]string, 0, len(names))
	for _, name := range names {
		if allowedNames[name] {
			available = append(available, name)
		}
	}
	return available
}

func ListModels(c *gin.Context) {
	modelSet := make(map[string]bool)
	for _, name := range relayModelNames(c) {
		modelSet[name] = true
	}
	availableOpenAIModels := make([]OpenAIModels, 0)
	for _, model := range models {
		if _, ok := modelSet[model.Id]; ok {
			modelSet[model.Id] = false
			availableOpenAIModels = append(availableOpenAIModels, model)
		}
	}
	for name, unlisted := range modelSet {
		if unlisted {
			availableOpenAIModels = append(availableOpenAIModels, openAIModelInfo(name))
		}
	}
	c.JSON(200, gin.H{
		"object": "list",
		"data":   availableOpenAIModels,
	})
}

func openAIModelInfo(name string) OpenAIModels {
	if info, ok := modelsMap[name]; ok {
		return info
	}
	return OpenAIModels{Id: name, Object: "model", Created: 1626777600, OwnedBy: "custom", Root: name}
}

func RetrieveModel(c *gin.Context) {
	name := c.Param("model")
	if slices.Contains(relayModelNames(c), name) {
		c.JSON(http.StatusOK, openAIModelInfo(name))
		return
	}
	c.JSON(http.StatusOK, gin.H{"error": relaymodel.Error{
		Message: fmt.Sprintf("The model '%s' does not exist", name),
		Type:    "invalid_request_error",
		Param:   "model",
		Code:    "model_not_found",
	}})
}
