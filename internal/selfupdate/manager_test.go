package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func managerFixture(t *testing.T) (*Manager, Package) {
	t.Helper()
	for _, key := range []string{bootIdentityEnv, admissionAddressEnv, admissionNonceEnv, readOnlyStartupEnv} {
		t.Setenv(key, "")
	}
	manager := NewManager(filepath.Join(t.TempDir(), "updates"), "v1.0.0")
	t.Cleanup(manager.Close)
	candidate := Package{Version: "v1.1.0", SHA256: strings.Repeat("a", 64), Size: 1}
	manager.cachedRelease = func(string) ReleaseSnapshot {
		return ReleaseSnapshot{Candidate: &candidate, ReleaseStatus: releaseNewer}
	}
	manager.checkRelease = func(context.Context, string) (ReleaseSnapshot, error) {
		t.Error("unexpected release discovery")
		return ReleaseSnapshot{}, errors.New("unexpected release discovery")
	}
	manager.checkNotice = manager.checkRelease
	return manager, candidate
}

func TestManagerPollKeepsLocalJobOnReleaseDiscoveryError(t *testing.T) {
	manager, candidate := managerFixture(t)
	manager.cachedRelease = func(string) ReleaseSnapshot {
		return ReleaseSnapshot{Reason: releaseUnchecked, ReleaseStatus: releaseUnchecked}
	}
	if view, created, err := manager.Start(candidate.Version, mustIdentity(t), ""); !errors.Is(err, ErrInvalidTarget) || created || view.Job != nil {
		t.Fatalf("Start without a fresh candidate = %+v, %t, %v", view, created, err)
	}
	job := &Job{ID: mustIdentity(t), FromVersion: manager.version, TargetVersion: candidate.Version,
		Status: StatusRestarting, Package: &candidate, originBoot: manager.bootID}
	if err := WriteState(manager.dir, State{Job: job}); err != nil {
		t.Fatal(err)
	}
	if view, err := manager.Status(context.Background(), false); err != nil || view.Job == nil || view.Job.ID != job.ID || view.AvailableVersion != "" {
		t.Fatalf("poll view = %+v, %v", view, err)
	}
	checkErr := errors.New("release metadata unreachable")
	notice := &ReleaseNotice{Tag: "v1.2.0"}
	manager.checkRelease = func(context.Context, string) (ReleaseSnapshot, error) {
		return ReleaseSnapshot{Published: notice, CheckedAt: 12, Reason: releaseUnavailable, ReleaseStatus: releaseNewer}, checkErr
	}
	view, err := manager.Status(context.Background(), true)
	if !errors.Is(err, checkErr) || errors.Is(err, errStateUnavailable) || !view.Enabled || view.CurrentVersion != manager.version ||
		view.Job == nil || view.Job.ID != job.ID || view.Job.Status != StatusRestarting || view.Published != notice ||
		view.CheckedAt != 12 || view.UnavailableReason != releaseUnavailable || view.ReleaseStatus != releaseNewer {
		t.Fatalf("discovery failure masked the journal: %+v, %v", view, err)
	}
	data, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, internal := range []string{"sha256", "package", "origin_boot", "handoff", manager.bootID} {
		if strings.Contains(string(data), internal) {
			t.Fatalf("view exposes internal job field %q in %s", internal, data)
		}
	}
}

func TestManagerKeepsKnownJobWhenLocalJournalBecomesUnreadable(t *testing.T) {
	manager, candidate := managerFixture(t)
	job := &Job{ID: mustIdentity(t), FromVersion: manager.version, TargetVersion: candidate.Version,
		Status: StatusRestarting, Package: &candidate, originBoot: manager.bootID}
	if err := WriteState(manager.dir, State{Job: job}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Status(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manager.dir, stateFileName), []byte("broken journal"), 0o600); err != nil {
		t.Fatal(err)
	}
	notice := &ReleaseNotice{Tag: "v1.2.0"}
	manager.checkNotice = func(context.Context, string) (ReleaseSnapshot, error) {
		return ReleaseSnapshot{Published: notice, ReleaseStatus: releaseNewer}, nil
	}
	view, err := manager.Status(context.Background(), true)
	if !errors.Is(err, errStateUnavailable) || view.Enabled || view.UnavailableReason != stateUnavailableReason ||
		view.CurrentVersion != manager.version || view.Job == nil || view.Job.ID != job.ID ||
		view.AvailableVersion != "" || view.Published != notice || view.ReleaseStatus != releaseNewer {
		t.Fatalf("status with unreadable journal = %+v, %v", view, err)
	}
	view, created, err := manager.Start(candidate.Version, mustIdentity(t), job.ID)
	if !errors.Is(err, errStateUnavailable) || created || view.CurrentVersion != manager.version ||
		view.Job == nil || view.Job.ID != job.ID || view.UnavailableReason != stateUnavailableReason {
		t.Fatalf("start with unreadable journal = %+v, %t, %v", view, created, err)
	}
}

func TestManagerRepairsFailureWhenJournalIsWritableAgain(t *testing.T) {
	for _, tc := range []struct {
		name    string
		visible bool
	}{{name: "rename failed"}, {name: "directory sync failed", visible: true}} {
		t.Run(tc.name, func(t *testing.T) {
			manager, candidate := managerFixture(t)
			job := &Job{ID: mustIdentity(t), FromVersion: manager.version, TargetVersion: candidate.Version,
				Status: StatusRestarting, Package: &candidate, originBoot: manager.bootID}
			if err := WriteState(manager.dir, State{Job: job}); err != nil {
				t.Fatal(err)
			}
			if _, err := manager.Status(context.Background(), false); err != nil {
				t.Fatal(err)
			}
			var writable atomic.Bool
			failedWrite, restoredWrite := make(chan struct{}, 1), make(chan struct{}, 1)
			manager.writeState = func(dir string, state State) error {
				failed := !writable.Load()
				if tc.visible || !failed {
					if err := WriteState(dir, state); err != nil {
						return err
					}
				}
				if failed {
					select {
					case failedWrite <- struct{}{}:
					default:
					}
					return errors.New("simulated journal write failure")
				}
				restoredWrite <- struct{}{}
				return nil
			}

			manager.Fail(job.ID, "drain timed out")
			receiveManagerTest(t, failedWrite, "failure write was not attempted")
			if view, created, err := manager.Start(candidate.Version, mustIdentity(t), job.ID); !errors.Is(err, errStateUnavailable) || created ||
				view.Enabled || view.Job == nil || view.Job.ID != job.ID {
				t.Fatalf("state IO failure did not fence installs: %+v, %t, %v", view, created, err)
			}
			writable.Store(true)
			receiveManagerTest(t, restoredWrite, "journal did not recover without a status poll")
			state, err := ReadState(manager.dir)
			if err != nil || state.Job == nil || state.Job.Status != StatusFailed || state.Job.ID != job.ID ||
				state.Job.Error != "drain timed out" || state.Job.handoff != nil {
				t.Fatalf("repair changed the job identity or result: %+v, %v", state.Job, err)
			}
			view := awaitEnabledManager(t, manager)
			if view.Job == nil || view.Job.Status != StatusFailed {
				t.Fatalf("installer was not restored after durable failure: %+v", view)
			}
		})
	}
}

func TestManagerCloseCancelsAndJoinsPreparation(t *testing.T) {
	manager, candidate := managerFixture(t)
	started, canceled, finish, closed := make(chan Package, 1), make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-finish:
		default:
			close(finish)
		}
	}()
	manager.download = func(ctx context.Context, selected Package, _ io.Writer) error {
		started <- selected
		<-ctx.Done()
		close(canceled)
		<-finish
		return ctx.Err()
	}
	id := mustIdentity(t)
	view, created, err := manager.Start(candidate.Version, id, "")
	if err != nil || !created || view.Job == nil || view.Job.ID != id {
		t.Fatalf("queued view = %+v, %t, %v", view, created, err)
	}
	select {
	case selected := <-started:
		if !samePackage(&selected, &candidate) {
			t.Fatalf("worker selected %v instead of cached %v", selected, candidate)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("prepare did not start")
	}
	if state, err := ReadState(manager.dir); err != nil || state.Job == nil || state.Job.ID != view.Job.ID ||
		state.Job.originBoot != manager.bootID || !samePackage(state.Job.Package, &candidate) {
		t.Fatalf("Start did not persist job and candidate before downloading: %+v, %v", state, err)
	}
	if _, created, err := manager.Start(candidate.Version, mustIdentity(t), id); !errors.Is(err, ErrUpdateInProgress) || created {
		t.Fatalf("second update not rejected: %t, %v", created, err)
	}
	manager.cachedRelease = func(string) ReleaseSnapshot { return ReleaseSnapshot{ReleaseStatus: releaseUnchecked} }
	if replay, created, err := manager.Start(candidate.Version, id, ""); err != nil || created || replay.Job == nil || replay.Job.ID != id {
		t.Fatalf("retry with an expired candidate and an active job lost the receipt: %+v, %t, %v", replay, created, err)
	}
	if _, created, err := manager.Start("v1.2.0", id, ""); !errors.Is(err, ErrStaleJob) || created {
		t.Fatalf("same ID accepted a different target: %t, %v", created, err)
	}
	if _, created, err := manager.Start(candidate.Version, mustIdentity(t), ""); !errors.Is(err, ErrStaleJob) || created {
		t.Fatalf("stale previous job ID accepted during an active task: %t, %v", created, err)
	}
	go func() { manager.Close(); close(closed) }()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not cancel the worker")
	}
	select {
	case <-closed:
		t.Fatal("Close returned before the worker exited")
	default:
	}
	close(finish)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not join the worker")
	}
	manager.Close()
	if state, err := ReadState(manager.dir); err != nil || state.Job == nil || state.Job.ID != view.Job.ID || state.Job.Status != StatusFailed {
		t.Fatalf("canceled job not durably failed: %+v, %v", state, err)
	}
	select {
	case jobID := <-manager.RestartRequested():
		t.Fatalf("canceled worker requested restart for %q", jobID)
	default:
	}
}

func TestManagerReplaysLatestReceiptFromDiskAcrossBoots(t *testing.T) {
	manager, candidate := managerFixture(t)
	job := &Job{ID: mustIdentity(t), FromVersion: "v0.9.0", TargetVersion: manager.version,
		Status: StatusSucceeded, originBoot: mustIdentity(t)}
	if err := WriteState(manager.dir, State{Job: job}); err != nil {
		t.Fatal(err)
	}
	if view, created, err := manager.Start(job.TargetVersion, job.ID, mustIdentity(t)); err != nil || created ||
		view.Job == nil || view.Job.ID != job.ID || view.Job.Status != StatusSucceeded {
		t.Fatalf("could not replay terminal receipt for the running target: %+v, %t, %v", view, created, err)
	}
	newID := mustIdentity(t)
	for _, ids := range [][2]string{{"", job.ID}, {strings.Repeat("A", 32), job.ID}, {newID, "invalid"}} {
		if _, created, err := manager.Start(candidate.Version, ids[0], ids[1]); !errors.Is(err, ErrInvalidRequest) || created {
			t.Fatalf("invalid identities %q accepted: %t, %v", ids, created, err)
		}
	}
	if _, created, err := manager.Start(candidate.Version, newID, ""); !errors.Is(err, ErrStaleJob) || created {
		t.Fatalf("terminal predecessor was ignored: %t, %v", created, err)
	}
	manager.download = func(ctx context.Context, _ Package, _ io.Writer) error {
		<-ctx.Done()
		return ctx.Err()
	}
	if view, created, err := manager.Start(candidate.Version, newID, job.ID); err != nil || !created ||
		view.Job == nil || view.Job.ID != newID || view.Job.Status != StatusDownloading {
		t.Fatalf("terminal job prevented a new selection: %+v, %t, %v", view, created, err)
	}
	if view, created, err := manager.Start(job.TargetVersion, job.ID, ""); !errors.Is(err, ErrStaleJob) || created ||
		view.Job == nil || view.Job.ID != newID {
		t.Fatalf("superseded job was treated as a current receipt: %+v, %t, %v", view, created, err)
	}
}

func TestManagerDoesNotStartPreparationAfterUncertainCreation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		visible bool
	}{{name: "rename failed"}, {name: "directory sync failed", visible: true}} {
		t.Run(tc.name, func(t *testing.T) {
			manager, candidate := managerFixture(t)
			id := mustIdentity(t)
			manager.download = func(context.Context, Package, io.Writer) error {
				t.Error("uncertain journal creation started a download")
				return errors.New("unexpected download")
			}
			manager.writeState = func(dir string, state State) error {
				if state.Job.Status == StatusDownloading {
					if tc.visible {
						if err := WriteState(dir, state); err != nil {
							return err
						}
					}
					return errors.New("simulated creation failure")
				}
				return WriteState(dir, state)
			}
			if view, created, err := manager.Start(candidate.Version, id, ""); !errors.Is(err, errStateUnavailable) || created || view.Enabled {
				t.Fatalf("uncertain creation returned %+v, %t, %v", view, created, err)
			}
			view := awaitEnabledManager(t, manager)
			if tc.visible {
				if view.Job == nil || view.Job.ID != id || view.Job.Status != StatusFailed {
					t.Fatalf("visible creation was not reconciled to the exact failed job: %+v", view)
				}
				if replay, created, err := manager.Start(candidate.Version, id, ""); err != nil || created ||
					replay.Job == nil || replay.Job.Status != StatusFailed {
					t.Fatalf("reconciled creation lost its receipt: %+v, %t, %v", replay, created, err)
				}
			} else if view.Job != nil {
				t.Fatalf("created a receipt for an uncommitted job: %+v", view)
			}
		})
	}
}

func TestManagerLateHandoffIsReconciledInOrderAndJoined(t *testing.T) {
	manager, candidate := managerFixture(t)
	job := &Job{ID: mustIdentity(t), FromVersion: manager.version, TargetVersion: candidate.Version,
		Status: StatusRestarting, Package: &candidate, originBoot: manager.bootID}
	if err := WriteState(manager.dir, State{Job: job}); err != nil {
		t.Fatal(err)
	}
	handoffStarted, failureStarted := make(chan struct{}), make(chan struct{})
	holdHandoff, releaseHandoff := managerTestBlock(t)
	holdFailure, releaseFailure := managerTestBlock(t)
	manager.writeState = func(dir string, state State) error {
		if state.Job.handoff != nil {
			close(handoffStarted)
			<-holdHandoff
		} else if state.Job.Status == StatusFailed {
			close(failureStarted)
			<-holdFailure
		}
		return WriteState(dir, state)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := manager.Handoff(ctx, job.ID)
	receiveManagerTest(t, handoffStarted, "handoff did not reach the writer")
	cancel()
	failed := make(chan struct{})
	go func() {
		manager.Fail(job.ID, "handoff timed out")
		close(failed)
	}()
	receiveManagerTest(t, failed, "Fail waited for a blocked handoff")
	select {
	case <-failureStarted:
		t.Fatal("failure write ran concurrently with handoff")
	default:
	}

	assertFenced := func() {
		t.Helper()
		checked := make(chan error, 1)
		id := mustIdentity(t)
		go func() {
			view, err := manager.Status(context.Background(), false)
			if err != nil || view.CurrentVersion != manager.version || view.Enabled || view.Job == nil || view.Job.ID != job.ID {
				checked <- errors.New("status did not expose the fenced job")
				return
			}
			view, created, err := manager.Start(candidate.Version, id, job.ID)
			if !errors.Is(err, errStateUnavailable) || created || view.Enabled || view.Job == nil || view.Job.ID != job.ID {
				checked <- errors.New("installer allowed a new job before failure was durable")
				return
			}
			checked <- nil
		}()
		if err := receiveManagerTest(t, checked, "status or start waited for journal I/O"); err != nil {
			t.Fatal(err)
		}
	}
	assertFenced()
	releaseHandoff()
	if err := receiveManagerTest(t, result, "late handoff never completed"); !errors.Is(err, context.Canceled) {
		t.Fatalf("late handoff delivered a valid result: %v", err)
	}
	receiveManagerTest(t, failureStarted, "abandoned handoff was not reconciled")
	if state, err := ReadState(manager.dir); err != nil || state.Job == nil || state.Job.handoff == nil ||
		state.Job.handoff.JobID != job.ID || state.Job.handoff.BootID != manager.bootID {
		t.Fatalf("failure repair did not follow the late handoff: %+v, %v", state.Job, err)
	}
	assertFenced()
	closed := make(chan struct{})
	go func() { manager.Close(); close(closed) }()
	receiveManagerTest(t, manager.ctx.Done(), "Close did not cancel manager work")
	select {
	case <-closed:
		t.Fatal("Close returned while failure reconciliation was still writing")
	case <-time.After(25 * time.Millisecond):
	}
	releaseFailure()
	receiveManagerTest(t, closed, "Close did not join the journal writer")
	if state, err := ReadState(manager.dir); err != nil || state.Job == nil || state.Job.handoff != nil ||
		state.Job.ID != job.ID || state.Job.Status != StatusFailed || state.Job.Error != "handoff timed out" {
		t.Fatalf("late handoff was not cleared on the exact failed job: %+v, %v", state.Job, err)
	}
}

func TestManagerAbandonedHandoffNeedsExactJobToRemoveFence(t *testing.T) {
	manager, candidate := managerFixture(t)
	job := &Job{ID: mustIdentity(t), FromVersion: manager.version, TargetVersion: candidate.Version,
		Status: StatusRestarting, Package: &candidate, originBoot: manager.bootID}
	if err := WriteState(manager.dir, State{Job: job}); err != nil {
		t.Fatal(err)
	}
	manager.writeState = func(dir string, state State) error {
		if state.Job.ID != job.ID {
			t.Error("reconciliation tried to modify another job")
		}
		return WriteState(dir, state)
	}
	if err := receiveManagerTest(t, manager.Handoff(context.Background(), job.ID), "handoff did not finish"); err != nil {
		t.Fatal(err)
	}
	original, err := ReadState(manager.dir)
	if err != nil || original.Job == nil || original.Job.handoff == nil {
		t.Fatalf("missing handoff: %+v, %v", original.Job, err)
	}
	other := *job
	other.ID, other.Status = mustIdentity(t), StatusFailed
	if err := WriteState(manager.dir, State{Job: &other}); err != nil {
		t.Fatal(err)
	}
	view, err := manager.Status(context.Background(), false)
	if !errors.Is(err, errStateUnavailable) || view.Job == nil || view.Job.ID != job.ID {
		t.Fatalf("foreign job replaced the known pending receipt: %+v, %v", view, err)
	}
	if err := manager.persistFailure(failedJob{id: job.ID, message: "handoff arrived after the deadline"}); err == nil {
		t.Fatal("missing exact handoff journal was treated as repaired")
	}
	// The durable result had already been reported, but the server can still
	// reject it at its deadline. Losing the exact journal entry is not repair.
	manager.Fail(job.ID, "handoff arrived after the deadline")
	if view, created, err := manager.Start(candidate.Version, mustIdentity(t), job.ID); !errors.Is(err, errStateUnavailable) || created ||
		view.Enabled || view.Job == nil || view.Job.ID != job.ID {
		t.Fatalf("installer dropped the exact-job fence: %+v, %t, %v", view, created, err)
	}
	manager.journal.Lock()
	err = WriteState(manager.dir, original)
	manager.journal.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	view = awaitEnabledManager(t, manager)
	if view.Job == nil || view.Job.ID != job.ID || view.Job.Status != StatusFailed {
		t.Fatalf("restored job did not get its failed receipt: %+v", view)
	}
	if state, err := ReadState(manager.dir); err != nil || state.Job == nil || state.Job.handoff != nil {
		t.Fatalf("reported handoff was not cleared by durable repair: %+v, %v", state.Job, err)
	}
}

func managerTestBlock(t *testing.T) (<-chan struct{}, func()) {
	t.Helper()
	block := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(block) }) }
	t.Cleanup(release)
	return block, release
}

func receiveManagerTest[T any](t *testing.T, ready <-chan T, message string) T {
	t.Helper()
	select {
	case value := <-ready:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal(message)
		var zero T
		return zero
	}
}

func awaitEnabledManager(t *testing.T, manager *Manager) View {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		view, err := manager.Status(context.Background(), false)
		if err == nil && view.Enabled {
			return view
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("installer did not reopen after reconciliation: %+v, %v", view, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
