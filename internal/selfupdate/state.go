package selfupdate

import (
	"crypto/rand"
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
	"time"
)

const (
	// Compatibility covers the launcher protocol, journal and storage shared
	// by successive app builds. A change requires a manual image upgrade.
	Compatibility          = 5
	InfoFlag               = "--self-update-info"
	StateDirEnv            = "JIEWAI_SELF_UPDATE_DIR"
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
	stateFileName    = "state.json"
	verifiedFileName = "verified.json"
	packagePrefix    = "jiewai-api-"
	stagingPrefix    = ".jiewai-api-stage-"
	maxStateSize     = 64 << 10
	maxInfoSize      = 4 << 10
	identitySize     = 16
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

// State is the journal's executable selection and current job. A nil active
// package represents the image's bundled executable. The launcher confirms
// the selection separately in the verified checkpoint.
type State struct {
	Active   *Package `json:"active"`
	Previous *Package `json:"previous"`
	Job      *Job     `json:"job"`
	boot     *bootRecord
	proposal *bootProposal
}

type Job struct {
	ID            string   `json:"id"`
	FromVersion   string   `json:"from_version"`
	TargetVersion string   `json:"target_version"`
	Status        string   `json:"status"`
	Error         string   `json:"error"`
	UpdatedAt     int64    `json:"updated_at"`
	Package       *Package `json:"-"`
	originBoot    string
	handoff       *jobHandoff
}

type jobHandoff struct {
	JobID  string `json:"job_id"`
	BootID string `json:"boot_id"`
}

type bootRecord struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// A proposal is durable before the launcher permits traffic. If interrupted,
// a cold start ignores it and rechecks the last verified pair first.
type bootProposal struct {
	bootRecord
	Package *Package `json:"package,omitempty"`
}

type jobRecord struct {
	Job
	Candidate  *Package    `json:"package"`
	OriginBoot string      `json:"origin_boot"`
	Handoff    *jobHandoff `json:"handoff,omitempty"`
}

type journalRecord struct {
	Compatibility int           `json:"compatibility"`
	Active        *Package      `json:"active"`
	Previous      *Package      `json:"previous"`
	Job           *jobRecord    `json:"job"`
	Boot          *bootRecord   `json:"boot,omitempty"`
	Proposal      *bootProposal `json:"proposal,omitempty"`
}

// Only the launcher writes this independent checkpoint, after syncing the
// final journal. A visible rename alone cannot confirm a new executable pair.
type verifiedRecord struct {
	Compatibility int        `json:"compatibility"`
	Boot          bootRecord `json:"boot"`
	Active        *Package   `json:"active"`
	Previous      *Package   `json:"previous"`
}

func (record verifiedRecord) matches(state State) bool {
	return state.boot != nil && *state.boot == record.Boot &&
		samePackage(state.Active, record.Active) && samePackage(state.Previous, record.Previous)
}

func (record verifiedRecord) validate() error {
	if record.Compatibility != Compatibility {
		return errors.New("incompatible verified update checkpoint")
	}
	if !record.Boot.valid() || (record.Active != nil && record.Active.Version != record.Boot.Version) {
		return errors.New("invalid boot identity in verified update checkpoint")
	}
	for _, pkg := range []*Package{record.Active, record.Previous} {
		if pkg != nil {
			if err := validatePackage(*pkg); err != nil {
				return fmt.Errorf("invalid package in verified update checkpoint: %w", err)
			}
		}
	}
	return nil
}

func (boot bootRecord) valid() bool {
	return validIdentity(boot.ID) && ValidVersion(boot.Version)
}

func newIdentity() (string, error) {
	var bytes [identitySize]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes[:]), nil
}

func validIdentity(id string) bool {
	if len(id) != identitySize*2 || strings.ToLower(id) != id {
		return false
	}
	var bytes [identitySize]byte
	_, err := hex.Decode(bytes[:], []byte(id))
	return err == nil
}

func samePackage(a, b *Package) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Version == b.Version && a.Size == b.Size && strings.EqualFold(a.SHA256, b.SHA256)
}

func pendingJob(job *Job) bool {
	if job == nil {
		return false
	}
	switch job.Status {
	case StatusDownloading, StatusRestarting, StatusVerifying:
		return true
	default:
		return false
	}
}

func jobStatus(job *Job, status, message string) *Job {
	updated := *job
	updated.Status, updated.Error, updated.UpdatedAt = status, message, time.Now().Unix()
	if !pendingJob(&updated) {
		updated.handoff = nil
	}
	return &updated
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

// ReadState returns an empty state before the first write.
func ReadState(dir string) (State, error) {
	if err := checkStateDir(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return State{}, nil
		}
		return State{}, err
	}
	data, err := readPrivateFile(filepath.Join(dir, stateFileName), maxStateSize)
	if errors.Is(err, os.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	var record journalRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return State{}, fmt.Errorf("decode update state: %w", err)
	}
	if record.Compatibility != Compatibility {
		return State{}, errors.New("incompatible update journal")
	}
	state := State{Active: record.Active, Previous: record.Previous, boot: record.Boot, proposal: record.Proposal}
	if job := record.Job; job != nil {
		state.Job = &job.Job
		state.Job.Package, state.Job.originBoot, state.Job.handoff = job.Candidate, job.OriginBoot, job.Handoff
	}
	return state, nil
}

// WriteState replaces the state atomically. The app owns its job through
// handoff; the launcher owns executable selection and subsequent transitions.
func WriteState(dir string, state State) error {
	if err := ensureStateDir(dir); err != nil {
		return err
	}
	record := journalRecord{Compatibility: Compatibility, Active: state.Active, Previous: state.Previous, Boot: state.boot, Proposal: state.proposal}
	if job := state.Job; job != nil {
		record.Job = &jobRecord{Job: *job, Candidate: job.Package, OriginBoot: job.originBoot, Handoff: job.handoff}
	}
	return writePrivateJSON(filepath.Join(dir, stateFileName), record, maxStateSize)
}

func readVerifiedState(dir string) (verifiedRecord, error) {
	if err := checkStateDir(dir); err != nil {
		return verifiedRecord{}, err
	}
	data, err := readPrivateFile(filepath.Join(dir, verifiedFileName), maxStateSize)
	if err != nil {
		return verifiedRecord{}, err
	}
	var record verifiedRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return verifiedRecord{}, fmt.Errorf("decode verified update checkpoint: %w", err)
	}
	if err := record.validate(); err != nil {
		return verifiedRecord{}, err
	}
	return record, nil
}

func writeVerifiedState(dir string, state State) error {
	if state.boot == nil || state.proposal != nil {
		return errors.New("cannot checkpoint an unconfirmed boot")
	}
	record := verifiedRecord{Compatibility: Compatibility, Boot: *state.boot, Active: state.Active, Previous: state.Previous}
	if err := record.validate(); err != nil {
		return err
	}
	if err := checkStateDir(dir); err != nil {
		return err
	}
	return writePrivateJSON(filepath.Join(dir, verifiedFileName), record, maxStateSize)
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
	// A concurrent cleanup must not leave a canceled worker waiting on a lock.
	lock, err := lockPackageFiles(dir, true)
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
	return atomicWriteNamed(packagePath(dir, pkg), mode, stagingPrefix+"*", func(file io.Writer) error {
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

func ensureStateDir(dir string) error {
	// Checking first also allows the launcher to open an existing journal on a
	// read-only filesystem; mkdir may fail with EROFS even if the path exists.
	if err := checkStateDir(dir); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return checkStateDir(dir)
		}
		return err
	}
	if err := checkStateDir(dir); err != nil {
		return err
	}
	return syncDir(filepath.Dir(dir))
}

func checkStateDir(dir string) error {
	if dir == "" {
		return errors.New("empty update state directory")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || !ownedByLauncher(info) || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o700) {
		return fmt.Errorf("update state path %s must be a private directory", dir)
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
	opened, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) || !isPrivateRegularFile(opened) {
		return nil, fmt.Errorf("%s changed while opening it", path)
	}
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
	return atomicWriteNamed(path, mode, "."+filepath.Base(path)+"-*", write)
}

func atomicWriteNamed(path string, mode os.FileMode, pattern string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, pattern)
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
