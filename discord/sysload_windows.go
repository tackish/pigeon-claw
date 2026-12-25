package discord

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var getSystemTimes = syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemTimes")

func systemTimes() (idle, kernel, user uint64, ok bool) {
	var i, k, u syscall.Filetime
	r, _, _ := getSystemTimes.Call(uintptr(unsafe.Pointer(&i)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u)))
	if r == 0 {
		return 0, 0, 0, false
	}
	ft := func(f syscall.Filetime) uint64 { return uint64(f.HighDateTime)<<32 | uint64(f.LowDateTime) }
	return ft(i), ft(k), ft(u), true
}

func readCPU(ctx context.Context) float64 {
	i1, k1, u1, ok := systemTimes()
	if !ok {
		return -1
	}
	select {
	case <-ctx.Done():
		return -1
	case <-time.After(time.Second):
	}
	i2, k2, u2, ok := systemTimes()
	if !ok {
		return -1
	}
	return cpuFromTimes(i2-i1, k2-k1, u2-u1)
}

// gpuScript sums the 3D engines' use, as Task Manager's GPU column does.
// The WMI class name is the same in every language, unlike the
// performance counter paths; its first reading of a rate is 0, so it reads
// twice.
const gpuScript = `$q = { (Get-CimInstance Win32_PerfFormattedData_GPUPerformanceCounters_GPUEngine -ErrorAction Stop | Where-Object Name -like '*engtype_3D').UtilizationPercentage }
$null = & $q
Start-Sleep -Milliseconds 1000
[int](((& $q) | Measure-Object -Sum).Sum)`

func readGPU(ctx context.Context) float64 {
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", gpuScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	out, err := cmd.Output()
	if err != nil {
		return -1
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return -1
	}
	return float64(v)
}
