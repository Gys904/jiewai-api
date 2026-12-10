package selfupdate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	bundledExecutable = "/jiewai-api"
	launcherStateDir  = "/data/.jiewai-updates"
	sessionSecretEnv  = "SESSION_SECRET"
	sessionSecretFile = "session-secret"
	sessionSecretSize = 32
)

var (
	errManagerRunning   = errors.New("another launcher already manages this update directory")
	errStateUnavailable = errors.New("update state unavailable")
)

type stopSignal struct{ signal os.Signal }

func (stop stopSignal) Error() string { return stop.signal.String() }

type launcher struct {
	ctx            context.Context
	bundled        string
	dir            string
	args           []string
	env            []string
	sessionSecret  string
	startupTimeout time.Duration
}

type application struct {
	path string
	info BuildInfo
	pkg  *Package
}

// RunLauncher runs the Docker entrypoint and returns the app's exit status.
func RunLauncher(args []string) int {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	go func() {
		select {
		case sig := <-signals:
			cancel(stopSignal{signal: sig})
		case <-ctx.Done():
		}
	}()

	// Linux delivers the parent-death signal when the creating thread exits.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	return launcher{
		ctx: ctx, bundled: bundledExecutable, dir: launcherStateDir,
		args: args, env: os.Environ(), startupTimeout: startupTimeout,
	}.run()
}

func (l launcher) run() int {
	if informationalArgs(l.args) {
		return l.runUnmanaged(nil)
	}
	if err := ensureStateDir(l.dir); err != nil {
		return l.runUnmanaged(err)
	}
	lock, err := lockStateDir(l.dir)
	if errors.Is(err, errManagerRunning) {
		launcherLog("%v", err)
		return 1
	}
	if err != nil {
		return l.runUnmanaged(err)
	}
	defer lock.Close()
	return l.runManaged()
}

func informationalArgs(args []string) bool {
	if len(args) == 1 && args[0] == InfoFlag {
		return true
	}
	flags := flag.NewFlagSet("jiewai-api", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	help := flags.Bool("help", false, "")
	version := flags.Bool("version", false, "")
	flags.Int("port", 3000, "")
	flags.String("log-dir", "", "")
	err := flags.Parse(args)
	return errors.Is(err, flag.ErrHelp) || (err == nil && (*help || *version))
}

func (l launcher) runUnmanaged(reason error) int {
	if reason != nil {
		launcherLog("managed updates disabled: %v", reason)
	}
	child, err := l.start(application{path: l.bundled}, false, "")
	if err != nil {
		return l.exitOnError(err)
	}
	return l.waitForExit(child)
}

func (l launcher) runManaged() int {
	if err := l.loadSessionSecret(); err != nil {
		return l.runUnmanaged(err)
	}
	info, err := inspectBuild(l.ctx, l.bundled, l.env)
	if err != nil {
		return l.runUnmanaged(err)
	}
	bundled := application{path: l.bundled, info: info}
	state, err := ReadState(l.dir)
	if err != nil {
		return l.runUnmanaged(err)
	}
	if pendingJob(state.Job) {
		state.Job = jobStatus(state.Job, StatusFailed, "升级在完成前中断，请重试")
	}
	// Publishing the initial state also checks that the filesystem supports
	// atomic durable state writes before the app exposes the installer.
	if err := WriteState(l.dir, state); err != nil {
		return l.runUnmanaged(err)
	}

	current, child, err := l.startInitial(bundled, state)
	for err == nil {
		code := l.waitForExit(child)
		if code != RestartExitCode || l.ctx.Err() != nil {
			return code
		}
		state, err = ReadState(l.dir)
		if err != nil {
			return l.runUnmanaged(err)
		}
		if state.Job == nil || state.Job.Status != StatusRestarting {
			launcherLog("app requested an update restart without a restarting job")
			if pendingJob(state.Job) {
				state.Job = jobStatus(state.Job, StatusFailed, "升级退出时缺少待安装版本")
				err = WriteState(l.dir, state)
				if err != nil {
					return l.runUnmanaged(err)
				}
			}
			return code
		}
		current, child, err = l.tryUpdate(current, state)
	}
	if errors.Is(err, errStateUnavailable) {
		return l.runUnmanaged(err)
	}
	return l.exitOnError(err)
}

func (l *launcher) loadSessionSecret() error {
	for i := len(l.env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(l.env[i], sessionSecretEnv+"="); ok {
			if value != "" && value != "random_string" {
				return nil
			}
			break
		}
	}

	path := filepath.Join(l.dir, sessionSecretFile)
	secret, err := readPrivateFile(path, sessionSecretSize*2)
	if errors.Is(err, os.ErrNotExist) {
		random := make([]byte, sessionSecretSize)
		if _, err := rand.Read(random); err != nil {
			return err
		}
		secret = []byte(hex.EncodeToString(random))
		err = atomicWrite(path, 0o600, func(writer io.Writer) error {
			_, err := writer.Write(secret)
			return err
		})
	}
	if err != nil {
		return err
	}
	if len(secret) != sessionSecretSize*2 {
		return errors.New("invalid persisted session secret length")
	}
	if _, err := hex.DecodeString(string(secret)); err != nil {
		return errors.New("invalid persisted session secret")
	}
	l.sessionSecret = string(secret)
	return nil
}

func (l launcher) buildApplication(pkg Package) (application, error) {
	info, err := verifyBuild(l.ctx, l.dir, pkg, l.env)
	if err != nil {
		return application{}, err
	}
	return application{path: packagePath(l.dir, pkg), info: info, pkg: &pkg}, nil
}

func (l launcher) startInitial(bundled application, state State) (application, *childProcess, error) {
	if state.Active == nil || !IsNewer(state.Active.Version, bundled.info.Version) {
		child, err := l.start(bundled, true, "")
		return bundled, child, err
	}
	active, err := l.buildApplication(*state.Active)
	if err == nil {
		var child *childProcess
		child, err = l.startChecked(active)
		// A committed app can accept a new update as soon as it serves HTTP.
		if err == nil {
			return active, child, nil
		}
		var exited *startupExitError
		if errors.As(err, &exited) && exited.code == RestartExitCode && l.ctx.Err() == nil {
			return active, child, nil
		}
	}
	if l.ctx.Err() != nil {
		return application{}, nil, l.ctx.Err()
	}
	launcherLog("active version %s failed startup: %v", state.Active.Version, err)

	fallback := bundled
	var fallbackChild *childProcess
	previous := state.Previous
	if previous != nil && IsNewer(previous.Version, bundled.info.Version) && IsNewer(state.Active.Version, previous.Version) {
		app, err := l.buildApplication(*previous)
		if err == nil {
			fallbackChild, err = l.startChecked(app)
		}
		if err == nil {
			fallback = app
		} else {
			// startChecked has reaped any child whose startup check failed.
			fallbackChild = nil
			launcherLog("previous version %s failed startup: %v", previous.Version, err)
		}
	}
	if l.ctx.Err() != nil {
		if fallbackChild != nil {
			l.waitForExit(fallbackChild)
		}
		return application{}, nil, l.ctx.Err()
	}
	if state.Job == nil || state.Job.TargetVersion == state.Active.Version || state.Job.Status != StatusFailed {
		job := &Job{FromVersion: fallback.info.Version, TargetVersion: state.Active.Version, Package: state.Active}
		state.Job = jobStatus(job, StatusRolledBack, "当前版本启动验证失败，已选择先前版本")
	}
	state.Active, state.Previous = fallback.pkg, nil
	if err := WriteState(l.dir, state); err != nil {
		if fallbackChild != nil {
			l.stopTrial(fallbackChild)
		}
		return application{}, nil, fmt.Errorf("%w: %w", errStateUnavailable, err)
	}
	if fallbackChild != nil {
		return fallback, fallbackChild, nil
	}
	child, err := l.start(bundled, true, "")
	return bundled, child, err
}

func (l launcher) tryUpdate(current application, state State) (application, *childProcess, error) {
	job := state.Job
	if job.Package == nil || job.Package.Version != job.TargetVersion ||
		normalizeReportedVersion(job.FromVersion) != current.info.Version ||
		!IsNewer(job.TargetVersion, current.info.Version) {
		return l.resume(current, state, StatusFailed, "待安装版本与当前运行版本不匹配", errors.New("invalid update handoff"))
	}
	state.Job = jobStatus(job, StatusVerifying, "")
	if err := WriteState(l.dir, state); err != nil {
		return application{}, nil, fmt.Errorf("%w: %w", errStateUnavailable, err)
	}

	candidate, err := l.buildApplication(*job.Package)
	if err != nil {
		return l.resume(current, state, StatusFailed, "待安装程序未通过完整性或兼容性验证", err)
	}
	child, err := l.startChecked(candidate)
	if err != nil {
		return l.resume(current, state, StatusRolledBack, "新版本启动验证失败，已选择先前版本", err)
	}
	if l.ctx.Err() != nil {
		l.waitForExit(child)
		return application{}, nil, l.ctx.Err()
	}

	committed := state
	committed.Active, committed.Previous = candidate.pkg, current.pkg
	committed.Job = jobStatus(state.Job, StatusSucceeded, "")
	if err := WriteState(l.dir, committed); err != nil {
		l.stopTrial(child)
		return l.resume(current, state, StatusFailed, "无法保存新版本状态", err)
	}
	if err := prunePackages(l.ctx, l.dir); err != nil {
		launcherLog("remove unused packages: %v", err)
	}
	return candidate, child, nil
}

func (l launcher) resume(current application, state State, status, message string, cause error) (application, *childProcess, error) {
	if l.ctx.Err() != nil {
		return application{}, nil, l.ctx.Err()
	}
	launcherLog("update to %s: %v", state.Job.TargetVersion, cause)
	state.Job = jobStatus(state.Job, status, message)
	if err := WriteState(l.dir, state); err != nil {
		return application{}, nil, fmt.Errorf("%w: %w", errStateUnavailable, err)
	}
	child, err := l.start(current, true, "")
	return current, child, err
}

func (l launcher) exitOnError(err error) int {
	if stop, ok := context.Cause(l.ctx).(stopSignal); ok {
		if sig, ok := stop.signal.(syscall.Signal); ok {
			return 128 + int(sig)
		}
	}
	launcherLog("%v", err)
	return 1
}

func pendingJob(job *Job) bool {
	if job == nil {
		return false
	}
	switch job.Status {
	case StatusDownloading, StatusRestarting, StatusVerifying:
		return true
	default:
		return false
	}
}

func jobStatus(job *Job, status, message string) *Job {
	updated := *job
	updated.Status = status
	updated.Error = message
	updated.UpdatedAt = time.Now().Unix()
	return &updated
}

func launcherLog(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "jiewai-launcher: "+format+"\n", args...)
}
