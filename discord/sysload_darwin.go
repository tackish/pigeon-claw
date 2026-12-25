package discord

import (
	"context"
	"os/exec"
)

func readCPU(ctx context.Context) float64 {
	out, err := exec.CommandContext(ctx, "top", "-l", "2", "-n", "0", "-s", "1").Output()
	if err != nil {
		return -1
	}
	return parseTopCPU(string(out))
}

func readGPU(ctx context.Context) float64 {
	out, err := exec.CommandContext(ctx, "ioreg", "-r", "-d", "1", "-c", "IOAccelerator").Output()
	if err != nil {
		return -1
	}
	return parseIORegGPU(string(out))
}
