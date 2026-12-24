//go:build windows

package cmd

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/tackish/pigeon-claw/update"
)

// On Windows the bot runs in the background as a hidden `serve` process.
// `start` also adds it to the user's Run key so it starts again at sign-in;
// `stop` asks it to shut down (see bot's stop request) so it saves what it
// was doing, as SIGTERM does on macOS.

const runKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

func runDaemon(action string) {
	switch action {
	case "start":
		daemonStart()
	case "stop":
		daemonStop()
	case "restart":
		daemonStop()
		daemonStart()
	case "status":
		daemonStatus()
	case "logs":
		home, _ := os.UserHomeDir()
		daemonLogs(filepath.Join(home, ".pigeon-claw", "stderr.log"))
	}
}

func stateDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".pigeon-claw")
}

func pidPath() string         { return filepath.Join(stateDir(), "pigeon-claw.pid") }
func stopRequestPath() string { return filepath.Join(stateDir(), "stop.request") }

// runningPID is the PID of the bot running in the background, "" if none.
func runningPID() string { return livePigeonClaw(readPIDFile(pidPath())) }

func selfPath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return exe
}

func daemonStart() {
	quiet := len(os.Args) > 2 && os.Args[2] == "--autostart"
	if pid := runningPID(); pid != "" {
		if !quiet {
			fmt.Printf("already running (PID %s)\n", pid)
		}
		return
	}
	exe := selfPath()
	if exe == "" {
		fmt.Fprintln(os.Stderr, "cannot find pigeon-claw.exe")
		os.Exit(1)
	}
	// Start again at sign-in.
	out, err := exec.Command("reg", "add", runKey, "/v", "pigeon-claw", "/t", "REG_SZ",
		"/d", `"`+exe+`" start --autostart`, "/f").CombinedOutput()
	if err != nil && !quiet {
		fmt.Fprintf(os.Stderr, "could not add pigeon-claw to start at sign-in: %s %s\n", err, out)
	}
	os.MkdirAll(stateDir(), 0755)
	os.Remove(stopRequestPath())
	if _, err := update.StartDetached(exe, []string{"serve"}, os.Environ()); err != nil {
		fmt.Fprintf(os.Stderr, "failed to start: %s\n", err)
		os.Exit(1)
	}
	if quiet {
		return
	}
	fmt.Println("pigeon-claw started")
	for i := 0; i < 20 && runningPID() == ""; i++ {
		time.Sleep(500 * time.Millisecond)
	}
	daemonStatus()
}

func daemonStop() {
	pid := runningPID()
	if pid == "" {
		fmt.Println("not running")
		return
	}
	// Ask it to shut down, so it saves the requests it was working on.
	os.WriteFile(stopRequestPath(), []byte("stop"), 0644)
	for i := 0; i < 120 && runningPID() != ""; i++ {
		time.Sleep(500 * time.Millisecond)
	}
	if runningPID() != "" {
		fmt.Println("did not stop within a minute; ending it")
		exec.Command("taskkill", "/T", "/F", "/PID", pid).Run()
	}
	os.Remove(stopRequestPath())
	fmt.Println("pigeon-claw stopped")
}

func daemonStatus() {
	if pid := runningPID(); pid != "" {
		fmt.Printf("Status: running (PID %s)\n", pid)
		return
	}
	fmt.Println("Status: not running")
}

// daemonLogs prints the log's end and follows it, like tail -f.
func daemonLogs(logPath string) {
	f, err := os.Open(logPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "log file not found: %s\n", logPath)
		os.Exit(1)
	}
	defer f.Close()
	fmt.Printf("Following %s (Ctrl+C to stop)\n\n", logPath)
	if st, err := f.Stat(); err == nil && st.Size() > 8192 {
		f.Seek(-8192, io.SeekEnd)
	}
	buf := make([]byte, 32*1024)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			os.Stdout.Write(buf[:n])
		}
		if err == io.EOF {
			time.Sleep(time.Second)
		} else if err != nil {
			return
		}
	}
}
