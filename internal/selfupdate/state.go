package selfupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// Compatibility covers both the launcher protocol and the storage shared by
	// successive app builds. A change requires a manual image upgrade.
	Compatibility          = 2
	InfoFlag               = "--self-update-info"
	ReadinessPath          = "/_jiewai-update-ready"
	StateDirEnv            = "JIEWAI_SELF_UPDATE_DIR"
	ReadyFileEnv           = "JIEWAI_SELF_UPDATE_READY_FILE"
	ModeEnv                = "JIEWAI_SELF_UPDATE_MANAGED"
	SessionSecretEnv       = "JIEWAI_SELF_UPDATE_SESSION_SECRET"
	RestartExitCode        = 75
	MaxPackageSize   int64 = 256 << 20

	StatusDownloading = "downloading"
	StatusRestarting  = "restarting"
	StatusVerifying   = "verifying"
	StatusSucceeded   = "succeeded"
	StatusFailed      = "failed"
	StatusRolledBack  = "rolled_back"
)

const (
	stateFileName = "state.json"
	packagePrefix = "jiewai-api-"
	maxStateSize  = 64 << 10
	maxInfoSize   = 4 << 10
)

type Package struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

type BuildInfo struct {
	Version       string `json:"version"`
	Compatibility int    `json:"compatibility"`
}

type State struct {
	Active   *Package `json:"active"`
	Previous *Package `json:"previous"`
	Job      *Job     `json:"job"`
}

type Job struct {
	FromVersion   string   `json:"from_version"`
	TargetVersion string   `json:"target_version"`
	Status        string   `json:"status"`
	Error         string   `json:"error"`
	UpdatedAt     int64    `json:"updated_at"`
	Package       *Package `json:"package"`
}

type readyInfo struct {
	BuildInfo
	Port int `json:"port"`
}

func versionParts(version string) []string {
	if len(version) == 0 || version[0] != 'v' {
		return nil
	}
	parts := strings.SplitN(version[1:], ".", 4)
	if len(parts) != 3 {
		return nil
	}
	for _, part := range parts {
		if part == "" || (len(part) > 1 && part[0] == '0') {
			return nil
		}
		for i := range part {
			if part[i] < '0' || part[i] > '9' {
				return nil
			}
		}
	}
	return parts
}

// ValidVersion accepts canonical stable tags such as v1.2.3.
func ValidVersion(version string) bool {
	return versionParts(version) != nil
}

// IsNewer compares two canonical stable tags numerically by component.
func IsNewer(candidate, current string) bool {
	candidateParts, currentParts := versionParts(candidate), versionParts(current)
	if candidateParts == nil || currentParts == nil {
		return false
	}
	for i, candidatePart := range candidateParts {
		currentPart := currentParts[i]
		if len(candidatePart) != len(currentPart) {
			return len(candidatePart) > len(currentPart)
		}
		if candidatePart != currentPart {
			return candidatePart > currentPart
		}
	}
	return false
}

func normalizeReportedVersion(version string) string {
	version = strings.TrimSpace(version)
	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	if !ValidVersion(version) {
		return ""
	}
	return version
}

// ReadState returns an empty state before the first write.
func ReadState(dir string) (State, error) {
	if dir == "" {
		return State{}, errors.New("empty update state directory")
	}
	data, err := readPrivateFile(filepath.Join(dir, stateFileName), maxStateSize)
	if errors.Is(err, os.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	var state *State
	if err := json.Unmarshal(data, &state); err != nil {
		return State{}, fmt.Errorf("decode update state: %w", err)
	}
	if state == nil {
		return State{}, errors.New("update state must be a JSON object")
	}
	return *state, nil
}

// WriteState replaces the state atomically. The child records its download and
// restart stages. The launcher owns the active and previous executable pointers.
func WriteState(dir string, state State) error {
	if err := ensureStateDir(dir); err != nil {
		return err
	}
	return writePrivateJSON(filepath.Join(dir, stateFileName), state, maxStateSize)
}

func validatePackage(pkg Package) error {
	if !ValidVersion(pkg.Version) {
		return errors.New("package version is not a stable tag")
	}
	if pkg.Size <= 0 || pkg.Size > MaxPackageSize {
		return errors.New("package size is outside the supported range")
	}
	if len(pkg.SHA256) != sha256.Size*2 {
		return errors.New("invalid package SHA256")
	}
	if _, err := hex.DecodeString(pkg.SHA256); err != nil {
		return errors.New("invalid package SHA256")
	}
	return nil
}

func packageFileName(digest string) string {
	name := packagePrefix + strings.ToLower(digest)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

func packagePath(dir string, pkg Package) string {
	return filepath.Join(dir, packageFileName(pkg.SHA256))
}

// StagePackage publishes a content-addressed executable after checking its
// byte count and SHA256. A partial or mismatched download never becomes staged.
func StagePackage(dir string, pkg Package, download func(io.Writer) error) error {
	if err := validatePackage(pkg); err != nil {
		return err
	}
	if download == nil {
		return errors.New("missing package downloader")
	}
	if err := ensureStateDir(dir); err != nil {
		return err
	}
	lock, err := lockPackageFiles(dir, false)
	if err != nil {
		return err
	}
	if lock != nil {
		defer lock.Close()
	}
	mode := os.FileMode(0o500)
	if runtime.GOOS == "windows" {
		// Windows cannot atomically replace an existing read-only file.
		mode = 0o700
	}
	return atomicWrite(packagePath(dir, pkg), mode, func(file io.Writer) error {
		digest := sha256.New()
		writer := limitWriter{dest: io.MultiWriter(file, digest), remaining: pkg.Size}
		if err := download(&writer); err != nil {
			return fmt.Errorf("download package: %w", err)
		}
		if writer.err != nil {
			return writer.err
		}
		if writer.remaining != 0 {
			return errors.New("package size mismatch")
		}
		if !strings.EqualFold(hex.EncodeToString(digest.Sum(nil)), pkg.SHA256) {
			return errors.New("package SHA256 mismatch")
		}
		return nil
	})
}

// WriteReady publishes the child's version and actual TCP port after binding.
// An empty path means the launcher is waiting only for the child's exit.
func WriteReady(file string, info BuildInfo, port int) error {
	if file == "" {
		return nil
	}
	info.Version = normalizeReportedVersion(info.Version)
	if info.Version == "" || info.Compatibility <= 0 || port < 1 || port > 65535 {
		return errors.New("invalid launcher readiness information")
	}
	return writePrivateJSON(file, readyInfo{BuildInfo: info, Port: port}, maxInfoSize)
}

func ensureStateDir(dir string) error {
	if dir == "" {
		return errors.New("empty update state directory")
	}
	err := os.Mkdir(dir, 0o700)
	if err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, statErr := os.Lstat(dir)
	if statErr != nil {
		return statErr
	}
	if !info.IsDir() || !ownedByLauncher(info) || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o700) {
		return fmt.Errorf("update state path %s must be a private directory", dir)
	}
	if err == nil {
		return syncDir(filepath.Dir(dir))
	}
	return nil
}

func readPrivateFile(path string, maxSize int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !isPrivateRegularFile(info) {
		return nil, fmt.Errorf("%s must be a private regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readLimited(file, maxSize)
}

func isPrivateRegularFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && ownedByLauncher(info) &&
		(runtime.GOOS == "windows" || info.Mode().Perm()&0o077 == 0)
}

func readLimited(reader io.Reader, maxSize int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxSize+1))
	if err == nil && int64(len(data)) > maxSize {
		err = errors.New("file or response exceeds the size limit")
	}
	return data, err
}

type limitWriter struct {
	dest      io.Writer
	remaining int64
	err       error
}

func (writer *limitWriter) Write(data []byte) (int, error) {
	if writer.err != nil {
		return 0, writer.err
	}
	if int64(len(data)) > writer.remaining {
		writer.err = errors.New("output exceeds the size limit")
		return 0, writer.err
	}
	var n int
	n, writer.err = writer.dest.Write(data)
	writer.remaining -= int64(n)
	return n, writer.err
}

func writePrivateJSON(path string, value any, maxSize int) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) > maxSize {
		return errors.New("JSON exceeds the size limit")
	}
	return atomicWrite(path, 0o600, func(writer io.Writer) error {
		_, err := writer.Write(data)
		return err
	})
}

func atomicWrite(path string, mode os.FileMode, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := write(file); err != nil {
		return err
	}
	if err := file.Chmod(mode); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	// The production launcher runs on Linux. Go cannot fsync directories on Windows.
	if runtime.GOOS == "windows" {
		return nil
	}
	file, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}
