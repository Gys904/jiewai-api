package image_test

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"jiewai-api/common/client"
	img "jiewai-api/common/image"
)

func TestGetImageSize(t *testing.T) {
	client.Init()

	// Each fixture is a 3 × 2 pixel image.
	cases := []struct {
		format string
		base64 string
	}{
		{"gif", "R0lGODdhAwACAIEAAAAAAAAAAAAAAAAAACwAAAAAAwACAAAIBgABCBwYEAA7"},
		{"jpeg", "/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/2wBDAQkJCQwLDBgNDRgyIRwhMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjL/wAARCAACAAMDASIAAhEBAxEB/8QAFQABAQAAAAAAAAAAAAAAAAAAAAj/xAAUEAEAAAAAAAAAAAAAAAAAAAAA/8QAFAEBAAAAAAAAAAAAAAAAAAAAAP/EABQRAQAAAAAAAAAAAAAAAAAAAAD/2gAMAwEAAhEDEQA/AJ/AB//Z"},
		{"png", "iVBORw0KGgoAAAANSUhEUgAAAAMAAAACCAIAAAASFvFNAAAAC0lEQVR4nGNgwAQAABQAAX3+Hu4AAAAASUVORK5CYII="},
		{"webp", "UklGRhoAAABXRUJQVlA4TA4AAAAvAkAAAAcQEf0PRET/Aw=="},
	}

	for _, fixture := range cases {
		t.Run(fixture.format, func(t *testing.T) {
			data, err := base64.StdEncoding.DecodeString(fixture.base64)
			require.NoError(t, err)

			contentType := "image/" + fixture.format
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", contentType)
				if r.Method == http.MethodGet {
					_, _ = w.Write(data)
				}
			}))
			t.Cleanup(server.Close)

			width, height, err := img.GetImageSize(server.URL)
			require.NoError(t, err)
			require.Equal(t, 3, width, "URL width")
			require.Equal(t, 2, height, "URL height")

			width, height, err = img.GetImageSize("data:" + contentType + ";base64," + fixture.base64)
			require.NoError(t, err)
			require.Equal(t, 3, width, "data URL width")
			require.Equal(t, 2, height, "data URL height")

			width, height, err = img.GetImageSizeFromBase64(fixture.base64)
			require.NoError(t, err)
			require.Equal(t, 3, width, "base64 width")
			require.Equal(t, 2, height, "base64 height")
		})
	}
}
