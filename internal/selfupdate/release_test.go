package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

const (
	testLatestReleaseURL = "https://api.github.com/repos/Gys904/jiewai-api/releases/latest"
	testBinaryURL        = "https://github.com/Gys904/jiewai-api/releases/download/v1.2.3/jiewai-api-linux-amd64"
	testChecksumURL      = testBinaryURL + ".sha256"
	testReleaseBinary    = "release binary fixture"
)

type releaseTestTransport func(*http.Request) (*http.Response, error)

func (transport releaseTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func releaseTestResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode:    status,
		ContentLength: int64(len(body)),
		Header:        make(http.Header),
		Body:          io.NopCloser(strings.NewReader(body)),
	}
}

func releaseTestPackage() Package {
	return Package{
		Version: "v1.2.3",
		SHA256:  fmt.Sprintf("%x", sha256.Sum256([]byte(testReleaseBinary))),
		Size:    int64(len(testReleaseBinary)),
	}
}

func TestLatestReleaseMetadata(t *testing.T) {
	type metadata struct {
		TagName    string               `json:"tag_name"`
		Draft      bool                 `json:"draft"`
		Prerelease bool                 `json:"prerelease"`
		Assets     []githubReleaseAsset `json:"assets"`
	}
	want := releaseTestPackage()
	tests := []struct {
		name    string
		change  func(*metadata)
		missing bool
		wantErr string
	}{
		{name: "eligible stable release"},
		{name: "draft", change: func(g *metadata) { g.Draft = true }, wantErr: "draft or prerelease"},
		{name: "prerelease", change: func(g *metadata) { g.Prerelease = true }, wantErr: "draft or prerelease"},
		{name: "invalid tag", change: func(g *metadata) { g.TagName = "v1.2.3-rc.1" }, wantErr: "invalid stable version"},
		{name: "duplicate binary", change: func(g *metadata) { g.Assets = append(g.Assets, g.Assets[0]) }, wantErr: "duplicate asset"},
		{name: "binary missing", change: func(g *metadata) { g.Assets = g.Assets[1:] }, missing: true},
		{name: "checksum missing", change: func(g *metadata) { g.Assets = g.Assets[:1] }, missing: true},
		{name: "binary digest absent", change: func(g *metadata) { g.Assets[0].Digest = "" }, missing: true},
		{name: "binary digest malformed", change: func(g *metadata) { g.Assets[0].Digest = "sha256:abcd" }, wantErr: "invalid SHA-256"},
		{name: "binary size zero", change: func(g *metadata) { g.Assets[0].Size = 0 }, wantErr: "invalid size"},
		{name: "binary oversized", change: func(g *metadata) { g.Assets[0].Size = MaxPackageSize + 1 }, wantErr: "invalid size"},
		{name: "checksum oversized", change: func(g *metadata) { g.Assets[1].Size = releaseChecksumLimit + 1 }, wantErr: "invalid size"},
		{name: "binary uploading", change: func(g *metadata) { g.Assets[0].State = "open" }, wantErr: "not uploaded"},
		{name: "checksum uploading", change: func(g *metadata) { g.Assets[1].State = "open" }, wantErr: "not uploaded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			release := metadata{TagName: want.Version, Assets: []githubReleaseAsset{
				{Name: BinaryAsset, State: "uploaded", Size: want.Size, Digest: "sha256:" + strings.ToUpper(want.SHA256)},
				{Name: checksumAsset, State: "uploaded", Size: 90},
				{Name: "jiewai-api-linux-arm64", State: "uploaded", Size: want.Size},
			}}
			if tt.change != nil {
				tt.change(&release)
			}
			body, err := json.Marshal(release)
			if err != nil {
				t.Fatal(err)
			}
			pkg, err := latest(context.Background(), releaseTestTransport(func(request *http.Request) (*http.Response, error) {
				if request.Method != http.MethodGet || request.URL.String() != testLatestReleaseURL {
					t.Fatalf("unexpected request %s %s", request.Method, request.URL)
				}
				return releaseTestResponse(http.StatusOK, string(body)), nil
			}))
			switch {
			case tt.wantErr != "":
				if pkg != nil || err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got (%+v, %v), want error containing %q", pkg, err, tt.wantErr)
				}
			case tt.missing:
				if pkg != nil || err != nil {
					t.Fatalf("got (%+v, %v), want no eligible package", pkg, err)
				}
			case err != nil || pkg == nil || *pkg != want:
				t.Fatalf("got (%+v, %v), want %+v", pkg, err, want)
			}
		})
	}
}

func TestLatestReleaseHTTPResponse(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{name: "no published release", status: http.StatusNotFound},
		{name: "rate limited", status: http.StatusForbidden, wantErr: "HTTP 403"},
		{name: "API redirect", status: http.StatusFound, wantErr: "HTTP 302"},
		{name: "malformed metadata", status: http.StatusOK, body: "{", wantErr: "decode"},
		{name: "oversized metadata", status: http.StatusOK, body: strings.Repeat(" ", releaseMetadataLimit+1), wantErr: "exceeds"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			pkg, err := latest(context.Background(), releaseTestTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				if request.URL.String() != testLatestReleaseURL {
					t.Fatalf("unexpected request %s", request.URL)
				}
				response := releaseTestResponse(tt.status, tt.body)
				response.ContentLength = -1
				response.Header.Set("Location", "https://api.github.com/repos/someone/other/releases/latest")
				return response, nil
			}))
			if calls != 1 || pkg != nil || (tt.wantErr == "" && err != nil) ||
				(tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr))) {
				t.Fatalf("got (%+v, %v) after %d calls, want no package and error substring %q", pkg, err, calls, tt.wantErr)
			}
		})
	}
}

func TestLatestReleaseAndDownloadUseOfficialURLs(t *testing.T) {
	want := releaseTestPackage()
	checksum := strings.ToUpper(want.SHA256) + " *jiewai-api-linux-amd64\r\n"
	metadata := fmt.Sprintf(`{
		"tag_name": "v1.2.3", "draft": false, "prerelease": false,
		"assets": [
			{"name": "jiewai-api-linux-amd64", "state": "uploaded", "size": %d,
			 "digest": "sha256:%s", "browser_download_url": "https://untrusted.example.test/binary"},
			{"name": "jiewai-api-linux-amd64.sha256", "state": "uploaded", "size": %d,
			 "browser_download_url": "https://untrusted.example.test/checksum"}
		]
	}`, want.Size, want.SHA256, len(checksum))
	const checksumCDN = "https://release-assets.githubusercontent.com/checksum?token=test"
	const binaryCDN = "https://objects.githubusercontent.com/binary?token=test"
	steps := []struct {
		url, location, body string
	}{
		{url: testLatestReleaseURL, body: metadata},
		{url: testChecksumURL, location: checksumCDN},
		{url: checksumCDN, body: checksum},
		{url: testBinaryURL, location: binaryCDN},
		{url: binaryCDN, body: testReleaseBinary},
	}
	calls := 0
	transport := releaseTestTransport(func(request *http.Request) (*http.Response, error) {
		if calls >= len(steps) {
			t.Fatalf("unexpected request %s after all expected requests", request.URL)
		}
		step := steps[calls]
		calls++
		if request.Method != http.MethodGet || request.URL.String() != step.url {
			t.Fatalf("got %s %s, want GET %s", request.Method, request.URL, step.url)
		}
		if request.URL.User != nil || request.Header.Get("Referer") != "" || request.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected credentials or referer on request %s", request.URL)
		}
		if step.location != "" {
			response := releaseTestResponse(http.StatusFound, "")
			response.Header.Set("Location", step.location)
			return response, nil
		}
		return releaseTestResponse(http.StatusOK, step.body), nil
	})
	ctx := context.Background()
	pkg, err := latest(ctx, transport)
	if err != nil || pkg == nil || *pkg != want {
		t.Fatalf("got (%+v, %v), want %+v", pkg, err, want)
	}
	var dst bytes.Buffer
	if err := download(ctx, *pkg, &dst, transport); err != nil {
		t.Fatal(err)
	}
	if got := dst.String(); got != testReleaseBinary || calls != len(steps) {
		t.Fatalf("got %q in %d requests, want %q in %d requests", got, calls, testReleaseBinary, len(steps))
	}
}

func TestDownloadRejectsUnsafeRedirects(t *testing.T) {
	for _, location := range []string{
		"http://release-assets.githubusercontent.com/checksum",
		"https://release-assets.githubusercontent.com.example.test/checksum",
		"https://untrusted.example.test/checksum",
		"https://redirect-user:redirect-password@objects.githubusercontent.com/checksum",
		"https://objects.githubusercontent.com:8443/checksum",
		"https://github.com/someone/else/releases/download/v1.2.3/jiewai-api-linux-amd64.sha256",
	} {
		t.Run(location, func(t *testing.T) {
			transport := releaseTestTransport(func(request *http.Request) (*http.Response, error) {
				if request.URL.String() != testChecksumURL {
					t.Fatalf("unsafe redirect followed to %s", request.URL)
				}
				response := releaseTestResponse(http.StatusFound, "")
				response.Header.Set("Location", location)
				return response, nil
			})
			err := download(context.Background(), releaseTestPackage(), io.Discard, transport)
			if err == nil || !strings.Contains(err.Error(), "unsafe GitHub release asset redirect") || strings.Contains(err.Error(), "redirect-user") {
				t.Fatalf("got %v, want unsafe redirect error without credentials", err)
			}
		})
	}
}

func TestDownloadVerifiesChecksumSizeAndBinaryDigest(t *testing.T) {
	pkg := releaseTestPackage()
	checksum := pkg.SHA256 + "  jiewai-api-linux-amd64\n"
	tests := []struct {
		name, checksum, binary, wantErr string
		unknownSize                     bool
	}{
		{name: "checksum names another file", checksum: pkg.SHA256 + "  other-file\n", wantErr: "invalid release checksum file"},
		{name: "checksum has two records", checksum: checksum + checksum, wantErr: "invalid release checksum file"},
		{name: "checksum is oversized", checksum: strings.Repeat("0", releaseChecksumLimit+1), wantErr: "response exceeds"},
		{name: "checksum and API disagree", checksum: strings.Repeat("0", 64) + "  jiewai-api-linux-amd64\n", wantErr: "checksum does not match"},
		{name: "binary content length mismatch", checksum: checksum, binary: "short", wantErr: "size mismatch"},
		{name: "binary truncated", checksum: checksum, binary: "short", unknownSize: true, wantErr: "size mismatch"},
		{name: "binary exceeds expected size", checksum: checksum, binary: testReleaseBinary + "!", unknownSize: true, wantErr: "exceeds expected size"},
		{name: "binary digest mismatch", checksum: checksum, binary: strings.Repeat("b", int(pkg.Size)), wantErr: "does not match the release SHA-256"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := releaseTestTransport(func(request *http.Request) (*http.Response, error) {
				switch request.URL.String() {
				case testChecksumURL:
					response := releaseTestResponse(http.StatusOK, tt.checksum)
					response.ContentLength = -1
					return response, nil
				case testBinaryURL:
					if tt.binary == "" {
						t.Fatal("requested the binary before verifying the checksum")
					}
					response := releaseTestResponse(http.StatusOK, tt.binary)
					if tt.unknownSize {
						response.ContentLength = -1
					}
					return response, nil
				default:
					t.Fatalf("unexpected request %s", request.URL)
					return nil, nil
				}
			})
			var dst bytes.Buffer
			err := download(context.Background(), pkg, &dst, transport)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("got %v, want error containing %q", err, tt.wantErr)
			}
			if int64(dst.Len()) > pkg.Size || (tt.binary == "" && dst.Len() != 0) {
				t.Fatalf("wrote %d bytes for invalid release package", dst.Len())
			}
		})
	}
}

func TestDownloadRejectsInvalidPackageBeforeHTTP(t *testing.T) {
	transport := releaseTestTransport(func(request *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected request %s", request.URL)
		return nil, nil
	})
	for _, change := range []func(*Package){
		func(pkg *Package) { pkg.Version = "v1.2.3/../other" },
		func(pkg *Package) { pkg.Size = 0 },
		func(pkg *Package) { pkg.Size = MaxPackageSize + 1 },
		func(pkg *Package) { pkg.SHA256 = "sha256:" + pkg.SHA256 },
	} {
		pkg := releaseTestPackage()
		change(&pkg)
		if err := download(context.Background(), pkg, io.Discard, transport); err == nil {
			t.Fatalf("accepted invalid package %+v", pkg)
		}
	}
}
