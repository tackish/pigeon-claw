//go:build windows

package bot

import (
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// watchStopRequest turns `pigeon-claw stop` into a shutdown. Windows can't
// send a background process SIGTERM, so stop leaves a file for it instead.
func watchStopRequest(quit chan<- os.Signal, stop <-chan struct{}) {
	home, _ := os.UserHomeDir()
	path := filepath.Join(home, ".pigeon-claw", "stop.request")
	os.Remove(path) // one left from before this start is not for us
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		if _, err := os.Stat(path); err == nil {
			os.Remove(path)
			quit <- syscall.SIGTERM
			return
		}
	}
}
