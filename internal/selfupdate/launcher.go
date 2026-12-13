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
	launcherStateRoot = "/data/.jiewai-updates"
	sessionSecretEnv  = "SESSION_SECRET"
	sessionSecretFile = "session-secret"
	sessionSecretSize = 32
)

var errManagerRunning = errors.New("another launcher already manages this update directory")

type stopSignal struct{ signal os.Signal }

func (stop stopSignal) Error() string { return stop.signal.String() }

type launcher struct {
	ctx                context.Context
	bundled            string
	dir                string
	args               []string
	env                []string
	sessionSecret      string
	startupTimeout     time.Duration
	writeState         func(string, State) error
	writeVerifiedState func(string, State) error
}

type application struct {
	path string
	info BuildInfo
	pkg  *Package
}

type runningApp struct {
	child   *childProcess
	boot    bootRecord
	state   State // last confirmed journal, retained in memory across IO errors
	managed bool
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
		ctx: ctx, bundled: bundledExecutable, dir: fmt.Sprintf("%s-v%d", launcherStateRoot, Compatibility),
		args: args, env: os.Environ(), startupTimeout: startupTimeout,
	}.run()
}

func (l launcher) run() int {
	if informationalArgs(l.args) {
		child, err := l.start(l.ctx, application{path: l.bundled}, false, startupControl{})
		if err != nil {
			return l.exitOnError(err)
		}
		return l.waitForExit(child)
	}
	if err := ensureStateDir(l.dir); err != nil {
		return l.exitOnError(err)
	}
	lock, err := lockStateDir(l.dir)
	if err != nil {
		return l.exitOnError(err)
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

func (l launcher) runManaged() int {
	state, policy, err := l.startupSelection()
	if err != nil {
		return l.exitOnError(err)
	}
	if err := l.loadSessionSecret(policy.managed); err != nil {
		launcherLog("installer disabled: could not load a persistent session secret: %v", err)
		policy.managed = false
		l.sessionSecret, err = generateSessionSecret()
		if err != nil {
			return l.exitOnError(err)
		}
	}
	var bundled application
	if info, err := inspectBuild(l.ctx, l.bundled, l.env); err == nil {
		bundled = application{path: l.bundled, info: info}
	} else {
		launcherLog("bundled executable failed verification: %v", err)
	}
	current, err := l.recover(state, bundled, policy, recoveryOutcome{})
	for err == nil {
		code := l.waitForExit(current.child)
		if l.ctx.Err() != nil || !current.managed || code != RestartExitCode {
			return code
		}
		state, readErr := ReadState(l.dir)
		verified, verifyErr := readVerifiedState(l.dir)
		if readErr != nil || verifyErr != nil || !verified.matches(state) || !current.ownsJournal(state) {
			launcherLog("handoff records do not confirm the admitted app, recovering with installer disabled: %v", errors.Join(errStateUnavailable, readErr, verifyErr))
			current, err = l.recover(current.state, bundled, recoveryPolicy{pairOnly: true}, recoveryOutcome{})
			continue
		}
		if !matchesHandoff(state.Job, current.boot) {
			launcherLog("ignoring restart exit without a matching durable job handoff")
			current, err = l.recover(state, bundled, recoveryPolicy{managed: true}, recoveryOutcome{
				status: StatusFailed, message: "升级退出时没有匹配的交接任务。",
			})
			continue
		}
		current, err = l.tryUpdate(state, bundled)
	}
	return l.exitOnError(err)
}

func (l launcher) startupSelection() (State, recoveryPolicy, error) {
	state, journalErr := ReadState(l.dir)
	verified, verifiedErr := readVerifiedState(l.dir)
	if verifiedErr == nil {
		if journalErr == nil && verified.matches(state) {
			return state, recoveryPolicy{initial: true, managed: true, pairOnly: state.proposal != nil}, nil
		}
		launcherLog("installer disabled: journal does not confirm the verified checkpoint: %v", errors.Join(errStateUnavailable, journalErr))
		return State{Active: verified.Active, Previous: verified.Previous, boot: &verified.Boot}, recoveryPolicy{pairOnly: true}, nil
	}

	// Before the first confirmed bundle boot, a proposal (or a final journal
	// written just before the checkpoint) can exist without any cached build.
	// Do not infer a new installation from a missing journal alone.
	if errors.Is(verifiedErr, os.ErrNotExist) && journalErr == nil && bundleBootstrap(state) {
		cached, err := hasCachedPackages(l.dir)
		if err != nil {
			journalErr = err
		} else if !cached {
			return state, recoveryPolicy{initial: state.boot == nil && state.proposal == nil, managed: true}, nil
		}
	}
	return State{}, recoveryPolicy{}, fmt.Errorf("no trustworthy update checkpoint; restore the confirmed records or recover the installation manually: %w",
		errors.Join(errStateUnavailable, verifiedErr, journalErr))
}

func bundleBootstrap(state State) bool {
	return state.Active == nil && state.Previous == nil && state.Job == nil &&
		(state.boot == nil || state.boot.valid()) &&
		(state.proposal == nil || (state.proposal.Package == nil && state.proposal.bootRecord.valid()))
}

func (app runningApp) ownsJournal(state State) bool {
	return state.boot != nil && *state.boot == app.boot && state.proposal == nil &&
		samePackage(state.Active, app.state.Active) && samePackage(state.Previous, app.state.Previous)
}

func matchesHandoff(job *Job, boot bootRecord) bool {
	return job != nil && job.Status == StatusRestarting && job.FromVersion == boot.Version &&
		validIdentity(boot.ID) && validIdentity(job.ID) && job.originBoot == boot.ID &&
		job.handoff != nil && job.handoff.JobID == job.ID && job.handoff.BootID == boot.ID &&
		validCandidate(job, boot.Version)
}

func generateSessionSecret() (string, error) {
	var random [sessionSecretSize]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(random[:]), nil
}

func (l *launcher) loadSessionSecret(allowCreate bool) error {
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
	if allowCreate && errors.Is(err, os.ErrNotExist) {
		generated, generateErr := generateSessionSecret()
		if generateErr != nil {
			return generateErr
		}
		secret = []byte(generated)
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

func (l launcher) buildApplication(bundled application, pkg *Package) (application, error) {
	if pkg == nil {
		if bundled.path == "" {
			return application{}, errors.New("no verified bundled executable")
		}
		return bundled, nil
	}
	info, err := verifyBuild(l.ctx, l.dir, *pkg, l.env)
	if err != nil {
		return application{}, err
	}
	return application{path: packagePath(l.dir, *pkg), info: info, pkg: pkg}, nil
}

func (l launcher) tryUpdate(state State, bundled application) (runningApp, error) {
	state.Job = jobStatus(state.Job, StatusVerifying, "")
	failure := recoveryOutcome{status: StatusFailed}
	if err := l.saveState(state); err != nil {
		launcherLog("could not record verification of %s: %v", state.Job.TargetVersion, err)
		failure.message = jobWriteFailedMessage
		return l.recover(state, bundled, recoveryPolicy{managed: true}, failure)
	}
	candidate, err := l.buildApplication(bundled, state.Job.Package)
	if err != nil {
		launcherLog("update package %s failed verification: %v", state.Job.TargetVersion, err)
		failure.message = "待安装程序未通过完整性或兼容性验证。"
		return l.recover(state, bundled, recoveryPolicy{managed: true}, failure)
	}
	result := state
	result.Active, result.Previous = candidate.pkg, state.Active
	result.Job = jobStatus(state.Job, StatusSucceeded, "")
	current, err := l.startChecked(candidate, true, &bootCommit{before: state, after: result})
	if err == nil {
		return current, nil
	}
	launcherLog("update to %s did not complete startup: %v", state.Job.TargetVersion, err)
	if errors.Is(err, errStateUnavailable) {
		failure.message = jobWriteFailedMessage
	} else {
		failure.status, failure.message = StatusRolledBack, "新版本未通过启动验证，已恢复可用版本。"
	}
	return l.recover(state, bundled, recoveryPolicy{managed: true}, failure)
}

type recoveryOutcome struct{ status, message string }

type recoveryPolicy struct {
	initial, managed bool
	pairOnly         bool
}

// recover rechecks the verified pair and, in normal recovery, may also try the
// bundled executable. Only a normal fresh/newer bundle may initialize storage.
// Failed selections never clear either verified pointer or report a rollback.
func (l launcher) recover(base State, bundled application, policy recoveryPolicy, outcome recoveryOutcome) (runningApp, error) {
	initializeBundle := policy.initial && !policy.pairOnly && prefersBundled(base, bundled)
	choices := []*Package{base.Active}
	if base.Previous != nil {
		choices = append(choices, base.Previous)
	}
	if !policy.pairOnly {
		choices = append(choices, nil)
	} else if base.Active == nil && (base.boot == nil || bundled.info.Version != base.boot.Version) {
		// A different image is not the bundled build named by the checkpoint.
		choices = choices[1:]
	}
	if initializeBundle {
		choices = append([]*Package{nil}, choices...)
	}
	seen := make(map[string]bool, len(choices))
	for i, pkg := range choices {
		if err := l.ctx.Err(); err != nil {
			return runningApp{}, err
		}
		key, version := "", bundled.info.Version
		if pkg != nil {
			key, version = pkg.SHA256, pkg.Version
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		app, err := l.buildApplication(bundled, pkg)
		if err != nil {
			launcherLog("cannot start %s: %v", version, err)
			continue
		}
		readOnly := !(i == 0 && initializeBundle)
		var commit *bootCommit
		if policy.managed {
			result := recoveryState(base, app, !readOnly, outcome)
			commit = &bootCommit{before: base, after: result}
		}
		current, err := l.startChecked(app, readOnly, commit)
		if policy.managed && errors.Is(err, errStateUnavailable) {
			// Retry the very same build with the same checks, not an unchecked
			// downgraded bundle. The degraded child cannot write the journal.
			launcherLog("recovering %s with installer disabled: %v", version, err)
			policy.managed = false
			current, err = l.startChecked(app, true, nil)
		}
		if err == nil {
			return current, nil
		}
		launcherLog("app %s failed startup: %v", version, err)
	}
	return runningApp{}, errors.New("no verified app completed startup")
}

func prefersBundled(state State, bundled application) bool {
	if bundled.path == "" || state.proposal != nil || pendingJob(state.Job) {
		return false
	}
	if state.Active != nil {
		return IsNewer(bundled.info.Version, state.Active.Version)
	}
	if state.boot != nil {
		return IsNewer(bundled.info.Version, state.boot.Version)
	}
	return state.Job == nil && state.Previous == nil
}

func recoveryState(base State, app application, normalBundle bool, outcome recoveryOutcome) State {
	result := base
	if !samePackage(base.Active, app.pkg) {
		result.Active, result.Previous = app.pkg, nil
		if normalBundle {
			result.Previous = base.Active
		}
	}
	if job := base.Job; job != nil {
		switch {
		case pendingJob(job) && outcome.status != "":
			result.Job = jobStatus(job, outcome.status, outcome.message)
		case pendingJob(job):
			result.Job = jobStatus(job, StatusFailed, "升级在完成前中断，请重试。")
		case !normalBundle && job.Status == StatusSucceeded && samePackage(job.Package, base.Active) &&
			!samePackage(base.Active, app.pkg):
			result.Job = jobStatus(job, StatusRolledBack, "当前版本启动验证失败，已恢复可用版本。")
		}
	}
	return result
}

func (l launcher) saveState(state State) error {
	write := l.writeState
	if write == nil {
		write = WriteState
	}
	if err := write(l.dir, state); err != nil {
		return errors.Join(errStateUnavailable, err)
	}
	return nil
}

func (l launcher) saveVerifiedState(state State) error {
	write := l.writeVerifiedState
	if write == nil {
		write = writeVerifiedState
	}
	return write(l.dir, state)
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

func launcherLog(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "jiewai-launcher: "+format+"\n", args...)
}
