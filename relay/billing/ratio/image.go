package ratio

var ImageSizes = map[string][]string{
	"dall-e-2":                  {"256x256", "512x512", "1024x1024"},
	"dall-e-3":                  {"1024x1024", "1024x1792", "1792x1024"},
	"ali-stable-diffusion-xl":   {"512x1024", "1024x768", "1024x1024", "576x1024", "1024x576"},
	"ali-stable-diffusion-v1.5": {"512x1024", "1024x768", "1024x1024", "576x1024", "1024x576"},
	"wanx-v1":                   {"1024x1024", "720x1280", "1280x720"},
	"step-1x-medium":            {"256x256", "512x512", "768x768", "1024x1024", "1280x800", "800x1280"},
}

var ImageGenerationAmounts = map[string][2]int{
	"dall-e-2":                  {1, 10},
	"dall-e-3":                  {1, 1}, // OpenAI allows n=1 currently.
	"ali-stable-diffusion-xl":   {1, 4}, // Ali
	"ali-stable-diffusion-v1.5": {1, 4}, // Ali
	"wanx-v1":                   {1, 4}, // Ali
	"cogview-3":                 {1, 1},
	"step-1x-medium":            {1, 1},
}

var ImagePromptLengthLimitations = map[string]int{
	"dall-e-2":                  1000,
	"dall-e-3":                  4000,
	"ali-stable-diffusion-xl":   4000,
	"ali-stable-diffusion-v1.5": 4000,
	"wanx-v1":                   4000,
	"cogview-3":                 833,
	"step-1x-medium":            4000,
}

var ImageOriginModelName = map[string]string{
	"ali-stable-diffusion-xl":   "stable-diffusion-xl",
	"ali-stable-diffusion-v1.5": "stable-diffusion-v1.5",
}
