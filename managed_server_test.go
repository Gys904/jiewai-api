package main

import (
	"context"
	"net"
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

const relayRecoveryTestVersion = "v1.0.3"

func TestTrialRelayRecoveryWaitsForActivation(t *testing.T) {
	for _, tt := range []struct {
		name     string
		activate bool
	}{
		{name: "activate without normal traffic", activate: true},
		{name: "stop before activation"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "updates")
			if err := selfupdate.WriteState(dir, selfupdate.State{Active: &selfupdate.Package{Version: "v1.0.2"}}); err != nil {
				t.Fatal(err)
			}
			manager := selfupdate.NewManager(dir, relayRecoveryTestVersion)
			defer manager.Close()
			started := make(chan struct{})
			listener, cancel, exited := startRecoveryTestServer(t, manager, filepath.Join(dir, "ready.json"), func(ctx context.Context) {
				close(started)
				<-ctx.Done()
			})

			if status := servingTestStatus(t, listener, selfupdate.ReadinessPath); status != http.StatusOK {
				t.Fatalf("trial readiness probe returned %d before activation", status)
			}
			select {
			case <-started:
				t.Fatal("trial started recovery before activation")
			case <-time.After(250 * time.Millisecond):
			}
			if tt.activate {
				if err := selfupdate.WriteState(dir, selfupdate.State{Active: &selfupdate.Package{Version: relayRecoveryTestVersion}}); err != nil {
					t.Fatal(err)
				}
				waitForServerTestSignal(t, started, "activated trial did not start recovery without normal traffic")
			}
			cancel()
			waitForServerTestExit(t, exited, 0)
			if !tt.activate {
				select {
				case <-started:
					t.Fatal("canceled trial started recovery without activation")
				default:
				}
			}
		})
	}
}

func TestServingJoinsRelayRecovery(t *testing.T) {
	for _, tt := range []struct {
		name          string
		managed       bool
		closeListener bool
	}{
		{name: "standalone signal"},
		{name: "managed boot without ready file", managed: true},
		{name: "listener failure", closeListener: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "updates")
			var manager *selfupdate.Manager
			// Standalone ignores even a stale readiness path that could not be written.
			readyFile := filepath.Join(dir, "ready.json")
			if tt.managed {
				manager = selfupdate.NewManager(dir, relayRecoveryTestVersion)
				defer manager.Close()
				readyFile = ""
			}
			started, canceled := make(chan struct{}), make(chan struct{})
			release := make(chan struct{})
			released := false
			defer func() {
				if !released {
					close(release)
				}
			}()
			listener, cancel, exited := startRecoveryTestServer(t, manager, readyFile, func(ctx context.Context) {
				close(started)
				<-ctx.Done()
				close(canceled)
				<-release
			})

			waitForServerTestSignal(t, started, "normal boot waited for launcher activation")
			if !tt.managed && !tt.closeListener {
				if status := servingTestStatus(t, listener, selfupdate.ReadinessPath); status != http.StatusNoContent {
					t.Fatalf("standalone server did not use the original handler, status=%d", status)
				}
			}
			wantExit := 0
			if tt.closeListener {
				if err := listener.Close(); err != nil {
					t.Fatal(err)
				}
				wantExit = 1
			} else {
				cancel()
			}
			waitForServerTestSignal(t, canceled, "server exit did not cancel recovery")
			select {
			case code := <-exited:
				t.Fatalf("server returned %d before recovery stopped", code)
			case <-time.After(25 * time.Millisecond):
			}
			close(release)
			released = true
			waitForServerTestExit(t, exited, wantExit)
		})
	}
}

func TestManagedShutdownWaitsForRelaySettlement(t *testing.T) {
	release := make(chan struct{})
	model.ScheduleRelaySettlement(context.Background(), func(context.Context) { <-release })
	finished := make(chan struct{})
	go func() {
		shutdownHTTPServer(&http.Server{}, time.Second)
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

func startRecoveryTestServer(t *testing.T, manager *selfupdate.Manager, readyFile string, recoverCharges func(context.Context)) (net.Listener, context.CancelFunc, <-chan int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = listener.Close()
	})
	exited := make(chan int, 1)
	go func() {
		info := selfupdate.BuildInfo{Version: relayRecoveryTestVersion, Compatibility: selfupdate.Compatibility}
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		exited <- serveHTTPListener(ctx, listener, handler, manager, readyFile, info, recoverCharges)
	}()
	return listener, cancel, exited
}

func servingTestStatus(t *testing.T, listener net.Listener, path string) int {
	t.Helper()
	client := &http.Client{Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Get("http://" + listener.Addr().String() + path)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	return response.StatusCode
}

func waitForServerTestSignal(t *testing.T, done <-chan struct{}, message string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal(message)
	}
}

func waitForServerTestExit(t *testing.T, exited <-chan int, want int) {
	t.Helper()
	select {
	case got := <-exited:
		if got != want {
			t.Fatalf("server returned %d, want %d", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not exit after recovery stopped")
	}
}

func upgradeResponseStatus(handler http.Handler, method, path string) int {
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w.Code
}
