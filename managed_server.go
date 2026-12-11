package main

import (
	"context"
	"encoding/json"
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

func serveHTTP(address string, handler http.Handler, updates *selfupdate.Manager, readyFile string, info selfupdate.BuildInfo) int {
	if updates != nil {
		defer updates.Close()
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		logger.SysErrorf("failed to listen: %v", err)
		return 1
	}
	defer listener.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveHTTPListener(ctx, listener, handler, updates, readyFile, info, model.RunRelayChargeRecovery)
}

func serveHTTPListener(ctx context.Context, listener net.Listener, handler http.Handler, updates *selfupdate.Manager, readyFile string, info selfupdate.BuildInfo, recoverCharges func(context.Context)) int {
	var requests *upgradeDrain
	var restart <-chan struct{} // nil disables restart handling in standalone mode
	trial := updates != nil && readyFile != ""
	if updates != nil {
		requests = &upgradeDrain{
			next: handler, updates: updates, version: info.Version,
			verifying: trial, probe: trial,
		}
		handler = requests
		restart = updates.RestartRequested()
	}
	server := &http.Server{Handler: handler}
	exited := make(chan error, 1)
	go func() { exited <- server.Serve(listener) }()
	var isActive func() bool
	if trial {
		if err := selfupdate.WriteReady(readyFile, info, listener.Addr().(*net.TCPAddr).Port); err != nil {
			_ = server.Close()
			logger.SysErrorf("failed to signal server readiness: %v", err)
			return 1
		}
		isActive = updates.IsActive
	}

	recoveryCtx, cancelRecovery := context.WithCancel(ctx)
	recoveryDone := make(chan struct{})
	go func() {
		defer close(recoveryDone)
		waitForRelayRecoveryActivation(recoveryCtx, isActive)
		if recoveryCtx.Err() == nil {
			recoverCharges(recoveryCtx)
		}
	}()
	defer func() {
		// Join before run closes the databases, regardless of why serving stops.
		cancelRecovery()
		<-recoveryDone
	}()

	for {
		select {
		case err := <-exited:
			if !errors.Is(err, http.ErrServerClosed) {
				logger.SysErrorf("HTTP server stopped: %v", err)
				return 1
			}
			return 0
		case <-restart:
			drainContext, cancel := context.WithTimeout(ctx, 45*time.Second)
			err := requests.wait(drainContext)
			if err == nil {
				err = model.WaitForRelaySettlements(drainContext)
			}
			cancel()
			if err != nil {
				updates.Fail("有调用还未结束，请稍后重试升级。")
				requests.resume()
				continue
			}
			cancelRecovery()
			shutdownHTTPServer(server, 5*time.Second)
			return selfupdate.RestartExitCode
		case <-ctx.Done():
			if updates != nil {
				updates.Close()
			}
			shutdownHTTPServer(server, 8*time.Second)
			return 0
		}
	}
}

// The readiness probe must be served before activation, and normal traffic may never arrive.
func waitForRelayRecoveryActivation(ctx context.Context, isActive func() bool) {
	if isActive == nil {
		return
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil && !isActive() {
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
		return
	}
	// HTTP shutdown waits for handlers, not their settlement workers.
	if err := model.WaitForRelaySettlements(ctx); err != nil {
		logger.SysErrorf("relay settlements did not finish before shutdown: %v", err)
	}
}

// The listener stays available during draining so a stalled request can abort
// the upgrade and the old process can resume serving requests.
type upgradeDrain struct {
	next      http.Handler
	updates   *selfupdate.Manager
	version   string
	mu        sync.Mutex
	verifying bool
	probe     bool
	paused    bool
	active    int
	idle      chan struct{}
}

func (g *upgradeDrain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == selfupdate.ReadinessPath {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if !g.probe || r.Method != http.MethodGet || err != nil || !net.ParseIP(host).IsLoopback() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]string{"version": g.version}})
		return
	}
	g.mu.Lock()
	if g.verifying {
		// Until the launcher commits this binary, admit only its loopback probe.
		if !g.updates.IsActive() {
			g.mu.Unlock()
			w.Header().Set("Retry-After", "1")
			http.Error(w, "Service is verifying the update", http.StatusServiceUnavailable)
			return
		}
		g.verifying = false
	}
	if g.paused {
		g.mu.Unlock()
		w.Header().Set("Retry-After", "1")
		http.Error(w, "Service is preparing to restart", http.StatusServiceUnavailable)
		return
	}
	if g.active == 0 {
		g.idle = make(chan struct{})
	}
	g.active++
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.active--
		if g.active == 0 {
			close(g.idle)
		}
		g.mu.Unlock()
	}()
	g.next.ServeHTTP(w, r)
}

func (g *upgradeDrain) wait(ctx context.Context) error {
	g.mu.Lock()
	g.paused = true
	idle, active := g.idle, g.active
	g.mu.Unlock()
	if active == 0 {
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
