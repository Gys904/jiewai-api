package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testReleaseBinary = "release binary fixture"
	testReleaseBase   = "https://github.com/Gys904/jiewai-api/releases/download/"
	testBinaryURL     = testReleaseBase + "v1.2.3/jiewai-api-linux-amd64"
	testManifestURL   = testBinaryURL + ".manifest.json"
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

func releaseTestJSON(t *testing.T, value any) string {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func releaseTestPage(page int) string {
	return fmt.Sprintf("https://api.github.com/repos/Gys904/jiewai-api/releases?per_page=20&page=%d", page)
}

func releaseTestPackage(version string) Package {
	return Package{
		Version: version,
		SHA256:  fmt.Sprintf("%x", sha256.Sum256([]byte(testReleaseBinary))),
		Size:    int64(len(testReleaseBinary)),
	}
}

func releaseTestManifest(pkg Package) releaseManifest {
	return releaseManifest{
		Version: pkg.Version, Platform: "linux/amd64", Compatibility: Compatibility,
		Asset: BinaryAsset, Size: pkg.Size, SHA256: pkg.SHA256,
	}
}

func releaseTestRecord(version string, prerelease bool) githubRelease {
	return githubRelease{TagName: version, Draft: new(bool), Prerelease: &prerelease}
}

func releaseTestReady(pkg Package, manifest string) githubRelease {
	release := releaseTestRecord(pkg.Version, false)
	release.Assets = []githubReleaseAsset{
		{Name: BinaryAsset, State: "uploaded", Size: pkg.Size, Digest: "sha256:" + strings.ToUpper(pkg.SHA256)},
		{Name: manifestAsset, State: "uploaded", Size: int64(len(manifest)), Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(manifest)))},
	}
	return release
}

func releaseTestSnapshot(index *releaseIndex, packages releasePackages, current string) ReleaseSnapshot {
	cache := releaseCache{index: index, packages: packages, checkedAt: time.Now()}
	return cache.cached(current, true)
}

func TestReleaseCatalogSelectsGreatestCompatibleStableAcrossPages(t *testing.T) {
	pkg := releaseTestPackage("v2.10.0")
	manifest := releaseTestJSON(t, releaseTestManifest(pkg))
	lowerPkg := releaseTestPackage("v2.9.0")
	lower := releaseTestReady(lowerPkg, releaseTestJSON(t, releaseTestManifest(lowerPkg))) // never fetched
	incompatiblePkg := releaseTestPackage("v3.0.0")
	incompatibleInfo := releaseTestManifest(incompatiblePkg)
	incompatibleInfo.Compatibility++
	incompatibleManifest := releaseTestJSON(t, incompatibleInfo)
	corrupt := releaseTestReady(releaseTestPackage("v4.0.0"), manifest)
	legacy := releaseTestRecord("v5.0.0", false)
	legacy.Assets = append(corrupt.Assets[:1:1], githubReleaseAsset{Name: BinaryAsset + ".sha256", State: "uploaded", Size: 100})

	preview := releaseTestRecord("v6.0.0-rc.10", true)
	preview.Body = "Changes"
	preview.PublishedAt = "2026-12-01T00:00:00Z"
	draft := releaseTestRecord("v7.0.0", false)
	*draft.Draft = true
	page1 := []githubRelease{
		lower,
		legacy,
		draft,
		releaseTestRecord("v8.0.0-rc.1", false),
		releaseTestRecord("v8.0.0", true),
		releaseTestRecord("v8.0.0-patch.1", true),
		releaseTestRecord("v08.0.0", false),
		{TagName: "v9.0.0"}, // missing GitHub draft/prerelease flags
		releaseTestRecord("v6.0.0-rc.2", true),
		releaseTestRecord("v6.0.0-beta.99", true),
	}
	for len(page1) < releasePageSize {
		page1 = append(page1, releaseTestRecord(fmt.Sprintf("v1.0.%d", len(page1)), false))
	}
	page2 := []githubRelease{releaseTestReady(pkg, manifest), corrupt, preview, releaseTestReady(incompatiblePkg, incompatibleManifest)}
	steps := []struct{ url, body string }{
		{releaseTestPage(1), releaseTestJSON(t, page1)},
		{releaseTestPage(2), releaseTestJSON(t, page2)},
		{testReleaseBase + "v4.0.0/" + manifestAsset, strings.Repeat("!", len(manifest))},
		{testReleaseBase + "v3.0.0/" + manifestAsset, incompatibleManifest},
		{testReleaseBase + "v2.10.0/" + manifestAsset, manifest},
	}
	var calls int
	transport := releaseTestTransport(func(request *http.Request) (*http.Response, error) {
		if calls >= len(steps) || request.URL.String() != steps[calls].url {
			t.Fatalf("unexpected request #%d: %s", calls+1, request.URL)
		}
		if calls < 2 && (request.Header.Get("Accept") != "application/vnd.github+json" || request.Header.Get("X-GitHub-Api-Version") != "2022-11-28") {
			t.Fatalf("missing GitHub API headers: %v", request.Header)
		}
		response := releaseTestResponse(http.StatusOK, steps[calls].body)
		response.Header.Set("Link", `<https://untrusted.example.test/list>; rel="next"`)
		calls++
		return response, nil
	})
	ctx := context.Background()
	index, err := lookupReleaseIndex(ctx, transport)
	if err != nil || calls != 2 {
		t.Fatalf("index made %d requests: %v", calls, err)
	}
	const current = "v2.0.0"
	packages := lookupReleasePackages(ctx, index, current, transport)
	if packages.err != nil || calls != len(steps) {
		t.Fatalf("install check made %d total requests: %v", calls, packages.err)
	}
	snapshot := releaseTestSnapshot(index, packages, current)
	wantNotice := ReleaseNotice{Tag: preview.TagName, Body: preview.Body, Prerelease: true, PublishedAt: 1796083200}
	if snapshot.Published == nil || *snapshot.Published != wantNotice || snapshot.ReleaseStatus != releaseNewer ||
		snapshot.Candidate == nil || *snapshot.Candidate != pkg || snapshot.Reason != "" {
		t.Fatalf("got %+v, published=%+v candidate=%+v", snapshot, snapshot.Published, snapshot.Candidate)
	}
	if got := releaseTestSnapshot(index, packages, pkg.Version); got.Candidate != nil || got.Reason != releaseNotReady {
		t.Fatalf("offered an equal or older package: %+v", got)
	}
	if got := releaseTestSnapshot(index, packages, legacy.TagName); got.Candidate != nil || got.Reason != releaseCurrent || got.ReleaseStatus != releaseNewer {
		t.Fatalf("prerelease was considered installable or not announced: %+v", got)
	}
}

func TestSupportedPublishedReleaseTags(t *testing.T) {
	ordered := []string{"v1.9.99", "v1.10.0-alpha", "v1.10.0-alpha.0", "v1.10.0-alpha.10", "v1.10.0-beta", "v1.10.0-rc", "v1.10.0", "v1.10.1-alpha"}
	var previous releaseVersion
	for i, tag := range ordered {
		version, ok := parseReleaseVersion(tag)
		if !ok || (i > 0 && !version.newer(previous)) {
			t.Fatalf("invalid ordering of supported tag %q (previous %+v)", tag, previous)
		}
		previous = version
	}
	for _, tag := range []string{"1.0.0", "v1.00.0", "v1.0.0-rc.01", "v1.0.0-rc.", "v1.0.0-rc.1.2", "v1.0.0-RC", "v1.0.0-preview", "v1.0.0+build", "v1.0.0\n", "v" + strings.Repeat("1", 124) + ".0.0"} {
		if _, ok := parseReleaseVersion(tag); ok {
			t.Errorf("accepted unsupported tag %q", tag)
		}
	}
}

func TestReleaseManifestValidation(t *testing.T) {
	pkg := releaseTestPackage("v1.2.3")
	for _, test := range []struct {
		name, reason, raw string
		changeManifest    func(*releaseManifest)
		changeAssets      func(*githubRelease)
		changeResponse    func(*http.Response)
		noManifestRequest bool
	}{
		{name: "validated manifest"},
		{name: "other compatibility", changeManifest: func(m *releaseManifest) { m.Compatibility++ }, reason: releaseIncompatible},
		{name: "zero compatibility", changeManifest: func(m *releaseManifest) { m.Compatibility = 0 }, reason: releaseNotReady},
		{name: "different version", changeManifest: func(m *releaseManifest) { m.Version = "v1.2.4" }, reason: releaseNotReady},
		{name: "different platform", changeManifest: func(m *releaseManifest) { m.Platform = "linux/arm64" }, reason: releaseNotReady},
		{name: "different asset", changeManifest: func(m *releaseManifest) { m.Asset = "other" }, reason: releaseNotReady},
		{name: "different binary size", changeManifest: func(m *releaseManifest) { m.Size++ }, reason: releaseNotReady},
		{name: "different binary digest", changeManifest: func(m *releaseManifest) { m.SHA256 = strings.Repeat("0", 64) }, reason: releaseNotReady},
		{name: "non-object manifest", raw: "null", reason: releaseNotReady},
		{name: "malformed manifest", raw: "{}{}", reason: releaseNotReady},
		{name: "binary is missing", changeAssets: func(r *githubRelease) { r.Assets = r.Assets[1:] }, noManifestRequest: true, reason: releaseNotReady},
		{name: "manifest is missing", changeAssets: func(r *githubRelease) { r.Assets = r.Assets[:1] }, noManifestRequest: true, reason: releaseNotReady},
		{name: "duplicate binary", changeAssets: func(r *githubRelease) { r.Assets = append(r.Assets, r.Assets[0]) }, noManifestRequest: true, reason: releaseNotReady},
		{name: "duplicate manifest", changeAssets: func(r *githubRelease) { r.Assets = append(r.Assets, r.Assets[1]) }, noManifestRequest: true, reason: releaseNotReady},
		{name: "binary not uploaded", changeAssets: func(r *githubRelease) { r.Assets[0].State = "starter" }, noManifestRequest: true, reason: releaseNotReady},
		{name: "manifest not uploaded", changeAssets: func(r *githubRelease) { r.Assets[1].State = "open" }, noManifestRequest: true, reason: releaseNotReady},
		{name: "unreported binary digest", changeAssets: func(r *githubRelease) { r.Assets[0].Digest = "" }, noManifestRequest: true, reason: releaseNotReady},
		{name: "invalid manifest digest", changeAssets: func(r *githubRelease) { r.Assets[1].Digest = "sha256:bad" }, noManifestRequest: true, reason: releaseNotReady},
		{name: "invalid binary size", changeAssets: func(r *githubRelease) { r.Assets[0].Size = MaxPackageSize + 1 }, noManifestRequest: true, reason: releaseNotReady},
		{name: "oversized manifest", changeAssets: func(r *githubRelease) { r.Assets[1].Size = releaseManifestLimit + 1 }, noManifestRequest: true, reason: releaseNotReady},
		{name: "manifest metadata length mismatch", changeAssets: func(r *githubRelease) { r.Assets[1].Size++ }, reason: releaseNotReady},
		{name: "manifest metadata digest mismatch", changeAssets: func(r *githubRelease) { r.Assets[1].Digest = "sha256:" + strings.Repeat("0", 64) }, reason: releaseNotReady},
		{name: "manifest not available yet", changeResponse: func(r *http.Response) { r.StatusCode = http.StatusNotFound }, reason: releaseNotReady},
		{name: "unknown content length with extra bytes", changeResponse: func(r *http.Response) {
			r.ContentLength = -1
			r.Body = io.NopCloser(io.MultiReader(r.Body, strings.NewReader("  ")))
		}, reason: releaseNotReady},
	} {
		t.Run(test.name, func(t *testing.T) {
			info := releaseTestManifest(pkg)
			if test.changeManifest != nil {
				test.changeManifest(&info)
			}
			body := test.raw
			if body == "" {
				body = releaseTestJSON(t, info)
			}
			release := releaseTestReady(pkg, body)
			if test.changeAssets != nil {
				test.changeAssets(&release)
			}
			var calls int
			client := &http.Client{Transport: releaseTestTransport(func(request *http.Request) (*http.Response, error) {
				if request.URL.String() != testManifestURL {
					t.Fatalf("unexpected request %s", request.URL)
				}
				calls++
				response := releaseTestResponse(http.StatusOK, body)
				if test.changeResponse != nil {
					test.changeResponse(response)
				}
				return response, nil
			})}
			got, reason, err := release.updatePackage(context.Background(), client)
			if err != nil || (test.noManifestRequest && calls != 0) || (!test.noManifestRequest && calls != 1) {
				t.Fatalf("check made %d manifest requests: %v", calls, err)
			}
			if reason != test.reason {
				t.Fatalf("got reason %q, want %q", reason, test.reason)
			}
			if test.reason == "" && got != pkg || test.reason != "" && got != (Package{}) {
				t.Fatalf("unexpected candidate %+v", got)
			}
		})
	}
}

func TestReleaseMetadataLimits(t *testing.T) {
	t.Run("bounded pages", func(t *testing.T) {
		body := releaseTestJSON(t, make([]githubRelease, releasePageSize))
		calls := 0
		index, err := lookupReleaseIndex(context.Background(), releaseTestTransport(func(request *http.Request) (*http.Response, error) {
			calls++
			if request.URL.String() != releaseTestPage(calls) || calls > releasePageLimit {
				t.Fatalf("unexpected page request: %s", request.URL)
			}
			return releaseTestResponse(http.StatusOK, body), nil
		}))
		if err != nil || calls != releasePageLimit {
			t.Fatalf("index made %d requests: %v", calls, err)
		}
		if got := releaseTestSnapshot(index, releasePackages{}, "v1.2.3"); got.ReleaseStatus != releaseUnavailable || got.Reason != releaseUnavailable {
			t.Fatalf("incomplete scan claimed to have ruled out newer releases: %+v", got)
		}
	})
	for _, test := range []struct {
		name, body, wantErr string
		status              int
	}{
		{name: "no published releases", status: http.StatusOK, body: "[]"},
		{name: "not found", status: http.StatusNotFound, wantErr: "HTTP 404"},
		{name: "rate limited", status: http.StatusForbidden, wantErr: "HTTP 403"},
		{name: "API redirect", status: http.StatusFound, wantErr: "HTTP 302"},
		{name: "malformed JSON", status: http.StatusOK, body: "{", wantErr: "decode"},
		{name: "not an array", status: http.StatusOK, body: "null", wantErr: "invalid GitHub release metadata page"},
		{name: "too many releases in one page", status: http.StatusOK, body: releaseTestJSON(t, make([]githubRelease, releasePageSize+1)), wantErr: "invalid GitHub release metadata page"},
		{name: "oversized metadata", status: http.StatusOK, body: strings.Repeat(" ", releaseMetadataLimit+1), wantErr: "exceeds"},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			_, err := lookupReleaseIndex(context.Background(), releaseTestTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				if request.URL.String() != releaseTestPage(1) || calls != 1 {
					t.Fatalf("unexpected request %s", request.URL)
				}
				response := releaseTestResponse(test.status, test.body)
				response.ContentLength = -1
				response.Header.Set("Location", "https://api.github.com/repos/someone/other/releases")
				return response, nil
			}))
			if calls != 1 || (test.wantErr == "" && err != nil) || (test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr))) {
				t.Fatalf("got %v after %d requests, want error containing %q", err, calls, test.wantErr)
			}
		})
	}
}

func TestReleaseCacheRetainsNoticeButNotInstallability(t *testing.T) {
	const current = "v1.2.2"
	pkg := releaseTestPackage("v1.2.3")
	manifest := releaseTestJSON(t, releaseTestManifest(pkg))
	metadata := releaseTestJSON(t, []githubRelease{releaseTestReady(pkg, manifest)})
	var calls, stage atomic.Int32
	cache := releaseCache{transport: releaseTestTransport(func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		switch request.URL.String() {
		case releaseTestPage(1):
			if stage.Load() == 1 {
				return releaseTestResponse(http.StatusServiceUnavailable, ""), nil
			}
			return releaseTestResponse(http.StatusOK, metadata), nil
		case testManifestURL:
			if stage.Load() == 2 {
				return releaseTestResponse(http.StatusServiceUnavailable, ""), nil
			}
			return releaseTestResponse(http.StatusOK, manifest), nil
		default:
			return nil, fmt.Errorf("unexpected request %s", request.URL)
		}
	})}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if got := cache.cached(current, true); got.ReleaseStatus != releaseUnchecked || got.Reason != releaseUnchecked || got.CheckedAt != 0 || got.Published != nil || got.Candidate != nil {
		t.Fatalf("unchecked cache: %+v", got)
	}
	ready, err := cache.check(ctx, current, true)
	if err != nil || ready.CheckedAt == 0 || ready.Candidate == nil || *ready.Candidate != pkg || ready.Published == nil || ready.Published.Tag != pkg.Version {
		t.Fatalf("ready cache: %+v, %v", ready, err)
	}
	candidateJSON := releaseTestJSON(t, ready)
	if strings.Contains(candidateJSON, pkg.SHA256) || strings.Contains(candidateJSON, "candidate") || !strings.Contains(candidateJSON, `"release_status":"newer"`) {
		t.Fatalf("candidate details leaked or release status omitted: %s", candidateJSON)
	}
	ready.Candidate.Version = "v9.0.0"
	ready.Published.Tag = "v9.0.0"
	if fresh, err := cache.check(ctx, current, true); err != nil || fresh.Candidate == nil || *fresh.Candidate != pkg || fresh.Published.Tag != pkg.Version || calls.Load() != 2 {
		t.Fatalf("fresh cache: %+v, %v after %d requests", fresh, err, calls.Load())
	}

	stage.Store(1)
	cache.mu.Lock()
	cache.checkedAt = time.Now().Add(-releaseCacheTTL)
	staleAt := cache.checkedAt.Unix()
	cache.mu.Unlock()
	for _, running := range []string{current, pkg.Version} {
		stale := cache.cached(running, true)
		if stale.Candidate != nil || stale.Reason != releaseUnchecked || stale.ReleaseStatus != releaseUnchecked ||
			stale.Published == nil || stale.Published.Tag != pkg.Version || stale.CheckedAt != staleAt || calls.Load() != 2 {
			t.Fatalf("expired snapshot: %+v", stale)
		}
	}
	failed, err := cache.check(ctx, pkg.Version, false)
	if err == nil || failed.Candidate != nil || failed.Reason != "" || failed.ReleaseStatus != releaseUnavailable ||
		failed.Published == nil || failed.Published.Tag != pkg.Version || failed.CheckedAt != staleAt || calls.Load() != 3 {
		t.Fatalf("failed index: %+v, %v after %d requests", failed, err, calls.Load())
	}
	if failed, err := cache.check(ctx, current, true); err == nil || failed.Reason != releaseUnavailable || failed.Candidate != nil || calls.Load() != 3 {
		t.Fatalf("index failure wasn't shared: %+v, %v after %d requests", failed, err, calls.Load())
	}

	stage.Store(2)
	cache.mu.Lock()
	cache.indexRetry = time.Time{}
	cache.mu.Unlock()
	notice, err := cache.check(ctx, current, false)
	if err != nil || notice.ReleaseStatus != releaseNewer || notice.Published == nil || notice.CheckedAt <= staleAt || calls.Load() != 4 {
		t.Fatalf("refreshed index: %+v, %v after %d requests", notice, err, calls.Load())
	}
	if got := cache.cached(current, true); got.Candidate != nil || got.Reason != releaseUnchecked {
		t.Fatalf("index-only refresh made an old package eligible: %+v", got)
	}
	for i := 0; i < 2; i++ {
		failed, err := cache.check(ctx, current, true)
		if err == nil || failed.Candidate != nil || failed.Reason != releaseUnavailable || failed.ReleaseStatus != releaseNewer ||
			failed.CheckedAt != notice.CheckedAt || calls.Load() != 5 {
			t.Fatalf("install failure was not cached separately: %+v, %v after %d requests", failed, err, calls.Load())
		}
	}
	if got, err := cache.check(ctx, current, false); err != nil || got.Reason != "" || got.ReleaseStatus != releaseNewer || calls.Load() != 5 {
		t.Fatalf("install failure poisoned a fresh notice: %+v, %v", got, err)
	}
}

func TestReleaseCacheCoalescesConcurrentChecks(t *testing.T) {
	pkg := releaseTestPackage("v1.2.3")
	manifest := releaseTestJSON(t, releaseTestManifest(pkg))
	metadata := releaseTestJSON(t, []githubRelease{releaseTestReady(pkg, manifest)})
	entered, unblock := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	cache := releaseCache{transport: releaseTestTransport(func(request *http.Request) (*http.Response, error) {
		call := calls.Add(1)
		switch request.URL.String() {
		case releaseTestPage(1):
			if call == 1 {
				close(entered)
				select {
				case <-unblock:
				case <-request.Context().Done():
					return nil, request.Context().Err()
				}
			}
			return releaseTestResponse(http.StatusOK, metadata), nil
		case testManifestURL:
			return releaseTestResponse(http.StatusOK, manifest), nil
		default:
			return nil, fmt.Errorf("unexpected request %s", request.URL)
		}
	})}
	timeout, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	first, cancel := context.WithCancel(timeout)
	defer cancel()
	firstResult := make(chan error, 1)
	go func() {
		_, err := cache.check(first, "v1.2.2", false)
		firstResult <- err
	}()
	select {
	case <-entered:
	case <-timeout.Done():
		t.Fatal("refresh never began")
	}

	type result struct {
		snapshot ReleaseSnapshot
		err      error
	}
	otherResults := make(chan result, 10)
	for i := 0; i < cap(otherResults); i++ {
		go func() {
			snapshot, err := cache.check(timeout, "v1.2.2", true)
			otherResults <- result{snapshot, err}
		}()
	}
	if snapshot := cache.cached(pkg.Version, true); snapshot.Reason != releaseUnchecked || snapshot.ReleaseStatus != releaseUnchecked || calls.Load() != 1 {
		t.Fatalf("cached read triggered or saw an incomplete refresh: %+v", snapshot)
	}
	cancel()
	if err := <-firstResult; !errors.Is(err, context.Canceled) {
		t.Fatalf("first caller: %v", err)
	}
	close(unblock)
	for i := 0; i < cap(otherResults); i++ {
		got := <-otherResults
		if got.err != nil || got.snapshot.Candidate == nil || *got.snapshot.Candidate != pkg {
			t.Fatalf("coalesced check: %+v, %v", got.snapshot, got.err)
		}
	}
	if snapshot := cache.cached(pkg.Version, true); snapshot.Candidate != nil || snapshot.Reason != releaseCurrent || snapshot.ReleaseStatus != releaseCurrent || calls.Load() != 2 {
		t.Fatalf("expected shared catalog but no same-version candidate: %+v (%d requests)", snapshot, calls.Load())
	}
}

func TestReleaseNoticeUsesSharedIndexWithoutWaitingForManifests(t *testing.T) {
	pkg := releaseTestPackage("v1.2.3")
	manifest := releaseTestJSON(t, releaseTestManifest(pkg))
	preview := releaseTestRecord("v1.3.0-rc.2", true)
	metadata := releaseTestJSON(t, []githubRelease{preview, releaseTestReady(pkg, manifest)})
	entered, unblock := make(chan struct{}), make(chan struct{})
	var pages, manifests atomic.Int32
	cache := releaseCache{transport: releaseTestTransport(func(request *http.Request) (*http.Response, error) {
		switch request.URL.String() {
		case releaseTestPage(1):
			pages.Add(1)
			return releaseTestResponse(http.StatusOK, metadata), nil
		case testManifestURL:
			if manifests.Add(1) == 1 {
				close(entered)
				select {
				case <-unblock:
				case <-request.Context().Done():
					return nil, request.Context().Err()
				}
			}
			return releaseTestResponse(http.StatusOK, manifest), nil
		default:
			return nil, fmt.Errorf("unexpected request %s", request.URL)
		}
	})}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, tc := range []struct{ current, status string }{
		{"v1.2.2", releaseNewer},
		{"v1.3.0-rc.1", releaseNewer},
		{preview.TagName, releaseCurrent},
		{"v1.3.0-rc.10", releaseCurrent},
		{"v1.3.0", releaseCurrent},
		{"v1.03.0", releaseUnavailable},
	} {
		got, err := cache.check(ctx, tc.current, false)
		if err != nil || got.Candidate != nil || got.Reason != "" || got.ReleaseStatus != tc.status ||
			got.Published == nil || got.Published.Tag != preview.TagName || manifests.Load() != 0 || pages.Load() != 1 {
			t.Fatalf("%s: notice fetched a manifest or compared incorrectly: %+v, %v", tc.current, got, err)
		}
	}

	const current = "v1.2.2"
	result := make(chan ReleaseSnapshot, 1)
	go func() {
		got, _ := cache.check(ctx, current, true)
		result <- got
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("manifest check did not begin")
	}
	if got, err := cache.check(ctx, current, false); err != nil || got.ReleaseStatus != releaseNewer || got.Candidate != nil || got.Reason != "" {
		t.Fatalf("notice waited for manifest: %+v, %v", got, err)
	}
	close(unblock)
	if got := <-result; got.Candidate == nil || *got.Candidate != pkg || pages.Load() != 1 || manifests.Load() != 1 {
		t.Fatalf("install check did not reuse the shared index: %+v", got)
	}
	if got := cache.cached(current, false); got.Candidate != nil || got.Reason != "" {
		t.Fatalf("cached notice leaked installer state: %+v", got)
	}
}

func TestReleaseManifestFailuresFallBackWithinBudget(t *testing.T) {
	var records []githubRelease
	var steps []string
	want := releaseTestPackage("v1.2.3")
	wantManifest := releaseTestJSON(t, releaseTestManifest(want))
	for _, version := range []string{"v1.2.6", "v1.2.5", "v1.2.4", want.Version, "v1.2.2"} {
		pkg := releaseTestPackage(version)
		records = append(records, releaseTestReady(pkg, releaseTestJSON(t, releaseTestManifest(pkg))))
		steps = append(steps, testReleaseBase+version+"/"+manifestAsset)
	}
	metadata := releaseTestJSON(t, records)
	var manifests atomic.Int32
	cache := releaseCache{transport: releaseTestTransport(func(request *http.Request) (*http.Response, error) {
		if request.URL.String() == releaseTestPage(1) {
			return releaseTestResponse(http.StatusOK, metadata), nil
		}
		i := int(manifests.Add(1)) - 1
		if i >= 4 || request.URL.String() != steps[i] {
			t.Errorf("unexpected manifest request #%d: %s", i+1, request.URL)
			return nil, errors.New("unexpected request")
		}
		if deadline, ok := request.Context().Deadline(); !ok || time.Until(deadline) > releaseManifestTimeout {
			t.Errorf("manifest request did not have its own bounded deadline: %v", deadline)
		}
		switch i {
		case 0:
			return releaseTestResponse(http.StatusServiceUnavailable, ""), nil
		case 1:
			return nil, context.DeadlineExceeded
		case 2:
			response := releaseTestResponse(http.StatusFound, "")
			response.Header.Set("Location", "https://untrusted.example.test/manifest?token=do-not-log")
			return response, nil
		default:
			return releaseTestResponse(http.StatusOK, wantManifest), nil
		}
	})}
	got, err := cache.check(context.Background(), "v1.2.2", true)
	if err != nil || got.Candidate == nil || *got.Candidate != want || got.Published == nil || got.Published.Tag != records[0].TagName ||
		got.ReleaseStatus != releaseNewer || got.Reason != "" || manifests.Load() != 4 {
		t.Fatalf("bad fallback after %d manifests: %+v, %v", manifests.Load(), got, err)
	}
	// A caller already running the fallback release must not see it as
	// installable or mistake the higher manifests' failures for 'current'.
	if got, err := cache.check(context.Background(), want.Version, true); err == nil || got.Candidate != nil ||
		got.Reason != releaseUnavailable || got.ReleaseStatus != releaseNewer || manifests.Load() != 4 {
		t.Fatalf("reused fallback without a newer verified package: %+v, %v", got, err)
	}
}

func TestReleaseCacheDiscardsPackageCheckFromSupersededIndex(t *testing.T) {
	const current = "v1.2.2"
	pkg := releaseTestPackage("v1.2.3")
	manifest := releaseTestJSON(t, releaseTestManifest(pkg))
	oldMetadata := releaseTestJSON(t, []githubRelease{releaseTestReady(pkg, manifest)})
	newMetadata := releaseTestJSON(t, []githubRelease{releaseTestRecord("v1.2.4", false)})
	entered, unblock := make(chan struct{}), make(chan struct{})
	var pages atomic.Int32
	cache := releaseCache{transport: releaseTestTransport(func(request *http.Request) (*http.Response, error) {
		switch request.URL.String() {
		case releaseTestPage(1):
			if pages.Add(1) == 1 {
				return releaseTestResponse(http.StatusOK, oldMetadata), nil
			}
			return releaseTestResponse(http.StatusOK, newMetadata), nil
		case testManifestURL:
			close(entered)
			select {
			case <-unblock:
				return releaseTestResponse(http.StatusOK, manifest), nil
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
		default:
			return nil, fmt.Errorf("unexpected request %s", request.URL)
		}
	})}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	result := make(chan ReleaseSnapshot, 1)
	go func() {
		got, _ := cache.check(ctx, current, true)
		result <- got
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("manifest check did not begin")
	}
	cache.mu.Lock()
	cache.checkedAt = time.Now().Add(-releaseCacheTTL)
	cache.mu.Unlock()
	if got, err := cache.check(ctx, current, false); err != nil || got.Published == nil || got.Published.Tag != "v1.2.4" {
		t.Fatalf("could not refresh index during install check: %+v, %v", got, err)
	}
	close(unblock)
	if got := <-result; got.Candidate != nil || got.Reason != releaseNotReady {
		t.Fatalf("superseded package became eligible: %+v", got)
	}
	if got := cache.cached(current, true); got.Candidate != nil || got.Reason != releaseNotReady {
		t.Fatalf("superseded check repopulated cache: %+v", got)
	}
}

func TestReleaseCheckDoesNotFetchCurrentOrOlderManifests(t *testing.T) {
	pkg := releaseTestPackage("v1.2.3")
	manifest := releaseTestJSON(t, releaseTestManifest(pkg))
	metadata := releaseTestJSON(t, []githubRelease{releaseTestReady(pkg, manifest)})
	var manifests atomic.Int32
	cache := releaseCache{transport: releaseTestTransport(func(request *http.Request) (*http.Response, error) {
		switch request.URL.String() {
		case releaseTestPage(1):
			return releaseTestResponse(http.StatusOK, metadata), nil
		case testManifestURL:
			manifests.Add(1)
			return releaseTestResponse(http.StatusOK, manifest), nil
		default:
			return nil, fmt.Errorf("unexpected request %s", request.URL)
		}
	})}
	for _, tc := range []struct{ current, reason, status string }{
		{pkg.Version, releaseCurrent, releaseCurrent},
		{"v1.2.4", releaseCurrent, releaseCurrent},
		{"v1.2.3-rc.1", releaseUnavailable, releaseNewer},
		{"invalid build version", releaseUnavailable, releaseUnavailable},
	} {
		got, err := cache.check(context.Background(), tc.current, true)
		if err != nil || got.Candidate != nil || got.Reason != tc.reason || got.ReleaseStatus != tc.status || manifests.Load() != 0 {
			t.Fatalf("%s: expected no lookup of ineligible package, got %+v and %v", tc.current, got, err)
		}
	}
	const older = "v1.2.2"
	if got := cache.cached(older, true); got.Candidate != nil || got.Reason != releaseUnchecked || got.ReleaseStatus != releaseNewer {
		t.Fatalf("unverified package appeared for older current version: %+v", got)
	}
	if got, err := cache.check(context.Background(), older, true); err != nil || got.Candidate == nil || *got.Candidate != pkg || manifests.Load() != 1 {
		t.Fatalf("older version did not get package: %+v, %v", got, err)
	}
}

func TestManifestAndDownloadUseOnlyOfficialURLs(t *testing.T) {
	pkg := releaseTestPackage("v1.2.3")
	manifest := releaseTestJSON(t, releaseTestManifest(pkg))
	metadata := releaseTestJSON(t, []githubRelease{releaseTestReady(pkg, manifest)})
	metadata = strings.ReplaceAll(metadata, `"state":"uploaded"`, `"state":"uploaded","browser_download_url":"https://untrusted.example.test/asset"`)
	const manifestCDN = "https://release-assets.githubusercontent.com/manifest?token=manifest"
	const binaryCDN = "https://objects.githubusercontent.com/binary?token=binary"
	steps := []struct{ url, location, body string }{
		{url: releaseTestPage(1), body: metadata},
		{url: testManifestURL, location: manifestCDN},
		{url: manifestCDN, body: manifest},
		{url: testBinaryURL, location: binaryCDN},
		{url: binaryCDN, body: testReleaseBinary},
	}
	calls := 0
	transport := releaseTestTransport(func(request *http.Request) (*http.Response, error) {
		if calls >= len(steps) || request.URL.String() != steps[calls].url || request.Method != http.MethodGet {
			t.Fatalf("unexpected request #%d: %s %s", calls+1, request.Method, request.URL)
		}
		step := steps[calls]
		calls++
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
	index, err := lookupReleaseIndex(ctx, transport)
	if err != nil {
		t.Fatal(err)
	}
	packages := lookupReleasePackages(ctx, index, "v1.2.2", transport)
	if packages.err != nil || packages.candidate != pkg {
		t.Fatalf("package candidate %+v, error %v", packages.candidate, packages.err)
	}
	var dst bytes.Buffer
	if err := download(ctx, pkg, &dst, transport); err != nil {
		t.Fatal(err)
	}
	if got := dst.String(); got != testReleaseBinary || calls != len(steps) {
		t.Fatalf("got %q in %d requests, want %q in %d requests", got, calls, testReleaseBinary, len(steps))
	}
}

func TestDownloadRejectsUnsafeRedirects(t *testing.T) {
	for _, location := range []string{
		"http://release-assets.githubusercontent.com/asset",
		"https://release-assets.githubusercontent.com.example.test/asset",
		"https://untrusted.example.test/asset",
		"https://redirect-user:redirect-password@objects.githubusercontent.com/asset",
		"https://objects.githubusercontent.com:8443/asset",
		"https://github.com/someone/else/releases/download/v1.2.3/jiewai-api-linux-amd64",
	} {
		t.Run(location, func(t *testing.T) {
			transport := releaseTestTransport(func(request *http.Request) (*http.Response, error) {
				if request.URL.String() != testBinaryURL {
					t.Fatalf("unsafe redirect followed to %s", request.URL)
				}
				response := releaseTestResponse(http.StatusFound, "")
				response.Header.Set("Location", location)
				return response, nil
			})
			err := download(context.Background(), releaseTestPackage("v1.2.3"), io.Discard, transport)
			if !errors.Is(err, errUnsafeAssetRedirect) || strings.Contains(err.Error(), "redirect-user") {
				t.Fatalf("got %v, want an unsafe redirect error without credentials", err)
			}
		})
	}
	for _, location := range []string{
		"https://objects.githubusercontent.com/loop?token=do-not-log",
		"https://objects.githubusercontent.com/invalid%zz?token=do-not-log",
	} {
		t.Run(location, func(t *testing.T) {
			calls := 0
			err := download(context.Background(), releaseTestPackage("v1.2.3"), io.Discard, releaseTestTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				if calls > 6 || request.Header.Get("Referer") != "" {
					t.Fatalf("unbounded or token-leaking redirect to %s", request.URL)
				}
				response := releaseTestResponse(http.StatusFound, "")
				response.Header.Set("Location", location)
				return response, nil
			}))
			if err == nil || strings.Contains(err.Error(), "do-not-log") {
				t.Fatalf("got %v, want a bounded redirect error without temporary tokens", err)
			}
		})
	}
}

func TestDownloadBoundsBinaryTransfer(t *testing.T) {
	pkg := releaseTestPackage("v1.2.3")
	for _, test := range []struct {
		name, body, wantErr string
		unknownSize         bool
	}{
		{name: "content length mismatch", body: "short", wantErr: "size mismatch"},
		{name: "binary truncated", body: "short", unknownSize: true, wantErr: "size mismatch"},
		{name: "binary exceeds expected size", body: testReleaseBinary + "!", unknownSize: true, wantErr: "exceeds expected size"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var dst bytes.Buffer
			err := download(context.Background(), pkg, &dst, releaseTestTransport(func(request *http.Request) (*http.Response, error) {
				if request.URL.String() != testBinaryURL {
					t.Fatalf("unexpected request %s", request.URL)
				}
				response := releaseTestResponse(http.StatusOK, test.body)
				if test.unknownSize {
					response.ContentLength = -1
				}
				return response, nil
			}))
			if err == nil || !strings.Contains(err.Error(), test.wantErr) || int64(dst.Len()) > pkg.Size || (!test.unknownSize && dst.Len() != 0) {
				t.Fatalf("got a %d-byte transfer and %v, want error containing %q", dst.Len(), err, test.wantErr)
			}
		})
	}
}

func TestStagingRejectsBinaryDigestMismatch(t *testing.T) {
	pkg := releaseTestPackage("v1.2.3")
	dir := filepath.Join(t.TempDir(), "updates")
	err := StagePackage(dir, pkg, func(dst io.Writer) error {
		return download(context.Background(), pkg, dst, releaseTestTransport(func(request *http.Request) (*http.Response, error) {
			if request.URL.String() != testBinaryURL {
				t.Fatalf("unexpected request %s", request.URL)
			}
			return releaseTestResponse(http.StatusOK, strings.Repeat("b", int(pkg.Size))), nil
		}))
	})
	if err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("staged binary with a mismatched digest: %v", err)
	}
	if _, err := os.Stat(packagePath(dir, pkg)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging left a binary at the package path: %v", err)
	}
}

func TestDownloadRejectsInvalidPackageBeforeHTTP(t *testing.T) {
	transport := releaseTestTransport(func(request *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected request %s", request.URL)
		return nil, nil
	})
	for _, change := range []func(*Package){
		func(pkg *Package) { pkg.Version = "v1.2.3/../other" },
		func(pkg *Package) { pkg.Version = "v" + strings.Repeat("1", releaseTagLimit) + ".0.0" },
		func(pkg *Package) { pkg.Size = 0 },
		func(pkg *Package) { pkg.Size = MaxPackageSize + 1 },
		func(pkg *Package) { pkg.SHA256 = "sha256:" + pkg.SHA256 },
	} {
		pkg := releaseTestPackage("v1.2.3")
		change(&pkg)
		if err := download(context.Background(), pkg, io.Discard, transport); err == nil {
			t.Fatalf("accepted invalid package %+v", pkg)
		}
	}
}
