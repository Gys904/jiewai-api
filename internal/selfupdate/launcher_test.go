package selfupdate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDurableStateAndPackageRetention(t *testing.T) {
	for _, version := range []string{"1.2.3", "v01.2.3", "v1.2.3-rc.1", "v1.2.3-patch.1", "v1.2.3+metadata", "v1.2.3\n", "v1.2", "v1.2.3.4"} {
		if ValidVersion(version) || IsNewer(version, "v1.0.0") {
			t.Errorf("accepted invalid version %q", version)
		}
	}
	if Compatibility != 5 || !ValidVersion("v0.0.0") || !IsNewer("v1.10.0", "v1.9.99") || IsNewer("v1.0.1", "v1.0.1") {
		t.Fatal("incorrect compatibility or stable version comparison")
	}

	dir := filepath.Join(t.TempDir(), "state")
	if state, err := ReadState(dir); err != nil || state != (State{}) {
		t.Fatalf("missing state = %+v, %v", state, err)
	}
	data := []byte("staged executable")
	pkg := stageFixture(t, dir, "v1.2.3", data)
	for _, bad := range []string{"too short", string(data) + "x", strings.Repeat("x", len(data))} {
		err := StagePackage(dir, pkg, func(writer io.Writer) error {
			_, _ = writer.Write([]byte(bad))
			return nil
		})
		if err == nil {
			t.Fatalf("accepted invalid bytes %q", bad)
		}
	}
	if err := verifyExecutable(context.Background(), dir, pkg); err != nil {
		t.Fatalf("a failed stage changed the published executable: %v", err)
	}

	jobID := mustIdentity(t)
	state := State{Job: &Job{ID: jobID, FromVersion: "v1.0.0", TargetVersion: pkg.Version, Status: StatusRestarting, Package: &pkg, originBoot: mustIdentity(t)}}
	if err := WriteState(dir, state); err != nil {
		t.Fatal(err)
	}
	got, err := ReadState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Job == nil || got.Job.ID != state.Job.ID || got.Job.FromVersion != state.Job.FromVersion ||
		got.Job.TargetVersion != state.Job.TargetVersion || got.Job.Status != state.Job.Status || !samePackage(got.Job.Package, state.Job.Package) ||
		got.Job.originBoot != state.Job.originBoot {
		t.Fatalf("read state lost durable job fields: got %+v", got.Job)
	}

	pending := stageFixture(t, dir, "v1.3.0", []byte("pending"))
	previous := stageFixture(t, dir, "v1.2.2", []byte("previous"))
	unused := stageFixture(t, dir, "v1.2.1", []byte("unused"))
	staging := filepath.Join(dir, stagingPrefix+"123")
	if err := os.WriteFile(staging, []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(dir, "jiewai-api-user-file")
	if err := os.WriteFile(unrelated, []byte("leave in place"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.Active, state.Previous = &pkg, &previous
	state.boot = &bootRecord{ID: mustIdentity(t), Version: pkg.Version}
	state.Job = &Job{ID: mustIdentity(t), FromVersion: pkg.Version, TargetVersion: pending.Version, Status: StatusDownloading, Package: &pending, originBoot: state.boot.ID}
	writeConfirmedFixture(t, dir, state)
	state.proposal = &bootProposal{bootRecord: bootRecord{ID: mustIdentity(t), Version: pending.Version}, Package: &pending}
	if err := WriteState(dir, state); err != nil {
		t.Fatal(err)
	}
	if err := prunePackages(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{staging, packagePath(dir, unused)} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("unresolved proposal did not protect %s: %v", path, err)
		}
	}
	state.proposal = nil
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
	if _, err := os.Stat(staging); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan staging file should be removed, got %v", err)
	}
	if _, err := os.Stat(packagePath(dir, unused)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unused package should be removed, got %v", err)
	}
}

func TestLauncherAndStagingLocks(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("production file locks require Linux")
	}
	dir := filepath.Join(t.TempDir(), "updates")
	writeConfirmedFixture(t, dir, State{boot: &bootRecord{ID: mustIdentity(t), Version: "v1.0.0"}})
	launcherLock, err := lockStateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer launcherLock.Close()
	if second, err := lockStateDir(dir); !errors.Is(err, errManagerRunning) {
		if second != nil {
			second.Close()
		}
		t.Fatalf("second launcher lock: %v", err)
	}

	path := filepath.Join(dir, stagingPrefix+"123")
	if err := os.WriteFile(path, []byte("writer's temporary bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := lockPackageFiles(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := prunePackages(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("cleanup touched a file while the staging lock was held: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := prunePackages(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cleanup missed the orphan after the writer lock was released: %v", err)
	}
}

func TestLegacyJournalIsNeverParsed(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "updates")
	if err := ensureStateDir(dir); err != nil {
		t.Fatal(err)
	}
	legacy := []byte(`{"active":{"version":"v1.0.0"},"job":{"status":"succeeded"}}`)
	if err := os.WriteFile(filepath.Join(dir, stateFileName), legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadState(dir); err == nil {
		t.Fatal("legacy journal was accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, stateFileName)); err != nil {
		t.Fatalf("legacy journal was removed or changed: %v", err)
	}
}

func TestVerifiedCheckpointRejectsInvalidMetadata(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "updates")
	if err := ensureStateDir(dir); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*verifiedRecord)
	}{
		{"different epoch", func(record *verifiedRecord) { record.Compatibility-- }},
		{"invalid boot ID", func(record *verifiedRecord) { record.Boot.ID = "unconfirmed" }},
		{"active version differs from boot", func(record *verifiedRecord) { record.Boot.Version = "v1.2.0" }},
		{"malformed previous package", func(record *verifiedRecord) { record.Previous.SHA256 = "invalid" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := verifiedRecord{
				Compatibility: Compatibility,
				Boot:          bootRecord{ID: mustIdentity(t), Version: "v1.1.0"},
				Active:        &Package{Version: "v1.1.0", SHA256: strings.Repeat("a", 64), Size: 1},
				Previous:      &Package{Version: "v1.0.0", SHA256: strings.Repeat("b", 64), Size: 1},
			}
			tc.mutate(&record)
			if err := writePrivateJSON(filepath.Join(dir, verifiedFileName), record, maxStateSize); err != nil {
				t.Fatal(err)
			}
			if _, err := readVerifiedState(dir); err == nil {
				t.Fatal("accepted an invalid checkpoint")
			}
		})
	}
}

func TestManagerHandoffRequiresExactJobAndBoot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "updates")
	manager := NewManager(dir, "v1.0.0")
	defer manager.Close()
	pkg := Package{Version: "v1.1.0", SHA256: strings.Repeat("a", 64), Size: 1}
	jobID := mustIdentity(t)
	state := State{Job: &Job{ID: jobID, FromVersion: manager.version, TargetVersion: pkg.Version, Status: StatusRestarting, Package: &pkg, originBoot: manager.bootID}}
	if err := WriteState(dir, state); err != nil {
		t.Fatal(err)
	}
	if err := <-manager.Handoff(context.Background(), mustIdentity(t)); err == nil {
		t.Fatal("accepted a different job ID")
	}
	if err := <-manager.Handoff(context.Background(), jobID); err != nil {
		t.Fatal(err)
	}
	got, err := ReadState(dir)
	if err != nil || got.Job == nil || got.Job.handoff == nil || got.Job.handoff.JobID != jobID || got.Job.handoff.BootID != manager.bootID {
		t.Fatalf("handoff = %+v, err=%v", got.Job, err)
	}
}

func TestLauncherHandoffAndRecovery(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		retained, recoverOnly            bool
		checkCleanup                     bool
		handoff, trial, writeFault       string
		oldFails, bundleFails            bool
		wantCode                         int
		wantStatus, wantActive, wantPrev string
		wantTrace, forbidTrace           string
	}{
		{name: "fresh bundle can initialize and install", wantCode: 13, wantStatus: StatusSucceeded, wantActive: "v1.2.0", wantTrace: "start rw v1.0.0\nadmit managed v1.0.0"},
		{name: "retained old app prunes before downloading and is kept after cutover", retained: true, checkCleanup: true, wantCode: 13, wantStatus: StatusSucceeded, wantActive: "v1.2.0", wantPrev: "v1.1.0", wantTrace: "start ro v1.1.0\nadmit managed v1.1.0"},
		{name: "restart exit without durable handoff", retained: true, handoff: "none", wantCode: 12, wantStatus: StatusFailed, wantActive: "v1.1.0", forbidTrace: "start ro v1.2.0"},
		{name: "wrong job in handoff", retained: true, handoff: "job", wantCode: 12, wantStatus: StatusFailed, wantActive: "v1.1.0", forbidTrace: "start ro v1.2.0"},
		{name: "stale boot in handoff", retained: true, handoff: "boot", wantCode: 12, wantStatus: StatusFailed, wantActive: "v1.1.0", forbidTrace: "start ro v1.2.0"},
		{name: "handoff without restart exit", retained: true, handoff: "exit", wantCode: 12, wantStatus: StatusRestarting, wantActive: "v1.1.0", forbidTrace: "start ro v1.2.0"},
		{name: "tampered staged binary not started", retained: true, handoff: "tamper", wantCode: 12, wantStatus: StatusFailed, wantActive: "v1.1.0", forbidTrace: "start ro v1.2.0"},
		{name: "unreadable journal recovers the same read-only app", retained: true, handoff: "read-fault", wantCode: 12, wantTrace: "start ro v1.1.0\nadmit disabled v1.1.0", forbidTrace: "start ro v1.2.0"},
		{name: "wrong ready build rolls back", retained: true, trial: "wrong-version", wantCode: 12, wantStatus: StatusRolledBack, wantActive: "v1.1.0", forbidTrace: "admit managed v1.2.0"},
		{name: "wrong nonce never admits the trial", retained: true, trial: "wrong-nonce", wantCode: 12, wantStatus: StatusRolledBack, wantActive: "v1.1.0", forbidTrace: "admit managed v1.2.0"},
		{name: "ambiguous permit does not kill or replace a live child", retained: true, trial: "missing-receipt", wantCode: 12, wantStatus: StatusRolledBack, wantActive: "v1.1.0", wantTrace: "finished after permit timeout v1.2.0\ninspect v1.1.0"},
		{name: "exit during durable selection does not permit trial", retained: true, trial: "exits-at-selection", wantCode: 12, wantStatus: StatusRolledBack, wantActive: "v1.1.0", forbidTrace: "admit managed v1.2.0"},
		{name: "visible unsynced proposal cannot admit and old app keeps serving", retained: true, writeFault: "proposal", wantCode: 12, wantStatus: StatusVerifying, wantActive: "v1.1.0", wantTrace: "start ro v1.1.0\nadmit disabled v1.1.0", forbidTrace: "admit managed v1.2.0"},
		{name: "post-permit write failure cannot evict a potentially live child", retained: true, writeFault: "final", wantCode: 13, wantStatus: StatusVerifying, wantActive: "v1.1.0", wantTrace: "admit disabled v1.2.0"},
		{name: "visible final rename and failed restore leave the checkpoint authoritative", retained: true, writeFault: "final+restore", wantCode: 13, wantStatus: StatusSucceeded, wantActive: "v1.2.0", wantPrev: "v1.1.0", wantTrace: "admit disabled v1.2.0", forbidTrace: "admit managed v1.2.0"},
		{name: "checkpoint write failure cannot enable the installer", retained: true, writeFault: "checkpoint", wantCode: 13, wantStatus: StatusSucceeded, wantActive: "v1.2.0", wantPrev: "v1.1.0", wantTrace: "admit disabled v1.2.0", forbidTrace: "admit managed v1.2.0"},
		{name: "cold startup recovers a checked previous app", recoverOnly: true, wantCode: 12, wantStatus: StatusRolledBack, wantActive: "v1.1.0", wantTrace: "start ro v1.1.0\nadmit managed v1.1.0"},
		{name: "cold startup checks the bundled fallback too", recoverOnly: true, oldFails: true, wantCode: 11, wantStatus: StatusRolledBack, wantTrace: "start ro v1.0.0\nadmit managed v1.0.0"},
		{name: "all recovery targets fail without clearing the pair", recoverOnly: true, oldFails: true, bundleFails: true, wantCode: 1, wantStatus: StatusSucceeded, wantActive: "v1.2.0", wantPrev: "v1.1.0", forbidTrace: "admit "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, config, bundle, old, candidate := launcherFixture(t)
			oldApp := fixtureApp{Info: BuildInfo{Version: old.Version, Compatibility: Compatibility}, Exit: 12, ExitBeforeReady: tc.oldFails}
			candidateApp := fixtureApp{Info: BuildInfo{Version: candidate.Version, Compatibility: Compatibility}, Exit: 13, Trial: tc.trial}
			bundleApp := fixtureApp{Info: BuildInfo{Version: "v1.0.0", Compatibility: Compatibility}, Exit: 11, ExitBeforeReady: tc.bundleFails}
			var state State
			switch {
			case tc.recoverOnly:
				stageFixture(t, l.dir, old.Version, readFixtureFile(t, config.OldSource))
				stageFixture(t, l.dir, candidate.Version, readFixtureFile(t, config.CandidateSource))
				state.Active, state.Previous = &candidate, &old
				state.Job = &Job{ID: mustIdentity(t), Status: StatusSucceeded, FromVersion: old.Version, TargetVersion: candidate.Version, Package: &candidate, originBoot: mustIdentity(t)}
				candidateApp.ExitBeforeReady = true
			case tc.retained:
				stageFixture(t, l.dir, old.Version, readFixtureFile(t, config.OldSource))
				state.Active = &old
				oldApp.Update, oldApp.Handoff, oldApp.CheckCleanup = &candidate, tc.handoff, tc.checkCleanup
			default:
				bundleApp.Update, bundleApp.Handoff = &candidate, tc.handoff
			}
			if state.Active != nil {
				state.boot = &bootRecord{ID: mustIdentity(t), Version: state.Active.Version}
				writeConfirmedFixture(t, l.dir, state)
			}
			config.Apps = map[string]fixtureApp{
				filepath.Base(bundle):                        bundleApp,
				filepath.Base(packagePath(l.dir, old)):       oldApp,
				filepath.Base(packagePath(l.dir, candidate)): candidateApp,
			}
			l.env = fixtureEnvironment(t, config)
			var selectionCut, finalCut, restoreAttempted bool
			l.writeState = func(dir string, state State) error {
				isCandidateProposal := state.proposal != nil && samePackage(state.proposal.Package, &candidate)
				if tc.writeFault == "proposal" && selectionCut {
					return errors.New("simulated persistent state write failure")
				}
				if tc.writeFault == "final+restore" && finalCut {
					restoreAttempted = isCandidateProposal
					return errors.New("simulated proposal restore failure")
				}
				if (tc.writeFault == "final" || tc.writeFault == "final+restore") && state.Job != nil && state.Job.Status == StatusSucceeded {
					if err := WriteState(dir, state); err != nil {
						return err
					}
					finalCut = true
					return errors.New("simulated final directory sync failure")
				}
				if err := WriteState(dir, state); err != nil {
					return err
				}
				if isCandidateProposal && tc.writeFault == "proposal" {
					selectionCut = true
					return errors.New("simulated directory sync failure after proposal rename")
				}
				if isCandidateProposal && tc.trial == "exits-at-selection" {
					if err := os.WriteFile(config.Cut, nil, 0o600); err != nil {
						return err
					}
					if err := waitFixtureFile(l.ctx, config.Cut+".closed"); err != nil {
						return err
					}
				}
				return nil
			}
			l.writeVerifiedState = func(dir string, confirmed State) error {
				if samePackage(confirmed.Active, &candidate) && finalCut {
					t.Error("launcher attempted to checkpoint the failed journal write")
				}
				if tc.writeFault == "checkpoint" && samePackage(confirmed.Active, &candidate) {
					journal, err := ReadState(dir)
					if err != nil || journal.boot == nil || *journal.boot != *confirmed.boot || journal.proposal != nil || !samePackage(journal.Active, &candidate) {
						t.Errorf("checkpoint attempted before the final journal: %+v, %v", journal, err)
					}
					return errors.New("simulated checkpoint write failure")
				}
				return writeVerifiedState(dir, confirmed)
			}
			code := l.runManaged()
			trace := string(readFixtureFile(t, config.Trace))
			if code != tc.wantCode || (tc.wantTrace != "" && !strings.Contains(trace, tc.wantTrace)) ||
				(tc.forbidTrace != "" && strings.Contains(trace, tc.forbidTrace)) {
				t.Fatalf("launcher exit = %d, want %d; missing %q or unexpectedly included %q in trace:\n%s", code, tc.wantCode, tc.wantTrace, tc.forbidTrace, trace)
			}
			state, err := ReadState(l.dir)
			if tc.handoff == "read-fault" {
				if err == nil {
					t.Fatal("degraded recovery overwrote an unreadable journal")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if state.Job == nil || state.Job.Status != tc.wantStatus || !validIdentity(state.Job.ID) ||
				packageVersion(state.Active) != tc.wantActive || packageVersion(state.Previous) != tc.wantPrev {
				t.Fatalf("journal = %q / %q, job %+v, want %q / %q with %q", packageVersion(state.Active), packageVersion(state.Previous), state.Job, tc.wantActive, tc.wantPrev, tc.wantStatus)
			}
			verified, err := readVerifiedState(l.dir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.writeFault == "final+restore" || tc.writeFault == "checkpoint" {
				if (tc.writeFault == "final+restore" && !restoreAttempted) || state.proposal != nil || verified.matches(state) || !samePackage(verified.Active, &old) {
					t.Fatalf("unconfirmed switch did not leave a visible final journal and the old checkpoint: %+v, %+v", state, verified)
				}
				journalPath, verifiedPath := filepath.Join(l.dir, stateFileName), filepath.Join(l.dir, verifiedFileName)
				journalBytes, verifiedBytes := readFixtureFile(t, journalPath), readFixtureFile(t, verifiedPath)
				l.writeState, l.writeVerifiedState = nil, nil
				code := l.runManaged()
				coldTrace := string(readFixtureFile(t, config.Trace))[len(trace):]
				if code != 12 || !strings.Contains(coldTrace, "start ro v1.1.0\nadmit disabled v1.1.0") || strings.Contains(coldTrace, "v1.2.0") {
					t.Fatalf("cold recovery exit = %d, want old app with installer disabled:\n%s", code, coldTrace)
				}
				if !bytes.Equal(journalBytes, readFixtureFile(t, journalPath)) || !bytes.Equal(verifiedBytes, readFixtureFile(t, verifiedPath)) {
					t.Fatal("degraded boot rewrote the journal or checkpoint")
				}
				return
			}
			if !verified.matches(state) {
				t.Fatal("confirmed journal did not match its checkpoint")
			}
			if tc.writeFault == "proposal" || tc.writeFault == "final" {
				if state.proposal == nil || !samePackage(state.proposal.Package, &candidate) {
					t.Fatal("uncertain switch lost its pending proposal")
				}
				l.writeState = nil
				if code := l.runManaged(); code != 12 {
					t.Fatalf("cold recovery after restoring writability = %d, want old app exit 12", code)
				}
				recovered, err := ReadState(l.dir)
				if err != nil || recovered.proposal != nil || recovered.Job == nil || recovered.Job.ID != state.Job.ID ||
					recovered.Job.Status != StatusFailed || !samePackage(recovered.Active, &old) {
					t.Fatalf("cold restart treated unconfirmed proposal as active: %+v, %v", recovered, err)
				}
			}
		})
	}
}

func TestLauncherReadOnlyRecoveryPreservesMissingOrUntrustedJournal(t *testing.T) {
	for _, fault := range []string{"missing", "corrupt", "different boot", "different pair"} {
		t.Run(fault, func(t *testing.T) {
			l, config, bundle, old, candidate := launcherFixture(t)
			stageFixture(t, l.dir, old.Version, readFixtureFile(t, config.OldSource))
			stageFixture(t, l.dir, candidate.Version, readFixtureFile(t, config.CandidateSource))
			previous := stageFixture(t, l.dir, "v1.0.1", []byte("retained previous bytes"))
			state := State{Active: &old, Previous: &previous, boot: &bootRecord{ID: mustIdentity(t), Version: old.Version}}
			writeConfirmedFixture(t, l.dir, state)
			journalPath, checkpointPath := filepath.Join(l.dir, stateFileName), filepath.Join(l.dir, verifiedFileName)
			var err error
			switch fault {
			case "missing":
				err = os.Remove(journalPath)
			case "corrupt":
				err = os.WriteFile(journalPath, []byte("incomplete journal"), 0o600)
			case "different boot":
				state.boot.ID = mustIdentity(t)
				err = WriteState(l.dir, state)
			case "different pair":
				state.Previous = &candidate
				err = WriteState(l.dir, state)
			}
			if err != nil {
				t.Fatal(err)
			}
			config.Apps = map[string]fixtureApp{
				filepath.Base(bundle):                        {Info: BuildInfo{Version: "v1.0.0", Compatibility: Compatibility}, Exit: 11},
				filepath.Base(packagePath(l.dir, old)):       {Info: BuildInfo{Version: old.Version, Compatibility: Compatibility}, Exit: 12},
				filepath.Base(packagePath(l.dir, candidate)): {Info: BuildInfo{Version: candidate.Version, Compatibility: Compatibility}, Exit: 13},
			}
			l.env = fixtureEnvironment(t, config)
			if err := l.loadSessionSecret(true); err != nil {
				t.Fatal(err)
			}
			checkpointBytes := readFixtureFile(t, checkpointPath)
			var journalBytes []byte
			if fault != "missing" {
				journalBytes = readFixtureFile(t, journalPath)
			}
			if err := prunePackages(l.ctx, l.dir); err != nil {
				t.Fatal(err)
			}
			code := l.runManaged()
			trace := string(readFixtureFile(t, config.Trace))
			if code != 12 || !strings.Contains(trace, "start ro v1.1.0\nadmit disabled v1.1.0") || strings.Contains(trace, "v1.2.0") {
				t.Fatalf("launcher exit = %d, want checked old app with installer disabled:\n%s", code, trace)
			}
			if fault == "missing" {
				if _, err := os.Stat(journalPath); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("degraded startup recreated the missing journal: %v", err)
				}
			} else if !bytes.Equal(journalBytes, readFixtureFile(t, journalPath)) {
				t.Fatal("degraded startup changed the journal")
			}
			if !bytes.Equal(checkpointBytes, readFixtureFile(t, checkpointPath)) {
				t.Fatal("degraded startup changed the checkpoint")
			}
			for _, pkg := range []Package{old, previous, candidate} {
				if err := verifyExecutable(l.ctx, l.dir, pkg); err != nil {
					t.Fatalf("cleanup or degraded boot changed %s: %v", pkg.Version, err)
				}
			}
		})
	}
}

func TestLauncherBootstrapsOnlyWithoutManagedBuildEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, journal, wantMode string
		cached                  bool
	}{
		{name: "pristine", wantMode: "rw"},
		{name: "bundle proposal", journal: "proposal", wantMode: "ro"},
		{name: "journal-only boot", journal: "boot", wantMode: "ro"},
		{name: "lost journal with package", cached: true},
		{name: "bundle-only journal with package", journal: "proposal", cached: true},
		{name: "managed journal without package", journal: "managed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, config, bundle, old, _ := launcherFixture(t)
			config.Apps = map[string]fixtureApp{
				filepath.Base(bundle): {Info: BuildInfo{Version: "v1.0.0", Compatibility: Compatibility}, Exit: 11},
			}
			l.env = fixtureEnvironment(t, config)
			if tc.journal != "" {
				state := State{}
				boot := bootRecord{ID: mustIdentity(t), Version: "v1.0.0"}
				switch tc.journal {
				case "proposal":
					state.proposal = &bootProposal{bootRecord: boot}
				case "boot":
					boot.Version = "v0.9.0" // No confirmed bundle proof, even when the image is newer.
					state.boot = &boot
				case "managed":
					boot.Version = old.Version
					state.boot, state.Active = &boot, &old
				}
				if err := WriteState(l.dir, state); err != nil {
					t.Fatal(err)
				}
			}
			if tc.cached {
				stageFixture(t, l.dir, old.Version, readFixtureFile(t, config.OldSource))
			}
			if err := prunePackages(l.ctx, l.dir); err != nil {
				t.Fatal(err)
			}
			code := l.runManaged()
			verified, verifiedErr := readVerifiedState(l.dir)
			if tc.wantMode == "" {
				if code != 1 || !errors.Is(verifiedErr, os.ErrNotExist) {
					t.Fatalf("unconfirmed managed installation should stop; code=%d, checkpoint=%+v, err=%v", code, verified, verifiedErr)
				}
				if _, err := os.Stat(config.Trace); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("launcher ran an app without trustworthy evidence: %v", err)
				}
				if tc.cached {
					if err := verifyExecutable(l.ctx, l.dir, old); err != nil {
						t.Fatalf("launcher changed the only package without trustworthy evidence: %v", err)
					}
				}
				return
			}
			trace := string(readFixtureFile(t, config.Trace))
			if code != 11 || !strings.Contains(trace, "start "+tc.wantMode+" v1.0.0\nadmit managed v1.0.0") {
				t.Fatalf("bootstrap exit=%d, want %s bundle with installer enabled:\n%s", code, tc.wantMode, trace)
			}
			state, stateErr := ReadState(l.dir)
			if stateErr != nil || verifiedErr != nil || !verified.matches(state) || state.proposal != nil {
				t.Fatalf("bootstrap did not confirm the same boot in both records: %+v, %v; %+v, %v", state, stateErr, verified, verifiedErr)
			}
		})
	}
}

func writeConfirmedFixture(t *testing.T, dir string, state State) {
	t.Helper()
	if err := WriteState(dir, state); err != nil {
		t.Fatal(err)
	}
	if err := writeVerifiedState(dir, state); err != nil {
		t.Fatal(err)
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

func mustIdentity(t *testing.T) string {
	t.Helper()
	id, err := newIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func packageVersion(pkg *Package) string {
	if pkg == nil {
		return ""
	}
	return pkg.Version
}

func readFixtureFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func launcherFixture(t *testing.T) (launcher, fixtureConfig, string, Package, Package) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bytes := readFixtureFile(t, executable)
	root := t.TempDir()
	bundle := filepath.Join(root, "fixture-bundle.exe")
	if err := os.WriteFile(bundle, bytes, 0o700); err != nil {
		t.Fatal(err)
	}
	// Distinct trailing bytes give each fixture its own content-addressed path
	// without changing the executable body or using external payloads.
	build := func(name, version string, marker byte) (string, Package) {
		data := append(bytes[:len(bytes):len(bytes)], marker)
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, data, 0o700); err != nil {
			t.Fatal(err)
		}
		return path, Package{Version: version, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}
	}
	oldSource, old := build("old", "v1.1.0", 1)
	candidateSource, candidate := build("candidate", "v1.2.0", 2)
	dir := filepath.Join(root, "updates")
	if err := ensureStateDir(dir); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	config := fixtureConfig{
		Dir: dir, Args: []string{"--port=0", "--log-dir", "original args with spaces"},
		Trace: filepath.Join(root, "trace"), Cut: filepath.Join(root, "cut"), OldSource: oldSource, CandidateSource: candidateSource,
	}
	return launcher{ctx: ctx, dir: dir, bundled: bundle, args: config.Args, startupTimeout: 1500 * time.Millisecond}, config, bundle, old, candidate
}

func fixtureEnvironment(t *testing.T, config fixtureConfig) []string {
	t.Helper()
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	return append(os.Environ(), fixtureEnv+"="+string(data), sessionSecretEnv+"=random_string",
		SessionSecretEnv+"=stale", ModeEnv+"=stale", StateDirEnv+"=stale", bootIdentityEnv+"=stale", admissionNonceEnv+"=stale", admissionAddressEnv+"=stale", readOnlyStartupEnv+"=stale")
}

const fixtureEnv = "JIEWAI_TEST_LAUNCHER_FIXTURE"

type fixtureConfig struct {
	Dir, Trace, Cut, OldSource, CandidateSource string
	Args                                        []string
	Apps                                        map[string]fixtureApp
}

type fixtureApp struct {
	Info            BuildInfo
	Exit            int
	ExitBeforeReady bool
	Update          *Package
	Handoff, Trial  string
	CheckCleanup    bool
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
	app, exists := config.Apps[filepath.Base(os.Args[0])]
	if !exists {
		return failure, errors.New("unconfigured fixture app")
	}
	trace := func(phase string) error {
		file, err := os.OpenFile(config.Trace, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(file, phase, app.Info.Version)
		return errors.Join(err, file.Close())
	}
	if len(os.Args) == 2 && os.Args[1] == InfoFlag {
		if os.Getenv(ModeEnv) != "0" || os.Getenv(StateDirEnv) != "" || os.Getenv(SessionSecretEnv) != "" || ControlledStartup() {
			return failure, errors.New("build inspection received managed environment")
		}
		if err := trace("inspect"); err != nil {
			return failure, err
		}
		return 0, json.NewEncoder(os.Stdout).Encode(app.Info)
	}
	if strings.Join(os.Args[1:], "\x00") != strings.Join(config.Args, "\x00") || !ControlledStartup() {
		return failure, errors.New("launcher failed to supply original arguments or startup controls")
	}
	secret, err := readPrivateFile(filepath.Join(config.Dir, sessionSecretFile), sessionSecretSize*2)
	if err != nil {
		return failure, err
	}
	if string(secret) != os.Getenv(SessionSecretEnv) || os.Getenv(sessionSecretEnv) != "random_string" {
		return failure, errors.New("launcher failed to preserve the session secret")
	}
	mode := "rw"
	if ReadOnlyStartup() {
		mode = "ro"
	}
	if err := trace("start " + mode); err != nil {
		return failure, err
	}
	if app.ExitBeforeReady {
		return app.Exit, nil
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return failure, err
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	port := listener.Addr().(*net.TCPAddr).Port
	readyInfo := app.Info
	switch app.Trial {
	case "exits-at-selection":
		return app.Exit, exitDuringSelection(ctx, config, readyInfo, port)
	case "missing-receipt":
		return app.Exit, finishAfterPermitTimeout(ctx, readyInfo, port, trace)
	case "wrong-version":
		readyInfo.Version = "v9.9.9"
	case "wrong-nonce":
		if err := os.Setenv(admissionNonceEnv, strings.Repeat("f", identitySize*2)); err != nil {
			return failure, err
		}
	}
	if err := WaitForAdmission(ctx, readyInfo, port); err != nil {
		return failure, err
	}
	if os.Getenv(ModeEnv) != "1" {
		return app.Exit, trace("admit disabled")
	}
	if os.Getenv(StateDirEnv) != config.Dir {
		return failure, errors.New("launcher failed to supply its update directory")
	}
	if err := trace("admit managed"); err != nil {
		return failure, err
	}
	state, err := ReadState(config.Dir)
	if err != nil {
		return failure, err
	}
	verified, err := readVerifiedState(config.Dir)
	if err != nil {
		return failure, err
	}
	if state.boot == nil || state.boot.ID != os.Getenv(bootIdentityEnv) || state.proposal != nil || !verified.matches(state) {
		return failure, errors.New("installer enabled before both records confirmed the selected boot")
	}
	if app.Update == nil || state.Job != nil {
		return app.Exit, nil
	}
	return fixtureHandoff(ctx, config, app)
}

func fixtureControl(ctx context.Context, info BuildInfo, port int) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", os.Getenv(admissionAddressEnv))
	if err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		conn.Close()
		return nil, err
	}
	if err := json.NewEncoder(conn).Encode(admissionHello{BuildInfo: info, Port: port, Nonce: os.Getenv(admissionNonceEnv), BootID: os.Getenv(bootIdentityEnv)}); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func finishAfterPermitTimeout(ctx context.Context, info BuildInfo, port int, trace func(string) error) error {
	conn, err := fixtureControl(ctx, info, port)
	if err != nil {
		return err
	}
	defer conn.Close()
	reader := bufio.NewReader(conn)
	if command, err := reader.ReadByte(); err != nil || command != admissionProbe {
		return protocolError(err)
	}
	if err := sendAdmissionByte(conn, admissionAlive); err != nil {
		return err
	}
	if command, err := reader.ReadByte(); err != nil || command != admissionPermit {
		return protocolError(err)
	}
	// Do not return a receipt. Wait until the launcher's startup budget has
	// expired and it has closed control, then finish simulated admitted work.
	if _, err := reader.ReadByte(); err != io.EOF {
		return protocolError(err)
	}
	return trace("finished after permit timeout")
}

func exitDuringSelection(ctx context.Context, config fixtureConfig, info BuildInfo, port int) error {
	conn, err := fixtureControl(ctx, info, port)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := waitFixtureFile(ctx, config.Cut); err != nil {
		return err
	}
	if err := conn.Close(); err != nil {
		return err
	}
	return os.WriteFile(config.Cut+".closed", nil, 0o600)
}

func waitFixtureFile(ctx context.Context, path string) error {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func fixtureHandoff(ctx context.Context, config fixtureConfig, app fixtureApp) (int, error) {
	const failure = 99
	var unused []string
	if app.CheckCleanup {
		// Create these after admission, so startup cleanup alone cannot pass
		// the check that space is reclaimed before the next download.
		staging := filepath.Join(config.Dir, stagingPrefix+"456")
		if err := os.WriteFile(staging, []byte("orphaned partial download"), 0o600); err != nil {
			return failure, err
		}
		data := []byte("orphaned cached package")
		pkg := Package{Version: "v0.9.0", SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}
		if err := StagePackage(config.Dir, pkg, func(writer io.Writer) error {
			_, err := writer.Write(data)
			return err
		}); err != nil {
			return failure, err
		}
		unused = []string{staging, packagePath(config.Dir, pkg)}
	}
	manager := NewManager(config.Dir, app.Info.Version)
	defer manager.Close()
	manager.cachedRelease = func(string) ReleaseSnapshot { return ReleaseSnapshot{Candidate: app.Update} }
	manager.download = func(_ context.Context, pkg Package, dst io.Writer) error {
		if !samePackage(&pkg, app.Update) {
			return errors.New("worker changed the selected package")
		}
		for _, path := range unused {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("worker did not prune %s before downloading: %v", path, err)
			}
		}
		file, err := os.Open(config.CandidateSource)
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = io.Copy(dst, file)
		return err
	}
	requestID, err := newIdentity()
	if err != nil {
		return failure, err
	}
	view, created, err := manager.Start(app.Update.Version, requestID, "")
	if err != nil {
		return failure, err
	}
	if !created || view.Job == nil || view.Job.ID != requestID {
		return failure, errors.New("submission did not create the requested job")
	}
	select {
	case jobID := <-manager.RestartRequested():
		if jobID != view.Job.ID {
			return failure, errors.New("restart did not carry the persisted ID")
		}
	case <-ctx.Done():
		return failure, ctx.Err()
	}
	if app.Handoff == "none" {
		return RestartExitCode, nil
	}
	select {
	case err := <-manager.Handoff(ctx, view.Job.ID):
		if err != nil {
			return failure, err
		}
	case <-ctx.Done():
		return failure, ctx.Err()
	}
	manager.Close()
	switch app.Handoff {
	case "exit":
		return app.Exit, nil
	case "job", "boot":
		state, err := ReadState(config.Dir)
		if err != nil {
			return failure, err
		}
		if app.Handoff == "job" {
			state.Job.handoff.JobID = strings.Repeat("e", identitySize*2)
		} else {
			state.Job.handoff.BootID = strings.Repeat("e", identitySize*2)
		}
		return RestartExitCode, WriteState(config.Dir, state)
	case "tamper":
		path := packagePath(config.Dir, *app.Update)
		bytes, err := os.ReadFile(path)
		if err != nil {
			return failure, err
		}
		if err := os.Chmod(path, 0o700); err != nil {
			return failure, err
		}
		bytes[len(bytes)-1] ^= 0xff
		return RestartExitCode, os.WriteFile(path, bytes, 0o700)
	case "read-fault":
		return RestartExitCode, os.WriteFile(filepath.Join(config.Dir, stateFileName), []byte("temporarily unreadable"), 0o600)
	}
	return RestartExitCode, nil
}
