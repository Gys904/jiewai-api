package router

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jiewai-api/common"
	"jiewai-api/common/config"
	"jiewai-api/controller"
	"jiewai-api/internal/selfupdate"
	"jiewai-api/model"
)

func TestOnlineUpdateRequiresCurrentRootSession(t *testing.T) {
	f := newLogAccessFixture(t)
	root := f.user(t, "update-root", model.RoleRootUser)
	admin := f.user(t, "update-admin", model.RoleAdminUser)
	rootSession := f.login(t, root)
	adminSession := f.login(t, admin)
	const path = "/api/admin/system/update"
	const request = `{"version":"v1.0.3","request_id":"11111111111111111111111111111111","previous_job_id":""}`

	f.call(t, adminSession, http.MethodPost, path, request, http.StatusOK, false)
	f.call(t, adminSession, http.MethodGet, path, "", http.StatusOK, false)
	f.call(t, f.systemToken(t, root), http.MethodPost, path, request, http.StatusUnauthorized, false)
	_, data := f.call(t, rootSession, http.MethodGet, path, "", http.StatusOK, true)
	if status := decodeLogAccessData[selfupdate.View](t, data); status.Enabled || status.UnavailableReason != "unmanaged" {
		t.Fatal("unmanaged deployment offered an upgrade")
	}
	f.call(t, rootSession, http.MethodPost, path, request, http.StatusConflict, false)
	f.call(t, adminSession, http.MethodGet, "/api/admin/system/releases", "", http.StatusOK, true)
	f.call(t, logAccessAuth{}, http.MethodGet, "/api/admin/system/releases", "", http.StatusUnauthorized, false)

	manager := selfupdate.NewManager(t.TempDir(), "v1.0.2")
	controller.SetOnlineUpdate(manager)
	t.Cleanup(func() { manager.Close(); controller.SetOnlineUpdate(nil) })
	if err := f.db.Model(&root).Update("role", model.RoleAdminUser).Error; err != nil {
		t.Fatal(err)
	}
	f.call(t, rootSession, http.MethodPost, path, request, http.StatusForbidden, false)
	f.call(t, rootSession, http.MethodGet, path, "", http.StatusForbidden, false)
}

func TestOnlineUpdateSelectsBeforeEnqueueAndKeepsJobID(t *testing.T) {
	f := newLogAccessFixture(t)
	root := f.login(t, f.user(t, "update-root", model.RoleRootUser))
	admin := f.login(t, f.user(t, "update-admin", model.RoleAdminUser))
	const (
		current       = "v1.0.2"
		candidate     = "v1.0.3"
		published     = "v1.0.4"
		rootPath      = "/api/admin/system/update"
		releasePath   = "/api/admin/system/releases"
		tarball       = "fixture release binary"
		manifestAsset = selfupdate.BinaryAsset + ".manifest.json"
		assetBase     = "https://github.com/" + selfupdate.Repository + "/releases/download/" + candidate + "/"
		requestID     = "11111111111111111111111111111111"
		anotherID     = "22222222222222222222222222222222"
	)
	oldMaster, oldTransport, oldVersion := config.IsMasterNode, http.DefaultTransport, common.Version
	config.IsMasterNode, common.Version = true, current
	t.Cleanup(func() {
		config.IsMasterNode, http.DefaultTransport, common.Version = oldMaster, oldTransport, oldVersion
	})
	request := func(version, id, previous string) string {
		return fmt.Sprintf(`{"version":%q,"request_id":%q,"previous_job_id":%q}`, version, id, previous)
	}
	binaryHash := sha256.Sum256([]byte(tarball))
	binaryDigest := hex.EncodeToString(binaryHash[:])
	manifest, err := json.Marshal(map[string]any{
		"version": candidate, "platform": "linux/amd64", "compatibility": selfupdate.Compatibility,
		"asset": selfupdate.BinaryAsset, "size": len(tarball), "sha256": binaryDigest,
	})
	if err != nil {
		t.Fatal(err)
	}
	manifestHash := sha256.Sum256(manifest)
	releases, err := json.Marshal([]map[string]any{
		{"tag_name": published, "draft": false, "prerelease": false, "published_at": "2026-12-13T12:00:00Z", "assets": []any{}},
		{"tag_name": candidate, "draft": false, "prerelease": false, "published_at": "2026-12-12T12:00:00Z", "assets": []map[string]any{
			{"name": selfupdate.BinaryAsset, "state": "uploaded", "size": len(tarball), "digest": "sha256:" + binaryDigest},
			{"name": manifestAsset, "state": "uploaded", "size": len(manifest), "digest": "sha256:" + hex.EncodeToString(manifestHash[:])},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var discovery, manifests, downloads atomic.Int32
	http.DefaultTransport = nativeRelayTransport(func(req *http.Request) (*http.Response, error) {
		var body string
		status := http.StatusOK
		switch {
		case req.URL.Host == "api.github.com" && req.URL.Path == "/repos/"+selfupdate.Repository+"/releases":
			discovery.Add(1)
			body = string(releases)
		case req.URL.String() == assetBase+manifestAsset:
			manifests.Add(1)
			body = string(manifest)
		case req.URL.String() == assetBase+selfupdate.BinaryAsset:
			downloads.Add(1)
			// An expected transfer failure records a terminal job without executing a package.
			status = http.StatusServiceUnavailable
		default:
			t.Errorf("unexpected upgrade request: %s", req.URL)
			status = http.StatusNotFound
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}, nil
	})

	dir := filepath.Join(t.TempDir(), "updates")
	manager := selfupdate.NewManager(dir, current)
	controller.SetOnlineUpdate(manager)
	t.Cleanup(func() { manager.Close(); controller.SetOnlineUpdate(nil) })
	f.call(t, root, http.MethodPost, rootPath, request(published, requestID, ""), http.StatusBadRequest, false)
	if discovery.Load() != 0 || manifests.Load() != 0 {
		t.Fatal("submit must not find a different target on the network")
	}
	_, notice := f.call(t, admin, http.MethodGet, releasePath+"?check=1", "", http.StatusOK, true)
	fields := decodeLogAccessData[map[string]json.RawMessage](t, notice)
	if len(fields) != 4 || fields["published"] == nil || fields["checked_at"] == nil || string(fields["current_version"]) != `"`+current+`"` || string(fields["release_status"]) != `"newer"` {
		t.Fatalf("release summary must include comparison without candidate or job state: %s", notice)
	}
	if manifests.Load() != 0 || downloads.Load() != 0 {
		t.Fatal("release summary must not fetch installer assets")
	}
	_, data := f.call(t, root, http.MethodGet, rootPath+"?check=1", "", http.StatusOK, true)
	status := decodeLogAccessData[selfupdate.View](t, data)
	if !status.Enabled || status.AvailableVersion != candidate || status.Published == nil || status.Published.Tag != published || status.ReleaseStatus != "newer" {
		t.Fatalf("published release was not separated from the compatible target: %s", data)
	}
	checkedLists, checkedManifests := discovery.Load(), manifests.Load()
	if checkedLists > 1 || checkedManifests > 1 {
		t.Fatal("notice and installer did not share the release index")
	}
	f.call(t, root, http.MethodPost, rootPath, request("v1.0.1", requestID, ""), http.StatusBadRequest, false)
	f.call(t, root, http.MethodPost, rootPath, request(published, requestID, ""), http.StatusBadRequest, false)
	f.call(t, root, http.MethodPost, rootPath, request(candidate, "invalid-id", ""), http.StatusBadRequest, false)
	f.call(t, root, http.MethodPost, rootPath, request(candidate, requestID, anotherID), http.StatusConflict, false)
	f.call(t, root, http.MethodPost, rootPath, strings.TrimSuffix(request(candidate, requestID, ""), "}")+`,"url":"https://example.invalid/binary"}`, http.StatusBadRequest, false)
	if state, err := selfupdate.ReadState(dir); err != nil || state.Job != nil {
		t.Fatalf("invalid or stale submissions must not queue a job: %v", err)
	}

	body := request(candidate, requestID, "")
	_, data = f.call(t, root, http.MethodPost, rootPath, body, http.StatusAccepted, true)
	status = decodeLogAccessData[selfupdate.View](t, data)
	if status.Job == nil || status.Job.ID != requestID || status.Job.Status != selfupdate.StatusDownloading || status.Job.TargetVersion != candidate {
		t.Fatalf("queued update does not have its requested receipt: %s", data)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, data = f.call(t, root, http.MethodGet, rootPath, "", http.StatusOK, true)
		status = decodeLogAccessData[selfupdate.View](t, data)
		if status.Job == nil || status.Job.ID != requestID {
			t.Fatalf("job ID changed during polling: %s", data)
		}
		if status.Job.Status == selfupdate.StatusFailed {
			if status.Job.Error == "" {
				t.Fatal("failed job has no terminal message")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("upgrade did not record its transfer failure")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// A missing 202 can be recovered by polling or replaying the exact receipt.
	_, replay := f.call(t, root, http.MethodPost, rootPath, body, http.StatusAccepted, true)
	receipt := decodeLogAccessData[selfupdate.View](t, replay)
	if receipt.Job == nil || receipt.Job.ID != requestID || receipt.Job.Status != selfupdate.StatusFailed {
		t.Fatalf("replay did not return the existing failed job: %s", replay)
	}
	f.call(t, root, http.MethodPost, rootPath, request(candidate, anotherID, ""), http.StatusConflict, false)
	f.call(t, root, http.MethodPost, rootPath, request(published, requestID, requestID), http.StatusConflict, false)

	if discovery.Load() != checkedLists || manifests.Load() != checkedManifests || downloads.Load() != 1 {
		t.Fatalf("enqueue, replay or polling repeated remote work: %d lists, %d manifests, %d downloads", discovery.Load(), manifests.Load(), downloads.Load())
	}
	select {
	case <-manager.RestartRequested():
		t.Fatal("a failed package transfer triggered a restart")
	default:
	}
	var audits []model.AuditLog
	if err := f.logDB.Where("action = ? AND target_id = ?", "system_update_start", candidate).Find(&audits).Error; err != nil || len(audits) != 1 {
		t.Fatalf("expected one enqueue audit, got %d: %v", len(audits), err)
	}
	if audit := audits[0]; !audit.RootOnly || audit.Actor != "update-root" || audit.RequestID == "" || audit.Route != rootPath {
		t.Fatalf("upgrade request lacks audit context: %+v", audit)
	}

	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte("unreadable fixture state"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, unavailable := f.call(t, root, http.MethodGet, rootPath, "", http.StatusOK, true)
	view := decodeLogAccessData[selfupdate.View](t, unavailable)
	if view.Enabled || view.UnavailableReason != "state_unavailable" || view.Job == nil || view.Job.ID != requestID {
		t.Fatalf("unavailable local state must retain the known task without enabling install: %s", unavailable)
	}
	if discovery.Load() != checkedLists || manifests.Load() != checkedManifests {
		t.Fatal("unavailable local state triggered remote discovery")
	}
}
