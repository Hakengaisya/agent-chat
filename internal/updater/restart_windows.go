//go:build windows

package updater

import (
	"errors"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const breakaway = windows.CREATE_BREAKAWAY_FROM_JOB

var (
	getConsoleWindow = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")
	isWindowVisible  = windows.NewLazySystemDLL("user32.dll").NewProc("IsWindowVisible")
)

func detached() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | breakaway,
	}
}

func server(console bool) *syscall.SysProcAttr {
	flags := uint32(windows.CREATE_NEW_PROCESS_GROUP | breakaway)
	if console {
		flags |= windows.CREATE_NEW_CONSOLE
	} else {
		flags |= windows.CREATE_NO_WINDOW
	}
	return &syscall.SysProcAttr{CreationFlags: flags}
}

func startDetached(cmd *exec.Cmd) (*exec.Cmd, error) {
	err := cmd.Start()
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) || cmd.SysProcAttr == nil {
		return cmd, err
	}
	retry := exec.Command(cmd.Path, cmd.Args[1:]...)
	retry.Dir, retry.Env = cmd.Dir, cmd.Env
	retry.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: cmd.SysProcAttr.CreationFlags &^ breakaway,
	}
	return retry, retry.Start()
}

func visibleConsole() bool {
	hwnd, _, _ := getConsoleWindow.Call()
	if hwnd == 0 {
		return false
	}
	visible, _, _ := isWindowVisible.Call(hwnd)
	return visible != 0
}

func waitExit(pid int, limit time.Duration) {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_, _ = windows.WaitForSingleObject(h, uint32(limit/time.Millisecond))
}
