//go:build !windows

package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// doctorPlatform checks macOS permissions, the LaunchAgent and sleep.
func doctorPlatform(home string, passed, failed *int) {
	// 6. macOS Permissions
	fmt.Println("[macOS Permissions]")
	if testScreenRecording() {
		fmt.Println("  ✓ Screen Recording")
		*passed++
	} else {
		fmt.Println("  ✗ Screen Recording — grant in System Settings > Privacy")
		*failed++
	}
	if testAccessibility() {
		fmt.Println("  ✓ Accessibility")
		*passed++
	} else {
		fmt.Println("  ✗ Accessibility — grant in System Settings > Privacy")
		*failed++
	}
	fmt.Println()

	// 7. Daemon
	fmt.Println("[Daemon]")
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "com.pigeon-claw.plist")
	if _, err := os.Stat(plistPath); err == nil {
		fmt.Printf("  ✓ LaunchAgent installed: %s\n", plistPath)
		*passed++
	} else {
		fmt.Println("  - LaunchAgent not installed (optional, use 'pigeon-claw start')")
	}
	out, _ := exec.Command("launchctl", "list").CombinedOutput()
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "pigeon-claw") {
			parts := strings.Fields(line)
			if len(parts) >= 1 && parts[0] != "-" {
				fmt.Printf("  ✓ Running (PID %s)\n", parts[0])
				*passed++
			}
			break
		}
	}
	fmt.Println()

	// 8. Network
	fmt.Println("[Network]")
	pmOut, _ := exec.Command("pmset", "-g").CombinedOutput()
	pmStr := string(pmOut)
	if strings.Contains(pmStr, "sleep\t\t0") || strings.Contains(pmStr, "sleep                0") {
		fmt.Println("  ✓ Sleep disabled")
		*passed++
	} else {
		fmt.Println("  ⚠ Sleep is enabled — run: sudo pmset -a sleep 0")
	}
	fmt.Println()
}
