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
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	buildInfoTimeout = 5 * time.Second
	startupTimeout   = 90 * time.Second
	stopTrialTimeout = 10 * time.Second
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
	cmd.Env = appEnvironment(env, "", "", startupControl{})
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
	if !ValidVersion(info.Version) {
		return BuildInfo{}, errors.New("executable does not report a stable version")
	}
	if info.Compatibility != Compatibility {
		return BuildInfo{}, fmt.Errorf("executable compatibility is %d, expected %d", info.Compatibility, Compatibility)
	}
	return info, nil
}

func appEnvironment(env []string, dir, sessionSecret string, control startupControl) []string {
	mode, readOnly := "0", "0"
	if dir != "" {
		mode = "1"
	}
	if control.readOnly {
		readOnly = "1"
	}
	childEnv := append([]string(nil), env...)
	// The last definition wins in exec.Cmd.Env, including when a caller supplied
	// stale launcher variables. Empty values keep dotenv from restoring them.
	return append(childEnv, ModeEnv+"="+mode, StateDirEnv+"="+dir, SessionSecretEnv+"="+sessionSecret,
		admissionAddressEnv+"="+control.address, admissionNonceEnv+"="+control.nonce,
		bootIdentityEnv+"="+control.bootID, readOnlyStartupEnv+"="+readOnly)
}

type childProcess struct {
	process *os.Process
	done    chan struct{}
	err     error
}

func (l launcher) start(ctx context.Context, app application, managed bool, control startupControl) (*childProcess, error) {
	if app.pkg != nil {
		if err := verifyExecutable(ctx, l.dir, *app.pkg); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir := ""
	if managed {
		dir = l.dir
	}
	// Do not tie the child's lifetime to the startup context. A process that
	// has been admitted is allowed to serve until its normal exit or shutdown.
	cmd := exec.Command(app.path, l.args...)
	cmd.Env = appEnvironment(l.env, dir, l.sessionSecret, control)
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
		_ = child.process.Kill()
	}
}

func (child *childProcess) stopTrial() {
	select {
	case <-child.done:
		return
	default:
	}
	child.forward(syscall.SIGTERM)
	timer := time.NewTimer(stopTrialTimeout)
	defer timer.Stop()
	select {
	case <-child.done:
	case <-timer.C:
		_ = child.process.Kill()
		<-child.done
	}
}

func (child *childProcess) exitError() error {
	select {
	case <-child.done:
		return fmt.Errorf("app exited during startup with code %d", processExitCode(child.err))
	default:
		return nil
	}
}

func (child *childProcess) startupError(ctx context.Context) error {
	if err := child.exitError(); err != nil {
		return err
	}
	return ctx.Err()
}

type bootCommit struct {
	before State
	after  State
}

// startChecked is shared by initial selection, update trials and recovery. The
// state directory is deliberately not part of transport setup, so a known app
// can still be checked and admitted with its installer disabled after journal IO
// failures.
func (l launcher) startChecked(app application, readOnly bool, commit *bootCommit) (runningApp, error) {
	ctx, cancel := context.WithTimeout(l.ctx, l.startupTimeout)
	defer cancel()
	listener, control, err := listenForAdmission(readOnly)
	if err != nil {
		return runningApp{}, err
	}
	defer listener.Close()
	child, err := l.start(ctx, app, commit != nil, control)
	if err != nil {
		return runningApp{}, err
	}
	permitted := false
	defer func() {
		if !permitted {
			child.stopTrial()
		}
	}()
	conn, reader, err := awaitReady(ctx, listener, child, control, app.info)
	if err != nil {
		return runningApp{}, err
	}
	defer conn.Close()
	defer closeOnCancel(ctx, conn)()
	var proposed State
	boot := bootRecord{ID: control.bootID, Version: app.info.Version}
	if commit != nil {
		proposed = commit.before
		proposed.proposal = &bootProposal{bootRecord: boot, Package: app.pkg}
		if err := l.saveState(proposed); err != nil {
			// Even if rename succeeded and directory sync failed, this record
			// retains the verified pair and does not claim a successful boot.
			return runningApp{}, err
		}
	}
	if err := child.startupError(ctx); err != nil {
		return runningApp{}, err
	}
	if err := sendAdmissionByte(conn, admissionProbe); err != nil {
		return runningApp{}, fmt.Errorf("check app after durable selection: %w", err)
	}
	response, err := reader.ReadByte()
	if err != nil || response != admissionAlive {
		return runningApp{}, fmt.Errorf("app did not confirm readiness after selection: %w", protocolError(err))
	}
	if err := child.startupError(ctx); err != nil {
		return runningApp{}, err
	}

	// From the first possible delivery of a permit, a timeout may no longer
	// kill or replace this child. If delivery cannot be confirmed, close the
	// channel and supervise it until it actually exits before trying again.
	n, receiptErr := conn.Write([]byte{admissionPermit})
	if n == 0 {
		return runningApp{}, fmt.Errorf("app was not admitted: %w", protocolError(receiptErr))
	}
	permitted = true
	if receiptErr == nil {
		response, receiptErr = reader.ReadByte()
		if receiptErr == nil && response != admissionReceived {
			receiptErr = protocolError(nil)
		}
	}
	if receiptErr != nil {
		conn.Close()
		launcherLog("admission receipt for %s is uncertain, supervising app: %v", app.info.Version, receiptErr)
		code := l.waitForExit(child)
		return runningApp{}, fmt.Errorf("app exited with code %d after uncertain admission: %w", code, receiptErr)
	}
	if err := child.exitError(); err != nil {
		return runningApp{}, err
	}

	running := runningApp{child: child, boot: boot}
	if commit == nil {
		return running, nil
	}
	running.state = commit.before
	// A potentially admitted app must keep running even if the remaining
	// installer bookkeeping exceeds the startup deadline or fails.
	if ctx.Err() != nil {
		return running, nil
	}
	confirmed := commit.after
	confirmed.boot, confirmed.proposal = &boot, nil
	writeErr := l.saveState(confirmed)
	if exitErr := child.exitError(); exitErr != nil {
		// No process remains to supervise. Keep the previous pair for checked
		// recovery; a failed restore is handled like any other journal error.
		return runningApp{}, errors.Join(exitErr, l.saveState(proposed))
	}
	if writeErr != nil {
		launcherLog("app %s admitted with installer disabled: %v", app.info.Version, writeErr)
		// The final rename may be visible. Leave the checkpoint on the old
		// pair so a cold start is safe even if restoring the proposal fails.
		if err := l.saveState(proposed); err != nil {
			launcherLog("could not restore the pending boot proposal: %v", err)
		}
		return running, nil
	}
	if err := l.saveVerifiedState(confirmed); err != nil {
		launcherLog("app %s admitted with installer disabled: could not sync the verified checkpoint: %v", app.info.Version, err)
		return running, nil
	}
	running.state = confirmed
	if ctx.Err() == nil {
		// Both records must be durable before this child can install another
		// update. A lost byte leaves its installer disabled as well.
		if err := sendAdmissionByte(conn, admissionInstaller); err != nil {
			launcherLog("could not confirm installer availability for %s: %v", app.info.Version, err)
		} else {
			running.managed = true
		}
	}
	return running, nil
}
