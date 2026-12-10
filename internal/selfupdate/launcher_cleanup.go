package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var errLockBusy = errors.New("update lock already held")

func prunePackages(ctx context.Context, dir string) error {
	lock, err := lockPackageFiles(dir, true)
	if errors.Is(err, errLockBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	if lock != nil {
		defer lock.Close()
	}
	state, err := ReadState(dir)
	if err != nil {
		return err
	}
	// The child serializes update jobs and takes the package lock before staging.
	// If it was already downloading when we took the lock, its package may
	// exist even though the job has not recorded its digest yet.
	if state.Job != nil && state.Job.Status == StatusDownloading {
		return nil
	}
	keep := make(map[string]bool, 3)
	for _, pkg := range []*Package{state.Active, state.Previous} {
		if pkg != nil {
			keep[packageFileName(pkg.SHA256)] = true
		}
	}
	if pendingJob(state.Job) && state.Job.Package != nil {
		keep[packageFileName(state.Job.Package.SHA256)] = true
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var changed bool
	var cleanupErr error
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if !cachedPackageName(entry.Name()) || keep[entry.Name()] || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		if !isPrivateRegularFile(info) || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o500) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		changed = true
	}
	if changed {
		cleanupErr = errors.Join(cleanupErr, syncDir(dir))
	}
	return cleanupErr
}

func cachedPackageName(name string) bool {
	digest, ok := strings.CutPrefix(name, packagePrefix)
	digest = strings.TrimSuffix(digest, ".exe")
	if !ok || len(digest) != sha256.Size*2 || name != packageFileName(digest) {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}
