package discord

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// sysLoad is how busy the machine is, in percent; a negative value is
// unknown (no reading on this system, or the reading failed).
type sysLoad struct{ cpu, gpu float64 }

// String is "CPU 23% GPU 5%", leaving out what is unknown.
func (l sysLoad) String() string {
	var parts []string
	if l.cpu >= 0 {
		parts = append(parts, fmt.Sprintf("CPU %.0f%%", l.cpu))
	}
	if l.gpu >= 0 {
		parts = append(parts, fmt.Sprintf("GPU %.0f%%", l.gpu))
	}
	return strings.Join(parts, " ")
}

// readSysLoad samples CPU and GPU use; each takes a second or two.
func readSysLoad(ctx context.Context) sysLoad {
	l := sysLoad{cpu: -1, gpu: -1}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); l.cpu = clampPercent(readCPU(ctx)) }()
	go func() { defer wg.Done(); l.gpu = clampPercent(readGPU(ctx)) }()
	wg.Wait()
	return l
}

func clampPercent(v float64) float64 {
	if v < 0 {
		return -1
	}
	return min(v, 100)
}

var topIdleRe = regexp.MustCompile(`CPU usage:.*?([\d.]+)% idle`)

// parseTopCPU reads macOS `top -l 2` output: the last sample's CPU use
// (the first one counts from boot).
func parseTopCPU(out string) float64 {
	m := topIdleRe.FindAllStringSubmatch(out, -1)
	if len(m) == 0 {
		return -1
	}
	idle, err := strconv.ParseFloat(m[len(m)-1][1], 64)
	if err != nil {
		return -1
	}
	return 100 - idle
}

var ioregGPURe = regexp.MustCompile(`"Device Utilization %"\s*=\s*(\d+)`)

// parseIORegGPU reads macOS `ioreg -c IOAccelerator` output: the busiest
// GPU's use.
func parseIORegGPU(out string) float64 {
	busiest := -1.0
	for _, m := range ioregGPURe.FindAllStringSubmatch(out, -1) {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > busiest {
			busiest = v
		}
	}
	return busiest
}

// cpuFromTimes is CPU use between two readings of Windows' system times,
// given the differences: kernel time includes idle time.
func cpuFromTimes(idle, kernel, user uint64) float64 {
	total := kernel + user
	if total == 0 || idle > total {
		return -1
	}
	return 100 * float64(total-idle) / float64(total)
}
