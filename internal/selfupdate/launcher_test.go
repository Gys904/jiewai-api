package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDurableState(t *testing.T) {
	for _, version := range []string{"1.2.3", "v01.2.3", "v1.2.3-rc.1", "v1.2.3+metadata", "v1.2.3\n", "v1.2"} {
		if ValidVersion(version) || IsNewer(version, "v1.0.0") {
			t.Errorf("accepted invalid version %q", version)
		}
	}
	if !ValidVersion("v0.0.0") || !IsNewer("v1.10.0", "v1.9.99") || IsNewer("v1.0.1", "v1.0.1") {
		t.Fatal("incorrect stable version comparison")
	}

	dir := filepath.Join(t.TempDir(), "state")
	if state, err := ReadState(dir); err != nil || state != (State{}) {
		t.Fatalf("missing state = %+v, %v", state, err)
	}
	data := []byte("staged executable")
	pkg := stageFixture(t, dir, "v1.2.3", data)
	for _, bad := range []string{"too short", string(data) + "x", strings.Repeat("x", len(data))} {
		err := StagePackage(dir, pkg, func(writer io.Writer) error {
			// The staging code also detects a download callback that ignores errors.
			writer.Write([]byte(bad))
			return nil
		})
		if err == nil {
			t.Fatalf("accepted invalid bytes %q", bad)
		}
	}
	if err := verifyExecutable(context.Background(), dir, pkg); err != nil {
		t.Fatalf("a failed stage changed the published executable: %v", err)
	}

	state := State{Job: &Job{FromVersion: "v1.0.0", TargetVersion: pkg.Version, Status: StatusRestarting, Package: &pkg}}
	if err := WriteState(dir, state); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadState(dir); err != nil || !reflect.DeepEqual(got, state) {
		t.Fatalf("read state = %+v, %v", got, err)
	}
	if err := WriteReady("", BuildInfo{}, 0); err != nil {
		t.Fatalf("ordinary startup requires no readiness file: %v", err)
	}
	pending := stageFixture(t, dir, "v1.3.0", []byte("pending"))
	previous := stageFixture(t, dir, "v1.2.2", []byte("previous"))
	unused := stageFixture(t, dir, "v1.2.1", []byte("unused"))
	unrelated := filepath.Join(dir, "jiewai-api-user-file")
	if err := os.WriteFile(unrelated, []byte("leave in place"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Preserve a live handoff and unrelated files while pruning old packages.
	state.Active, state.Previous = &pkg, &previous
	state.Job = &Job{Status: StatusRestarting, Package: &pending}
	if err := WriteState(dir, state); err != nil {
		t.Fatal(err)
	}
	if err := prunePackages(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{unrelated, packagePath(dir, pkg), packagePath(dir, previous), packagePath(dir, pending)} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("pruning removed %s: %v", kept, err)
		}
	}
	if _, err := os.Stat(packagePath(dir, unused)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unused package should be removed, got %v", err)
	}
	if runtime.GOOS == "linux" {
		lock, err := lockStateDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		second, err := lockStateDir(dir)
		if second != nil {
			second.Close()
		}
		if !errors.Is(err, errManagerRunning) {
			t.Fatalf("second manager lock = %v", err)
		}
	}
}

func TestLauncherSelectionAndRecovery(t *testing.T) {
	// The test executable acts as each app. Distinct trailers give each fixture
	// its own checksum while leaving the executable loadable.
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name             string
		latest           bool
		knownActive      bool
		interrupted      bool
		wrongStatus      bool
		wrongCompat      bool
		tampered         bool
		activeBootFail   bool
		previousBootFail bool
		wantCode         int
		wantJob          string
		wantActive       string
		wantPrevious     string
		wantRollbackFrom string
	}{
		{name: "commit and retain after later exit", wantCode: 13, wantJob: StatusSucceeded, wantActive: "v1.2.0"},
		{name: "commit preserves the last active app", knownActive: true, wantCode: 13, wantJob: StatusSucceeded, wantActive: "v1.2.0", wantPrevious: "v1.1.0"},
		{name: "wrong status rolls back", knownActive: true, wrongStatus: true, wantCode: 12, wantJob: StatusRolledBack, wantActive: "v1.1.0"},
		{name: "incompatible build never starts", wrongCompat: true, wantCode: 11, wantJob: StatusFailed},
		{name: "corrupt build is never inspected", tampered: true, wantCode: 11, wantJob: StatusFailed},
		{name: "interrupted trial is not retried", knownActive: true, interrupted: true, wantCode: 12, wantJob: StatusFailed, wantActive: "v1.1.0"},
		{name: "newer bundle wins", latest: true, knownActive: true, wantCode: 11, wantActive: "v1.1.0"},
		{name: "active startup failure recovers a healthy previous", activeBootFail: true, wantCode: 12, wantJob: StatusRolledBack, wantActive: "v1.1.0", wantRollbackFrom: "v1.1.0"},
		{name: "active and previous startup fail before bundled recovery", activeBootFail: true, previousBootFail: true, wantCode: 11, wantJob: StatusRolledBack, wantRollbackFrom: "v1.0.0"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "state")
			bundle := filepath.Join(root, "bundled.exe")
			if err := os.WriteFile(bundle, executable, 0o700); err != nil {
				t.Fatal(err)
			}
			old := stageFixture(t, dir, "v1.1.0", append(executable[:len(executable):len(executable)], 1))
			newBytes := append(executable[:len(executable):len(executable)], 2)
			candidate := stageFixture(t, dir, "v1.2.0", newBytes)
			candidatePath := packagePath(dir, candidate)
			if test.tampered {
				newBytes[len(newBytes)-1]++
				if err := os.Chmod(candidatePath, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(candidatePath, newBytes, 0o700); err != nil {
					t.Fatal(err)
				}
			}

			state := State{}
			bundledApp := fixtureApp{Info: BuildInfo{Version: "v1.0.0", Compatibility: Compatibility}, Exit: 11, Update: &candidate}
			activeApp := fixtureApp{Info: BuildInfo{Version: old.Version, Compatibility: Compatibility}, Exit: 12}
			newApp := fixtureApp{Info: BuildInfo{Version: " 1.2.0 ", Compatibility: Compatibility}, Exit: 13}
			if test.knownActive {
				state.Active = &old
				activeApp.Update = &candidate
			}
			if test.latest {
				bundledApp.Info.Version, bundledApp.Update = "v2.0.0", nil
			}
			if test.interrupted {
				state.Job = &Job{FromVersion: old.Version, TargetVersion: candidate.Version, Package: &candidate, Status: StatusVerifying}
			}
			if test.wrongStatus {
				newApp.StatusVersion = "v1.0.0"
			}
			if test.wrongCompat {
				newApp.Info.Compatibility++
			}
			if test.activeBootFail {
				state.Active, state.Previous = &candidate, &old
				state.Job = &Job{FromVersion: old.Version, TargetVersion: candidate.Version, Status: StatusSucceeded, Package: &candidate}
				bundledApp.Update = nil
				newApp.ExitBeforeReady = true
				activeApp.ExitBeforeReady = test.previousBootFail
			}
			if err := WriteState(dir, state); err != nil {
				t.Fatal(err)
			}

			args := []string{"--port=0", "--log-dir", "original args with spaces"}
			trace := filepath.Join(root, "trace")
			config, err := json.Marshal(fixtureConfig{Dir: dir, Args: args, Trace: trace, Apps: map[string]fixtureApp{
				filepath.Base(bundle):                      bundledApp,
				filepath.Base(packagePath(dir, old)):       activeApp,
				filepath.Base(packagePath(dir, candidate)): newApp,
			}})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			l := launcher{ctx: ctx, dir: dir, bundled: bundle, args: args, startupTimeout: 2 * time.Second,
				env: append(os.Environ(), fixtureEnv+"="+string(config), sessionSecretEnv+"=random_string", SessionSecretEnv+"=stale", ModeEnv+"=stale", StateDirEnv+"=stale", ReadyFileEnv+"=stale")}
			if code := l.runManaged(); code != test.wantCode {
				t.Fatalf("launcher exit = %d, want %d", code, test.wantCode)
			}
			state, err = ReadState(dir)
			if err != nil {
				t.Fatal(err)
			}
			var status, activeVersion string
			if state.Job != nil {
				status = state.Job.Status
			}
			if state.Active != nil {
				activeVersion = state.Active.Version
			}
			var previousVersion string
			if state.Previous != nil {
				previousVersion = state.Previous.Version
			}
			if status != test.wantJob || activeVersion != test.wantActive || previousVersion != test.wantPrevious {
				t.Fatalf("job, active and previous = %q, %q, %q, want %q, %q, %q", status, activeVersion, previousVersion, test.wantJob, test.wantActive, test.wantPrevious)
			}
			if status == StatusSucceeded {
				_, err := os.Stat(packagePath(dir, old))
				if (test.wantPrevious == "" && !errors.Is(err, os.ErrNotExist)) || (test.wantPrevious != "" && err != nil) {
					t.Fatalf("retention of previous package = %v", err)
				}
			}
			log, err := os.ReadFile(trace)
			if err != nil {
				t.Fatal(err)
			}
			if (test.interrupted || test.tampered || test.latest) && strings.Contains(string(log), candidate.Version) {
				t.Fatalf("unexpected inspection or launch of the staged app: %s", log)
			}
			if test.wrongCompat && strings.Contains(string(log), "start "+candidate.Version) {
				t.Fatalf("incompatible package started: %s", log)
			}
			if test.activeBootFail {
				if state.Job.FromVersion != test.wantRollbackFrom || state.Job.TargetVersion != candidate.Version {
					t.Fatalf("incorrect rollback job: %+v", state.Job)
				}
				wantTrace := "inspect v1.0.0\ninspect v1.2.0\nstart v1.2.0\ninspect v1.1.0\nstart v1.1.0\n"
				if test.previousBootFail {
					wantTrace += "start v1.0.0\n"
				} else {
					wantTrace += "checked v1.1.0\n"
				}
				if string(log) != wantTrace {
					t.Fatalf("recovery trace = %q, want %q", log, wantTrace)
				}
			}
		})
	}
}

func stageFixture(t *testing.T, dir, version string, data []byte) Package {
	t.Helper()
	pkg := Package{Version: version, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}
	if err := StagePackage(dir, pkg, func(writer io.Writer) error {
		_, err := io.Copy(writer, bytes.NewReader(data))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return pkg
}

const fixtureEnv = "JIEWAI_TEST_LAUNCHER_FIXTURE"

type fixtureConfig struct {
	Dir   string
	Args  []string
	Trace string
	Apps  map[string]fixtureApp
}

type fixtureApp struct {
	Info            BuildInfo
	Exit            int
	Update          *Package
	StatusVersion   string
	ExitBeforeReady bool
}

func init() {
	if config := os.Getenv(fixtureEnv); config != "" {
		code, err := runFixture(config)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(code)
	}
}

func runFixture(encoded string) (int, error) {
	const failure = 99
	var config fixtureConfig
	if err := json.Unmarshal([]byte(encoded), &config); err != nil {
		return failure, err
	}
	app, ok := config.Apps[filepath.Base(os.Args[0])]
	if !ok {
		return failure, errors.New("unconfigured fake app")
	}
	inspect := len(os.Args) == 2 && os.Args[1] == InfoFlag
	phase := "start"
	if inspect {
		phase = "inspect"
	}
	trace, err := os.OpenFile(config.Trace, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return failure, err
	}
	fmt.Fprintln(trace, phase, normalizeReportedVersion(app.Info.Version))
	trace.Close()
	if inspect {
		if os.Getenv(ModeEnv) != "0" || os.Getenv(SessionSecretEnv) != "" || os.Getenv(StateDirEnv) != "" || os.Getenv(ReadyFileEnv) != "" {
			return failure, errors.New("build inspection received managed environment")
		}
		return 0, json.NewEncoder(os.Stdout).Encode(app.Info)
	}
	if !reflect.DeepEqual(os.Args[1:], config.Args) || os.Getenv(ModeEnv) != "1" || os.Getenv(StateDirEnv) != config.Dir {
		return failure, errors.New("launcher changed the child arguments or managed environment")
	}
	secret, err := readPrivateFile(filepath.Join(config.Dir, sessionSecretFile), sessionSecretSize*2)
	if err != nil {
		return failure, err
	}
	if os.Getenv(sessionSecretEnv) != "random_string" || os.Getenv(SessionSecretEnv) != string(secret) || len(secret) != sessionSecretSize*2 {
		return failure, errors.New("launcher changed SESSION_SECRET or failed to supply its persisted fallback")
	}
	state, err := ReadState(config.Dir)
	if err != nil {
		return failure, err
	}
	if app.Update != nil && state.Job == nil {
		state.Job = &Job{FromVersion: app.Info.Version, TargetVersion: app.Update.Version, Status: StatusRestarting, Package: app.Update}
		return RestartExitCode, WriteState(config.Dir, state)
	}
	file := os.Getenv(ReadyFileEnv)
	if file == "" || app.ExitBeforeReady {
		return app.Exit, nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return failure, err
	}
	defer listener.Close()
	statusVersion := app.StatusVersion
	if statusVersion == "" {
		statusVersion = app.Info.Version
	}
	go http.Serve(listener, http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		if req.URL.Path != ReadinessPath {
			http.NotFound(writer, req)
			return
		}
		fmt.Fprintf(writer, `{"success":true,"data":{"version":%q}}`, statusVersion)
	}))
	if err := WriteReady(file, app.Info, listener.Addr().(*net.TCPAddr).Port); err != nil {
		return failure, err
	}
	for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
			state, err := ReadState(config.Dir)
			if err != nil {
				return failure, err
			}
			if !pendingJob(state.Job) && state.Active != nil && state.Active.Version == normalizeReportedVersion(app.Info.Version) {
				trace, err := os.OpenFile(config.Trace, os.O_APPEND|os.O_WRONLY, 0o600)
				if err != nil {
					return failure, err
				}
				fmt.Fprintln(trace, "checked", state.Active.Version)
				trace.Close()
				return app.Exit, nil
			}
		}
	}
	return failure, errors.New("timed out waiting for the launcher")
}
