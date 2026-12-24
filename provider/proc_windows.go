//go:build windows

package provider

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

// Windows process creation flags.
const (
	createNewProcessGroup = 0x00000200
	createNoWindow        = 0x08000000
)

// ownProcessGroup starts an agent CLI in a process group of its own and
// without a console window of its own.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup | createNoWindow, HideWindow: true}
}

// detachProcess starts cmd apart from pigeon-claw, without a window, so it
// outlives a pigeon-claw restart.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup | createNoWindow, HideWindow: true}
}

// terminate ends the process and everything it started. Windows has no
// SIGTERM to let a CLI wind its work down, so its process tree goes with
// it rather than running on unseen.
func terminate(pid int) error {
	return exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}

// rememberNoCodexServer: Codex may not serve on a socket on Windows. Once
// starting it has failed, later requests go straight to `codex exec`
// rather than wait for a server that won't come.
const rememberNoCodexServer = true

// codexListenURL is where pigeon-claw's Codex app server listens.
func codexListenURL(sock string) string { return "unix://" + filepath.ToSlash(sock) }

// binNames are the files a CLI installed at path may be: an .exe, or an
// npm .cmd shim.
func binNames(path string) []string { return []string{path + ".exe", path + ".cmd", path} }
