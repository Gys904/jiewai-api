package selfupdate

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func ownedByLauncher(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

func lockStateDir(dir string) (*os.File, error) {
	file, err := lockPrivateFile(filepath.Join(dir, "launcher.lock"), true, true)
	if errors.Is(err, errLockBusy) {
		return nil, errManagerRunning
	}
	return file, err
}

func lockPackageFiles(dir string, nonblocking bool) (*os.File, error) {
	return lockPrivateFile(filepath.Join(dir, "packages.lock"), nonblocking, false)
}

func lockPrivateFile(path string, nonblocking, allowReadOnly bool) (*os.File, error) {
	const flags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|flags, 0o600)
	if allowReadOnly && (errors.Is(err, syscall.EROFS) || errors.Is(err, syscall.EACCES)) {
		// flock still protects an existing launcher lock on a locally mounted
		// read-only filesystem. Never skip the lock to fall back to the bundle.
		file, err = os.OpenFile(path, os.O_RDONLY|flags, 0)
	}
	if err != nil {
		return nil, err
	}
	mode := syscall.LOCK_EX
	if nonblocking {
		mode |= syscall.LOCK_NB
	}
	info, err := file.Stat()
	if err == nil && !isPrivateRegularFile(info) {
		err = errors.New("update lock must be a private regular file")
	}
	if err == nil {
		err = syscall.Flock(int(file.Fd()), mode)
	}
	if err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errLockBusy
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return file, nil
}

func configureChild(cmd *exec.Cmd) {
	// The launcher keeps the creating OS thread alive until the app exits.
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
