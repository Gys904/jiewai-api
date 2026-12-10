package relay

import (
	"jiewai-api/relay/adaptor"
	"jiewai-api/relay/adaptor/aiproxy"
	"jiewai-api/relay/adaptor/ali"
	"jiewai-api/relay/adaptor/anthropic"
	"jiewai-api/relay/adaptor/aws"
	"jiewai-api/relay/adaptor/baidu"
	"jiewai-api/relay/adaptor/cloudflare"
	"jiewai-api/relay/adaptor/cohere"
	"jiewai-api/relay/adaptor/coze"
	"jiewai-api/relay/adaptor/deepl"
	"jiewai-api/relay/adaptor/gemini"
	"jiewai-api/relay/adaptor/ollama"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/relay/adaptor/palm"
	"jiewai-api/relay/adaptor/proxy"
	"jiewai-api/relay/adaptor/replicate"
	"jiewai-api/relay/adaptor/tencent"
	"jiewai-api/relay/adaptor/vertexai"
	"jiewai-api/relay/adaptor/xunfei"
	"jiewai-api/relay/adaptor/zhipu"
	"jiewai-api/relay/apitype"
)

func GetAdaptor(apiType int) adaptor.Adaptor {
	switch apiType {
	case apitype.AIProxyLibrary:
		return &aiproxy.Adaptor{}
	case apitype.Ali:
		return &ali.Adaptor{}
	case apitype.Anthropic:
		return &anthropic.Adaptor{}
	case apitype.AwsClaude:
		return &aws.Adaptor{}
	case apitype.Baidu:
		return &baidu.Adaptor{}
	case apitype.Gemini:
		return &gemini.Adaptor{}
	case apitype.OpenAI:
		return &openai.Adaptor{}
	case apitype.PaLM:
		return &palm.Adaptor{}
	case apitype.Tencent:
		return &tencent.Adaptor{}
	case apitype.Xunfei:
		return &xunfei.Adaptor{}
	case apitype.Zhipu:
		return &zhipu.Adaptor{}
	case apitype.Ollama:
		return &ollama.Adaptor{}
	case apitype.Coze:
		return &coze.Adaptor{}
	case apitype.Cohere:
		return &cohere.Adaptor{}
	case apitype.Cloudflare:
		return &cloudflare.Adaptor{}
	case apitype.DeepL:
		return &deepl.Adaptor{}
	case apitype.VertexAI:
		return &vertexai.Adaptor{}
	case apitype.Proxy:
		return &proxy.Adaptor{}
	case apitype.Replicate:
		return &replicate.Adaptor{}
	}
	return nil
}
