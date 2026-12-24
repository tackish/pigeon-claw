//go:build windows

package update

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
)

// assetURL is the newest release's zip for this machine.
var assetURL = "https://github.com/tackish/pigeon-claw/releases/latest/download/pigeon-claw-windows-" + runtime.GOARCH + ".zip"

// Upgrade downloads the newest release and puts its pigeon-claw.exe in
// place of the running one. A running .exe can't be overwritten but can be
// renamed, so the old one moves aside to .old (removed on the next start).
func Upgrade(ctx context.Context) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}

	zipPath := exe + ".download.zip"
	defer os.Remove(zipPath)
	if err := download(ctx, assetURL, zipPath); err != nil {
		return err
	}
	fresh := exe + ".new"
	defer os.Remove(fresh)
	if err := extractExe(zipPath, fresh); err != nil {
		return err
	}

	old := exe + ".old"
	os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("moving the old pigeon-claw.exe aside: %w", err)
	}
	if err := os.Rename(fresh, exe); err != nil {
		os.Rename(old, exe)
		return fmt.Errorf("putting the new pigeon-claw.exe in place: %w", err)
	}
	return nil
}

func download(ctx context.Context, url, to string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", url, resp.Status)
	}
	f, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// extractExe copies pigeon-claw.exe out of the release zip.
func extractExe(zipPath, to string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		if filepath.Base(f.Name) != "pigeon-claw.exe" {
			continue
		}
		src, err := f.Open()
		if err != nil {
			return err
		}
		defer src.Close()
		dst, err := os.Create(to)
		if err != nil {
			return err
		}
		if _, err := io.Copy(dst, src); err != nil {
			dst.Close()
			return err
		}
		return dst.Close()
	}
	return fmt.Errorf("pigeon-claw.exe is not in the release zip")
}

// Windows process creation flags.
const (
	createNewProcessGroup  = 0x00000200
	createNoWindow         = 0x08000000
	createBreakawayFromJob = 0x01000000
)

// StartDetached starts exe in the background: no window, its output in
// ~/.pigeon-claw/stdout.log and stderr.log, and apart from this process so
// it keeps running after this one exits. Its console programs (the agent
// CLIs) share its hidden console, so none of them opens a window either.
func StartDetached(exe string, args, env []string) (int, error) {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".pigeon-claw")
	os.MkdirAll(dir, 0755)
	stdout, err := os.OpenFile(filepath.Join(dir, "stdout.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return 0, err
	}
	defer stdout.Close()
	stderr, err := os.OpenFile(filepath.Join(dir, "stderr.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return 0, err
	}
	defer stderr.Close()

	start := func(flags uint32) (int, error) {
		cmd := exec.Command(exe, args...)
		cmd.Env = env
		cmd.Dir = home
		cmd.Stdout, cmd.Stderr = stdout, stderr
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
		if err := cmd.Start(); err != nil {
			return 0, err
		}
		pid := cmd.Process.Pid
		cmd.Process.Release()
		return pid, nil
	}
	// Leave this process's job if it is in one (a launcher that kills its
	// job when done would take the bot along); not every job allows it.
	if pid, err := start(createNewProcessGroup | createNoWindow | createBreakawayFromJob); err == nil {
		return pid, nil
	}
	return start(createNewProcessGroup | createNoWindow)
}

// Exec starts exe in the background in place of this process, which then
// exits. The new one waits for this one's instance lock to free up.
func Exec(exe string, args, env []string) error {
	env = append(env, "PIGEON_WAIT_LOCK=1")
	if _, err := StartDetached(exe, args[1:], env); err != nil {
		return err
	}
	os.Exit(0)
	return nil
}

// ManualHint is how to update by hand.
const ManualHint = "download the newest pigeon-claw-windows zip from https://github.com/tackish/pigeon-claw/releases"

// Cleanup removes the .exe an update moved aside, once it no longer runs.
func Cleanup() {
	if exe, err := os.Executable(); err == nil {
		os.Remove(exe + ".old")
	}
}
