package channeltype

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"jiewai-api/relay/apitype"
	"jiewai-api/relay/relaymode"
)

func TestChannelBaseURLs(t *testing.T) {
	Convey("channel base urls", t, func() {
		So(len(ChannelBaseURLs), ShouldEqual, Dummy)
	})
}

func TestChannelTypeIDs(t *testing.T) {
	if OhMyGPT != 7 || Ails != 9 || Anthropic != 14 || OpenAICompatible != 50 || GeminiOpenAICompatible != 51 {
		t.Fatal("existing provider IDs must remain unchanged")
	}
	if IsValid(8) || SupportsRelayMode(relaymode.ChatCompletions, 8) || SupportsResponses(8) || ToAPIType(8) != apitype.Dummy {
		t.Fatal("retired type 8 must not select a relay adaptor")
	}
	if !SupportsResponses(OpenAI) || !SupportsResponses(OpenAICompatible) || ToAPIType(OpenAICompatible) != apitype.OpenAI {
		t.Fatal("current OpenAI channel types must continue to support Responses")
	}
}
