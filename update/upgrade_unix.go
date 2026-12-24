//go:build !windows

package update

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
)

// Upgrade runs `brew update && brew upgrade pigeon-claw`. On failure the
// error carries the command's combined output, which is the only useful
// thing to show a user who can't see the terminal.
func Upgrade(ctx context.Context) error {
	for _, args := range [][]string{
		{"update"},
		{"upgrade", "pigeon-claw"},
	} {
		cmd := exec.CommandContext(ctx, "brew", args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			detail := strings.TrimSpace(string(out))
			if len(detail) > 1500 { // keep it inside a Discord message
				detail = detail[len(detail)-1500:]
			}
			return fmt.Errorf("brew %s failed: %w\n%s", strings.Join(args, " "), err, detail)
		}
	}
	return nil
}

// Exec replaces this process with exe. The instance lock is on an
// O_CLOEXEC descriptor, so it goes with the old image and the new one
// takes it again.
func Exec(exe string, args, env []string) error {
	return syscall.Exec(exe, args, env)
}

// ManualHint is how to update by hand.
const ManualHint = "brew update && brew upgrade pigeon-claw"

// Cleanup removes what an update left behind; nothing here.
func Cleanup() {}
