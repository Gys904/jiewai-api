package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"jiewai-api/common/logger"
	"jiewai-api/internal/selfupdate"
	"jiewai-api/model"
)

const upgradeDrainTimeout = 45 * time.Second

type restartManager interface {
	RestartRequested() <-chan string
	// These schedule journal work without waiting for disk I/O. Close joins it.
	Handoff(ctx context.Context, jobID string) <-chan error
	Fail(jobID, message string)
	Close()
}

type serverLifecycle struct {
	waitForAdmission func(context.Context, int) error
	activate         func() restartManager
	recoverCharges   func(context.Context) error
	drainTimeout     time.Duration
}

func serveHTTP(address string, handler http.Handler, lifecycle serverLifecycle) int {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		logger.SysErrorf("failed to listen: %v", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveHTTPListener(ctx, listener, handler, lifecycle)
}

func serveHTTPListener(ctx context.Context, listener net.Listener, handler http.Handler, lifecycle serverLifecycle) int {
	defer listener.Close()
	if lifecycle.waitForAdmission != nil {
		address, ok := listener.Addr().(*net.TCPAddr)
		if !ok {
			logger.SysError("controlled startup requires a TCP listener")
			return 1
		}
		// Reserve the public port, but do not run HTTP or start any writers
		// until the launcher explicitly admits this process on its private channel.
		if err := lifecycle.waitForAdmission(ctx, address.Port); err != nil {
			if ctx.Err() != nil {
				return 0
			}
			logger.SysErrorf("startup was not admitted: %v", err)
			return 1
		}
	}
	if ctx.Err() != nil {
		return 0
	}

	var updates restartManager
	var restart <-chan string
	if lifecycle.activate != nil {
		updates = lifecycle.activate()
		if updates != nil {
			defer updates.Close()
			restart = updates.RestartRequested()
		}
	}
	requests := &upgradeDrain{next: handler}
	recoveryCtx, cancelRecovery := context.WithCancel(ctx)
	recoveryDone := make(chan struct{})
	go func() {
		defer close(recoveryDone)
		if lifecycle.recoverCharges != nil {
			runRelayRecovery(recoveryCtx, requests, lifecycle.recoverCharges)
		}
	}()
	defer func() {
		// Join before run closes the databases, even if the listener fails.
		cancelRecovery()
		<-recoveryDone
	}()

	server := &http.Server{Handler: requests}
	exited := make(chan error, 1)
	go func() { exited <- server.Serve(listener) }()
	logger.SysLogf("server started on %s", listener.Addr())
	shutdown := func(timeout time.Duration) {
		requests.pause()
		cancelRecovery()
		shutdownHTTPServer(server, timeout)
	}
	for {
		select {
		case err := <-exited:
			shutdown(8 * time.Second)
			if !errors.Is(err, http.ErrServerClosed) {
				logger.SysErrorf("HTTP server stopped: %v", err)
				return 1
			}
			return 0
		case jobID, ok := <-restart:
			if !ok {
				restart = nil
				continue
			}
			if !tryUpgradeHandoff(ctx, requests, updates, jobID, lifecycle.drainTimeout) {
				continue
			}
			shutdown(5 * time.Second)
			return selfupdate.RestartExitCode
		case <-ctx.Done():
			shutdown(8 * time.Second)
			return 0
		}
	}
}

func tryUpgradeHandoff(ctx context.Context, requests *upgradeDrain, updates restartManager, jobID string, timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = upgradeDrainTimeout
	}
	attempt, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline, _ := attempt.Deadline()
	attemptError := func() error {
		if err := attempt.Err(); err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return context.DeadlineExceeded
		}
		return nil
	}
	abort := func(message string) {
		cancel()
		if ctx.Err() == nil {
			// Reopen admission before handing even failure bookkeeping to the
			// writer. Active handlers and recovery keep their original contexts.
			requests.resume()
		}
		updates.Fail(jobID, message)
	}

	err := requests.wait(attempt)
	if err == nil {
		err = model.WaitForRelaySettlements(attempt)
	}
	if err == nil {
		err = attemptError()
	}
	if err != nil {
		abort("有调用还未结束，请稍后重试升级。")
		return false
	}

	select {
	case result, ok := <-updates.Handoff(attempt, jobID):
		err = result
		if !ok {
			err = errors.New("missing handoff result")
		}
	case <-attempt.Done():
		err = attempt.Err()
	}
	if err == nil {
		// A successful result and cancellation can be ready together. Only
		// the serving loop can accept a result, and only within this attempt.
		err = attemptError()
	}
	if err != nil {
		abort("无法保存升级交接状态，请稍后重试升级。")
		logger.SysErrorf("could not hand off upgrade job %s: %v", jobID, err)
		return false
	}
	return true
}

func runRelayRecovery(ctx context.Context, requests *upgradeDrain, recoverCharges func(context.Context) error) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		// A recovery pass can settle charges too. Let the current pass finish
		// before handoff and skip new passes while paused, without canceling it
		// on a failed upgrade. The batch and its billing rules stay in model.
		if requests.enter() {
			if err := recoverCharges(ctx); err != nil && ctx.Err() == nil {
				logger.SysErrorf("recover relay charges: %v", err)
			}
			requests.leave()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func shutdownHTTPServer(server *http.Server, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		_ = server.Close()
	}
	// HTTP shutdown waits for handlers, not their settlement workers.
	if err := model.WaitForRelaySettlements(ctx); err != nil {
		logger.SysErrorf("relay settlements did not finish before shutdown: %v", err)
	}
}

// The listener stays available during draining so a stalled request can abort
// the upgrade and the old process can resume serving requests.
type upgradeDrain struct {
	next   http.Handler
	mu     sync.Mutex
	paused bool
	active int
	idle   chan struct{}
}

func (g *upgradeDrain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !g.enter() {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "Service is preparing to restart", http.StatusServiceUnavailable)
		return
	}
	defer g.leave()
	g.next.ServeHTTP(w, r)
}

func (g *upgradeDrain) enter() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.paused {
		return false
	}
	if g.active == 0 {
		g.idle = make(chan struct{})
	}
	g.active++
	return true
}

func (g *upgradeDrain) leave() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.active--
	if g.active == 0 {
		close(g.idle)
	}
}

func (g *upgradeDrain) pause() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.paused = true
	if g.active == 0 {
		return nil
	}
	return g.idle
}

func (g *upgradeDrain) wait(ctx context.Context) error {
	idle := g.pause()
	if idle == nil {
		return ctx.Err()
	}
	select {
	case <-idle:
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *upgradeDrain) resume() {
	g.mu.Lock()
	g.paused = false
	g.mu.Unlock()
}
