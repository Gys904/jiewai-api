package model

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"gorm.io/gorm"

	"jiewai-api/relay/channeltype"
)

func TestWebChatListAndSelectShareEligibility(t *testing.T) {
	db := useChannelMetadataTestDB(t)
	ctx := context.Background()
	const openAI, compatible = channeltype.OpenAI, channeltype.OpenAICompatible
	zero, two := 0.0, 2.0
	tokenPrice := ModelPriceRates{TokenPrices: TokenPrices{InputPrice: &zero, OutputPrice: &two}}
	setWebChatTestPrices(t, db, map[string]ModelPriceRates{
		modelPriceKey("text", openAI):            tokenPrice,
		modelPriceKey("text", compatible):        tokenPrice,
		modelPriceKey("text", channeltype.Azure): tokenPrice,
		modelPriceKey("no-price", openAI):        tokenPrice, // The alias price must not replace a missing target price.
		modelPriceKey("fixed", compatible):       {TokenPrices: TokenPrices{RequestPrice: &zero}},
		modelPriceKey("media", openAI):           {ImagePrice: &two},
	})
	best := addWebChatTestChannel(t, db, "alpha", "text", openAI, 20, nil)
	backup := addWebChatTestChannel(t, db, "alpha", "text", compatible, 10, nil)
	fixed := addWebChatTestChannel(t, db, "bravo", "fixed", compatible, 0, nil)
	addWebChatTestChannel(t, db, "alpha", "text", openAI, 40, func(c *Channel, a *Ability, _ *boundModelCapabilities) {
		c.Group, a.Group = "other", "other"
	})
	addWebChatTestChannel(t, db, "alpha", "absent", openAI, 40, nil)
	for _, tc := range []struct {
		alias, upstream string
		kind            int
		edit            func(*Channel, *Ability, *boundModelCapabilities)
	}{
		{"no-price", "absent", openAI, nil},
		{"media-price", "media", openAI, nil},
		{"unsupported-type", "text", channeltype.Azure, nil},
		{"disabled-channel", "text", openAI, func(c *Channel, _ *Ability, _ *boundModelCapabilities) {
			c.Status = ChannelStatusManuallyDisabled // Deliberately leave its ability enabled.
		}},
		{"disabled-ability", "text", openAI, func(_ *Channel, a *Ability, _ *boundModelCapabilities) {
			a.Enabled = false
		}},
		{"inactive-alias", "text", openAI, func(c *Channel, _ *Ability, _ *boundModelCapabilities) {
			c.Models = ""
		}},
		{"moved-channel", "text", openAI, func(c *Channel, _ *Ability, _ *boundModelCapabilities) {
			c.Group = "other"
		}},
		{"unknown-input", "text", openAI, func(_ *Channel, _ *Ability, caps *boundModelCapabilities) {
			caps.InputModalities = nil
		}},
		{"nontext-output", "text", openAI, func(_ *Channel, _ *Ability, caps *boundModelCapabilities) {
			caps.OutputModalities = []string{"image"}
		}},
		{"stale-target", "text", openAI, func(_ *Channel, _ *Ability, caps *boundModelCapabilities) {
			caps.Upstream = "previous-target"
		}},
		{"stale-type", "text", openAI, func(_ *Channel, _ *Ability, caps *boundModelCapabilities) {
			caps.ChannelType = compatible
		}},
	} {
		addWebChatTestChannel(t, db, tc.alias, tc.upstream, tc.kind, 100, tc.edit)
		assertNoWebChatChannel(t, "team", tc.alias, 0)
	}

	if got, err := ListWebChatModels(ctx, "team"); err != nil || !reflect.DeepEqual(got, []string{"alpha", "bravo"}) {
		t.Fatalf("model list = %v, %v; want [alpha bravo]", got, err)
	}
	for _, tc := range []struct {
		alias   string
		exclude int
		want    int
	}{
		{"alpha", 0, best},
		{"alpha", best, backup},
		{"bravo", 0, fixed},
	} {
		got, err := SelectWebChatChannel(ctx, "team", tc.alias, tc.exclude)
		if err != nil || got == nil || got.Id != tc.want {
			t.Fatalf("select %q excluding channel %d: id want %d, error %v", tc.alias, tc.exclude, tc.want, err)
		}
		upstream, mapped := ResolveMappedModelName(tc.alias, got.GetModelMapping())
		if !mapped || (tc.alias == "alpha" && upstream != "text") || got.GetModelSettings(tc.alias).SystemPrompt != "fixture prompt" {
			t.Fatalf("dispatch omitted channel mapping or settings for %q", tc.alias)
		}
	}
	if err := db.Model(&Channel{}).Where("id = ?", backup).Update("status", ChannelStatusAutoDisabled).Error; err != nil {
		t.Fatal(err)
	}
	assertNoWebChatChannel(t, "team", "alpha", best) // No fallback to other groups or an unpriced channel.
	assertNoWebChatChannel(t, "team", "bravo", fixed)
}

func TestWebChatExactNamesDespiteCaseInsensitiveAbilityCollation(t *testing.T) {
	db := useChannelMetadataTestDB(t)
	// Match case-folding equality on databases whose default collation is insensitive.
	if err := db.Exec("DROP TABLE abilities").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE abilities (
		"group" TEXT COLLATE NOCASE, model TEXT COLLATE NOCASE, channel_id INTEGER,
		enabled BOOLEAN, priority INTEGER, PRIMARY KEY ("group", model, channel_id)
	)`).Error; err != nil {
		t.Fatal(err)
	}
	const kind = channeltype.OpenAI
	zero := 0.0
	setWebChatTestPrices(t, db, map[string]ModelPriceRates{
		modelPriceKey("text", kind): {TokenPrices: TokenPrices{InputPrice: &zero, OutputPrice: &zero}},
	})
	aliasCase := addWebChatTestChannel(t, db, "Named", "text", kind, 1, nil)
	groupCase := addWebChatTestChannel(t, db, "Restricted", "text", kind, 1, func(c *Channel, a *Ability, _ *boundModelCapabilities) {
		c.Group, a.Group = "team,Team", "Team" // Active on the channel, but the ability is not for "team".
	})
	addWebChatTestChannel(t, db, "StaleAlias", "text", kind, 1, func(_ *Channel, a *Ability, _ *boundModelCapabilities) {
		a.Model = "stalealias" // An active alias and ability must also agree in case.
	})
	addWebChatTestChannel(t, db, "StaleGroup", "text", kind, 1, func(c *Channel, _ *Ability, _ *boundModelCapabilities) {
		c.Group = "Team"
	})
	ctx := context.Background()
	for _, tc := range []struct {
		group, alias string
		channel      int
	}{
		{"team", "Named", aliasCase},
		{"Team", "Restricted", groupCase},
	} {
		listed, err := ListWebChatModels(ctx, tc.group)
		if err != nil || !reflect.DeepEqual(listed, []string{tc.alias}) {
			t.Fatalf("list for %q = %v, %v; want [%s]", tc.group, listed, err, tc.alias)
		}
		got, err := SelectWebChatChannel(ctx, tc.group, tc.alias, 0)
		if err != nil || got == nil || got.Id != tc.channel {
			t.Fatalf("exact selection of %q in %q failed: %v", tc.alias, tc.group, err)
		}
	}
	assertNoWebChatChannel(t, "team", "named", 0)
	assertNoWebChatChannel(t, "team", "Restricted", 0)
	assertNoWebChatChannel(t, "team", "StaleAlias", 0)
	assertNoWebChatChannel(t, "team", "StaleGroup", 0)
}

func TestWebChatPriceDoesNotFallBackToStaleCache(t *testing.T) {
	db := useChannelMetadataTestDB(t)
	ctx := context.Background()
	const kind = channeltype.OpenAICompatible
	zero, ten := 0.0, 10.0
	key := modelPriceKey("text", kind)
	modelPricesMu.RLock()
	previous := modelPrices
	modelPricesMu.RUnlock()
	replaceModelPrices(map[string]ModelPriceRates{key: {TokenPrices: TokenPrices{RequestPrice: &ten}}})
	t.Cleanup(func() { replaceModelPrices(previous) })
	setWebChatTestPrices(t, db, map[string]ModelPriceRates{key: {TokenPrices: TokenPrices{RequestPrice: &zero}}})
	addWebChatTestChannel(t, db, "chat", "text", kind, 0, nil)
	if units, err := GetWebChatModelPriceRates(ctx, "text", kind); err != nil || units.RequestPrice == nil || *units.RequestPrice != 0 {
		t.Fatalf("did not use the configured zero request price: %v", err)
	}
	if err := db.Delete(&Option{Key: modelPricesOption}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := GetWebChatModelPriceRates(ctx, "text", kind); !errors.Is(err, ErrModelPriceNotConfigured) {
		t.Fatalf("read of deleted request price returned %v", err)
	}
	if got, err := ListWebChatModels(ctx, "team"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("list with deleted price = %v, %v; want empty", got, err)
	}
	assertNoWebChatChannel(t, "team", "chat", 0)
}

func addWebChatTestChannel(t *testing.T, db *gorm.DB, alias, upstream string, kind int, priority int64, edit func(*Channel, *Ability, *boundModelCapabilities)) int {
	t.Helper()
	mapping := encodeManagedModelMap(map[string]string{alias: upstream})
	channel := Channel{Type: kind, Models: alias, Group: "team", Status: ChannelStatusEnabled, Priority: &priority, ModelMapping: &mapping}
	ability := Ability{Group: channel.Group, Model: alias, Enabled: true}
	caps := &boundModelCapabilities{
		ModelCapabilities: ModelCapabilities{InputModalities: []string{"text"}, OutputModalities: []string{"text"}},
		ChannelType:       kind,
		Upstream:          upstream,
	}
	if edit != nil {
		edit(&channel, &ability, caps)
	}
	settings, err := json.Marshal(map[string]storedModelSettings{
		alias: {ModelSettings: ModelSettings{SystemPrompt: "fixture prompt"}, Capabilities: caps},
	})
	if err != nil {
		t.Fatal(err)
	}
	channel.ModelSettingsJSON = string(settings)
	if err := db.Create(&channel).Error; err != nil {
		t.Fatal(err)
	}
	ability.ChannelId = channel.Id
	if err := db.Create(&ability).Error; err != nil {
		t.Fatal(err)
	}
	return channel.Id
}

func setWebChatTestPrices(t *testing.T, db *gorm.DB, prices map[string]ModelPriceRates) {
	t.Helper()
	encoded, err := json.Marshal(prices)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&Option{Key: modelPricesOption, Value: string(encoded)}).Error; err != nil {
		t.Fatal(err)
	}
}

func assertNoWebChatChannel(t *testing.T, group, alias string, excludeID int) {
	t.Helper()
	if got, err := SelectWebChatChannel(context.Background(), group, alias, excludeID); got != nil || !errors.Is(err, ErrNoWebChatChannel) {
		t.Fatalf("selection of %q in %q (excluding %d) returned a channel: %t, error: %v", alias, group, excludeID, got != nil, err)
	}
}
