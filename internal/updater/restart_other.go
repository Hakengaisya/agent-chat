//go:build !windows

package updater

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

func detached() *syscall.SysProcAttr { return nil }

func server(bool) *syscall.SysProcAttr { return nil }

func startDetached(cmd *exec.Cmd) (*exec.Cmd, error) {
	return cmd, errors.New("updates are available for the Windows installation only")
}

func visibleConsole() bool { return false }

func waitExit(int, time.Duration) {}
