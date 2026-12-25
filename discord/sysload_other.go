//go:build !darwin && !windows

package discord

import "context"

func readCPU(context.Context) float64 { return -1 }

func readGPU(context.Context) float64 { return -1 }
