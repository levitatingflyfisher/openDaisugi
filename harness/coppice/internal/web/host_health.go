package web

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// HostHealth summarizes live host resource telemetry collected from Linux /proc
// and statfs without spawning external processes.
type HostHealth struct {
	CPUCores     int     `json:"cpu_cores"`
	Load1        float64 `json:"load_1"`
	Load5        float64 `json:"load_5"`
	Load15       float64 `json:"load_15"`
	RunningProcs int     `json:"running_procs"`
	TotalProcs   int     `json:"total_procs"`
	MemTotalMB   int64   `json:"mem_total_mb"`
	MemUsedMB    int64   `json:"mem_used_mb"`
	MemAvailMB   int64   `json:"mem_avail_mb"`
	MemUsedPct   int     `json:"mem_used_pct"`
	DiskTotalGB  float64 `json:"disk_total_gb"`
	DiskFreeGB   float64 `json:"disk_free_gb"`
	DiskUsedPct  int     `json:"disk_used_pct"`
	UptimeSec    int64   `json:"uptime_sec"`
}

// ReadHostHealth collects host health metrics from /proc and diskPath.
func ReadHostHealth(diskPath string) HostHealth {
	return readHostHealthFrom("/proc", diskPath)
}

func readHostHealthFrom(procDir, diskPath string) HostHealth {
	h := HostHealth{
		CPUCores: runtime.NumCPU(),
	}

	if raw, err := os.ReadFile(filepath.Join(procDir, "loadavg")); err == nil {
		parseLoadAvg(string(raw), &h)
	}
	if raw, err := os.ReadFile(filepath.Join(procDir, "meminfo")); err == nil {
		parseMemInfo(string(raw), &h)
	}
	if raw, err := os.ReadFile(filepath.Join(procDir, "uptime")); err == nil {
		parseUptime(string(raw), &h)
	}
	if diskPath == "" {
		diskPath = "/"
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(diskPath, &st); err == nil && st.Blocks > 0 {
		bsize := float64(st.Bsize)
		totalBytes := float64(st.Blocks) * bsize
		availBytes := float64(st.Bavail) * bsize
		const gib = 1024 * 1024 * 1024
		h.DiskTotalGB = math.Round((totalBytes/gib)*10) / 10
		h.DiskFreeGB = math.Round((availBytes/gib)*10) / 10
		usedPct := int(math.Round(((totalBytes - availBytes) / totalBytes) * 100))
		if usedPct < 0 {
			usedPct = 0
		}
		if usedPct > 100 {
			usedPct = 100
		}
		h.DiskUsedPct = usedPct
	}
	return h
}

func parseLoadAvg(raw string, h *HostHealth) {
	fields := strings.Fields(raw)
	if len(fields) >= 3 {
		h.Load1, _ = strconv.ParseFloat(fields[0], 64)
		h.Load5, _ = strconv.ParseFloat(fields[1], 64)
		h.Load15, _ = strconv.ParseFloat(fields[2], 64)
	}
	if len(fields) >= 4 {
		parts := strings.SplitN(fields[3], "/", 2)
		if len(parts) == 2 {
			h.RunningProcs, _ = strconv.Atoi(parts[0])
			h.TotalProcs, _ = strconv.Atoi(parts[1])
		}
	}
}

func parseMemInfo(raw string, h *HostHealth) {
	var totalKB, availKB, freeKB, buffersKB, cachedKB int64
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB = val
		case "MemAvailable:":
			availKB = val
		case "MemFree:":
			freeKB = val
		case "Buffers:":
			buffersKB = val
		case "Cached:":
			cachedKB = val
		}
	}
	if totalKB <= 0 {
		return
	}
	if availKB <= 0 {
		availKB = freeKB + buffersKB + cachedKB
	}
	usedKB := totalKB - availKB
	if usedKB < 0 {
		usedKB = 0
	}
	h.MemTotalMB = totalKB / 1024
	h.MemAvailMB = availKB / 1024
	h.MemUsedMB = usedKB / 1024
	h.MemUsedPct = int(math.Round((float64(usedKB) / float64(totalKB)) * 100))
}

func parseUptime(raw string, h *HostHealth) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return
	}
	if sec, err := strconv.ParseFloat(fields[0], 64); err == nil && sec >= 0 {
		h.UptimeSec = int64(sec)
	}
}
