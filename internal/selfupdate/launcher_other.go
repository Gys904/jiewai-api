//go:build !linux

package selfupdate

import (
	"errors"
	"os"
	"os/exec"
)

func ownedByLauncher(os.FileInfo) bool { return true }

func lockStateDir(string) (*os.File, error) {
	return nil, errors.New("the managed launcher requires Linux")
}

func lockPackageFiles(string, bool) (*os.File, error) { return nil, nil }

func configureChild(*exec.Cmd) {}
