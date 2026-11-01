package cockpit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/opendaisugi/coppice/internal/adapters"
)

// CollectorConfig configures where the live telemetry collector reads local
// signals. Every optional source degrades gracefully when absent.
type CollectorConfig struct {
	PulsePath       string
	SiteCheckinPath string
	TrellisDir      string
	ReposDir        string
	UserHome        string
	Workspace       string
	DiskPath        string
	ProcDir         string
	Env             map[string]string
}

// Collector aggregates live coppice adapters, read-only observers, workshop
// pulse snapshots, site health check-ins, local git activity, and host health.
type Collector struct {
	cfg CollectorConfig
}

// NewCollector returns a Collector initialized with sensible local defaults.
func NewCollector(cfg CollectorConfig) *Collector {
	if cfg.UserHome == "" {
		cfg.UserHome, _ = os.UserHomeDir()
	}
	if cfg.Workspace == "" {
		cfg.Workspace, _ = os.Getwd()
	}
	if cfg.ProcDir == "" {
		cfg.ProcDir = "/proc"
	}
	if cfg.DiskPath == "" {
		if cfg.UserHome != "" {
			cfg.DiskPath = cfg.UserHome
		} else {
			cfg.DiskPath = "/"
		}
	}
	if cfg.Env == nil {
		cfg.Env = envMap()
	}
	return &Collector{cfg: cfg}
}

// Collect gathers a fresh point-in-time Snapshot.
func (c *Collector) Collect(_ context.Context) Snapshot {
	hostName, _ := os.Hostname()
	hostHealth := readHostHealthFrom(c.cfg.ProcDir, c.cfg.DiskPath)

	snap := Snapshot{
		Mode:          "live",
		Timestamp:     time.Now().UTC(),
		Hostname:      hostName,
		UptimeSec:     hostHealth.UptimeSec,
		Adapters:      adapters.Names(),
		Observers:     c.collectObservers(),
		Host:          hostHealth,
		RecentCommits: []GitCommit{},
	}

	if pulse := c.readPulse(); pulse != nil {
		snap.Pulse = pulse
	}
	if siteHealth := c.ReadSiteCheckin(); siteHealth != nil {
		snap.SiteHealth = siteHealth
	}
	snap.RecentCommits = c.collectRecentCommits(snap.Pulse)
	return snap
}

// ReadSiteCheckin parses the optional site-checkin.json report.
func (c *Collector) ReadSiteCheckin() *SiteCheckinSummary {
	p := strings.TrimSpace(c.cfg.SiteCheckinPath)
	if p == "" && strings.TrimSpace(c.cfg.PulsePath) != "" {
		candidate := filepath.Join(filepath.Dir(c.cfg.PulsePath), "site-checkin.json")
		if _, err := os.Stat(candidate); err == nil {
			p = candidate
		}
	}
	if p == "" {
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var parsed struct {
		CheckedAt string `json:"checked_at"`
		Summary   struct {
			Total    int `json:"total"`
			Green    int `json:"green"`
			Degraded int `json:"degraded"`
		} `json:"summary"`
		Domains []struct {
			Domain string `json:"domain"`
			OK     bool   `json:"ok"`
			TLS    struct {
				DaysRemaining float64 `json:"days_remaining"`
				OK            bool    `json:"ok"`
			} `json:"tls"`
			Paths map[string]struct {
				Status int  `json:"status"`
				OK     bool `json:"ok"`
			} `json:"paths"`
			Files map[string]struct {
				Status int  `json:"status"`
				OK     bool `json:"ok"`
			} `json:"files"`
			Bots map[string]struct {
				Status int  `json:"status"`
				OK     bool `json:"ok"`
			} `json:"bots"`
		} `json:"domains"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	out := &SiteCheckinSummary{
		CheckedAt: parsed.CheckedAt,
		Total:     parsed.Summary.Total,
		Green:     parsed.Summary.Green,
		Degraded:  parsed.Summary.Degraded,
		Domains:   make([]SiteDomainHealth, 0, len(parsed.Domains)),
	}
	minTLS := math.MaxFloat64
	for _, d := range parsed.Domains {
		if d.TLS.DaysRemaining > 0 && d.TLS.DaysRemaining < minTLS {
			minTLS = d.TLS.DaysRemaining
		}
		homeStatus := 0
		if rootPath, ok := d.Paths["/"]; ok {
			homeStatus = rootPath.Status
		}
		botsOK := len(d.Bots) > 0
		for _, b := range d.Bots {
			if !b.OK {
				botsOK = false
				break
			}
		}
		stdOK := len(d.Files) > 0
		for _, f := range d.Files {
			if !f.OK {
				stdOK = false
				break
			}
		}
		out.Domains = append(out.Domains, SiteDomainHealth{
			Domain:     d.Domain,
			OK:         d.OK,
			TLSDays:    math.Round(d.TLS.DaysRemaining*10) / 10,
			HomeStatus: homeStatus,
			BotsOK:     botsOK,
			StandardOK: stdOK,
		})
	}
	if minTLS < math.MaxFloat64 {
		out.MinTLSDays = math.Round(minTLS*10) / 10
	}
	if out.Total == 0 && len(out.Domains) > 0 {
		out.Total = len(out.Domains)
		for _, d := range out.Domains {
			if d.OK {
				out.Green++
			} else {
				out.Degraded++
			}
		}
	}
	return out
}

// ReadTrellisFeed scans the optional Trellis directory for study primers and courses.
func (c *Collector) ReadTrellisFeed() []TrellisItem {
	dir := strings.TrimSpace(c.cfg.TrellisDir)
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	items := make([]TrellisItem, 0, len(entries))
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ent.IsDir() {
			// Include sub-courses that contain index.html or .ohcourse files.
			subPath := filepath.Join(dir, name, "index.html")
			if subInfo, serr := os.Stat(subPath); serr == nil {
				items = append(items, TrellisItem{
					Name:    humanizeName(name),
					File:    filepath.Join(name, "index.html"),
					SizeKB:  max(1, subInfo.Size()/1024),
					Updated: subInfo.ModTime().UTC().Format("2006-01-02 15:04"),
				})
			}
			continue
		}
		if ext == ".ohcourse" || ext == ".html" || ext == ".md" || ext == ".json" {
			items = append(items, TrellisItem{
				Name:    humanizeName(strings.TrimSuffix(name, ext)),
				File:    name,
				SizeKB:  max(1, info.Size()/1024),
				Updated: info.ModTime().UTC().Format("2006-01-02 15:04"),
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Updated != items[j].Updated {
			return items[i].Updated > items[j].Updated
		}
		return items[i].Name < items[j].Name
	})
	if len(items) > 16 {
		items = items[:16]
	}
	return items
}

// InspectRepo reads safe pure-Go git metadata for a named repository under ReposDir
// or from the latest pulse snapshot. No shell commands are executed.
func (c *Collector) InspectRepo(repoName string, pulse *PulseSnapshot) (string, error) {
	clean := sanitizeIdentifier(repoName, 80)
	if clean != "" {
		if strings.Contains(clean, "..") || strings.ContainsAny(clean, `/\`) {
			return "", fmt.Errorf("invalid repo name %q", repoName)
		}
		if strings.TrimSpace(c.cfg.ReposDir) != "" {
			repoPath := filepath.Join(c.cfg.ReposDir, clean)
			if commit, ok := readGitHeadSummary(clean, repoPath); ok {
				dirty := commit.DirtyFiles
				if pulse != nil {
					for _, pr := range pulse.Repos {
						if pr.Name == clean {
							dirty = pr.DirtyFiles
							break
						}
					}
				}
				return fmt.Sprintf("Repo %s | branch %s | HEAD %s (%s) | dirty files: %d\nLatest commit: %s",
					commit.Repo, commit.Branch, commit.SHA, commit.CommitDate, dirty, commit.Subject), nil
			}
		}
		if pulse != nil {
			for _, pr := range pulse.Repos {
				if strings.EqualFold(pr.Name, clean) {
					return fmt.Sprintf("Repo %s | branch %s | HEAD %s (%s) | dirty files: %d | worktrees: %d\nLatest commit: %s",
						pr.Name, pr.Branch, pr.SHA, pr.CommitDate, pr.DirtyFiles, pr.Worktrees, pr.Subject), nil
				}
			}
		}
		return "", fmt.Errorf("repository %q not found in local repos or pulse", clean)
	}

	commits := c.collectRecentCommits(pulse)
	if len(commits) == 0 {
		return "No local git repositories detected.", nil
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Top %d active repositories:\n", min(8, len(commits))))
	for i, cm := range commits {
		if i >= 8 {
			break
		}
		dirtyTag := "clean"
		if cm.DirtyFiles > 0 {
			dirtyTag = fmt.Sprintf("%d dirty", cm.DirtyFiles)
		}
		b.WriteString(fmt.Sprintf("- %s [%s @ %s, %s]: %s\n", cm.Repo, cm.Branch, cm.SHA, dirtyTag, truncateRunes(cm.Subject, 80)))
	}
	return strings.TrimSpace(b.String()), nil
}

func humanizeName(s string) string {
	s = strings.ReplaceAll(s, "-", " ")
	s = strings.ReplaceAll(s, "_", " ")
	return strings.TrimSpace(s)
}

func (c *Collector) collectObservers() []ObserverStatus {
	names := adapters.ObserverNames()
	out := make([]ObserverStatus, 0, len(names))
	for _, name := range names {
		obs, ok := adapters.GetObserver(name)
		if !ok {
			continue
		}
		st := ObserverStatus{
			Name:     obs.Name(),
			ReadOnly: obs.ReadOnly(),
			Status:   "standby",
		}
		res, err := obs.Observe(nil, c.cfg.Env, c.cfg.UserHome, c.cfg.Workspace)
		if err != nil {
			st.Available = false
			st.Status = "unavailable"
			st.Note = "state store not active"
		} else if res.Available {
			st.Available = true
			st.Status = "active"
			st.SessionID = res.SessionID
			st.MessageCount = res.MessageCount
			st.LastRole = res.LastRole
			st.LastAt = res.LastAt
		} else {
			st.Available = false
			st.Status = "standby"
			st.Note = "no active session in store"
		}
		out = append(out, st)
	}
	return out
}

func (c *Collector) readPulse() *PulseSnapshot {
	if strings.TrimSpace(c.cfg.PulsePath) == "" {
		return nil
	}
	raw, err := os.ReadFile(c.cfg.PulsePath)
	if err != nil {
		return nil
	}
	var p PulseSnapshot
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	return &p
}

func (c *Collector) collectRecentCommits(pulse *PulseSnapshot) []GitCommit {
	byRepo := make(map[string]GitCommit)

	// Start with any repositories reported in pulse.json.
	if pulse != nil {
		for _, r := range pulse.Repos {
			if r.Name == "" || r.SHA == "" {
				continue
			}
			byRepo[r.Name] = GitCommit{
				Repo:       r.Name,
				Branch:     r.Branch,
				SHA:        r.SHA,
				Subject:    r.Subject,
				CommitDate: r.CommitDate,
				CommitTS:   r.CommitTS,
				DirtyFiles: r.DirtyFiles,
			}
		}
	}

	// Overlay live git reflog reads directly from ReposDir without spawning git.
	if strings.TrimSpace(c.cfg.ReposDir) != "" {
		entries, err := os.ReadDir(c.cfg.ReposDir)
		if err == nil {
			for _, ent := range entries {
				if !ent.IsDir() || ent.Type()&os.ModeSymlink != 0 || strings.HasPrefix(ent.Name(), ".") {
					continue
				}
				repoPath := filepath.Join(c.cfg.ReposDir, ent.Name())
				commit, ok := readGitHeadSummary(ent.Name(), repoPath)
				if !ok {
					continue
				}
				if prev, exists := byRepo[commit.Repo]; exists {
					commit.DirtyFiles = prev.DirtyFiles
					if commit.CommitTS == 0 {
						commit.CommitTS = prev.CommitTS
						commit.CommitDate = prev.CommitDate
					}
					if commit.Subject == "" {
						commit.Subject = prev.Subject
					}
				}
				byRepo[commit.Repo] = commit
			}
		}
	}

	list := make([]GitCommit, 0, len(byRepo))
	for _, item := range byRepo {
		list = append(list, item)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CommitTS != list[j].CommitTS {
			return list[i].CommitTS > list[j].CommitTS
		}
		return list[i].Repo < list[j].Repo
	})
	if len(list) > 16 {
		list = list[:16]
	}
	return list
}

// readGitHeadSummary reads .git/HEAD and .git/logs/HEAD directly in pure Go.
func readGitHeadSummary(repoName, repoPath string) (GitCommit, bool) {
	gitDir := filepath.Join(repoPath, ".git")
	info, err := os.Stat(gitDir)
	if err != nil {
		return GitCommit{}, false
	}
	if !info.IsDir() {
		// Handle git worktree .git pointer files cleanly.
		raw, err := os.ReadFile(gitDir)
		if err != nil {
			return GitCommit{}, false
		}
		line := strings.TrimSpace(string(raw))
		if !strings.HasPrefix(line, "gitdir:") {
			return GitCommit{}, false
		}
		target := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if !filepath.IsAbs(target) {
			target = filepath.Join(repoPath, target)
		}
		gitDir = target
	}

	headRaw, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return GitCommit{}, false
	}
	headLine := strings.TrimSpace(string(headRaw))
	branch := "detached"
	sha := ""
	if strings.HasPrefix(headLine, "ref:") {
		ref := strings.TrimSpace(strings.TrimPrefix(headLine, "ref:"))
		branch = strings.TrimPrefix(ref, "refs/heads/")
		if refRaw, err := os.ReadFile(filepath.Join(gitDir, filepath.FromSlash(ref))); err == nil {
			sha = shortSHA(strings.TrimSpace(string(refRaw)))
		}
	} else {
		sha = shortSHA(headLine)
	}

	subject := ""
	var commitTS int64
	commitDate := ""
	if logRaw, err := readTailBytes(filepath.Join(gitDir, "logs", "HEAD"), 8192); err == nil {
		lines := strings.Split(strings.TrimSpace(string(logRaw)), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			line := strings.TrimSpace(lines[i])
			if line == "" {
				continue
			}
			parsedSHA, ts, msg := parseReflogLine(line)
			if sha == "" && parsedSHA != "" {
				sha = shortSHA(parsedSHA)
			}
			if ts > 0 {
				commitTS = ts
				commitDate = time.Unix(ts, 0).UTC().Format("2006-01-02")
			}
			subject = msg
			break
		}
	}

	if sha == "" {
		return GitCommit{}, false
	}
	return GitCommit{
		Repo:       repoName,
		Branch:     branch,
		SHA:        sha,
		Subject:    subject,
		CommitDate: commitDate,
		CommitTS:   commitTS,
	}, true
}

func parseReflogLine(line string) (sha string, ts int64, subject string) {
	tabParts := strings.SplitN(line, "\t", 2)
	meta := tabParts[0]
	if len(tabParts) == 2 {
		subject = strings.TrimSpace(tabParts[1])
		for _, prefix := range []string{"commit: ", "commit (initial): ", "commit (amend): ", "merge ", "checkout: "} {
			if strings.HasPrefix(subject, prefix) {
				subject = strings.TrimSpace(strings.TrimPrefix(subject, prefix))
				break
			}
		}
	}
	fields := strings.Fields(meta)
	if len(fields) >= 2 {
		sha = fields[1]
	}
	if len(fields) >= 2 {
		for i := len(fields) - 1; i >= 2; i-- {
			if v, err := strconv.ParseInt(fields[i], 10, 64); err == nil && v > 1000000000 {
				ts = v
				break
			}
		}
	}
	return sha, ts, subject
}

func shortSHA(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func readTailBytes(p string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	size := info.Size()
	if size > maxBytes {
		if _, err := f.Seek(size-maxBytes, io.SeekStart); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func envMap() map[string]string {
	out := make(map[string]string)
	for _, entry := range os.Environ() {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			out[k] = v
		}
	}
	return out
}
