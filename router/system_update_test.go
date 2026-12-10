package router

import (
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	const path = "/api/system/update"
	const request = `{"version":"v1.0.3"}`

	f.call(t, f.login(t, admin), http.MethodPost, path, request, http.StatusOK, false)
	f.call(t, f.systemToken(t, root), http.MethodPost, path, request, http.StatusUnauthorized, false)
	_, data := f.call(t, rootSession, http.MethodGet, path, "", http.StatusOK, true)
	if status := decodeLogAccessData[selfupdate.View](t, data); status.Enabled {
		t.Fatal("unmanaged deployment offered an upgrade")
	}
	f.call(t, rootSession, http.MethodPost, path, request, http.StatusConflict, false)

	manager := selfupdate.NewManager(t.TempDir(), "v1.0.2")
	controller.SetOnlineUpdate(manager)
	t.Cleanup(func() { manager.Close(); controller.SetOnlineUpdate(nil) })
	if err := f.db.Model(&root).Update("role", model.RoleAdminUser).Error; err != nil {
		t.Fatal(err)
	}
	f.call(t, rootSession, http.MethodPost, path, request, http.StatusForbidden, false)
}

func TestOnlineUpdatePersistsJobAndRejectsUnavailablePackage(t *testing.T) {
	f := newLogAccessFixture(t)
	root := f.login(t, f.user(t, "update-root", model.RoleRootUser))
	oldMaster, oldTransport := config.IsMasterNode, http.DefaultTransport
	config.IsMasterNode = true
	http.DefaultTransport = nativeRelayTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://api.github.com/repos/Gys904/jiewai-api/releases/latest" {
			t.Errorf("unexpected upgrade request: %s", req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"tag_name":"v1.0.3","assets":[]}`))}, nil
	})
	t.Cleanup(func() { config.IsMasterNode, http.DefaultTransport = oldMaster, oldTransport })
	dir := filepath.Join(t.TempDir(), "updates")
	manager := selfupdate.NewManager(dir, "v1.0.2")
	controller.SetOnlineUpdate(manager)
	t.Cleanup(func() { manager.Close(); controller.SetOnlineUpdate(nil) })
	const path = "/api/system/update"
	_, data := f.call(t, root, http.MethodGet, path+"?check=1", "", http.StatusOK, true)
	if status := decodeLogAccessData[selfupdate.View](t, data); !status.Enabled || status.AvailableVersion != "" {
		t.Fatalf("release without assets offered an update: %s", data)
	}
	f.call(t, root, http.MethodPost, path, `{"version":"v1.0.1"}`, http.StatusBadRequest, false)
	f.call(t, root, http.MethodPost, path, `{"version":"v1.0.3","url":"https://example.invalid/binary"}`, http.StatusBadRequest, false)
	_, data = f.call(t, root, http.MethodPost, path, `{"version":"v1.0.3"}`, http.StatusAccepted, true)
	status := decodeLogAccessData[selfupdate.View](t, data)
	if status.Job == nil || status.Job.Status != selfupdate.StatusDownloading || status.Job.TargetVersion != "v1.0.3" {
		t.Fatalf("upgrade did not return the queued job: %s", data)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		state, err := selfupdate.ReadState(dir)
		if err != nil {
			t.Fatal(err)
		}
		if state.Job != nil && state.Job.Status == selfupdate.StatusFailed {
			if state.Active != nil || state.Job.Package != nil || state.Job.Error == "" {
				t.Fatalf("failed upgrade left inconsistent state: %+v", state)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("upgrade did not record its failure")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-manager.RestartRequested():
		t.Fatal("a missing update package triggered a restart")
	default:
	}
	var audit model.AuditLog
	if err := f.logDB.Where("action = ? AND target_id = ?", "system_update_start", "v1.0.3").First(&audit).Error; err != nil {
		t.Fatal(err)
	}
	if !audit.RootOnly || audit.Actor != "update-root" || audit.RequestID == "" {
		t.Fatalf("upgrade request lacks audit context: %+v", audit)
	}
}
