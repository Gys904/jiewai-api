package selfupdate

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"sync"
	"time"
)

var (
	ErrUpdateInProgress = errors.New("update already in progress")
	ErrInvalidTarget    = errors.New("invalid update target")
	ErrInvalidRequest   = errors.New("invalid upgrade request identity")
	ErrStaleJob         = errors.New("upgrade request does not match the latest job")
	errStateUnavailable = errors.New("update state unavailable")
)

const (
	stateUnavailableReason = "state_unavailable"
	jobWriteFailedMessage  = "无法保存升级任务状态。"
	failureRetryInterval   = time.Second
)

type View struct {
	Enabled           bool           `json:"enabled"`
	CurrentVersion    string         `json:"current_version"`
	AvailableVersion  string         `json:"available_version,omitempty"`
	Job               *Job           `json:"job,omitempty"`
	Published         *ReleaseNotice `json:"published"`
	CheckedAt         int64          `json:"checked_at"`
	ReleaseStatus     string         `json:"release_status"`
	UnavailableReason string         `json:"unavailable_reason,omitempty"`
}

type failedJob struct {
	id, message string
	// Only an unsuccessful creation can be reconciled by finding the
	// unchanged predecessor instead of the exact failed job.
	previousOnCreate *string
}

// Manager owns the download and restart request until handoff. It never
// changes the active executable pointers or repairs a job from another boot.
type Manager struct {
	dir, version string
	bootID       string
	controlled   bool
	ctx          context.Context
	cancel       context.CancelFunc
	restart      chan string

	// Journal read/modify/write transactions are serialized independently of
	// mu. The server loop only takes mu, which is never held across disk I/O.
	journal     sync.RWMutex
	mu          sync.Mutex
	work        sync.WaitGroup
	closed      bool
	last        State
	workerID    string
	stopPrepare context.CancelFunc
	handoffID   string
	failure     *failedJob
	asyncWriter bool // Single writer for the handoff and any ensuing reconciliation.

	checkRelease  func(context.Context, string) (ReleaseSnapshot, error)
	cachedRelease func(string) ReleaseSnapshot
	checkNotice   func(context.Context, string) (ReleaseSnapshot, error)
	download      func(context.Context, Package, io.Writer) error
	writeState    func(string, State) error
}

func NewManager(dir, version string) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	bootID := os.Getenv(bootIdentityEnv)
	controlled := ControlledStartup()
	if !controlled {
		// In-process callers can prepare jobs, but only the launcher-generated
		// ID on an admitted boot can match a production handoff.
		bootID, _ = newIdentity()
	}
	return &Manager{
		dir: dir, version: version, bootID: bootID, controlled: controlled,
		ctx: ctx, cancel: cancel, restart: make(chan string, 1),
		checkRelease: CheckReleases, cachedRelease: CachedReleases, checkNotice: CheckReleaseNotice,
		download: Download, writeState: WriteState,
	}
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	m.cancel()
	m.mu.Unlock()
	m.work.Wait()
}

func (m *Manager) RestartRequested() <-chan string { return m.restart }

func (m *Manager) Status(ctx context.Context, check bool) (View, error) {
	if !check {
		return m.statusView(m.cachedRelease(m.version))
	}
	local, _ := m.statusView(ReleaseSnapshot{})
	discover := m.checkNotice
	if local.Enabled {
		discover = m.checkRelease
	}
	snapshot, discoveryErr := discover(ctx, m.version)
	view, localErr := m.statusView(snapshot)
	return view, errors.Join(localErr, discoveryErr)
}

func (m *Manager) statusView(snapshot ReleaseSnapshot) (View, error) {
	if !m.journal.TryRLock() {
		// A journal rename may be visible while the writer is still waiting
		// for directory sync. Use the last known job instead of waiting or
		// interpreting an in-flight write as a confirmed transition.
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.viewLocked(snapshot, errStateUnavailable), nil
	}
	defer m.journal.RUnlock()
	_, err := m.readJournal()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.viewLocked(snapshot, err), err
}

// Start consumes only an already verified cached package. The latest job is
// also the receipt: retries cannot create a second job or adopt another one.
func (m *Manager) Start(version, requestID, previousJobID string) (View, bool, error) {
	snapshot := m.cachedRelease(m.version)
	m.mu.Lock()
	if !validIdentity(requestID) || (previousJobID != "" && !validIdentity(previousJobID)) {
		view := m.viewLocked(snapshot, nil)
		m.mu.Unlock()
		return view, false, ErrInvalidRequest
	}
	if m.closed || m.handoffID != "" || m.failure != nil {
		view := m.viewLocked(snapshot, nil)
		err := m.fencedStartLocked(view.Job, version, requestID, previousJobID)
		m.mu.Unlock()
		return view, false, err
	}
	m.work.Add(1)
	m.mu.Unlock()
	defer m.work.Done()

	m.journal.Lock()
	defer m.journal.Unlock()
	state, err := m.readJournal()
	m.mu.Lock()
	view := m.viewLocked(snapshot, err)
	if err != nil {
		m.mu.Unlock()
		return view, false, err
	}
	if !view.Enabled {
		err := m.fencedStartLocked(view.Job, version, requestID, previousJobID)
		m.mu.Unlock()
		return view, false, err
	}
	if matched, receiptErr := matchReceipt(state.Job, version, requestID); matched {
		m.mu.Unlock()
		return view, false, receiptErr
	}
	if latestJobID(state.Job) != previousJobID {
		m.mu.Unlock()
		return view, false, ErrStaleJob
	}
	if pendingJob(state.Job) || m.workerID != "" {
		m.mu.Unlock()
		return view, false, ErrUpdateInProgress
	}
	m.mu.Unlock()
	if snapshot.Candidate == nil || snapshot.Candidate.Version != version ||
		!IsNewer(version, m.version) || validatePackage(*snapshot.Candidate) != nil {
		return view, false, ErrInvalidTarget
	}

	pkg := *snapshot.Candidate
	state.Job = &Job{
		ID: requestID, FromVersion: m.version, TargetVersion: version, Status: StatusDownloading,
		UpdatedAt: time.Now().Unix(), Package: &pkg, originBoot: m.bootID,
	}
	err = m.persistJournal(state)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		// A directory sync error can follow an already-visible rename. Never
		// launch a worker for an uncertain write; reconcile the exact ID.
		m.failLocked(failedJob{id: requestID, message: jobWriteFailedMessage, previousOnCreate: &previousJobID})
		return m.viewLocked(snapshot, err), false, err
	}
	if m.closed {
		m.failLocked(failedJob{id: requestID, message: "更新准备已中断。"})
		return m.viewLocked(snapshot, errStateUnavailable), false, errStateUnavailable
	}
	ctx, cancel := context.WithTimeout(m.ctx, 8*time.Minute)
	m.workerID, m.stopPrepare = requestID, cancel
	m.work.Add(1)
	go m.prepare(ctx, cancel, requestID, pkg)
	return m.viewLocked(snapshot, nil), true, nil
}

func (m *Manager) fencedStartLocked(job *Job, version, requestID, previousJobID string) error {
	// During handoff and repair the cached job is enough to replay a known
	// receipt without waiting on disk. An uncertain first write is different:
	// it may or may not have replaced the latest receipt.
	if m.failure != nil && m.failure.previousOnCreate != nil {
		return errStateUnavailable
	}
	if matched, err := matchReceipt(job, version, requestID); matched {
		return err
	}
	if job != nil && job.ID != previousJobID {
		return ErrStaleJob
	}
	return errStateUnavailable
}

func matchReceipt(job *Job, version, requestID string) (bool, error) {
	if job == nil || job.ID != requestID {
		return false, nil
	}
	if job.TargetVersion != version {
		return true, ErrStaleJob
	}
	return true, nil
}

func latestJobID(job *Job) string {
	if job != nil {
		return job.ID
	}
	return ""
}

func (m *Manager) prepare(ctx context.Context, cancel context.CancelFunc, id string, pkg Package) {
	defer m.work.Done()
	defer func() {
		cancel()
		m.mu.Lock()
		m.workerID, m.stopPrepare = "", nil
		m.mu.Unlock()
	}()

	if m.controlled && ctx.Err() == nil {
		// Cleanup takes the package lock and rechecks the launcher's
		// checkpoint; this job is already recorded so its package is kept.
		if err := prunePackages(ctx, m.dir); err != nil {
			log.Printf("self-update: package cleanup failed: %v", err)
			m.failPrepare(id, "无法清理旧更新包。")
			return
		}
	}
	if ctx.Err() != nil {
		m.failPrepare(id, "更新准备已中断。")
		return
	}
	if err := StagePackage(m.dir, pkg, func(dst io.Writer) error {
		return m.download(ctx, pkg, dst)
	}); err != nil {
		log.Printf("self-update: package staging failed: %v", err)
		m.failPrepare(id, "更新包下载或校验失败。")
		return
	}
	verifyCtx, stopVerification := context.WithTimeout(ctx, 10*time.Second)
	_, err := VerifyBuild(verifyCtx, m.dir, pkg)
	stopVerification()
	if err != nil {
		log.Printf("self-update: package compatibility check failed: %v", err)
		m.failPrepare(id, "更新包与当前运行环境不兼容或准备已中断。")
		return
	}

	m.journal.Lock()
	defer m.journal.Unlock()
	state, err := m.readJournal()
	if err != nil {
		log.Printf("self-update: could not read the staged update: %v", err)
		m.failPrepare(id, jobWriteFailedMessage)
		return
	}
	if !m.ownsJob(state.Job, id) || state.Job.Status != StatusDownloading {
		return
	}
	if ctx.Err() != nil {
		m.failPrepare(id, "更新准备已中断。")
		return
	}
	state.Job = jobStatus(state.Job, StatusRestarting, "")
	if err := m.persistJournal(state); err != nil {
		log.Printf("self-update: could not record the staged update: %v", err)
		m.failPrepare(id, jobWriteFailedMessage)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failure != nil {
		return
	}
	if m.closed || ctx.Err() != nil {
		m.failLocked(failedJob{id: id, message: "更新准备已中断。"})
		return
	}
	select {
	case m.restart <- id:
	default:
		m.failLocked(failedJob{id: id, message: "无法发出升级重启请求。"})
	}
}

// Handoff starts the journal write and returns a buffered result for this
// attempt only. The caller still has to accept it before ctx's deadline; once
// an attempt has been aborted, a late write must be reconciled with Fail.
func (m *Manager) Handoff(ctx context.Context, jobID string) <-chan error {
	result := make(chan error, 1)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		result <- err
	} else if m.closed || m.failure != nil || m.handoffID != "" || m.asyncWriter {
		result <- errStateUnavailable
	} else {
		m.handoffID, m.asyncWriter = jobID, true
		m.work.Add(1)
		go m.writeHandoff(ctx, jobID, result)
	}
	return result
}

func (m *Manager) writeHandoff(ctx context.Context, jobID string, result chan<- error) {
	defer m.work.Done()
	err := m.persistHandoff(ctx, jobID)
	m.mu.Lock()
	if !m.ownsJob(m.last.Job, jobID) || m.last.Job.Status != StatusRestarting {
		m.handoffID = ""
	}
	if err == nil {
		err = ctx.Err()
		if err == nil && (m.failure != nil || m.closed) {
			err = errStateUnavailable
		}
	}
	repair := m.failure != nil
	if !repair {
		m.asyncWriter = false
	}
	result <- err
	m.mu.Unlock()
	if repair {
		m.reconcileFailures()
	}
}

func (m *Manager) persistHandoff(ctx context.Context, jobID string) error {
	m.journal.Lock()
	defer m.journal.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	state, err := m.readJournal()
	if err != nil {
		return err
	}
	job := state.Job
	if !m.ownsJob(job, jobID) || job.Status != StatusRestarting || job.handoff != nil || !validCandidate(job, m.version) {
		return errors.New("no matching staged update to hand off")
	}
	m.mu.Lock()
	aborted := m.closed || m.failure != nil
	m.mu.Unlock()
	if aborted {
		return errStateUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	state.Job = jobStatus(job, StatusRestarting, "")
	state.Job.handoff = &jobHandoff{JobID: jobID, BootID: m.bootID}
	return m.persistJournal(state)
}

// Fail only fences and schedules reconciliation. It must not wait for the
// handoff (or its own failure record) to sync before the server can resume.
func (m *Manager) Fail(jobID, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed && m.ownsJob(m.last.Job, jobID) && pendingJob(m.last.Job) {
		m.failLocked(failedJob{id: jobID, message: message})
	}
}

func (m *Manager) failPrepare(id, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Even on Close, the already tracked preparation worker can schedule a
	// final write. It can't publish a restart once its context is canceled.
	if m.ownsJob(m.last.Job, id) && pendingJob(m.last.Job) {
		m.failLocked(failedJob{id: id, message: message})
	}
}

func (m *Manager) failLocked(failed failedJob) {
	if m.failure != nil {
		return
	}
	m.failure = &failed
	if m.workerID == failed.id {
		m.stopPrepare()
	}
	select {
	case queued := <-m.restart:
		if queued != failed.id {
			m.restart <- queued
		}
	default:
	}
	if !m.asyncWriter {
		m.asyncWriter = true
		m.work.Add(1)
		go func() {
			defer m.work.Done()
			m.reconcileFailures()
		}()
	}
}

func (m *Manager) reconcileFailures() {
	for retry := false; ; retry = true {
		m.mu.Lock()
		if retry && m.closed {
			m.asyncWriter = false
			m.mu.Unlock()
			return
		}
		failure := *m.failure
		m.mu.Unlock()
		err := m.persistFailure(failure)
		if err != nil {
			log.Printf("self-update: could not record the failed update: %v", err)
		}
		m.mu.Lock()
		if err == nil {
			m.failure = nil
			if m.handoffID == failure.id {
				m.handoffID = ""
			}
		}
		if err == nil || m.closed {
			m.asyncWriter = false
			m.mu.Unlock()
			return
		}
		m.mu.Unlock()
		select {
		case <-time.After(failureRetryInterval):
		case <-m.ctx.Done():
			m.mu.Lock()
			m.asyncWriter = false
			m.mu.Unlock()
			return
		}
	}
}

func (m *Manager) persistFailure(failure failedJob) error {
	m.journal.Lock()
	defer m.journal.Unlock()
	state, err := m.readJournal()
	if err != nil {
		return err
	}
	if m.ownsJob(state.Job, failure.id) {
		switch state.Job.Status {
		case StatusDownloading, StatusRestarting, StatusFailed:
			// Even a visible failed record may not have been synced. A
			// durable rewrite also removes any late successful handoff.
			state.Job = jobStatus(state.Job, StatusFailed, failure.message)
			return m.persistJournal(state)
		}
	}
	if failure.previousOnCreate != nil && latestJobID(state.Job) == *failure.previousOnCreate {
		return nil
	}
	return errors.New("no matching update job to reconcile")
}

func (m *Manager) ownsJob(job *Job, id string) bool {
	return validIdentity(id) && job != nil && job.ID == id && job.originBoot == m.bootID && job.FromVersion == m.version
}

func validCandidate(job *Job, version string) bool {
	return job != nil && job.Package != nil && job.TargetVersion == job.Package.Version &&
		IsNewer(job.TargetVersion, version) && validatePackage(*job.Package) == nil
}

// readJournal requires the journal lock (shared for a status read).
func (m *Manager) readJournal() (State, error) {
	state, err := ReadState(m.dir)
	if err != nil {
		return State{}, errors.Join(errStateUnavailable, err)
	}
	if !validIdentity(m.bootID) || state.proposal != nil || (!m.controlled && state.boot != nil) {
		return State{}, errStateUnavailable
	}
	if m.controlled {
		if !installerAdmitted.Load() || state.boot == nil || state.boot.ID != m.bootID || state.boot.Version != m.version {
			return State{}, errStateUnavailable
		}
		verified, err := readVerifiedState(m.dir)
		if err != nil || !verified.matches(state) {
			return State{}, errors.Join(errStateUnavailable, err)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	job, lastJob := state.Job, m.last.Job
	if (job == nil && lastJob != nil) || (job != nil && !validIdentity(job.ID)) {
		return State{}, errStateUnavailable
	}
	if pendingJob(lastJob) && m.ownsJob(lastJob, lastJob.ID) &&
		(!m.ownsJob(job, lastJob.ID) || job.TargetVersion != lastJob.TargetVersion || !samePackage(job.Package, lastJob.Package)) {
		// No other process can replace or retarget a pending local job.
		return State{}, errStateUnavailable
	}
	if m.failure == nil {
		m.last = state
	}
	return state, nil
}

// persistJournal requires the exclusive journal lock.
func (m *Manager) persistJournal(state State) error {
	if err := m.writeState(m.dir, state); err != nil {
		return errors.Join(errStateUnavailable, err)
	}
	m.mu.Lock()
	m.last = state
	m.mu.Unlock()
	return nil
}

func (m *Manager) viewLocked(snapshot ReleaseSnapshot, localErr error) View {
	view := View{
		Enabled:        !m.closed && m.failure == nil && m.handoffID == "" && localErr == nil,
		CurrentVersion: m.version, Published: snapshot.Published, CheckedAt: snapshot.CheckedAt,
		ReleaseStatus: snapshot.ReleaseStatus, UnavailableReason: snapshot.Reason,
	}
	if !view.Enabled {
		view.UnavailableReason = stateUnavailableReason
	} else if snapshot.Candidate != nil {
		view.AvailableVersion = snapshot.Candidate.Version
	}
	if job := m.last.Job; job != nil {
		view.Job = &Job{ID: job.ID, FromVersion: job.FromVersion, TargetVersion: job.TargetVersion,
			Status: job.Status, Error: job.Error, UpdatedAt: job.UpdatedAt}
	}
	return view
}
