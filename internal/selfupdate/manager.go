package selfupdate

import (
	"context"
	"errors"
	"io"
	"log"
	"sync"
	"time"
)

var (
	ErrUpdateInProgress = errors.New("update already in progress")
	ErrInvalidTarget    = errors.New("invalid update target")
)

type View struct {
	Enabled          bool   `json:"enabled"`
	CurrentVersion   string `json:"current_version"`
	AvailableVersion string `json:"available_version,omitempty"`
	Job              *Job   `json:"job,omitempty"`
}

// Manager belongs to the running application. The launcher owns activation and
// verifies that a replacement has started before making it the active binary.
type Manager struct {
	dir, version string
	mu           sync.Mutex
	restart      chan struct{}
	ctx          context.Context
	cancel       context.CancelFunc
}

func NewManager(dir, version string) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{dir: dir, version: version, restart: make(chan struct{}, 1), ctx: ctx, cancel: cancel}
}

func (m *Manager) Close() { m.cancel() }

func (m *Manager) RestartRequested() <-chan struct{} { return m.restart }

// IsActive is used by a checked child before admitting normal traffic.
func (m *Manager) IsActive() bool {
	state, err := ReadState(m.dir)
	return err == nil && state.Active != nil && state.Active.Version == m.version
}

func (m *Manager) Status(ctx context.Context, check bool) (View, error) {
	state, err := ReadState(m.dir)
	if err != nil {
		return View{}, err
	}
	view := m.view(state)
	if check && !pendingJob(state.Job) {
		pkg, err := Latest(ctx)
		if err != nil {
			return view, err
		}
		if pkg != nil && IsNewer(pkg.Version, m.version) {
			view.AvailableVersion = pkg.Version
		}
	}
	return view, nil
}

func (m *Manager) Start(version string) (View, error) {
	if !ValidVersion(version) || !IsNewer(version, m.version) {
		return View{}, ErrInvalidTarget
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := ReadState(m.dir)
	if err != nil {
		return View{}, err
	}
	if pendingJob(state.Job) {
		return m.view(state), ErrUpdateInProgress
	}
	state.Job = &Job{
		FromVersion: m.version, TargetVersion: version, Status: StatusDownloading, UpdatedAt: time.Now().Unix(),
	}
	if err := WriteState(m.dir, state); err != nil {
		return View{}, err
	}
	go m.prepare(version)
	return m.view(state), nil
}

func (m *Manager) prepare(version string) {
	ctx, cancel := context.WithTimeout(m.ctx, 8*time.Minute)
	defer cancel()
	pkg, err := Latest(ctx)
	if err != nil {
		log.Printf("self-update: release lookup failed: %v", err)
		m.Fail("无法获取官方发布信息，请稍后重试。")
		return
	}
	if pkg == nil || pkg.Version != version {
		m.Fail("当前发布的可安装版本已变化，请重新检查更新。")
		return
	}
	if err := StagePackage(m.dir, *pkg, func(dst io.Writer) error {
		return Download(ctx, *pkg, dst)
	}); err != nil {
		log.Printf("self-update: package staging failed: %v", err)
		m.Fail("更新包下载、校验或兼容性检查失败。")
		return
	}
	verifyCtx, stopVerification := context.WithTimeout(ctx, 10*time.Second)
	_, err = VerifyBuild(verifyCtx, m.dir, *pkg)
	stopVerification()
	if err != nil {
		log.Printf("self-update: package compatibility check failed: %v", err)
		m.Fail("更新包与当前运行环境不兼容。")
		return
	}
	if ctx.Err() != nil {
		m.Fail("更新准备已中断。")
		return
	}
	if err := m.updateJob(StatusRestarting, "", pkg); err != nil {
		log.Printf("self-update: could not record the staged update: %v", err)
		m.Fail("无法保存升级任务状态。")
		return
	}
	m.restart <- struct{}{}
}

func (m *Manager) Fail(message string) {
	if err := m.updateJob(StatusFailed, message, nil); err != nil {
		log.Printf("self-update: could not record the failed update: %v", err)
	}
}

func (m *Manager) updateJob(status, message string, pkg *Package) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := ReadState(m.dir)
	if err != nil {
		return err
	}
	if state.Job == nil {
		return errors.New("update job is missing")
	}
	state.Job.Status, state.Job.Error, state.Job.Package = status, message, pkg
	state.Job.UpdatedAt = time.Now().Unix()
	return WriteState(m.dir, state)
}

func (m *Manager) view(state State) View {
	return View{Enabled: true, CurrentVersion: m.version, Job: state.Job}
}
