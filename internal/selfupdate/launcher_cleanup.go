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
	if ctx.Err() != nil {
		return nil
	}
	if err := checkStateDir(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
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
	// StagePackage uses the same lock. Without both confirmed records there is
	// no reliable list of references, even when the journal looks empty.
	state, err := ReadState(dir)
	if err != nil || state.proposal != nil {
		return nil
	}
	verified, err := readVerifiedState(dir)
	if err != nil || !verified.matches(state) {
		return nil
	}
	keep := make(map[string]bool, 3)
	reference := func(pkg *Package) {
		if pkg != nil {
			keep[packageFileName(pkg.SHA256)] = true
		}
	}
	reference(state.Active)
	reference(state.Previous)
	if state.Job != nil {
		reference(state.Job.Package)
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
		name := entry.Name()
		staging := stagingPackageName(name)
		if (!staging && !cachedPackageName(name)) || keep[name] || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		mode := info.Mode().Perm()
		if !isPrivateRegularFile(info) ||
			(runtime.GOOS != "windows" && mode != 0o500 && !(staging && mode == 0o600)) {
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

// hasCachedPackages checks for evidence of a published managed executable.
// Even a damaged file at a cache path rules out initializing a fresh bundle.
func hasCachedPackages(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if cachedPackageName(entry.Name()) {
			return true, nil
		}
	}
	return false, nil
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

func stagingPackageName(name string) bool {
	// Match only the private temporary names used by atomicWrite/CreateTemp.
	suffix, ok := strings.CutPrefix(name, stagingPrefix)
	if !ok || len(suffix) == 0 || len(suffix) > 10 {
		return false
	}
	for i := range suffix {
		if suffix[i] < '0' || suffix[i] > '9' {
			return false
		}
	}
	return true
}
