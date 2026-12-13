package model

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"gorm.io/gorm"

	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/relay/channeltype"
)

func TestChannelUpdateTypeRequiresEnabledModelPrices(t *testing.T) {
	db := useChannelMetadataTestDB(t)
	const source, target = channeltype.OpenAI, channeltype.Anthropic
	const alias, upstream, direct = "public-model", "upstream-model", "direct-model"
	// An existing channel can have enabled aliases even before prices are configured.
	mapping := `{"public-model":"upstream-model","direct-model":""}`
	channel := Channel{
		Type: source, Name: "old channel", Group: "old-group", Models: direct + "," + alias,
		ModelMapping: &mapping, DraftModels: `{"draft":"draft-upstream"}`,
	}
	if err := channel.Insert(); err != nil {
		t.Fatal(err)
	}
	for _, unchangedType := range []int{channeltype.Unknown, source} {
		patch := Channel{Id: channel.Id, Type: unchangedType, Name: "renamed channel"}
		if err := patch.Update(); err != nil || patch.Type != source || patch.Name != "renamed channel" {
			t.Fatalf("unchanged type %d did not allow a metadata edit: %v", unchangedType, err)
		}
	}

	const price = `{"input_price":0,"output_price":0}`
	// Neither the upstream's source price nor the public alias's destination price suffices.
	initialPrices := fmt.Sprintf(`%q:%s,%q:%s,%q:%s`, modelPriceKey(upstream, source), price,
		modelPriceKey(alias, target), price, modelPriceKey(direct, target), price)
	if err := db.Create(&Option{Key: modelPricesOption, Value: "{" + initialPrices + "}"}).Error; err != nil {
		t.Fatal(err)
	}
	readAbilities := func() []Ability {
		t.Helper()
		var abilities []Ability
		if err := db.Where("channel_id = ?", channel.Id).Order("model").Find(&abilities).Error; err != nil {
			t.Fatal(err)
		}
		return abilities
	}
	before, err := GetChannelById(channel.Id, true)
	if err != nil {
		t.Fatal(err)
	}
	beforeAbilities := readAbilities()
	if len(beforeAbilities) != 2 {
		t.Fatalf("expected two original abilities, got %d", len(beforeAbilities))
	}
	patch := Channel{Id: channel.Id, Type: target, Name: "new channel", Group: "new-group"}
	if err := patch.Update(); !errors.Is(err, ErrChannelTypePriceRequired) {
		t.Fatalf("type switch with missing destination price returned %v", err)
	}
	if after, err := GetChannelById(channel.Id, true); err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("rejected switch changed persisted channel metadata or models: %v", err)
	}
	if got := readAbilities(); !reflect.DeepEqual(got, beforeAbilities) {
		t.Fatalf("rejected switch changed abilities: %+v", got)
	}

	prices := fmt.Sprintf(`{%s,%q:%s}`, initialPrices, modelPriceKey(upstream, target), price)
	if err := db.Model(&Option{}).Where(&Option{Key: modelPricesOption}).Update("value", prices).Error; err != nil {
		t.Fatal(err)
	}
	if err := patch.Update(); err != nil {
		t.Fatalf("type switch with all enabled models priced failed: %v", err)
	}
	if patch.Type != target || patch.Name != "new channel" || patch.Group != "new-group" ||
		patch.Models != before.Models || patch.DraftModels != before.DraftModels || !reflect.DeepEqual(patch.ModelMapping, before.ModelMapping) {
		t.Fatalf("priced switch failed to preserve model bindings and apply metadata: %+v", patch)
	}
	if got := readAbilities(); len(got) != 2 || got[0].Group != patch.Group || got[1].Group != patch.Group ||
		!got[0].Enabled || !got[1].Enabled || got[0].Model != direct || got[1].Model != alias {
		t.Fatalf("priced switch did not rebuild the enabled abilities in the new group: %+v", got)
	}

	proxy := Channel{Id: channel.Id, Type: channeltype.Proxy}
	if err := proxy.Update(); err != nil || proxy.Type != channeltype.Proxy {
		t.Fatalf("switch to Proxy should not require destination prices: %v", err)
	}
}

func TestChannelUpdateTypeWithoutEnabledModels(t *testing.T) {
	useChannelMetadataTestDB(t)
	channel := Channel{Type: channeltype.OpenAI}
	if err := channel.Insert(); err != nil {
		t.Fatal(err)
	}
	patch := Channel{Id: channel.Id, Type: channeltype.Anthropic}
	if err := patch.Update(); err != nil || patch.Type != channeltype.Anthropic {
		t.Fatalf("type switch on empty channel failed: %v", err)
	}
	if err := ImportManagedModels(context.Background(), channel.Id, []ManagedModelInput{{Name: "draft", Upstream: "draft-upstream"}}); err != nil {
		t.Fatal(err)
	}
	patch = Channel{Id: channel.Id, Type: channeltype.OpenAI}
	if err := patch.Update(); err != nil || patch.Type != channeltype.OpenAI || patch.Models != "" || patch.DraftModels != `{"draft":"draft-upstream"}` {
		t.Fatalf("type switch on draft-only channel failed or changed the models: %+v (%v)", patch, err)
	}
}

func TestChannelExactPrefixBaseURLWrites(t *testing.T) {
	useChannelMetadataTestDB(t)
	for _, tc := range []struct {
		name       string
		kind       int
		defaultErr error
	}{
		{"OpenAI compatible", channeltype.OpenAICompatible, ErrInvalidChannelBaseURL},
		{"Gemini compatible", channeltype.GeminiOpenAICompatible, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const validURL = "http://upstream.test/tenant%3Fname/v1/"
			padded := " " + validURL + " "
			channel := Channel{Type: tc.kind, BaseURL: &padded}
			if err := channel.Insert(); err != nil || channel.GetBaseURL() != validURL {
				t.Fatalf("valid exact prefix did not save as %q: %v", validURL, err)
			}
			for _, invalid := range []string{
				"https://upstream.test/v1?token=fixture", "https://upstream.test/v1?",
				"https://upstream.test/v1#fragment", "https://upstream.test/v1#",
				"https://user@upstream.test/v1", "ftp://upstream.test/v1", "http:///v1",
			} {
				create := Channel{Type: tc.kind, BaseURL: &invalid}
				if err := create.Insert(); !errors.Is(err, ErrInvalidChannelBaseURL) {
					t.Errorf("insert with invalid Base URL %q returned %v", invalid, err)
				}
				update := Channel{Id: channel.Id, BaseURL: &invalid}
				if err := update.Update(); !errors.Is(err, ErrInvalidChannelBaseURL) {
					t.Errorf("update with invalid Base URL %q returned %v", invalid, err)
				}
			}
			if saved, err := GetChannelById(channel.Id, true); err != nil || saved.GetBaseURL() != validURL {
				t.Fatalf("rejected edits changed the saved prefix: %v", err)
			}
			defaultChannel := Channel{Type: tc.kind}
			if err := defaultChannel.Insert(); !errors.Is(err, tc.defaultErr) || defaultChannel.GetBaseURL() != "" {
				t.Fatalf("omitting the prefix returned %v, want %v and no stored default", err, tc.defaultErr)
			}
			empty := ""
			patch := Channel{Id: channel.Id, BaseURL: &empty}
			if err := patch.Update(); !errors.Is(err, tc.defaultErr) || patch.GetBaseURL() != "" {
				t.Fatalf("clearing the prefix returned %v, want %v and no stored default", err, tc.defaultErr)
			}
		})
	}
}

func TestChannelUpdateTypeValidatesRetainedPrefixBaseURL(t *testing.T) {
	useChannelMetadataTestDB(t)
	for _, target := range []int{channeltype.OpenAICompatible, channeltype.GeminiOpenAICompatible} {
		t.Run(fmt.Sprint(target), func(t *testing.T) {
			retained := "wss://upstream.test/v1"
			channel := Channel{Type: channeltype.Xunfei, BaseURL: &retained}
			if err := channel.Insert(); err != nil || channel.GetBaseURL() != retained {
				t.Fatalf("existing provider's non-HTTP protocol was rejected: %v", err)
			}
			patch := Channel{Id: channel.Id, Type: target}
			if err := patch.Update(); !errors.Is(err, ErrInvalidChannelBaseURL) {
				t.Fatalf("switch retained an invalid prefix: %v", err)
			}
			if saved, err := GetChannelById(channel.Id, true); err != nil || saved.Type != channel.Type || saved.GetBaseURL() != retained {
				t.Fatalf("rejected switch altered the channel: %v", err)
			}

			const validURL = "https://upstream.test/custom-prefix"
			padded := " " + validURL + " "
			setBase := Channel{Id: channel.Id, BaseURL: &padded}
			if err := setBase.Update(); err != nil || setBase.GetBaseURL() != padded {
				t.Fatalf("Base URL for the original provider failed to round trip: %v", err)
			}
			if err := patch.Update(); err != nil || patch.Type != target || patch.GetBaseURL() != validURL {
				t.Fatalf("switch with valid retained Base URL failed: %v", err)
			}
		})
	}
}

func useChannelMetadataTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := openLedgerTestDB(t, filepath.ToSlash(filepath.Join(t.TempDir(), "channels.sqlite")))
	previousDB, previousRedis, previousCache := DB, common.RedisEnabled, config.MemoryCacheEnabled
	DB, common.RedisEnabled, config.MemoryCacheEnabled = db, false, false
	t.Cleanup(func() {
		DB, common.RedisEnabled, config.MemoryCacheEnabled = previousDB, previousRedis, previousCache
		if err := closeDB(db); err != nil {
			t.Error(err)
		}
	})
	if err := db.AutoMigrate(&Channel{}, &Ability{}, &Option{}); err != nil {
		t.Fatal(err)
	}
	return db
}
