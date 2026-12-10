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

func serveManaged(address string, handler http.Handler, updates *selfupdate.Manager, readyFile string, info selfupdate.BuildInfo) int {
	defer updates.Close()
	listener, err := net.Listen("tcp", address)
	if err != nil {
		logger.SysErrorf("failed to listen: %v", err)
		return 1
	}
	defer listener.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	requests := &upgradeDrain{
		next: handler, updates: updates, version: info.Version,
		verifying: readyFile != "", probe: readyFile != "",
	}
	server := &http.Server{Handler: requests}
	exited := make(chan error, 1)
	go func() { exited <- server.Serve(listener) }()
	if readyFile != "" {
		if err := selfupdate.WriteReady(readyFile, info, listener.Addr().(*net.TCPAddr).Port); err != nil {
			_ = server.Close()
			logger.SysErrorf("failed to signal server readiness: %v", err)
			return 1
		}
	}

	for {
		select {
		case err := <-exited:
			if !errors.Is(err, http.ErrServerClosed) {
				logger.SysErrorf("HTTP server stopped: %v", err)
				return 1
			}
			return 0
		case <-updates.RestartRequested():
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
			shutdownManaged(server, 5*time.Second)
			return selfupdate.RestartExitCode
		case <-ctx.Done():
			updates.Close()
			shutdownManaged(server, 8*time.Second)
			return 0
		}
	}
}

func shutdownManaged(server *http.Server, timeout time.Duration) {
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
