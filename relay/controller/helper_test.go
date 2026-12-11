package controller

import (
	"encoding/json"
	"testing"

	"jiewai-api/common/config"
	"jiewai-api/relay/adaptor/openai"
	relaymodel "jiewai-api/relay/model"
	"jiewai-api/relay/relaymode"
)

func TestGetPromptTokensBatchInput(t *testing.T) {
	saved := config.ApproximateTokenEnabled
	config.ApproximateTokenEnabled = true
	t.Cleanup(func() { config.ApproximateTokenEnabled = saved })

	var request relaymodel.GeneralOpenAIRequest
	if err := json.Unmarshal([]byte(`{"model":"test-model","input":["hello",123,["nested text"],null,{"text":"ignored text"},"world"]}`), &request); err != nil {
		t.Fatal(err)
	}
	want := openai.CountTokenText("hello", request.Model) + openai.CountTokenText("world", request.Model)
	for _, tc := range []struct {
		name  string
		input any
	}{
		{"decoded JSON array", request.Input},
		{"typed string slice", []string{"hello", "world"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request.Input = tc.input
			for _, mode := range []int{relaymode.Embeddings, relaymode.Moderations} {
				if got := getPromptTokens(&request, mode); got != want {
					t.Errorf("getPromptTokens for mode %d = %d, want %d", mode, got, want)
				}
			}
		})
	}
}
