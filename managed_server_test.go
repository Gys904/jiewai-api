package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"jiewai-api/internal/selfupdate"
	"jiewai-api/model"
)

func TestUpgradeDrainingCanResumeExistingServer(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	gate := &upgradeDrain{next: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/active" {
			close(entered)
			<-release
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	finished := make(chan struct{})
	go func() {
		gate.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/active", nil))
		close(finished)
	}()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := gate.wait(ctx); err == nil {
		t.Error("the drain completed with a request still active")
	}
	if status := upgradeResponseStatus(gate, http.MethodGet, "/api/status"); status != http.StatusServiceUnavailable {
		t.Errorf("draining returned %d for new requests", status)
	}
	gate.resume()
	if status := upgradeResponseStatus(gate, http.MethodGet, "/api/status"); status != http.StatusNoContent {
		t.Errorf("the old server did not resume, status=%d", status)
	}
	close(release)
	<-finished
	if err := gate.wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestUncommittedVersionServesOnlyHealthCheck(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "updates")
	job := &selfupdate.Job{FromVersion: "v1.0.2", TargetVersion: "v1.0.3", Status: selfupdate.StatusVerifying}
	if err := selfupdate.WriteState(dir, selfupdate.State{Job: job}); err != nil {
		t.Fatal(err)
	}
	manager := selfupdate.NewManager(dir, job.TargetVersion)
	defer manager.Close()
	gate := &upgradeDrain{verifying: true, probe: true, version: job.TargetVersion, updates: manager, next: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})}
	probe := httptest.NewRequest(http.MethodGet, selfupdate.ReadinessPath, nil)
	probe.RemoteAddr = "127.0.0.1:30001"
	w := httptest.NewRecorder()
	gate.ServeHTTP(w, probe)
	if w.Code != http.StatusOK || w.Body.String() != "{\"data\":{\"version\":\"v1.0.3\"},\"success\":true}\n" {
		t.Fatalf("local health probe failed: %d %s", w.Code, w.Body)
	}
	if status := upgradeResponseStatus(gate, http.MethodGet, selfupdate.ReadinessPath); status != http.StatusNotFound {
		t.Fatalf("remote health probe returned %d", status)
	}
	if status := upgradeResponseStatus(gate, http.MethodPost, "/v1/chat/completions"); status != http.StatusServiceUnavailable {
		t.Fatalf("uncommitted binary accepted traffic with status %d", status)
	}
	job.Status = selfupdate.StatusSucceeded
	if err := selfupdate.WriteState(dir, selfupdate.State{Active: &selfupdate.Package{Version: job.TargetVersion}, Job: job}); err != nil {
		t.Fatal(err)
	}
	if status := upgradeResponseStatus(gate, http.MethodPost, "/v1/chat/completions"); status != http.StatusNoContent {
		t.Fatalf("committed binary failed to start serving traffic, status=%d", status)
	}
}

func TestManagedShutdownWaitsForRelaySettlement(t *testing.T) {
	release := make(chan struct{})
	model.ScheduleRelaySettlement(context.Background(), func(context.Context) { <-release })
	finished := make(chan struct{})
	go func() {
		shutdownManaged(&http.Server{}, time.Second)
		close(finished)
	}()
	select {
	case <-finished:
		t.Error("shutdown returned with a settlement still running")
	case <-time.After(25 * time.Millisecond):
	}
	close(release)
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not finish after the settlement")
	}
}

func upgradeResponseStatus(handler http.Handler, method, path string) int {
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w.Code
}
