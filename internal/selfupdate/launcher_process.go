package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	buildInfoTimeout = 5 * time.Second
	startupTimeout   = 90 * time.Second
	stopTrialTimeout = 10 * time.Second
	statusTimeout    = 2 * time.Second
	statusInterval   = 200 * time.Millisecond
	maxStatusSize    = 2 << 20
)

// VerifyBuild checks the staged bytes before asking the executable for its
// build information. Call it only for artifacts from the trusted release source.
func VerifyBuild(ctx context.Context, dir string, pkg Package) (BuildInfo, error) {
	return verifyBuild(ctx, dir, pkg, os.Environ())
}

func verifyBuild(ctx context.Context, dir string, pkg Package, env []string) (BuildInfo, error) {
	if err := verifyExecutable(ctx, dir, pkg); err != nil {
		return BuildInfo{}, err
	}
	info, err := inspectBuild(ctx, packagePath(dir, pkg), env)
	if err != nil {
		return BuildInfo{}, err
	}
	if info.Version != pkg.Version {
		return BuildInfo{}, fmt.Errorf("executable reports %s, expected %s", info.Version, pkg.Version)
	}
	return info, nil
}

func verifyExecutable(ctx context.Context, dir string, pkg Package) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validatePackage(pkg); err != nil {
		return err
	}
	if dir == "" {
		return errors.New("empty update state directory")
	}
	path := packagePath(dir, pkg)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !isPrivateRegularFile(info) || (runtime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0) {
		return errors.New("package must be a private regular executable")
	}
	if info.Size() != pkg.Size {
		return errors.New("package size mismatch")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) {
		return errors.New("package changed while opening it")
	}
	digest := sha256.New()
	size, err := io.Copy(digest, io.LimitReader(file, pkg.Size+1))
	if err != nil {
		return err
	}
	if size != pkg.Size || !strings.EqualFold(hex.EncodeToString(digest.Sum(nil)), pkg.SHA256) {
		return errors.New("package size or SHA256 mismatch")
	}
	return ctx.Err()
}

func inspectBuild(ctx context.Context, path string, env []string) (BuildInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, buildInfoTimeout)
	defer cancel()
	var output bytes.Buffer
	cmd := exec.CommandContext(ctx, path, InfoFlag)
	cmd.Env = appEnvironment(env, "", "", "")
	cmd.Stdout = &limitWriter{dest: &output, remaining: maxInfoSize}
	cmd.WaitDelay = time.Second
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	configureChild(cmd)
	if err := cmd.Run(); err != nil {
		return BuildInfo{}, fmt.Errorf("inspect executable: %w", err)
	}
	var info BuildInfo
	if err := json.Unmarshal(output.Bytes(), &info); err != nil {
		return BuildInfo{}, fmt.Errorf("decode executable build info: %w", err)
	}
	info.Version = normalizeReportedVersion(info.Version)
	if info.Version == "" {
		return BuildInfo{}, errors.New("executable does not report a stable version")
	}
	if info.Compatibility != Compatibility {
		return BuildInfo{}, fmt.Errorf("executable compatibility is %d, expected %d", info.Compatibility, Compatibility)
	}
	return info, nil
}

func appEnvironment(env []string, dir, ready, sessionSecret string) []string {
	mode := "0"
	if dir != "" {
		mode = "1"
	}
	childEnv := append([]string(nil), env...)
	// The last definition wins in exec.Cmd.Env, including when a caller supplied
	// stale launcher variables. Empty values keep dotenv from restoring them.
	return append(childEnv, ModeEnv+"="+mode, StateDirEnv+"="+dir,
		ReadyFileEnv+"="+ready, SessionSecretEnv+"="+sessionSecret)
}

type childProcess struct {
	process *os.Process
	done    chan struct{}
	err     error
}

func (l launcher) start(app application, managed bool, ready string) (*childProcess, error) {
	if app.pkg != nil {
		if err := verifyExecutable(l.ctx, l.dir, *app.pkg); err != nil {
			return nil, err
		}
	}
	if err := l.ctx.Err(); err != nil {
		return nil, err
	}
	dir := ""
	if managed {
		dir = l.dir
	}
	cmd := exec.Command(app.path, l.args...)
	cmd.Env = appEnvironment(l.env, dir, ready, l.sessionSecret)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	configureChild(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	child := &childProcess{process: cmd.Process, done: make(chan struct{})}
	go func() {
		child.err = cmd.Wait()
		close(child.done)
	}()
	return child, nil
}

func processExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if code := exit.ExitCode(); code >= 0 {
			return code
		}
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal())
		}
	}
	return 1
}

func (l launcher) waitForExit(child *childProcess) int {
	select {
	case <-child.done:
	case <-l.ctx.Done():
		sig := os.Signal(syscall.SIGTERM)
		if stop, ok := context.Cause(l.ctx).(stopSignal); ok {
			sig = stop.signal
		}
		child.forward(sig)
		<-child.done
	}
	return processExitCode(child.err)
}

func (child *childProcess) forward(sig os.Signal) {
	if err := child.process.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
		child.process.Kill()
	}
}

func (l launcher) stopTrial(child *childProcess) {
	if l.ctx.Err() != nil {
		l.waitForExit(child)
		return
	}
	child.forward(syscall.SIGTERM)
	timer := time.NewTimer(stopTrialTimeout)
	defer timer.Stop()
	select {
	case <-child.done:
	case <-l.ctx.Done():
		l.waitForExit(child)
	case <-timer.C:
		child.process.Kill()
		<-child.done
	}
}

func (l launcher) startChecked(app application) (*childProcess, error) {
	readyFile, err := os.CreateTemp(l.dir, ".ready-*.json")
	if err != nil {
		return nil, err
	}
	defer os.Remove(readyFile.Name())
	if err := readyFile.Close(); err != nil {
		return nil, err
	}
	child, err := l.start(app, true, readyFile.Name())
	if err != nil {
		return nil, err
	}
	if err := l.waitForReady(child, readyFile.Name(), app.info); err != nil {
		var exited *startupExitError
		if !errors.As(err, &exited) {
			l.stopTrial(child)
		}
		return child, err
	}
	return child, nil
}

type startupExitError struct{ code int }

func (err *startupExitError) Error() string {
	return fmt.Sprintf("app exited during startup with code %d", err.code)
}

func (l launcher) waitForReady(child *childProcess, file string, info BuildInfo) error {
	ctx, cancel := context.WithTimeout(l.ctx, l.startupTimeout)
	defer cancel()
	client := &http.Client{
		Transport: &http.Transport{},
		Timeout:   statusTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	defer client.CloseIdleConnections()
	ticker := time.NewTicker(statusInterval)
	defer ticker.Stop()
	var port int
	var statusErr error
	for {
		select {
		case <-child.done:
			return &startupExitError{code: processExitCode(child.err)}
		case <-ctx.Done():
			if statusErr != nil {
				return fmt.Errorf("startup check: %w (%v)", ctx.Err(), statusErr)
			}
			return ctx.Err()
		case <-ticker.C:
		}
		if port == 0 {
			var err error
			port, err = readReadyPort(file, info)
			if err != nil {
				return err
			}
		}
		if port == 0 {
			continue
		}
		if err := checkStatus(ctx, client, port, info.Version); err != nil {
			if ctx.Err() == nil || statusErr == nil {
				statusErr = err
			}
			continue
		}
		select {
		case <-child.done:
			return &startupExitError{code: processExitCode(child.err)}
		default:
			return ctx.Err()
		}
	}
}

func readReadyPort(file string, expected BuildInfo) (int, error) {
	data, err := readPrivateFile(file, maxInfoSize)
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(data) == 0) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var ready readyInfo
	if err := json.Unmarshal(data, &ready); err != nil {
		return 0, fmt.Errorf("decode readiness file: %w", err)
	}
	ready.Version = normalizeReportedVersion(ready.Version)
	if ready.BuildInfo != expected || ready.Port < 1 || ready.Port > 65535 {
		return 0, errors.New("readiness file does not match the inspected build or a valid TCP port")
	}
	return ready.Port, nil
}

func checkStatus(ctx context.Context, client *http.Client, port int, version string) error {
	url := "http://127.0.0.1:" + strconv.Itoa(port) + ReadinessPath
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("status endpoint returned HTTP %d", response.StatusCode)
	}
	data, err := readLimited(response.Body, maxStatusSize)
	if err != nil {
		return err
	}
	var status struct {
		Success bool `json:"success"`
		Data    struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &status); err != nil {
		return err
	}
	if !status.Success || normalizeReportedVersion(status.Data.Version) != version {
		return errors.New("status endpoint did not report success for the inspected build")
	}
	return nil
}
