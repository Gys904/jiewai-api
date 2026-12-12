package controller

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/ctxkey"
	"jiewai-api/model"
)

var (
	errInvalidTokenModelScope   = errors.New("无效的令牌模型权限设置")
	errUnavailableTokenModel    = errors.New("包含不可用的模型，请刷新后重试")
	errUnavailableTokenGroup    = errors.New("包含不可用的模型分组，请刷新后重试")
	errTokenModelPreviewChanged = errors.New("模型分组可用模型已变更，请刷新后重新确认")
	errTokenModelOptions        = errors.New("无法读取可用模型，请稍后重试")
)

// optionalTokenScopeField distinguishes an omitted field from an explicit null.
type optionalTokenScopeField[T any] struct {
	present bool
	value   T
}

func (f *optionalTokenScopeField[T]) UnmarshalJSON(data []byte) error {
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	f.present, f.value = true, value
	return nil
}

type tokenModelScopeEdit struct {
	mode     string
	models   *string
	groupIDs []int
	names    []string // selected aliases, or the expected group projection
}

func (request tokenWriteRequest) parseModelScope() (tokenModelScopeEdit, error) {
	if !request.ModelScope.present {
		if request.ModelGroupIDs.present || request.ExpectedModels.present {
			return tokenModelScopeEdit{}, errInvalidTokenModelScope
		}
		if request.Models.present {
			return tokenModelScopeEdit{mode: "legacy", models: request.Models.value}, nil
		}
		return tokenModelScopeEdit{}, nil
	}

	switch request.ModelScope.value {
	case "all":
		if !request.Models.present && !request.ModelGroupIDs.present && !request.ExpectedModels.present {
			return tokenModelScopeEdit{mode: "all"}, nil
		}
	case "groups":
		if request.Models.present || !validTokenScopeNames(request.ExpectedModels.value) {
			break
		}
		ids := slices.Clone(request.ModelGroupIDs.value)
		sort.Ints(ids)
		for i, id := range ids {
			if id <= 0 || i > 0 && ids[i-1] == id {
				return tokenModelScopeEdit{}, errInvalidTokenModelScope
			}
		}
		if len(ids) != 0 {
			return tokenModelScopeEdit{mode: "groups", groupIDs: ids, names: request.ExpectedModels.value}, nil
		}
	case "models":
		if request.ModelGroupIDs.present || request.ExpectedModels.present || request.Models.value == nil {
			break
		}
		names := strings.Split(*request.Models.value, ",")
		if validTokenScopeNames(names) {
			return tokenModelScopeEdit{mode: "models", models: request.Models.value, names: names}, nil
		}
	}
	return tokenModelScopeEdit{}, errInvalidTokenModelScope
}

func validTokenScopeAlias(name string) bool {
	return strings.TrimSpace(name) != "" && !strings.Contains(name, ",")
}

func validTokenScopeNames(names []string) bool {
	for _, name := range names {
		if !validTokenScopeAlias(name) {
			return false
		}
	}
	return len(names) != 0
}

func tokenModelSet(names []string) map[string]struct{} {
	set := make(map[string]struct{}, len(names))
	for _, name := range names {
		set[name] = struct{}{}
	}
	return set
}

// apply returns whether both scope columns should be written. An unrelated edit
// must not write back the scope values from a potentially stale token read.
func (edit tokenModelScopeEdit) apply(ctx context.Context, token *model.Token) (bool, error) {
	switch edit.mode {
	case "":
		return false, nil
	case "all":
		return setTokenModelScope(token, nil, nil), nil
	case "legacy":
		// Older clients may echo the saved CSV while editing other token fields.
		if edit.models != nil && *edit.models != "" && sameTokenModels(token.Models, edit.models) {
			return false, nil
		}
		return setTokenModelScope(token, edit.models, nil), nil
	case "groups":
		return edit.applyGroups(ctx, token)
	case "models":
		newNames := tokenModelSet(edit.names)
		if token.Models != nil {
			for _, name := range strings.Split(*token.Models, ",") {
				delete(newNames, name)
			}
		}
		if len(newNames) != 0 {
			available, err := tokenAvailableModels(ctx, token.UserId)
			if err != nil {
				return false, err
			}
			for _, name := range available {
				delete(newNames, name)
			}
			if len(newNames) != 0 {
				return false, errUnavailableTokenModel
			}
		}
		return setTokenModelScope(token, edit.models, nil), nil
	default:
		return false, errInvalidTokenModelScope
	}
}

func (edit tokenModelScopeEdit) applyGroups(ctx context.Context, token *model.Token) (bool, error) {
	// Resubmitting the same selected groups is not a request to refresh the saved snapshot.
	if token.Models != nil && *token.Models != "" {
		previousIDs := slices.Clone(token.ModelGroupIDs)
		sort.Ints(previousIDs)
		if slices.Equal(previousIDs, edit.groupIDs) {
			return false, nil
		}
	}

	options, err := listTokenModelOptions(ctx, token.UserId)
	if err != nil {
		return false, err
	}
	groups := make(map[int][]string, len(options.Groups))
	for _, group := range options.Groups {
		groups[group.ID] = group.ModelNames
	}
	resolved := make(map[string]struct{})
	for _, id := range edit.groupIDs {
		names := groups[id]
		if len(names) == 0 {
			return false, errUnavailableTokenGroup
		}
		for _, name := range names {
			resolved[name] = struct{}{}
		}
	}
	if !maps.Equal(resolved, tokenModelSet(edit.names)) {
		return false, errTokenModelPreviewChanged
	}
	names := make([]string, 0, len(resolved))
	for name := range resolved {
		names = append(names, name)
	}
	sort.Strings(names)
	csv := strings.Join(names, ",")
	return setTokenModelScope(token, &csv, edit.groupIDs), nil
}

func sameTokenModels(a, b *string) bool {
	return a == b || a != nil && b != nil && *a == *b
}

func setTokenModelScope(token *model.Token, models *string, groupIDs []int) bool {
	if sameTokenModels(token.Models, models) && slices.Equal(token.ModelGroupIDs, groupIDs) {
		return false
	}
	token.Models, token.ModelGroupIDs = models, groupIDs
	return true
}

type tokenModelOptions struct {
	Models []string                `json:"models"`
	Groups []tokenModelGroupOption `json:"groups"`
}

type tokenModelGroupOption struct {
	ID         int      `json:"id"`
	Name       string   `json:"name"`
	ModelNames []string `json:"model_names"`
}

func tokenAvailableModels(ctx context.Context, userID int) ([]string, error) {
	group, err := model.GetUserGroup(userID)
	if err != nil {
		return nil, errTokenModelOptions
	}
	models, err := model.GetGroupModels(ctx, group)
	if err != nil {
		return nil, errTokenModelOptions
	}
	available := make([]string, 0, len(models))
	for _, name := range models {
		if validTokenScopeAlias(name) {
			available = append(available, name)
		}
	}
	return available, nil
}

// listTokenModelOptions is shared by the picker and group snapshot validation.
func listTokenModelOptions(ctx context.Context, userID int) (tokenModelOptions, error) {
	models, err := tokenAvailableModels(ctx, userID)
	if err != nil {
		return tokenModelOptions{}, err
	}
	options := tokenModelOptions{Models: models, Groups: []tokenModelGroupOption{}}
	if len(models) == 0 {
		return options, nil
	}
	groups, err := model.ListModelGroups(ctx)
	if err != nil {
		return tokenModelOptions{}, errTokenModelOptions
	}
	available := tokenModelSet(models)
	for _, group := range groups {
		names := make([]string, 0, len(group.ModelNames))
		for _, name := range group.ModelNames {
			if _, ok := available[name]; ok {
				names = append(names, name)
			}
		}
		if len(names) != 0 {
			options.Groups = append(options.Groups, tokenModelGroupOption{ID: group.Id, Name: group.Name, ModelNames: names})
		}
	}
	return options, nil
}

func GetTokenModelOptions(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	options, err := listTokenModelOptions(c.Request.Context(), c.GetInt(ctxkey.Id))
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": options})
}
