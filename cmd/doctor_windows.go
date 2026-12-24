//go:build windows

package cmd

import (
	"fmt"
	"os/exec"
	"strings"
)

// doctorPlatform checks the background bot and its start at sign-in.
func doctorPlatform(home string, passed, failed *int) {
	fmt.Println("[Background]")
	out, _ := exec.Command("reg", "query", runKey, "/v", "pigeon-claw").CombinedOutput()
	if strings.Contains(string(out), "pigeon-claw") {
		fmt.Println("  ✓ Starts at sign-in")
		*passed++
	} else {
		fmt.Println("  - Doesn't start at sign-in (optional, use 'pigeon-claw start')")
	}
	if pid := runningPID(); pid != "" {
		fmt.Printf("  ✓ Running (PID %s)\n", pid)
		*passed++
	} else {
		fmt.Println("  - Not running in the background")
	}
	fmt.Println("  ⚠ Keep the PC from sleeping while the bot should answer (Settings > System > Power)")
	fmt.Println()
}
