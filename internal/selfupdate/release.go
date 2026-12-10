package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	Repository  = "Gys904/jiewai-api"
	BinaryAsset = "jiewai-api-linux-amd64"

	latestReleaseURL     = "https://api.github.com/repos/" + Repository + "/releases/latest"
	releaseDownloadURL   = "https://github.com/" + Repository + "/releases/download/"
	checksumAsset        = BinaryAsset + ".sha256"
	releaseMetadataLimit = 1 << 20
	releaseChecksumLimit = 4 << 10
	releaseLookupTimeout = 15 * time.Second
	releaseFetchTimeout  = 3 * time.Minute
)

type githubReleaseAsset struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

// Latest returns the latest stable release with the required Linux amd64 assets.
// A nil package and nil error mean that GitHub has no eligible update package.
func Latest(ctx context.Context) (*Package, error) {
	return latest(ctx, nil)
}

func latest(ctx context.Context, transport http.RoundTripper) (*Package, error) {
	client := &http.Client{
		Transport: transport,
		Timeout:   releaseLookupTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := getGitHubRelease(ctx, client, latestReleaseURL)
	if err != nil {
		return nil, fmt.Errorf("fetch latest GitHub release: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch latest GitHub release: HTTP %d", response.StatusCode)
	}

	body, err := readReleaseBody(response, releaseMetadataLimit)
	if err != nil {
		return nil, fmt.Errorf("read latest GitHub release: %w", err)
	}
	var release struct {
		TagName    string               `json:"tag_name"`
		Draft      bool                 `json:"draft"`
		Prerelease bool                 `json:"prerelease"`
		Assets     []githubReleaseAsset `json:"assets"`
	}
	if err := json.Unmarshal(body, &release); err != nil {
		return nil, fmt.Errorf("decode latest GitHub release: %w", err)
	}
	if release.Draft || release.Prerelease {
		return nil, errors.New("GitHub latest release is a draft or prerelease")
	}
	if !ValidVersion(release.TagName) {
		return nil, errors.New("GitHub latest release has an invalid stable version tag")
	}

	assets := make(map[string]githubReleaseAsset, len(release.Assets))
	for _, asset := range release.Assets {
		if _, exists := assets[asset.Name]; exists {
			return nil, errors.New("GitHub release has duplicate asset names")
		}
		assets[asset.Name] = asset
	}
	binary, hasBinary := assets[BinaryAsset]
	checksum, hasChecksum := assets[checksumAsset]
	if !hasBinary || !hasChecksum {
		return nil, nil
	}
	digest, err := validateReleaseAsset(binary, MaxPackageSize)
	if err != nil {
		return nil, err
	}
	if _, err := validateReleaseAsset(checksum, releaseChecksumLimit); err != nil {
		return nil, err
	}
	if digest == "" {
		return nil, nil
	}
	return &Package{Version: release.TagName, SHA256: digest, Size: binary.Size}, nil
}

func validateReleaseAsset(asset githubReleaseAsset, limit int64) (string, error) {
	if asset.State != "uploaded" {
		return "", fmt.Errorf("GitHub release asset %s is not uploaded", asset.Name)
	}
	if asset.Size <= 0 || asset.Size > limit {
		return "", fmt.Errorf("GitHub release asset %s has invalid size %d", asset.Name, asset.Size)
	}
	if asset.Digest == "" {
		return "", nil
	}
	digest, ok := strings.CutPrefix(asset.Digest, "sha256:")
	if !ok || !validReleaseDigest(digest) {
		return "", fmt.Errorf("GitHub release asset %s has an invalid SHA-256 digest", asset.Name)
	}
	return strings.ToLower(digest), nil
}

// Download checks the official checksum and verifies the binary as it streams to dst.
// The caller must discard any bytes written to dst if Download returns an error.
func Download(ctx context.Context, pkg Package, dst io.Writer) error {
	return download(ctx, pkg, dst, nil)
}

func download(ctx context.Context, pkg Package, dst io.Writer, transport http.RoundTripper) error {
	if err := validatePackage(pkg); err != nil {
		return fmt.Errorf("invalid release package metadata: %w", err)
	}
	if dst == nil {
		return errors.New("release download requires a destination writer")
	}

	client := &http.Client{
		Transport:     transport,
		Timeout:       releaseFetchTimeout,
		CheckRedirect: checkReleaseAssetRedirect,
	}
	baseURL := releaseDownloadURL + url.PathEscape(pkg.Version) + "/"
	expectedDigest := strings.ToLower(pkg.SHA256)
	digest, err := fetchReleaseChecksum(ctx, client, baseURL)
	if err != nil {
		return err
	}
	if digest != expectedDigest {
		return errors.New("official release checksum does not match the GitHub asset digest")
	}

	response, err := getReleaseAsset(ctx, client, baseURL, BinaryAsset)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.ContentLength >= 0 && response.ContentLength != pkg.Size {
		return fmt.Errorf("release binary size mismatch: expected %d, got %d", pkg.Size, response.ContentLength)
	}

	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(response.Body, pkg.Size))
	if err != nil {
		return fmt.Errorf("stream release binary: %w", err)
	}
	if written != pkg.Size {
		return fmt.Errorf("release binary size mismatch: expected %d, got %d", pkg.Size, written)
	}
	var extra [1]byte
	if _, err := io.ReadFull(response.Body, extra[:]); err != io.EOF {
		if err != nil {
			return fmt.Errorf("read end of release binary: %w", err)
		}
		return fmt.Errorf("release binary exceeds expected size %d", pkg.Size)
	}
	if hex.EncodeToString(hash.Sum(nil)) != expectedDigest {
		return errors.New("downloaded binary does not match the release SHA-256 digest")
	}
	return nil
}

func fetchReleaseChecksum(ctx context.Context, client *http.Client, baseURL string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, releaseLookupTimeout)
	defer cancel()
	response, err := getReleaseAsset(ctx, client, baseURL, checksumAsset)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	body, err := readReleaseBody(response, releaseChecksumLimit)
	if err != nil {
		return "", fmt.Errorf("read release checksum: %w", err)
	}

	record := string(body)
	if line, ok := strings.CutSuffix(record, "\n"); ok {
		record = strings.TrimSuffix(line, "\r")
	}
	const digestLength = 2 * sha256.Size
	if len(record) >= digestLength {
		digest, filename := record[:digestLength], record[digestLength:]
		if validReleaseDigest(digest) && (filename == "  "+BinaryAsset || filename == " *"+BinaryAsset) {
			return strings.ToLower(digest), nil
		}
	}
	return "", errors.New("invalid release checksum file: expected one sha256sum record for " + BinaryAsset)
}

func validReleaseDigest(digest string) bool {
	if len(digest) != 2*sha256.Size {
		return false
	}
	var decoded [sha256.Size]byte
	_, err := hex.Decode(decoded[:], []byte(digest))
	return err == nil
}

func getReleaseAsset(ctx context.Context, client *http.Client, baseURL, name string) (*http.Response, error) {
	response, err := getGitHubRelease(ctx, client, baseURL+name)
	if err != nil {
		return nil, fmt.Errorf("fetch release asset %s: %w", name, err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("fetch release asset %s: HTTP %d", name, response.StatusCode)
	}
	return response, nil
}

func getGitHubRelease(ctx context.Context, client *http.Client, endpoint string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "jiewai-api-selfupdate")
	if endpoint == latestReleaseURL {
		request.Header.Set("Accept", "application/vnd.github+json")
		request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	response, err := client.Do(request)
	var requestErr *url.Error
	if errors.As(err, &requestErr) {
		// A redirected URL can contain a temporary GitHub asset token.
		return nil, requestErr.Err
	}
	return response, err
}

func checkReleaseAssetRedirect(request *http.Request, previous []*http.Request) error {
	if len(previous) > 5 {
		return errors.New("too many GitHub release asset redirects")
	}
	if request.URL.Scheme != "https" || request.URL.User != nil {
		return errors.New("unsafe GitHub release asset redirect")
	}
	switch strings.ToLower(request.URL.Host) {
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		request.Header.Del("Referer")
		return nil
	default:
		return errors.New("unsafe GitHub release asset redirect")
	}
}

func readReleaseBody(response *http.Response, limit int64) ([]byte, error) {
	if response.ContentLength > limit {
		return nil, fmt.Errorf("response exceeds %d bytes", limit)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return body, nil
}
