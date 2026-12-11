package model

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"testing"

	"gorm.io/gorm"

	"jiewai-api/relay/channeltype"
)

func TestContextPriceTiersMergeAndVersion(t *testing.T) {
	const name = "context-model"
	db := newModelPriceTestDB(t, Channel{Type: channeltype.OpenAI, Models: name})
	key := modelPriceKey(name, channeltype.OpenAI)
	legacyKey := modelPriceKey("legacy-fixed", channeltype.OpenAI)
	const legacyBase = `{"input_price":2,"output_price":3,"cache":{"read_price":1},"fast":{"input_price":4,"cache":{"read_price":0}}}`
	const legacyFixed = `{"request_price":0}`
	legacy := fmt.Sprintf(`{%q:%s,%q:%s}`, key, legacyBase, legacyKey, legacyFixed)
	if err := db.Create(&Option{Key: modelTokenPricesOption, Value: legacy}).Error; err != nil {
		t.Fatal(err)
	}
	put := func(prices ModelPriceRates, version string) ModelPrice {
		t.Helper()
		row, err := updateModelPrice(db, ModelPrice{ModelName: name, ChannelType: channeltype.OpenAI, ModelPriceRates: prices}, &version, 0)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}

	zero, one, two, three := 0.0, 1.0, 2.0, 3.0
	tiers := []ContextPriceTier{
		{MinInputTokens: 100, InputPrice: &zero, Cache: &CachePrices{WritePrice: &one}, Fast: &FastPrices{OutputPrice: &zero, Cache: &CachePrices{LongWritePrice: &two}}},
		{MinInputTokens: maxContextInputTokens, OutputPrice: &three},
	}
	legacyVersion := fmt.Sprintf("%x", sha256.Sum256([]byte(legacyBase)))
	added := put(ModelPriceRates{ContextTiers: tiers}, legacyVersion)
	if !added.SupportsContextPricing || added.Version == legacyVersion || !reflect.DeepEqual(added.ContextTiers, tiers) {
		t.Fatalf("interval-only save lost tier data or version: %+v", added)
	}
	if got := (ModelPriceRates{TokenPrices: added.TokenPrices}).Version(); got != legacyVersion {
		t.Fatalf("interval-only save changed the legacy token prices: %+v", added.TokenPrices)
	}
	stale := ModelPrice{ModelName: name, ChannelType: channeltype.OpenAI, ModelPriceRates: ModelPriceRates{ImagePrice: &zero}}
	if _, err := updateModelPrice(db, stale, &legacyVersion, 0); !errors.Is(err, ErrModelPriceChanged) {
		t.Fatalf("stale media edit returned %v, want version conflict", err)
	}

	media := put(ModelPriceRates{ImagePrice: &zero, SpeechPrice: &one, TranscriptionPrice: &two}, added.Version)
	if !reflect.DeepEqual(media.ContextTiers, tiers) || !reflect.DeepEqual(media.TokenPrices, added.TokenPrices) {
		t.Fatalf("media save changed text pricing: %+v", media)
	}
	request := put(ModelPriceRates{TokenPrices: TokenPrices{RequestPrice: &one, Fast: &FastPrices{RequestPrice: &zero}}}, media.Version)
	wantRequest := TokenPrices{InputPrice: &two, OutputPrice: &three, RequestPrice: &one, Fast: &FastPrices{RequestPrice: &zero}}
	if !reflect.DeepEqual(request.ContextTiers, tiers) || !reflect.DeepEqual(request.TokenPrices, wantRequest) {
		t.Fatalf("request pricing save lost dormant rates: %+v", request)
	}
	nextBase := TokenPrices{InputPrice: &three, OutputPrice: &zero}
	token := put(ModelPriceRates{TokenPrices: nextBase}, request.Version)
	if !reflect.DeepEqual(token.ContextTiers, tiers) || !reflect.DeepEqual(token.TokenPrices, nextBase) {
		t.Fatalf("token pricing save lost dormant cache and Fast rates: %+v", token)
	}

	replacement := []ContextPriceTier{{MinInputTokens: 150, OutputPrice: &zero}}
	replaced := put(ModelPriceRates{ContextTiers: replacement}, token.Version)
	stored, err := readConfiguredModelPrices(db)
	if err != nil {
		t.Fatal(err)
	}
	if got := stored[key]; got.Version() != replaced.Version || !reflect.DeepEqual(got.ContextTiers, replacement) {
		t.Fatalf("stored interval replacement = %+v", got)
	}
	if live, ok := GetModelPriceRates(name, channeltype.OpenAI); !ok || !reflect.DeepEqual(live, stored[key]) {
		t.Fatalf("published pricing = %+v, want %+v", live, stored[key])
	}
	if got, want := stored[legacyKey].Version(), fmt.Sprintf("%x", sha256.Sum256([]byte(legacyFixed))); got != want {
		t.Fatalf("the unrelated legacy price version is %q, want %q", got, want)
	}

	cleared := put(ModelPriceRates{ContextTiers: []ContextPriceTier{}}, replaced.Version)
	const baseAfterClear = `{"input_price":3,"output_price":0,"image_price":0,"speech_price":1,"transcription_price":2}`
	data, err := json.Marshal(cleared.ModelPriceRates)
	if err != nil || string(data) != baseAfterClear || cleared.ContextTiers != nil {
		t.Fatalf("clear produced %s with intervals %+v and error %v", data, cleared.ContextTiers, err)
	}
	if want := fmt.Sprintf("%x", sha256.Sum256([]byte(baseAfterClear))); cleared.Version != want {
		t.Fatalf("cleared price version = %q, want canonical version %q", cleared.Version, want)
	}
}

func TestContextPriceTiersRejectInvalidUpdates(t *testing.T) {
	db := newModelPriceTestDB(t,
		Channel{Type: channeltype.OpenAI, Models: "openai-model"},
		Channel{Type: channeltype.Gemini, Models: "gemini-model"},
		Channel{Type: channeltype.VertextAI, Models: "claude-on-vertex"},
		Channel{Type: channeltype.AwsClaude, Models: "aws-model"},
	)
	zero, two, minus := 0.0, 2.0, -1.0
	nan, infinity := math.NaN(), math.Inf(1)
	base := TokenPrices{InputPrice: &zero, OutputPrice: &two}
	for _, tc := range []struct {
		name        string
		model       string
		channelType int
		base        TokenPrices
		tiers       []ContextPriceTier
		want        error
	}{
		{"missing base", "openai-model", channeltype.OpenAI, TokenPrices{}, []ContextPriceTier{{MinInputTokens: 1, InputPrice: &zero, OutputPrice: &two}}, ErrInvalidModelPrice},
		{"request price without base", "openai-model", channeltype.OpenAI, TokenPrices{RequestPrice: &zero}, []ContextPriceTier{{MinInputTokens: 1}}, ErrInvalidModelPrice},
		{"invalid threshold", "openai-model", channeltype.OpenAI, base, []ContextPriceTier{{MinInputTokens: 0}}, ErrInvalidModelPrice},
		{"unsafe threshold", "openai-model", channeltype.OpenAI, base, []ContextPriceTier{{MinInputTokens: maxContextInputTokens + 1}}, ErrInvalidModelPrice},
		{"unordered thresholds", "openai-model", channeltype.OpenAI, base, []ContextPriceTier{{MinInputTokens: 2}, {MinInputTokens: 1}}, ErrInvalidModelPrice},
		{"duplicate thresholds", "openai-model", channeltype.OpenAI, base, []ContextPriceTier{{MinInputTokens: 1}, {MinInputTokens: 1}}, ErrInvalidModelPrice},
		{"negative cache rate", "openai-model", channeltype.OpenAI, base, []ContextPriceTier{{MinInputTokens: 1, Cache: &CachePrices{ReadPrice: &minus}}}, ErrInvalidModelPrice},
		{"NaN input rate", "openai-model", channeltype.OpenAI, base, []ContextPriceTier{{MinInputTokens: 1, InputPrice: &nan}}, ErrInvalidModelPrice},
		{"infinite Fast output rate", "openai-model", channeltype.OpenAI, base, []ContextPriceTier{{MinInputTokens: 1, Fast: &FastPrices{OutputPrice: &infinity}}}, ErrInvalidModelPrice},
		{"Fast request rate", "openai-model", channeltype.OpenAI, base, []ContextPriceTier{{MinInputTokens: 1, Fast: &FastPrices{RequestPrice: &zero}}}, ErrInvalidModelPrice},
		{"unsupported Fast", "gemini-model", channeltype.Gemini, base, []ContextPriceTier{{MinInputTokens: 1, Fast: &FastPrices{InputPrice: &zero}}}, ErrUnsupportedPricing},
		{"unsupported write bucket", "gemini-model", channeltype.Gemini, base, []ContextPriceTier{{MinInputTokens: 1, Cache: &CachePrices{WritePrice: &zero}}}, ErrUnsupportedPricing},
		{"unsupported cache", "claude-on-vertex", channeltype.VertextAI, base, []ContextPriceTier{{MinInputTokens: 1, Cache: &CachePrices{ReadPrice: &zero}}}, ErrUnsupportedPricing},
		{"unsupported channel", "aws-model", channeltype.AwsClaude, base, []ContextPriceTier{{MinInputTokens: 1}}, ErrUnsupportedPricing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := ModelPrice{ModelName: tc.model, ChannelType: tc.channelType, ModelPriceRates: ModelPriceRates{TokenPrices: tc.base, ContextTiers: tc.tiers}}
			if _, err := updateModelPrice(db, row, nil, 0); !errors.Is(err, tc.want) {
				t.Fatalf("update returned %v, want %v", err, tc.want)
			}
			if rates, ok := GetModelPriceRates(tc.model, tc.channelType); ok {
				t.Fatalf("invalid update published pricing: %+v", rates)
			}
		})
	}
	var count int64
	if err := db.Model(&Option{}).Where(Option{Key: modelPricesOption}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("rejected updates left %d stored pricing rows, error = %v", count, err)
	}
}

func TestContextPriceTiersRejectInvalidStoredJSON(t *testing.T) {
	openAI := modelPriceKey("openai-model", channeltype.OpenAI)
	for _, tc := range []struct{ name, key, tiers string }{
		{"array expected", openAI, `{}`},
		{"object expected", openAI, `[null]`},
		{"integer threshold expected", openAI, `[{"min_input_tokens":1.5}]`},
		{"numeric price expected", openAI, `[{"min_input_tokens":1,"input_price":"0"}]`},
		{"finite price expected", openAI, `[{"min_input_tokens":1,"output_price":1e400}]`},
		{"interval request price", openAI, `[{"min_input_tokens":1,"request_price":0}]`},
		{"Fast request price", openAI, `[{"min_input_tokens":1,"fast":{"request_price":null}}]`},
		{"unknown cache bucket", openAI, `[{"min_input_tokens":1,"cache":{"read_tokens":0}}]`},
		{"unsupported channel", modelPriceKey("aws-model", channeltype.AwsClaude), `[{"min_input_tokens":1}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := fmt.Sprintf(`{%q:{"input_price":0,"output_price":1,"context_tiers":%s}}`, tc.key, tc.tiers)
			if prices, err := decodeModelPrices(value); err == nil || prices != nil {
				t.Fatalf("decoded invalid stored prices: %+v, error = %v", prices, err)
			}
		})
	}
}

func newModelPriceTestDB(t *testing.T, channels ...Channel) *gorm.DB {
	t.Helper()
	db := openLedgerTestDB(t, filepath.ToSlash(filepath.Join(t.TempDir(), "model-prices.sqlite")))
	modelPricesMu.RLock()
	previous := modelPrices
	modelPricesMu.RUnlock()
	replaceModelPrices(nil)
	t.Cleanup(func() {
		replaceModelPrices(previous)
		if err := closeDB(db); err != nil {
			t.Error(err)
		}
	})
	if err := db.AutoMigrate(&Channel{}, &Option{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	return db
}
