package web

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const ramHUDStaleAfter = 10 * time.Minute

// SystemRAMSnapshot is the compact JSON payload returned by GET /api/system/ram.
type SystemRAMSnapshot struct {
	Level        string   `json:"level"`
	Label        string   `json:"label"`
	MemAvailGiB  float64  `json:"mem_avail_gib"`
	MemTotalGiB  float64  `json:"mem_total_gib"`
	Zram0RAMGiB  float64  `json:"zram0_ram_gib"`
	PSIFullAvg60 float64  `json:"psi_full_avg60"`
	Alerts       []string `json:"alerts"`
	Source       string   `json:"source,omitempty"`
	TS           string   `json:"ts,omitempty"`
}

type rawRAMHUD struct {
	TS           string   `json:"ts"`
	Level        string   `json:"level"`
	Label        string   `json:"label"`
	MemAvailGiB  float64  `json:"mem_avail_gib"`
	MemTotalGiB  float64  `json:"mem_total_gib"`
	Zram0RAMGiB  float64  `json:"zram0_ram_gib"`
	PSIFullAvg60 float64  `json:"psi_full_avg60"`
	Alerts       []string `json:"alerts"`
}

func (s *Server) ramHUDPath() string {
	if p := strings.TrimSpace(s.opts.RAMHUDPath); p != "" {
		return filepath.Clean(p)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		home, _ := os.UserHomeDir()
		return filepath.Join(expandUserPath(xdg, home), "ram-checkin", "hud.json")
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "state", "ram-checkin", "hud.json")
}

func (s *Server) procDir() string {
	if p := strings.TrimSpace(s.opts.ProcDir); p != "" {
		return filepath.Clean(p)
	}
	return "/proc"
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func normalizeRAMLevel(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "green", "ok", "healthy":
		return "green", true
	case "amber", "warn", "warning", "elevated":
		return "amber", true
	case "red", "crit", "critical", "pressure":
		return "red", true
	default:
		return "", false
	}
}

func defaultLabelForRAMLevel(level string) string {
	switch level {
	case "red":
		return "PRESSURE"
	case "amber":
		return "ELEVATED"
	default:
		return "HEALTHY"
	}
}

func readRAMFromHUD(path string, now time.Time) (SystemRAMSnapshot, bool) {
	if strings.TrimSpace(path) == "" {
		return SystemRAMSnapshot{}, false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return SystemRAMSnapshot{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return SystemRAMSnapshot{}, false
	}
	var doc rawRAMHUD
	if err := json.Unmarshal(raw, &doc); err != nil {
		return SystemRAMSnapshot{}, false
	}
	level, ok := normalizeRAMLevel(doc.Level)
	if !ok || doc.MemTotalGiB <= 0 {
		return SystemRAMSnapshot{}, false
	}
	stamp := info.ModTime()
	if ts := strings.TrimSpace(doc.TS); ts != "" {
		if parsed, perr := time.Parse(time.RFC3339Nano, ts); perr == nil {
			stamp = parsed
		} else if parsed, perr := time.Parse(time.RFC3339, ts); perr == nil {
			stamp = parsed
		}
	}
	age := now.Sub(stamp)
	if age > ramHUDStaleAfter || age < -5*time.Minute {
		return SystemRAMSnapshot{}, false
	}
	label := strings.TrimSpace(doc.Label)
	if label == "" {
		label = defaultLabelForRAMLevel(level)
	}
	alerts := doc.Alerts
	if alerts == nil {
		alerts = []string{}
	}
	return SystemRAMSnapshot{
		Level:        level,
		Label:        label,
		MemAvailGiB:  round2(math.Max(0, doc.MemAvailGiB)),
		MemTotalGiB:  round2(math.Max(0, doc.MemTotalGiB)),
		Zram0RAMGiB:  round2(math.Max(0, doc.Zram0RAMGiB)),
		PSIFullAvg60: round2(math.Max(0, doc.PSIFullAvg60)),
		Alerts:       alerts,
		Source:       "hud",
		TS:           stamp.UTC().Format(time.RFC3339),
	}, true
}

func parseMemInfoGiB(raw string) (availGiB, totalGiB float64, ok bool) {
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
		return 0, 0, false
	}
	if availKB <= 0 {
		availKB = freeKB + buffersKB + cachedKB
	}
	const kibPerGiB = 1024.0 * 1024.0
	return round2(float64(availKB) / kibPerGiB), round2(float64(totalKB) / kibPerGiB), true
}

func parsePSIMemoryFullAvg60(raw string) float64 {
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "full" {
			continue
		}
		for _, tok := range fields[1:] {
			if strings.HasPrefix(tok, "avg60=") {
				v, err := strconv.ParseFloat(strings.TrimPrefix(tok, "avg60="), 64)
				if err == nil && v >= 0 {
					return round2(v)
				}
			}
		}
	}
	return 0
}

func readRAMFromProc(procDir string, now time.Time) SystemRAMSnapshot {
	snap := SystemRAMSnapshot{
		Level:  "green",
		Label:  "HEALTHY",
		Alerts: []string{},
		Source: "proc",
		TS:     now.UTC().Format(time.RFC3339),
	}
	if raw, err := os.ReadFile(filepath.Join(procDir, "meminfo")); err == nil {
		if avail, total, ok := parseMemInfoGiB(string(raw)); ok {
			snap.MemAvailGiB = avail
			snap.MemTotalGiB = total
		}
	}
	if raw, err := os.ReadFile(filepath.Join(procDir, "pressure", "memory")); err == nil {
		snap.PSIFullAvg60 = parsePSIMemoryFullAvg60(string(raw))
	}

	usedPct := 0.0
	if snap.MemTotalGiB > 0 {
		usedPct = ((snap.MemTotalGiB - snap.MemAvailGiB) / snap.MemTotalGiB) * 100.0
	}
	switch {
	case snap.MemTotalGiB > 0 && (snap.MemAvailGiB < 4.0 || usedPct >= 88.0 || snap.PSIFullAvg60 >= 2.0):
		snap.Level = "red"
		snap.Label = "PRESSURE"
		snap.Alerts = append(snap.Alerts, fmt.Sprintf("Available memory low (%.2f GiB free)", snap.MemAvailGiB))
	case snap.MemTotalGiB > 0 && (snap.MemAvailGiB < 8.0 || usedPct >= 75.0 || snap.PSIFullAvg60 >= 0.5):
		snap.Level = "amber"
		snap.Label = "ELEVATED"
		snap.Alerts = append(snap.Alerts, fmt.Sprintf("Memory usage elevated (%.2f GiB free)", snap.MemAvailGiB))
	}
	return snap
}

func (s *Server) readSystemRAM() SystemRAMSnapshot {
	now := s.opts.Now()
	if snap, ok := readRAMFromHUD(s.ramHUDPath(), now); ok {
		return snap
	}
	return readRAMFromProc(s.procDir(), now)
}

func (s *Server) handleSystemRAM(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.readSystemRAM())
}
