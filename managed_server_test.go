package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"jiewai-api/internal/selfupdate"
	"jiewai-api/model"
)

func TestUpgradeDrainingCanResumeExistingServer(t *testing.T) {
	entered := make(chan struct{})
	release, releaseRequest := serverTestBlock(t)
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
	waitForServerTestSignal(t, entered, "request did not reach the gate")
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
	releaseRequest()
	waitForServerTestSignal(t, finished, "the original request did not finish")
	if err := gate.wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestControlledStartupWaitsForExplicitAdmission(t *testing.T) {
	for _, outcome := range []string{"admit", "reject", "cancel"} {
		t.Run(outcome, func(t *testing.T) {
			port := make(chan int, 1)
			decision := make(chan error, 1)
			activated, started := make(chan struct{}), make(chan struct{})
			listener, cancel, exited := startTestServer(t, nil, serverLifecycle{
				waitForAdmission: func(ctx context.Context, boundPort int) error {
					port <- boundPort
					select {
					case err := <-decision:
						return err
					case <-ctx.Done():
						return ctx.Err()
					}
				},
				activate: func() restartManager {
					close(activated)
					// A controlled fallback can be admitted without an installer.
					return nil
				},
				recoverCharges: func(context.Context) error {
					close(started)
					return nil
				},
			})
			if got := receiveServerTestValue(t, port, "startup did not enter admission"); got != listener.Addr().(*net.TCPAddr).Port {
				t.Fatalf("reported port %d does not match bound listener %s", got, listener.Addr())
			}
			assertPublicListenerFenced(t, listener)
			assertNoServerTestSignal(t, activated, "startup activated before admission")
			assertNoServerTestSignal(t, started, "recovery started before admission")

			switch outcome {
			case "admit":
				decision <- nil
				waitForServerTestSignal(t, activated, "admitted startup did not activate")
				waitForServerTestSignal(t, started, "admitted startup did not start recovery")
				if got := servingTestStatus(t, listener, "/api/status"); got != http.StatusNoContent {
					t.Fatalf("admitted startup returned HTTP %d", got)
				}
				cancel()
				waitForServerTestExit(t, exited, 0)
			case "reject":
				decision <- errors.New("test admission rejected")
				waitForServerTestExit(t, exited, 1)
			case "cancel":
				cancel()
				waitForServerTestExit(t, exited, 0)
			}
			if outcome != "admit" {
				assertNoServerTestSignal(t, activated, "unadmitted startup activated")
				assertNoServerTestSignal(t, started, "unadmitted startup started recovery")
			}
		})
	}
}

func assertPublicListenerFenced(t *testing.T, listener net.Listener) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("GET /api/status HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	var netErr net.Error
	if n, err := conn.Read(make([]byte, 1)); n != 0 || !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("public listener was not fenced: read %d byte(s), %v", n, err)
	}
}

func TestServingJoinsRelayRecovery(t *testing.T) {
	for _, tt := range []struct {
		name          string
		controlled    bool
		closeListener bool
	}{
		{name: "standalone signal"},
		{name: "controlled signal without installer", controlled: true},
		{name: "listener failure", closeListener: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			started, canceled := make(chan struct{}), make(chan struct{})
			release, releaseRecovery := serverTestBlock(t)
			lifecycle := serverLifecycle{recoverCharges: func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				close(canceled)
				<-release
				return ctx.Err()
			}}
			if tt.controlled {
				lifecycle.waitForAdmission = func(context.Context, int) error { return nil }
			}
			listener, cancel, exited := startTestServer(t, nil, lifecycle)
			waitForServerTestSignal(t, started, "normal boot did not start recovery")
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
			releaseRecovery()
			waitForServerTestExit(t, exited, wantExit)
		})
	}
}

func TestUpgradeHandsOffAfterHandlersRecoveryAndSettlement(t *testing.T) {
	const jobID = "matching-job"
	manager := newServerTestManager(nil)
	handlerStarted, recoveryStarted, settlementStarted := make(chan struct{}), make(chan struct{}), make(chan struct{})
	holdHandler, releaseHandler := serverTestBlock(t)
	holdRecovery, releaseRecovery := serverTestBlock(t)
	holdSettlement, releaseSettlement := serverTestBlock(t)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/active" {
			close(handlerStarted)
			<-holdHandler
			model.ScheduleRelaySettlement(context.Background(), func(context.Context) {
				close(settlementStarted)
				<-holdSettlement
			})
		}
		w.WriteHeader(http.StatusNoContent)
	})
	listener, _, exited := startTestServer(t, handler, serverLifecycle{
		activate: func() restartManager { return manager },
		recoverCharges: func(ctx context.Context) error {
			close(recoveryStarted)
			select {
			case <-holdRecovery:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	})
	active := startServerTestRequest(listener, "/active")
	waitForServerTestSignal(t, handlerStarted, "old process did not start the request")
	waitForServerTestSignal(t, recoveryStarted, "old process did not start recovery")
	manager.restart <- jobID
	waitForServerStatus(t, listener, http.StatusServiceUnavailable)
	assertNoServerTestSignal(t, manager.handedOff, "handoff ran before the active handler completed")
	assertNoServerTestSignal(t, manager.closed, "manager closed before handoff")
	releaseHandler()
	waitForServerTestSignal(t, active, "handler did not finish")
	waitForServerTestSignal(t, settlementStarted, "handler did not start its settlement")
	releaseRecovery()
	select {
	case <-manager.handedOff:
		t.Fatal("handoff ran before the handler's settlement completed")
	case <-time.After(25 * time.Millisecond):
	}
	releaseSettlement()
	if got := receiveServerTestValue(t, manager.handedOff, "no durable handoff after drain"); got != jobID {
		t.Fatalf("handed off job %q, want %q", got, jobID)
	}
	waitForServerTestExit(t, exited, selfupdate.RestartExitCode)
	waitForServerTestSignal(t, manager.closed, "restart did not close manager")
	assertNoServerTestSignal(t, manager.failed, "successful handoff failed a job")
}

func TestUpgradeTimeoutResumesLiveServer(t *testing.T) {
	for _, work := range []string{"handler", "settlement", "recovery"} {
		t.Run(work, func(t *testing.T) {
			manager := newServerTestManager(nil)
			hold, release := serverTestBlock(t)
			started, finished := make(chan struct{}), make(chan struct{})
			block := func() {
				close(started)
				<-hold
				close(finished)
			}
			lifecycle := serverLifecycle{activate: func() restartManager { return manager }, drainTimeout: 100 * time.Millisecond}
			if work == "recovery" {
				lifecycle.recoverCharges = func(ctx context.Context) error {
					close(started)
					select {
					case <-hold:
						close(finished)
						return nil
					case <-ctx.Done():
						close(finished)
						return ctx.Err()
					}
				}
			}
			listener, cancel, exited := startTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/active" {
					block()
				}
				w.WriteHeader(http.StatusNoContent)
			}), lifecycle)
			switch work {
			case "handler":
				_ = startServerTestRequest(listener, "/active")
			case "settlement":
				model.ScheduleRelaySettlement(context.Background(), func(context.Context) { block() })
			}
			waitForServerTestSignal(t, started, "no active work to drain")
			const jobID = "timed-out-job"
			manager.restart <- jobID
			if got := receiveServerTestValue(t, manager.failed, "timed-out job was not failed"); got != jobID {
				t.Fatalf("failed job %q, want %q", got, jobID)
			}
			waitForServerStatus(t, listener, http.StatusNoContent)
			assertNoServerTestSignal(t, finished, "timed-out upgrade interrupted live work")
			assertNoServerTestSignal(t, manager.handedOff, "timed-out upgrade ran handoff")
			assertNoServerTestSignal(t, manager.closed, "timed-out upgrade closed manager")
			release()
			waitForServerTestSignal(t, finished, "live work did not finish after upgrade failed")
			cancel()
			waitForServerTestExit(t, exited, 0)
		})
	}
}

func TestUpgradeHandoffIOFailureResumesBeforeFailureBookkeeping(t *testing.T) {
	const jobID = "handoff-io-failure"
	manager := newServerTestManager(errors.New("state storage not writable"))
	holdFailure, releaseFailure := serverTestBlock(t)
	manager.onFail = func() { <-holdFailure }
	listener, cancel, exited := startTestServer(t, nil, serverLifecycle{activate: func() restartManager { return manager }})
	manager.restart <- jobID
	if got := receiveServerTestValue(t, manager.handedOff, "handoff was not attempted"); got != jobID {
		t.Fatalf("attempted handoff of job %q, want %q", got, jobID)
	}
	if got := receiveServerTestValue(t, manager.failed, "handoff error did not fail job"); got != jobID {
		t.Fatalf("failed job %q, want %q", got, jobID)
	}
	if got := servingTestStatus(t, listener, "/api/status"); got != http.StatusNoContent {
		t.Fatalf("HTTP was still paused during failure bookkeeping: %d", got)
	}
	assertNoServerTestSignal(t, manager.closed, "handoff error closed manager")
	releaseFailure()
	cancel()
	waitForServerTestExit(t, exited, 0)
}

func TestUpgradeTimeoutIncludesHandoffAndIgnoresLateSuccess(t *testing.T) {
	const jobID = "late-handoff"
	const timeout = 500 * time.Millisecond
	manager := newServerTestManager(nil)
	results := make(chan error, 1)
	deadlines := make(chan time.Time, 1)
	manager.handoff = func(ctx context.Context) <-chan error {
		deadline, _ := ctx.Deadline()
		deadlines <- deadline
		return results
	}
	entered := make(chan struct{})
	hold, release := serverTestBlock(t)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/active" {
			close(entered)
			<-hold
		}
		w.WriteHeader(http.StatusNoContent)
	})
	listener, cancel, exited := startTestServer(t, handler, serverLifecycle{
		activate: func() restartManager { return manager }, drainTimeout: timeout,
	})
	active := startServerTestRequest(listener, "/active")
	waitForServerTestSignal(t, entered, "request did not start")
	manager.restart <- jobID
	waitForServerStatus(t, listener, http.StatusServiceUnavailable)
	latestDeadline := time.Now().Add(timeout)
	release()
	waitForServerTestSignal(t, active, "active request did not finish")
	if got := receiveServerTestValue(t, deadlines, "handoff never started"); got.After(latestDeadline) {
		t.Fatalf("handoff reset the drain deadline: %v > %v", got, latestDeadline)
	}
	if got := receiveServerTestValue(t, manager.failed, "waiting for the handoff did not time out"); got != jobID {
		t.Fatalf("failed job %q, want %q", got, jobID)
	}
	waitForServerStatus(t, listener, http.StatusNoContent)
	results <- nil // The journal write returned successfully after the attempt ended.
	if got := servingTestStatus(t, listener, "/api/status"); got != http.StatusNoContent {
		t.Fatalf("late handoff did not leave the old server serving: %d", got)
	}
	assertNoServerTestSignal(t, manager.closed, "late handoff closed manager")
	cancel()
	waitForServerTestExit(t, exited, 0)
}

func TestUpgradeRejectsReadyHandoffResultOnCancellation(t *testing.T) {
	const jobID = "canceled-at-result"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	manager := newServerTestManager(nil)
	manager.handoff = func(context.Context) <-chan error {
		result := make(chan error, 1)
		result <- nil
		cancel()
		return result
	}
	if tryUpgradeHandoff(ctx, &upgradeDrain{}, manager, jobID, time.Second) {
		t.Fatal("server accepted success after its attempt had been canceled")
	}
	if got := receiveServerTestValue(t, manager.failed, "abandoned handoff was not failed"); got != jobID {
		t.Fatalf("failed job %q, want %q", got, jobID)
	}
}

func TestManagedShutdownWaitsForRelaySettlement(t *testing.T) {
	release, releaseSettlement := serverTestBlock(t)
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
	releaseSettlement()
	waitForServerTestSignal(t, finished, "shutdown did not finish after the settlement")
}

type serverTestManager struct {
	restart, failed, handedOff chan string
	closed                     chan struct{}
	handoffErr                 error
	handoff                    func(context.Context) <-chan error
	onFail                     func()
}

func newServerTestManager(handoffErr error) *serverTestManager {
	return &serverTestManager{
		restart: make(chan string, 1), failed: make(chan string, 1), handedOff: make(chan string, 1),
		closed: make(chan struct{}), handoffErr: handoffErr,
	}
}

func (m *serverTestManager) RestartRequested() <-chan string { return m.restart }
func (m *serverTestManager) Fail(jobID, _ string) {
	m.failed <- jobID
	if m.onFail != nil {
		m.onFail()
	}
}
func (m *serverTestManager) Handoff(ctx context.Context, jobID string) <-chan error {
	m.handedOff <- jobID
	if m.handoff != nil {
		return m.handoff(ctx)
	}
	result := make(chan error, 1)
	result <- m.handoffErr
	return result
}
func (m *serverTestManager) Close() { close(m.closed) }

func startTestServer(t *testing.T, handler http.Handler, lifecycle serverLifecycle) (net.Listener, context.CancelFunc, <-chan int) {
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
	if handler == nil {
		handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	}
	exited := make(chan int, 1)
	go func() { exited <- serveHTTPListener(ctx, listener, handler, lifecycle) }()
	return listener, cancel, exited
}

func serverTestBlock(t *testing.T) (<-chan struct{}, func()) {
	t.Helper()
	block := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(block) }) }
	t.Cleanup(release)
	return block, release
}

func startServerTestRequest(listener net.Listener, path string) <-chan struct{} {
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, _ = serverTestStatus(listener, path)
	}()
	return finished
}

func serverTestStatus(listener net.Listener, path string) (int, error) {
	client := &http.Client{Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Get("http://" + listener.Addr().String() + path)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	return response.StatusCode, nil
}

func servingTestStatus(t *testing.T, listener net.Listener, path string) int {
	t.Helper()
	status, err := serverTestStatus(listener, path)
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func waitForServerStatus(t *testing.T, listener net.Listener, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		status := servingTestStatus(t, listener, "/api/status")
		if status == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("server returned HTTP %d, want %d", status, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func assertNoServerTestSignal[T any](t *testing.T, ch <-chan T, message string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatal(message)
	default:
	}
}

func receiveServerTestValue[T any](t *testing.T, done <-chan T, message string) T {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-time.After(2 * time.Second):
		t.Fatal(message)
		var zero T
		return zero
	}
}

func waitForServerTestSignal(t *testing.T, done <-chan struct{}, message string) {
	t.Helper()
	receiveServerTestValue(t, done, message)
}

func waitForServerTestExit(t *testing.T, exited <-chan int, want int) {
	t.Helper()
	if got := receiveServerTestValue(t, exited, "server did not exit"); got != want {
		t.Fatalf("server returned %d, want %d", got, want)
	}
}

func upgradeResponseStatus(handler http.Handler, method, path string) int {
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w.Code
}
