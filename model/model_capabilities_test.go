package model

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"jiewai-api/common/config"
	"jiewai-api/relay/channeltype"
)

func TestManagedModelCapabilityJSON(t *testing.T) {
	channel := Channel{Type: channeltype.Gemini, Config: `{"api_version":"v1beta"}`}
	const pro = "gemini-3.1-pro-preview"
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"omitted", `{}`, ``},
		{"clear", `{"capabilities":null}`, `null`},
		{"unknown", `{"capabilities":{}}`, `{"input_modalities":null,"output_modalities":null,"reasoning_efforts":null}`},
		{"explicit none", `{"capabilities":{"input_modalities":[],"reasoning_efforts":[],"translate_chat_reasoning":false}}`, `{"input_modalities":[],"output_modalities":null,"reasoning_efforts":[]}`},
		{"canonically ordered", `{"capabilities":{"input_modalities":["audio","image","text"],"output_modalities":["audio","text"],"reasoning_efforts":["max","high","minimal","low","xhigh","medium","none"],"translate_chat_reasoning":true}}`,
			`{"input_modalities":["text","image","audio"],"output_modalities":["text","audio"],"reasoning_efforts":["none","minimal","low","medium","high","xhigh","max"],"translate_chat_reasoning":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var update ManagedModelUpdate
			if err := json.Unmarshal([]byte(tc.body), &update); err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if update.Capabilities != nil {
					t.Fatalf("omitted capabilities were decoded as %s", update.Capabilities)
				}
				return
			}
			caps, err := parseModelCapabilities(update.Capabilities, &channel, pro)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := json.Marshal(caps); err != nil || string(got) != tc.want {
				t.Fatalf("capabilities encoded as %s (%v), want %s", got, err, tc.want)
			}
		})
	}

	for _, invalid := range []string{
		`[]`,
		`{"input_modalities":["video"]}`,
		`{"input_modalities":["image","image"]}`,
		`{"output_modalities":["TEXT"]}`,
		`{"output_modalities":[null]}`,
		`{"reasoning_efforts":"low"}`,
		`{"reasoning_efforts":["medium","medium"]}`,
		`{"reasoning_efforts":["high-plus"]}`,
		`{"translate_chat_reasoning":null}`,
		`{"translate_chat_reasoning":"true"}`,
		`{"translate_chat_reasoning":true}`,
		`{"translate_chat_reasoning":true,"reasoning_efforts":[]}`,
		`{"translate_chat_reasoning":true,"reasoning_efforts":["none","minimal","max"]}`,
	} {
		if _, err := parseModelCapabilities(json.RawMessage(invalid), &channel, pro); !errors.Is(err, ErrInvalidModelCapabilities) {
			t.Fatalf("parseModelCapabilities(%s) returned %v, want validation error", invalid, err)
		}
	}
}

func TestManagedModelCapabilityBindingAndVersion(t *testing.T) {
	const alias, sibling, pro, flash = "public-model", "other-model", "gemini-3.1-pro-preview", "gemini-3-flash-preview"
	mapping := encodeManagedModelMap(map[string]string{alias: pro, sibling: pro})
	prompt := "legacy prompt"
	channel := Channel{
		Id: 19, Type: channeltype.Gemini, Models: alias + "," + sibling, ModelMapping: &mapping,
		SystemPrompt: &prompt, Config: `{"api_version":"v1"}`,
	}
	lookup := func(channel *Channel, name string) ManagedModel {
		t.Helper()
		entries, err := channel.ManagedModels()
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.Name == name {
				return entry
			}
		}
		t.Fatalf("%q missing from managed models", name)
		return ManagedModel{}
	}

	legacy := lookup(&channel, alias)
	legacyHash := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf(`19/%d/true/"public-model"/"gemini-3.1-pro-preview"/false/"legacy prompt"`, channeltype.Gemini))))
	if legacy.Version != legacyHash || legacy.Capabilities != nil || !reflect.DeepEqual(legacy.ChatReasoningLevels, []string{"low", "medium", "high"}) {
		t.Fatalf("legacy alias changed: %+v", legacy)
	}
	state, err := channel.readManagedModels()
	if err != nil {
		t.Fatal(err)
	}
	current := state.entries()[alias]
	next := current
	next.Capabilities, err = parseModelCapabilities(json.RawMessage(`{"translate_chat_reasoning":true,"reasoning_efforts":["max","medium","minimal"],"output_modalities":[]}`), &channel, pro)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(state channelModelState) {
		encoded := state.encode()
		channel.Models, channel.DraftModels, channel.ModelMapping, channel.ModelSettingsJSON = encoded.active, encoded.drafts, &encoded.mapping, encoded.settings
	}
	state.replace(current, next)
	apply(state)
	declared := lookup(&channel, alias)
	if declared.Version == legacy.Version || !reflect.DeepEqual(declared.Capabilities, next.Capabilities) || declared.SystemPrompt != prompt {
		t.Fatalf("capabilities or legacy settings did not round trip: %+v", declared)
	}
	if got := channel.GetModelSettings(alias, ChannelConfig{}); got.SystemPrompt != prompt {
		t.Fatalf("routing settings lost the prompt: %+v", got)
	}
	reordered := declared
	reordered.Capabilities, err = parseModelCapabilities(json.RawMessage(`{"translate_chat_reasoning":true,"reasoning_efforts":["minimal","max","medium"],"output_modalities":[]}`), &channel, pro)
	if err != nil || !reflect.DeepEqual(reordered.Capabilities, declared.Capabilities) || channel.managedModelVersion(reordered) != declared.Version {
		t.Fatalf("reordering capability values changed the declaration: %+v (%v)", reordered.Capabilities, err)
	}
	if _, err := channel.expectedManagedModel(state.entries(), alias, legacy.Version); !errors.Is(err, ErrManagedModelConflict) {
		t.Fatalf("previous version accepted after setting capabilities: %v", err)
	}
	if got := channel.ChatReasoningTranslationLevels(alias); !reflect.DeepEqual(got, []string{"medium"}) {
		t.Fatalf("runtime allowed levels = %v, want only medium", got)
	}
	if lookup(&channel, sibling).Capabilities != nil || channel.ChatReasoningTranslationLevels(sibling) != nil {
		t.Fatal("declaration leaked to an alias with the same upstream")
	}
	otherChannel := channel
	otherChannel.Id, otherChannel.ModelSettingsJSON = 20, ""
	if lookup(&otherChannel, alias).Capabilities != nil || otherChannel.ChatReasoningTranslationLevels(alias) != nil {
		t.Fatal("declaration leaked between channels")
	}

	legacyEdit := channel
	remapped := encodeManagedModelMap(map[string]string{alias: flash, sibling: pro})
	legacyEdit.ModelMapping = &remapped
	if edited := lookup(&legacyEdit, alias); edited.Capabilities != nil || !reflect.DeepEqual(edited.ChatReasoningLevels, []string{"minimal", "low", "medium", "high"}) || legacyEdit.ChatReasoningTranslationLevels(alias) != nil {
		t.Fatalf("old declaration exposed after remapping: %+v", edited)
	}
	legacyEdit.ModelMapping, legacyEdit.Type = &mapping, channeltype.GeminiOpenAICompatible
	if edited := lookup(&legacyEdit, alias); edited.Capabilities != nil || edited.ChatReasoningLevels != nil || legacyEdit.ChatReasoningTranslationLevels(alias) != nil {
		t.Fatalf("old declaration exposed after provider change: %+v", edited)
	}
	legacyEdit = channel
	legacyEdit.Config = `{"api_version":"v1alpha"}`
	if edited := lookup(&legacyEdit, alias); edited.ChatReasoningLevels != nil || legacyEdit.ChatReasoningTranslationLevels(alias) != nil {
		t.Fatalf("unverified API version still exposes translation: %+v", edited)
	}

	// Reordering the channel allowlist does not affect the declaration or version.
	channel.Models = sibling + "," + alias
	if got := lookup(&channel, alias); got.Version != declared.Version {
		t.Fatalf("model reordering changed version: got %s, want %s", got.Version, declared.Version)
	}

	// Unpublishing and renaming keep intent for the same target, but a draft is not routable.
	state.replace(next, ManagedModel{Name: "renamed", Upstream: pro, ModelSettings: next.ModelSettings, Capabilities: next.Capabilities})
	apply(state)
	if draft := lookup(&channel, "renamed"); draft.Enabled || !reflect.DeepEqual(draft.Capabilities, next.Capabilities) || len(draft.ChatReasoningLevels) != 3 || channel.ChatReasoningTranslationLevels(draft.Name) != nil {
		t.Fatalf("declared capabilities were lost or routable on draft: %+v", draft)
	}
	draft := state.entries()["renamed"]
	state.replace(draft, ManagedModel{})
	apply(state)
	if _, ok := state.settings[draft.Name]; ok {
		t.Fatal("deletion left stored capabilities")
	}
}

func TestManagedModelCapabilityRequiresVerifiedGeminiChatRoute(t *testing.T) {
	previous := config.GeminiVersion
	config.GeminiVersion = "v1"
	t.Cleanup(func() { config.GeminiVersion = previous })
	const pro, flash = "gemini-3.1-pro-preview", "gemini-3-flash-preview"
	legacyVersion, unverified := "v1beta", "v1alpha"
	for _, tc := range []struct {
		name     string
		provider int
		upstream string
		config   string
		other    *string
		want     []string
	}{
		{"default version", channeltype.Gemini, pro, "", nil, []string{"low", "medium", "high"}},
		{"saved legacy version", channeltype.Gemini, flash, "", &legacyVersion, []string{"minimal", "low", "medium", "high"}},
		{"config version takes precedence", channeltype.Gemini, flash, `{"api_version":"v1beta"}`, &unverified, []string{"minimal", "low", "medium", "high"}},
		{"unverified configured version", channeltype.Gemini, pro, `{"api_version":"v1alpha"}`, &legacyVersion, nil},
		{"unverified legacy version", channeltype.Gemini, flash, "", &unverified, nil},
		{"other Gemini ID", channeltype.Gemini, pro + "-latest", "", nil, nil},
		{"Vertex", channeltype.VertextAI, flash, "", nil, nil},
		{"Gemini OpenAI-compatible", channeltype.GeminiOpenAICompatible, pro, "", nil, nil},
		{"OpenAI", channeltype.OpenAI, pro, "", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := Channel{Type: tc.provider, Models: tc.upstream, Config: tc.config, Other: tc.other}
			entries, err := channel.ManagedModels()
			if err != nil || len(entries) != 1 || !reflect.DeepEqual(entries[0].ChatReasoningLevels, tc.want) {
				t.Fatalf("managed entries = %+v (%v), want verified levels %v", entries, err, tc.want)
			}
			encodedEntry, err := json.Marshal(entries[0])
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(encodedEntry, &fields); err != nil || (fields["chat_reasoning_levels"] != nil) != (tc.want != nil) || fields["capabilities"] != nil {
				t.Fatalf("unexpected management response: %s (%v)", encodedEntry, err)
			}
			raw := json.RawMessage(`{"translate_chat_reasoning":true,"reasoning_efforts":["low"]}`)
			caps, err := parseModelCapabilities(raw, &channel, tc.upstream)
			if tc.want == nil {
				if !errors.Is(err, ErrInvalidModelCapabilities) {
					t.Fatalf("unverified route accepted opt-in: %v", err)
				}
			} else if err != nil || caps == nil || !caps.TranslateChatReasoning {
				t.Fatalf("verified route rejected opt-in: %v", err)
			}
		})
	}
}
