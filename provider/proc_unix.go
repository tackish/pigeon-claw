//go:build !windows

package provider

import (
	"os/exec"
	"syscall"
)

// ownProcessGroup puts an agent CLI in its own process group, so a
// cancel signals just it, not the processes it spawned.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// detachProcess starts cmd in a session of its own, so it outlives
// pigeon-claw.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// terminate asks the process to end (SIGTERM); it winds down what it
// started.
func terminate(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}

// rememberNoCodexServer: when the Codex app server can't be started, try
// again on the next request.
const rememberNoCodexServer = false

// codexListenURL is where pigeon-claw's Codex app server listens.
func codexListenURL(sock string) string { return "unix://" + sock }

// binNames is the file a CLI installed at path is.
func binNames(path string) []string { return []string{path} }
