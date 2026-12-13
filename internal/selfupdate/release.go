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
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	Repository  = "Gys904/jiewai-api"
	BinaryAsset = "jiewai-api-linux-amd64"

	releaseAPIURL          = "https://api.github.com/repos/" + Repository + "/releases"
	releaseDownloadURL     = "https://github.com/" + Repository + "/releases/download/"
	manifestAsset          = BinaryAsset + ".manifest.json"
	releasePlatform        = "linux/amd64"
	releasePageSize        = 20
	releasePageLimit       = 3
	releaseTagLimit        = 128
	releaseMetadataLimit   = 1 << 20
	releaseManifestLimit   = 4 << 10
	releaseLookupTimeout   = 15 * time.Second
	releaseManifestTimeout = 3 * time.Second
	releaseFetchTimeout    = 3 * time.Minute
	releaseCacheTTL        = 5 * time.Minute
	releaseRetryDelay      = 30 * time.Second

	releaseNewer        = "newer"
	releaseCurrent      = "current"
	releaseNotReady     = "not_ready"
	releaseIncompatible = "incompatible"
	releaseUnchecked    = "unchecked"
	releaseUnavailable  = "unavailable"
)

// ReleaseNotice is public release information, independent of installation eligibility.
type ReleaseNotice struct {
	Tag         string `json:"tag"`
	Body        string `json:"body"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt int64  `json:"published_at"`
}

// ReleaseSnapshot separates the publication comparison from install eligibility.
// CheckedAt is the last successful index refresh, in Unix seconds. Published
// may be retained for display even when ReleaseStatus is unchecked or unavailable.
type ReleaseSnapshot struct {
	Published     *ReleaseNotice `json:"published"`
	ReleaseStatus string         `json:"release_status"`
	Candidate     *Package       `json:"-"`
	Reason        string         `json:"reason,omitempty"`
	CheckedAt     int64          `json:"checked_at"`
}

type githubReleaseAsset struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

type githubRelease struct {
	TagName     string               `json:"tag_name"`
	Body        string               `json:"body"`
	Draft       *bool                `json:"draft"`
	Prerelease  *bool                `json:"prerelease"`
	PublishedAt string               `json:"published_at"`
	Assets      []githubReleaseAsset `json:"assets"`
}

type releaseManifest struct {
	Version       string `json:"version"`
	Platform      string `json:"platform"`
	Compatibility int    `json:"compatibility"`
	Asset         string `json:"asset"`
	Size          int64  `json:"size"`
	SHA256        string `json:"sha256"`
}

type releaseVersion struct {
	base, sequence string
	stage          int
}

const stableReleaseStage = 3

func parseReleaseVersion(tag string) (releaseVersion, bool) {
	if len(tag) > releaseTagLimit {
		return releaseVersion{}, false
	}
	base, suffix, prerelease := strings.Cut(tag, "-")
	if !ValidVersion(base) {
		return releaseVersion{}, false
	}
	version := releaseVersion{base: base, stage: stableReleaseStage}
	if !prerelease {
		return version, true
	}
	stage, sequence, numbered := strings.Cut(suffix, ".")
	if numbered && !ValidVersion("v0.0."+sequence) {
		return releaseVersion{}, false
	}
	switch stage {
	case "alpha":
		version.stage = 0
	case "beta":
		version.stage = 1
	case "rc":
		version.stage = 2
	default:
		return releaseVersion{}, false
	}
	version.sequence = sequence
	return version, true
}

func (v releaseVersion) newer(other releaseVersion) bool {
	if v.base != other.base {
		return IsNewer(v.base, other.base)
	}
	if v.stage != other.stage {
		return v.stage > other.stage
	}
	if len(v.sequence) != len(other.sequence) {
		return len(v.sequence) > len(other.sequence)
	}
	return v.sequence > other.sequence
}

// A completed index is immutable, including the asset metadata used by the
// separate install check. Do not follow pagination or asset URLs from GitHub.
type releaseIndex struct {
	published ReleaseNotice
	latest    releaseVersion
	stable    []githubRelease
	capped    bool
}

type releasePackages struct {
	candidate Package
	reason    string // rejection reason from the newest stable release
	// The first stable release skipped because it was not newer than the
	// running version. A lower running version can need another check.
	unverified string
	failedTag  string // highest tag whose manifest could not be fetched
	err        error
	retryAt    time.Time
}

type releaseCache struct {
	mu         sync.Mutex
	transport  http.RoundTripper
	index      *releaseIndex
	checkedAt  time.Time
	indexErr   error
	indexRetry time.Time
	indexRun   chan struct{}
	packages   releasePackages
	packageRun chan struct{}
}

var officialReleases releaseCache

// CheckReleaseNotice refreshes official release metadata only, never manifests.
func CheckReleaseNotice(ctx context.Context, current string) (ReleaseSnapshot, error) {
	return officialReleases.check(ctx, current, false)
}

// CachedReleaseNotice reads the last publication without contacting GitHub.
func CachedReleaseNotice(current string) ReleaseSnapshot {
	return officialReleases.cached(current, false)
}

// CheckReleases uses the shared index and checks installation manifests in
// a separate bounded pass. Concurrent checks share both kinds of work.
func CheckReleases(ctx context.Context, current string) (ReleaseSnapshot, error) {
	return officialReleases.check(ctx, current, true)
}

// CachedReleases reads the last release and package checks without contacting
// GitHub. An expired or failed check cannot expose a previous candidate.
func CachedReleases(current string) ReleaseSnapshot {
	return officialReleases.cached(current, true)
}

func (c *releaseCache) check(ctx context.Context, current string, install bool) (ReleaseSnapshot, error) {
	// One budget for waiting on both shared phases. The underlying refreshes
	// have their own deadlines and can serve other callers if this one leaves.
	ctx, cancel := context.WithTimeout(ctx, 2*releaseLookupTimeout)
	defer cancel()
	for {
		if err := ctx.Err(); err != nil {
			return c.cached(current, install), err
		}
		c.mu.Lock()
		now := time.Now()
		snapshot := c.snapshot(current, now, install)
		var done <-chan struct{}
		var err error
		switch {
		case !c.freshIndex(now):
			if c.indexErr != nil && now.Before(c.indexRetry) {
				err = c.indexErr
			} else {
				done = c.startIndexRefresh()
			}
		case install && snapshot.Reason == releaseUnchecked:
			done = c.startPackageCheck(current)
		case install && snapshot.Reason == releaseUnavailable && len(current) <= releaseTagLimit && IsNewer(c.packages.failedTag, current):
			if now.Before(c.packages.retryAt) {
				err = c.packages.err
			} else {
				done = c.startPackageCheck(current)
			}
		}
		c.mu.Unlock()
		if done == nil {
			return snapshot, err
		}
		select {
		case <-ctx.Done():
			return c.cached(current, install), ctx.Err()
		case <-done:
		}
	}
}

// Cache transitions hold mu, but no network request does.
func (c *releaseCache) freshIndex(now time.Time) bool {
	return c.index != nil && c.indexErr == nil && now.Before(c.checkedAt.Add(releaseCacheTTL))
}

func (c *releaseCache) startIndexRefresh() <-chan struct{} {
	if c.indexRun == nil {
		c.packages = releasePackages{}
		c.packageRun = nil // Discard any result still being checked against the old index.
		c.indexRun = make(chan struct{})
		go c.refreshIndex()
	}
	return c.indexRun
}

func (c *releaseCache) refreshIndex() {
	index, err := lookupReleaseIndex(context.Background(), c.transport)
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if err == nil {
		c.index = index
		c.checkedAt = now
	} else {
		c.indexRetry = now.Add(releaseRetryDelay)
	}
	c.indexErr = err
	close(c.indexRun)
	c.indexRun = nil
}

func (c *releaseCache) startPackageCheck(current string) <-chan struct{} {
	if c.packageRun == nil {
		c.packages = releasePackages{}
		c.packageRun = make(chan struct{})
		go c.checkPackages(c.index, current, c.packageRun)
	}
	return c.packageRun
}

func (c *releaseCache) checkPackages(index *releaseIndex, current string, done chan struct{}) {
	packages := lookupReleasePackages(context.Background(), index, current, c.transport)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.packageRun == done {
		if packages.err != nil {
			packages.retryAt = time.Now().Add(releaseRetryDelay)
		}
		c.packages = packages
		c.packageRun = nil
	}
	close(done)
}

func (c *releaseCache) cached(current string, install bool) ReleaseSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshot(current, time.Now(), install)
}

// snapshot requires mu. Return copies rather than exposing cached fields.
func (c *releaseCache) snapshot(current string, now time.Time, install bool) ReleaseSnapshot {
	out := ReleaseSnapshot{ReleaseStatus: releaseUnchecked}
	if c.index != nil {
		if notice := c.index.published; notice.Tag != "" {
			out.Published = &notice
		}
		out.CheckedAt = c.checkedAt.Unix()
	}
	if c.indexErr != nil {
		out.ReleaseStatus = releaseUnavailable
	}
	if !c.freshIndex(now) {
		if install {
			out.Reason = out.ReleaseStatus
		}
		return out
	}

	local, ok := parseReleaseVersion(current)
	switch {
	case !ok:
		out.ReleaseStatus = releaseUnavailable
	case out.Published != nil && c.index.latest.newer(local):
		out.ReleaseStatus = releaseNewer
	case c.index.capped:
		// There may be releases beyond the bounded scan. In their absence
		// we can prove a discovered tag is newer, but not that none exist.
		out.ReleaseStatus = releaseUnavailable
	default:
		out.ReleaseStatus = releaseCurrent
	}
	if !install {
		return out
	}

	packages := c.packages
	switch {
	case !ok || local.stage != stableReleaseStage:
		out.Reason = releaseUnavailable
	case IsNewer(packages.candidate.Version, current):
		out.Candidate = &packages.candidate
	case len(c.index.stable) == 0 || !IsNewer(c.index.stable[0].TagName, current):
		out.Reason = releaseCurrent
		if c.index.capped {
			out.Reason = releaseUnavailable
		}
	case IsNewer(packages.unverified, current):
		out.Reason = releaseUnchecked
	case IsNewer(packages.failedTag, current):
		out.Reason = releaseUnavailable
	case packages.reason != "":
		out.Reason = packages.reason
	default:
		out.Reason = releaseUnchecked
	}
	return out
}

func lookupReleaseIndex(ctx context.Context, transport http.RoundTripper) (*releaseIndex, error) {
	ctx, cancel := context.WithTimeout(ctx, releaseLookupTimeout)
	defer cancel()
	api := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var index releaseIndex
	seenStable := make(map[string]bool)
	for page := 1; page <= releasePageLimit; page++ {
		releases, err := fetchReleasePage(ctx, api, page)
		if err != nil {
			return nil, err
		}
		for _, release := range releases {
			version, ok := parseReleaseVersion(release.TagName)
			if !ok || release.Draft == nil || *release.Draft || release.Prerelease == nil ||
				*release.Prerelease != (version.stage != stableReleaseStage) {
				continue
			}
			if index.published.Tag == "" || version.newer(index.latest) {
				index.latest = version
				index.published = ReleaseNotice{Tag: release.TagName, Body: release.Body, Prerelease: *release.Prerelease}
				if published, err := time.Parse(time.RFC3339, release.PublishedAt); err == nil {
					index.published.PublishedAt = published.Unix()
				}
			}
			if !*release.Prerelease && !seenStable[release.TagName] {
				index.stable = append(index.stable, githubRelease{TagName: release.TagName, Assets: release.Assets})
				seenStable[release.TagName] = true
			}
		}
		if len(releases) < releasePageSize {
			break
		}
		index.capped = page == releasePageLimit
	}
	sort.Slice(index.stable, func(i, j int) bool { return IsNewer(index.stable[i].TagName, index.stable[j].TagName) })
	return &index, nil
}

func lookupReleasePackages(ctx context.Context, index *releaseIndex, current string, transport http.RoundTripper) releasePackages {
	ctx, cancel := context.WithTimeout(ctx, releaseLookupTimeout)
	defer cancel()
	assets := &http.Client{Transport: transport, CheckRedirect: checkReleaseAssetRedirect}
	var packages releasePackages
	for i, release := range index.stable {
		if !IsNewer(release.TagName, current) {
			packages.unverified = release.TagName
			break
		}
		if err := ctx.Err(); err != nil {
			packages.recordFailure(release.TagName, err)
			break
		}
		// A slow/broken manifest must not consume the whole search budget.
		request, stop := context.WithTimeout(ctx, releaseManifestTimeout)
		pkg, reason, err := release.updatePackage(request, assets)
		if err == nil && request.Err() != nil {
			err = fmt.Errorf("verify release manifest for %s: %w", release.TagName, request.Err())
		}
		stop()
		if err != nil {
			packages.recordFailure(release.TagName, err)
			continue
		}
		if i == 0 {
			packages.reason = reason
		}
		if pkg.Version != "" {
			packages.candidate = pkg
			break
		}
	}
	return packages
}

func (p *releasePackages) recordFailure(tag string, err error) {
	if p.err == nil {
		p.failedTag, p.err = tag, err
	}
}

func fetchReleasePage(ctx context.Context, client *http.Client, page int) ([]githubRelease, error) {
	endpoint := fmt.Sprintf("%s?per_page=%d&page=%d", releaseAPIURL, releasePageSize, page)
	response, err := getGitHubRelease(ctx, client, endpoint)
	if err != nil {
		return nil, fmt.Errorf("fetch GitHub release metadata: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch GitHub release metadata: HTTP %d", response.StatusCode)
	}
	body, err := readReleaseBody(response, releaseMetadataLimit)
	if err != nil {
		return nil, fmt.Errorf("read GitHub release metadata: %w", err)
	}
	var releases []githubRelease
	if err := json.Unmarshal(body, &releases); err != nil {
		return nil, fmt.Errorf("decode GitHub release metadata: %w", err)
	}
	if releases == nil || len(releases) > releasePageSize {
		return nil, errors.New("invalid GitHub release metadata page")
	}
	return releases, nil
}

func (release githubRelease) updatePackage(ctx context.Context, client *http.Client) (Package, string, error) {
	var binary, manifest githubReleaseAsset
	for _, asset := range release.Assets {
		switch asset.Name {
		case BinaryAsset:
			if binary.Name != "" {
				return Package{}, releaseNotReady, nil
			}
			binary = asset
		case manifestAsset:
			if manifest.Name != "" {
				return Package{}, releaseNotReady, nil
			}
			manifest = asset
		}
	}
	binaryDigest := releaseAssetDigest(binary, MaxPackageSize)
	manifestDigest := releaseAssetDigest(manifest, releaseManifestLimit)
	if binaryDigest == "" || manifestDigest == "" {
		return Package{}, releaseNotReady, nil
	}

	response, err := getGitHubRelease(ctx, client, releaseAssetURL(release.TagName, manifestAsset))
	if err != nil {
		return Package{}, "", fmt.Errorf("fetch release manifest for %s: %w", release.TagName, err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return Package{}, releaseNotReady, nil
	}
	if response.StatusCode != http.StatusOK {
		return Package{}, "", fmt.Errorf("fetch release manifest for %s: HTTP %d", release.TagName, response.StatusCode)
	}
	if response.ContentLength >= 0 && response.ContentLength != manifest.Size {
		return Package{}, releaseNotReady, nil
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, manifest.Size+1))
	if err != nil {
		return Package{}, "", fmt.Errorf("read release manifest for %s: %w", release.TagName, err)
	}
	if int64(len(body)) != manifest.Size || fmt.Sprintf("%x", sha256.Sum256(body)) != manifestDigest {
		return Package{}, releaseNotReady, nil
	}

	var info releaseManifest
	if err := json.Unmarshal(body, &info); err != nil || info.Version != release.TagName ||
		info.Platform != releasePlatform || info.Asset != BinaryAsset || info.Compatibility <= 0 ||
		info.Size != binary.Size || !strings.EqualFold(info.SHA256, binaryDigest) {
		return Package{}, releaseNotReady, nil
	}
	if info.Compatibility != Compatibility {
		return Package{}, releaseIncompatible, nil
	}
	return Package{Version: info.Version, SHA256: binaryDigest, Size: binary.Size}, "", nil
}

func releaseAssetDigest(asset githubReleaseAsset, limit int64) string {
	if asset.State != "uploaded" || asset.Size <= 0 || asset.Size > limit {
		return ""
	}
	const prefix = "sha256:"
	digest, ok := strings.CutPrefix(asset.Digest, prefix)
	if !ok || len(digest) != 2*sha256.Size {
		return ""
	}
	var decoded [sha256.Size]byte
	if _, err := hex.Decode(decoded[:], []byte(digest)); err != nil {
		return ""
	}
	return strings.ToLower(digest)
}

func releaseAssetURL(version, name string) string {
	return releaseDownloadURL + url.PathEscape(version) + "/" + name
}

// Download streams the selected official binary with a size limit. Use
// StagePackage as the destination's owner: it checks the streamed SHA-256 and
// publishes the file atomically. It must discard any bytes on an error.
func Download(ctx context.Context, pkg Package, dst io.Writer) error {
	return download(ctx, pkg, dst, nil)
}

func download(ctx context.Context, pkg Package, dst io.Writer, transport http.RoundTripper) error {
	if err := validatePackage(pkg); err != nil {
		return fmt.Errorf("invalid release package metadata: %w", err)
	}
	if len(pkg.Version) > releaseTagLimit {
		return errors.New("release package version exceeds the tag length limit")
	}
	if dst == nil {
		return errors.New("release download requires a destination writer")
	}

	client := &http.Client{
		Transport:     transport,
		Timeout:       releaseFetchTimeout,
		CheckRedirect: checkReleaseAssetRedirect,
	}
	response, err := getGitHubRelease(ctx, client, releaseAssetURL(pkg.Version, BinaryAsset))
	if err != nil {
		return fmt.Errorf("fetch release binary: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch release binary: HTTP %d", response.StatusCode)
	}
	if response.ContentLength >= 0 && response.ContentLength != pkg.Size {
		return fmt.Errorf("release binary size mismatch: expected %d, got %d", pkg.Size, response.ContentLength)
	}

	written, err := io.Copy(dst, io.LimitReader(response.Body, pkg.Size))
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
	return nil
}

var (
	errUnsafeAssetRedirect = errors.New("unsafe GitHub release asset redirect")
	errTooManyRedirects    = errors.New("too many GitHub release asset redirects")
)

func getGitHubRelease(ctx context.Context, client *http.Client, endpoint string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "jiewai-api-selfupdate")
	if request.URL.Host == "api.github.com" {
		request.Header.Set("Accept", "application/vnd.github+json")
		request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	response, err := client.Do(request)
	if err != nil {
		// Both the redirected URL and an invalid Location header can contain
		// temporary asset tokens, so do not propagate raw request errors.
		for _, known := range []error{context.Canceled, context.DeadlineExceeded, errUnsafeAssetRedirect, errTooManyRedirects} {
			if errors.Is(err, known) {
				return nil, known
			}
		}
		return nil, errors.New("request to GitHub releases failed")
	}
	return response, nil
}

func checkReleaseAssetRedirect(request *http.Request, previous []*http.Request) error {
	if len(previous) > 5 {
		return errTooManyRedirects
	}
	if request.URL.Scheme != "https" || request.URL.User != nil {
		return errUnsafeAssetRedirect
	}
	switch strings.ToLower(request.URL.Host) {
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		request.Header.Del("Referer")
		return nil
	default:
		return errUnsafeAssetRedirect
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
