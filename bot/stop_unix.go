//go:build !windows

package bot

import "os"

// watchStopRequest: on Unix, `pigeon-claw stop` sends SIGTERM.
func watchStopRequest(quit chan<- os.Signal, stop <-chan struct{}) {}
