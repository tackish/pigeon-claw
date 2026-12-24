//go:build windows

package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// lockFile is the instance lock, held open for the process lifetime.
var lockFile *os.File

const errSharingViolation syscall.Errno = 32

// acquireLock opens path for writing with no one else allowed to write it,
// so only one bot runs per machine; others may still read the PID in it.
// Windows drops the lock when the process ends. A bot restarting itself
// (PIGEON_WAIT_LOCK) waits for the one it replaces to exit.
func acquireLock(path string) error {
	wait := os.Getenv("PIGEON_WAIT_LOCK") == "1"
	os.Unsetenv("PIGEON_WAIT_LOCK")
	deadline := time.Now().Add(30 * time.Second)
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	for {
		h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE,
			syscall.FILE_SHARE_READ, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
		if err == nil {
			f := os.NewFile(uintptr(h), path)
			if err := f.Truncate(0); err == nil {
				if _, err := f.Seek(0, io.SeekStart); err == nil {
					fmt.Fprint(f, os.Getpid())
				}
			}
			lockFile = f
			return nil
		}
		if !errors.Is(err, errSharingViolation) {
			return err
		}
		if !wait || time.Now().After(deadline) {
			if holder := readPIDFile(path); holder != "" {
				return fmt.Errorf("another instance is running (PID %s); stop it with `pigeon-claw stop`", holder)
			}
			return fmt.Errorf("another instance is running; stop it with `pigeon-claw stop`")
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// releaseLock closes the lock file; the file stays.
func releaseLock() {
	if lockFile == nil {
		return
	}
	lockFile.Close()
	lockFile = nil
}

// readPIDFile reads the PID the lock holder wrote.
func readPIDFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	pid := strings.TrimSpace(string(data))
	if n, err := strconv.Atoi(pid); err != nil || n <= 0 {
		return ""
	}
	return pid
}

// livePigeonClaw returns pid when it names a running pigeon-claw that is
// not this process, else "".
func livePigeonClaw(pid string) string {
	if pid == "" || pid == strconv.Itoa(os.Getpid()) {
		return ""
	}
	out, err := exec.Command("tasklist", "/FI", "PID eq "+pid, "/FO", "CSV", "/NH").Output()
	if err != nil || !strings.Contains(strings.ToLower(string(out)), "pigeon-claw") {
		return ""
	}
	return pid
}
