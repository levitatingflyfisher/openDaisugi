package willow

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// SyncResult holds counts and converged state returned by any room sync transport.
type SyncResult struct {
	Digest            string   `json:"digest"`
	Heads             []string `json:"heads"`
	PulledEvents      int      `json:"pulled_events"`
	PulledSummaries   int      `json:"pulled_summaries"`
	PushedEvents      int      `json:"pushed_events"`
	PushedSummaries   int      `json:"pushed_summaries"`
	QuarantinedEvents int      `json:"quarantined_events"`
	RejectedEvents    int      `json:"rejected_events"`
	RejectedSummaries int      `json:"rejected_summaries"`
	RoomID            string   `json:"room_id"`
	Transport         string   `json:"transport"`
}

var (
	urlScheme    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)
	urlAuthority = regexp.MustCompile(`^(?:[^@ \t]*@)?` +
		`(?:\[[0-9A-Fa-f:.]+(?:%25[A-Za-z0-9._~-]+)?\]|[^@:\[\] \t]+)` +
		`(?::[0-9]{1,5})?$`)
)

const badAddress = "refusing the remote's address, because a secret in it could be printed. Percent-encode any /, ?, # or @ in a user name or password, and any ?, # or @ in a path (write @ as %40). The port is a number, there is no query string, and an ssh address holds no password. Give a relay token with --auth-token."

// checkRemoteAddress refuses an address whose secret hideURLSecrets could not
// find. Every remote passes here before it is saved, used or printed, so the
// refusal never quotes it.
func checkRemoteAddress(target string) error {
	var ok bool
	if scheme, rest, isURL := strings.Cut(target, "://"); isURL {
		authority, path, _ := strings.Cut(rest, "/")
		ok = urlScheme.MatchString(scheme) && !strings.ContainsAny(rest, "?#")
		if strings.ToLower(scheme) != "file" || authority != "" {
			ok = ok && urlAuthority.MatchString(authority) && !strings.Contains(path, "@")
		}
	} else {
		// user:password@host:/path reads as host "user" and a path.
		host, path, _ := strings.Cut(target, ":")
		ok = strings.Contains(host, "/") || strings.HasPrefix(path, "/") || !strings.Contains(path, "@")
	}
	if !ok {
		return roomErrCoded("invalid_remote", "", "%s", badAddress)
	}
	return nil
}

func validateGitURL(repoURLOrPath string) (string, error) {
	if strings.ContainsAny(repoURLOrPath, "\n\r\x00") {
		return "", roomErrCoded("invalid_remote", "", "refusing git remote with control characters")
	}
	trimmed := strings.TrimSpace(repoURLOrPath)
	if trimmed == "" {
		return "", roomErrCoded("invalid_remote", "", "git remote must be a non-empty URL or path")
	}
	if strings.HasPrefix(trimmed, "-") {
		return "", roomErrCoded("invalid_remote", "", "refusing git remote: leading '-' is not allowed")
	}
	low := strings.ToLower(trimmed)
	if strings.HasPrefix(low, "ext::") || strings.HasPrefix(low, "fd::") {
		return "", roomErrCoded("invalid_remote", "", "refusing git remote: ext:: and fd:: transports are not allowed")
	}
	if err := checkRemoteAddress(trimmed); err != nil {
		return "", err
	}
	if _, err := os.Stat(trimmed); err == nil {
		if abs, err := filepath.Abs(trimmed); err == nil {
			return resolveExistingPrefix(abs), nil
		}
	}
	return trimmed, nil
}

func validateBranch(branch string) (string, error) {
	if !branchRe.MatchString(branch) ||
		strings.Contains(branch, "..") ||
		strings.HasSuffix(branch, ".lock") ||
		strings.HasSuffix(branch, "/") ||
		strings.Contains(branch, "//") {
		return "", roomErrCoded("invalid_branch", "", "invalid git branch name %q", branch)
	}
	return branch, nil
}

// SyncDir performs bidirectional sync between two room directories with full BFT validation.
func SyncDir(localRoomDir, remoteRoomDir string) (SyncResult, error) {
	localRoom, err := LoadRoom(localRoomDir)
	if err != nil {
		return SyncResult{}, err
	}
	rid := localRoom.RoomID

	remoteEventsDir := filepath.Join(remoteRoomDir, "events")
	remoteSummariesDir := filepath.Join(remoteRoomDir, "summaries")
	if err := os.MkdirAll(remoteEventsDir, 0o700); err != nil {
		return SyncResult{}, roomErr("mkdir remote events: %v", err)
	}
	if err := os.MkdirAll(remoteSummariesDir, 0o700); err != nil {
		return SyncResult{}, roomErr("mkdir remote summaries: %v", err)
	}

	remoteMeta := filepath.Join(remoteRoomDir, "room.json")
	if _, err := os.Stat(remoteMeta); err == nil {
		remoteRID, err := readRoomID(remoteRoomDir)
		if err != nil {
			return SyncResult{}, err
		}
		if remoteRID != rid {
			return SyncResult{}, roomErrCoded("room_mismatch", "", "remote room_id %q does not match local %q", remoteRID, rid)
		}
	} else {
		localMeta, err := readRoomMeta(localRoomDir)
		if err != nil {
			return SyncResult{}, err
		}
		versionVal, ok := localMeta["version"]
		if !ok || versionVal == nil {
			versionVal = RoomVersion
		}
		createdVal, ok := localMeta["created_ms"]
		if !ok || createdVal == nil {
			createdVal = time.Now().UnixMilli()
		}
		publicMeta := map[string]any{
			"version":    versionVal,
			"room_id":    rid,
			"created_ms": createdVal,
		}
		if err := atomicWriteJSON(remoteMeta, publicMeta); err != nil {
			return SyncResult{}, err
		}
	}

	beforeEvents := mapKeysSet(localRoom.Delivered)
	beforeSummaries := mapKeysSet(localRoom.Summaries)
	beforeRejEv := mapKeysSet(localRoom.Rejected)
	beforeRejSum := mapKeysSet(localRoom.RejectedSummaries)

	remoteEventFiles, err := sortedJSONFiles(remoteEventsDir)
	if err != nil {
		return SyncResult{}, roomErr("list remote events: %v", err)
	}
	for _, fp := range remoteEventFiles {
		stem := fileStem(fp)
		if _, have := localRoom.Delivered[stem]; have {
			continue
		}
		data, rerr := os.ReadFile(fp)
		if rerr != nil {
			localRoom.Rejected[stem] = fmt.Sprintf("invalid JSON: %v", rerr)
			continue
		}
		raw, jerr := decodeJSONUseNumber(data)
		if jerr != nil {
			localRoom.Rejected[stem] = fmt.Sprintf("invalid JSON: %v", jerr)
			continue
		}
		localRoom.IngestRawEvent(raw, stem)
	}

	pulledEvents := 0
	for _, eid := range sortedDiffKeys(localRoom.Delivered, beforeEvents) {
		if _, err := PersistEvent(localRoomDir, localRoom.Delivered[eid]); err != nil {
			return SyncResult{}, err
		}
		pulledEvents++
	}

	remoteSummaryFiles, err := sortedJSONFiles(remoteSummariesDir)
	if err != nil {
		return SyncResult{}, roomErr("list remote summaries: %v", err)
	}
	for _, fp := range remoteSummaryFiles {
		stem := fileStem(fp)
		if _, have := localRoom.Summaries[stem]; have {
			continue
		}
		data, rerr := os.ReadFile(fp)
		if rerr != nil {
			localRoom.RejectedSummaries[stem] = fmt.Sprintf("invalid JSON: %v", rerr)
			continue
		}
		raw, jerr := decodeJSONUseNumber(data)
		if jerr != nil {
			localRoom.RejectedSummaries[stem] = fmt.Sprintf("invalid JSON: %v", jerr)
			continue
		}
		localRoom.IngestRawSummary(raw, stem)
	}

	pulledSummaries := 0
	for _, sid := range sortedDiffKeys(localRoom.Summaries, beforeSummaries) {
		if _, err := PersistSummary(localRoomDir, localRoom.Summaries[sid]); err != nil {
			return SyncResult{}, err
		}
		pulledSummaries++
	}

	pushedEvents := 0
	for _, eid := range sortedKeys(localRoom.Delivered) {
		target := filepath.Join(remoteEventsDir, eid+".json")
		if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
			if err := atomicWriteJSON(target, localRoom.Delivered[eid].ToMap()); err != nil {
				return SyncResult{}, err
			}
			pushedEvents++
		}
	}

	pushedSummaries := 0
	for _, sid := range sortedKeys(localRoom.Summaries) {
		target := filepath.Join(remoteSummariesDir, sid+".json")
		if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
			if err := atomicWriteJSON(target, localRoom.Summaries[sid].ToMap()); err != nil {
				return SyncResult{}, err
			}
			pushedSummaries++
		}
	}

	return SyncResult{
		RoomID:            rid,
		Transport:         "dir",
		PulledEvents:      pulledEvents,
		PushedEvents:      pushedEvents,
		PulledSummaries:   pulledSummaries,
		PushedSummaries:   pushedSummaries,
		RejectedEvents:    len(sortedDiffKeys(localRoom.Rejected, beforeRejEv)),
		RejectedSummaries: len(sortedDiffKeys(localRoom.RejectedSummaries, beforeRejSum)),
		QuarantinedEvents: len(localRoom.Quarantine),
		Digest:            localRoom.Digest(),
		Heads:             localRoom.Heads(),
	}, nil
}

func mapKeysSet[V any](m map[string]V) map[string]struct{} {
	out := make(map[string]struct{}, len(m))
	for k := range m {
		out[k] = struct{}{}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedDiffKeys[V any](cur map[string]V, before map[string]struct{}) []string {
	var out []string
	for k := range cur {
		if _, ok := before[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func cleanGitEnv(ceilingDir string) []string {
	base := os.Environ()
	env := make([]string, 0, len(base)+3)
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GIT_ALLOW_PROTOCOL=https:http:ssh:git:file")
	env = append(env, "GIT_TERMINAL_PROMPT=0")
	if ceilingDir != "" {
		if abs, err := filepath.Abs(ceilingDir); err == nil {
			env = append(env, "GIT_CEILING_DIRECTORIES="+resolveExistingPrefix(abs))
		}
	}
	return env
}

type gitOutput struct {
	stdout string
	stderr string
	code   int
}

const gitLoginHelper = `!f() { test "$1" = get || return 0; ` +
	`printf "username=%s\npassword=%s\n" "$WILLOW_GIT_USER" "$WILLOW_GIT_PASSWORD"; }; f`

var percentByte = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)

func percentDecode(s string) string {
	return percentByte.ReplaceAllStringFunc(s, func(m string) string {
		b, _ := hex.DecodeString(m[1:])
		return string(b)
	})
}

// splitGitLogin takes the login out of a git address. It returns the clean
// address, and what to add to git's environment.
//
// Git repeats its remote's address on the command line of the programs it
// starts, and any user of the machine can read a command line. The login goes
// through the environment, and only to the host that the address names.
func splitGitLogin(remote string) (string, []string, error) {
	scheme, rest, isURL := strings.Cut(remote, "://")
	authority, path, hasPath := strings.Cut(rest, "/")
	at := strings.LastIndex(authority, "@")
	if !isURL || at < 0 {
		return remote, nil, nil
	}
	user, password, hasPassword := strings.Cut(authority[:at], ":")
	host := authority[at+1:]
	if hasPath {
		path = "/" + path
	}
	if s := strings.ToLower(scheme); s != "http" && s != "https" {
		// ssh takes no password from an address.
		return scheme + "://" + user + "@" + host + path, nil, nil
	}
	user, password = percentDecode(user), percentDecode(password)
	if strings.ContainsFunc(user+password, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return "", nil, roomErrCoded("invalid_remote", "", "%s", badAddress)
	}
	base := scheme + "://" + host
	if !hasPassword {
		return base + path, []string{
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=credential." + base + ".username",
			"GIT_CONFIG_VALUE_0=" + user,
		}, nil
	}
	return base + path, []string{
		"GIT_CONFIG_COUNT=2",
		// An empty helper drops the ones from the person's own git settings.
		"GIT_CONFIG_KEY_0=credential." + base + ".helper",
		"GIT_CONFIG_VALUE_0=",
		"GIT_CONFIG_KEY_1=credential." + base + ".helper",
		"GIT_CONFIG_VALUE_1=" + gitLoginHelper,
		"WILLOW_GIT_USER=" + user,
		"WILLOW_GIT_PASSWORD=" + password,
	}, nil
}

func runGit(cwd string, args []string, ceilingDir string, login ...string) (gitOutput, error) {
	fullArgs := make([]string, 0, len(args)+2)
	if cwd != "" {
		fullArgs = append(fullArgs, "-C", cwd)
	}
	fullArgs = append(fullArgs, args...)
	cmd := exec.Command("git", fullArgs...)
	cmd.Env = append(cleanGitEnv(ceilingDir), login...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	res := gitOutput{stdout: outBuf.String(), stderr: errBuf.String()}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.code = exitErr.ExitCode()
		} else {
			res.code = -1
		}
		return res, err
	}
	return res, nil
}

func gitIdentityArgs(cacheDir, ceilingDir string) []string {
	nameRes, nameErr := runGit(cacheDir, []string{"config", "user.name"}, ceilingDir)
	emailRes, emailErr := runGit(cacheDir, []string{"config", "user.email"}, ceilingDir)
	var args []string
	if nameErr != nil || strings.TrimSpace(nameRes.stdout) == "" {
		args = append(args, "-c", "user.name=openDaisugi Room")
	}
	if emailErr != nil || strings.TrimSpace(emailRes.stdout) == "" {
		args = append(args, "-c", "user.email=room@opendaisugi.local")
	}
	return args
}

// SyncGit syncs a Willow room over any Git remote.
func SyncGit(localRoomDir, repoURLOrPath, branch string, maxPushRetries int) (SyncResult, error) {
	localAbs, err := filepath.Abs(localRoomDir)
	if err != nil {
		return SyncResult{}, roomErr("resolve local room dir: %v", err)
	}
	localPath := resolveExistingPrefix(localAbs)
	rid, err := readRoomID(localPath)
	if err != nil {
		return SyncResult{}, err
	}
	remote, err := validateGitURL(repoURLOrPath)
	if err != nil {
		return SyncResult{}, err
	}
	remote, login, err := splitGitLogin(remote)
	if err != nil {
		return SyncResult{}, err
	}
	if branch == "" {
		branch = "main"
	}
	br, err := validateBranch(branch)
	if err != nil {
		return SyncResult{}, err
	}
	if maxPushRetries <= 0 {
		maxPushRetries = 4
	}

	cacheDir := filepath.Join(localPath, ".sync-git")
	ceiling := localPath

	if _, err := os.Stat(filepath.Join(cacheDir, ".git")); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(cacheDir, 0o700); err != nil {
			return SyncResult{}, roomErr("mkdir git cache: %v", err)
		}
		cloneRes, cloneErr := runGit("", []string{"clone", "--origin", "origin", "--", remote, cacheDir}, "", login...)
		if cloneErr != nil {
			msg := strings.TrimSpace(cloneRes.stderr)
			if msg == "" {
				msg = strings.TrimSpace(cloneRes.stdout)
			}
			if msg == "" {
				msg = cloneErr.Error()
			}
			return SyncResult{}, roomErr("git clone failed: %s", msg)
		}
	} else {
		if setRes, setErr := runGit(cacheDir, []string{"remote", "set-url", "origin", "--", remote}, ceiling); setErr != nil {
			return SyncResult{}, roomErr("git remote set-url failed: %s", strings.TrimSpace(setRes.stderr))
		}
	}

	checkoutRemoteOrOrphan := func() error {
		_, _ = runGit(cacheDir, []string{"fetch", "origin", "--", br}, ceiling, login...)
		ref := "refs/remotes/origin/" + br
		if _, verifyErr := runGit(cacheDir, []string{"rev-parse", "--verify", ref}, ceiling); verifyErr == nil {
			if coRes, coErr := runGit(cacheDir, []string{"checkout", "-B", br, ref}, ceiling); coErr != nil {
				return roomErr("git checkout failed: %s", strings.TrimSpace(coRes.stderr))
			}
			return nil
		}
		if symRes, symErr := runGit(cacheDir, []string{"symbolic-ref", "HEAD", "refs/heads/" + br}, ceiling); symErr != nil {
			return roomErr("git symbolic-ref failed: %s", strings.TrimSpace(symRes.stderr))
		}
		return nil
	}

	if err := checkoutRemoteOrOrphan(); err != nil {
		return SyncResult{}, err
	}

	var (
		totalPulledEv  int
		totalPushedEv  int
		totalPulledSum int
		totalPushedSum int
		totalRejEv     int
		totalRejSum    int
		lastRes        *SyncResult
	)

	for attempt := 0; attempt < maxPushRetries; attempt++ {
		gitRoomPath := filepath.Join(cacheDir, "rooms", rid)
		res, err := SyncDir(localPath, gitRoomPath)
		if err != nil {
			return SyncResult{}, err
		}
		resCopy := res
		lastRes = &resCopy
		totalPulledEv += res.PulledEvents
		totalPushedEv += res.PushedEvents
		totalPulledSum += res.PulledSummaries
		totalPushedSum += res.PushedSummaries
		totalRejEv += res.RejectedEvents
		totalRejSum += res.RejectedSummaries

		relRoom := "rooms/" + rid
		if addRes, addErr := runGit(cacheDir, []string{"add", "--", relRoom}, ceiling); addErr != nil {
			return SyncResult{}, roomErr("git add failed: %s", strings.TrimSpace(addRes.stderr))
		}
		statusRes, statusErr := runGit(cacheDir, []string{"status", "--porcelain", "--", relRoom}, ceiling)
		if statusErr != nil {
			return SyncResult{}, roomErr("git status failed: %s", strings.TrimSpace(statusRes.stderr))
		}
		if strings.TrimSpace(statusRes.stdout) == "" {
			break
		}

		idArgs := gitIdentityArgs(cacheDir, ceiling)
		msg := fmt.Sprintf("willow(%s): sync %d event(s), %d summary(s)", rid, res.PushedEvents, res.PushedSummaries)
		commitArgs := append(idArgs, "commit", "-m", msg)
		commitRes, commitErr := runGit(cacheDir, commitArgs, ceiling)
		if commitErr != nil {
			errMsg := strings.TrimSpace(commitRes.stderr)
			if errMsg == "" {
				errMsg = strings.TrimSpace(commitRes.stdout)
			}
			return SyncResult{}, roomErr("git commit failed: %s", errMsg)
		}

		pushRes, pushErr := runGit(cacheDir, []string{"push", "origin", "HEAD:refs/heads/" + br}, ceiling, login...)
		if pushErr == nil {
			break
		}
		if attempt+1 >= maxPushRetries {
			errMsg := strings.TrimSpace(pushRes.stderr)
			if errMsg == "" {
				errMsg = strings.TrimSpace(pushRes.stdout)
			}
			return SyncResult{}, roomErr("git push failed after %d attempts: %s", maxPushRetries, errMsg)
		}
		if err := checkoutRemoteOrOrphan(); err != nil {
			return SyncResult{}, err
		}
	}

	finalRoom, err := LoadRoom(localPath)
	if err != nil {
		return SyncResult{}, err
	}
	quarantined := len(finalRoom.Quarantine)
	if lastRes != nil {
		quarantined = lastRes.QuarantinedEvents
	}
	return SyncResult{
		RoomID:            rid,
		Transport:         "git",
		PulledEvents:      totalPulledEv,
		PushedEvents:      totalPushedEv,
		PulledSummaries:   totalPulledSum,
		PushedSummaries:   totalPushedSum,
		RejectedEvents:    totalRejEv,
		RejectedSummaries: totalRejSum,
		QuarantinedEvents: quarantined,
		Digest:            finalRoom.Digest(),
		Heads:             finalRoom.Heads(),
	}, nil
}

// ParseSSHTarget parses and strictly validates a [user@]host:/remote/path SSH target.
func ParseSSHTarget(sshTarget string) (string, string, error) {
	if !strings.Contains(sshTarget, ":") {
		return "", "", roomErrCoded("invalid_remote", "", "invalid SSH target: expected [user@]host:/path")
	}
	if strings.ContainsAny(sshTarget, "\n\r\x00") {
		return "", "", roomErrCoded("invalid_remote", "", "invalid SSH target: control characters are not allowed")
	}
	if err := checkRemoteAddress(sshTarget); err != nil {
		return "", "", err
	}
	hostSpec, remotePath, _ := strings.Cut(sshTarget, ":")
	if !sshHostRe.MatchString(hostSpec) {
		return "", "", roomErrCoded("invalid_remote", "", "invalid SSH host")
	}
	if remotePath == "" || strings.HasPrefix(remotePath, "-") {
		return "", "", roomErrCoded("invalid_remote", "", "invalid SSH remote path")
	}
	for _, part := range strings.Split(remotePath, "/") {
		if part == ".." {
			return "", "", roomErrCoded("invalid_remote", "", "invalid SSH remote path: '..' is not allowed")
		}
	}
	return hostSpec, remotePath, nil
}

func shlexQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '@' || c == '%' || c == '+' || c == '=' || c == ':' || c == ',' || c == '.' || c == '/' || c == '-') {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func runCommandCapture(argv []string) (string, string, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

// SyncSSH syncs a Willow room over SSH + rsync with full BFT validation on ingest.
func SyncSSH(localRoomDir, sshTarget string) (SyncResult, error) {
	localAbs, err := filepath.Abs(localRoomDir)
	if err != nil {
		return SyncResult{}, roomErr("resolve local room dir: %v", err)
	}
	localPath := resolveExistingPrefix(localAbs)
	rid, err := readRoomID(localPath)
	if err != nil {
		return SyncResult{}, err
	}
	hostSpec, remotePath, err := ParseSSHTarget(sshTarget)
	if err != nil {
		return SyncResult{}, err
	}
	base := strings.TrimRight(remotePath, "/") + "/rooms/" + rid
	mkdirCmd := []string{"ssh", "-o", "BatchMode=yes", "--", hostSpec, fmt.Sprintf("mkdir -p -- %s %s", shlexQuote(base+"/events"), shlexQuote(base+"/summaries"))}
	if out, errOut, err := runCommandCapture(mkdirCmd); err != nil {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = strings.TrimSpace(out)
		}
		if msg == "" {
			msg = err.Error()
		}
		return SyncResult{}, roomErr("ssh mkdir failed: %s", msg)
	}

	staging, err := os.MkdirTemp("", "daisugi-room-ssh-*")
	if err != nil {
		return SyncResult{}, roomErr("create staging dir: %v", err)
	}
	defer os.RemoveAll(staging)

	pullCmd := []string{"rsync", "-az", "-e", "ssh -o BatchMode=yes", "--", fmt.Sprintf("%s:%s/", hostSpec, base), strings.TrimRight(staging, "/") + "/"}
	if out, errOut, err := runCommandCapture(pullCmd); err != nil {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = strings.TrimSpace(out)
		}
		if msg == "" {
			msg = err.Error()
		}
		return SyncResult{}, roomErr("rsync pull failed: %s", msg)
	}

	res, err := SyncDir(localPath, staging)
	if err != nil {
		return SyncResult{}, err
	}

	pushCmd := []string{
		"rsync", "-az", "-e", "ssh -o BatchMode=yes",
		"--include=room.json", "--include=events/", "--include=events/*.json",
		"--include=summaries/", "--include=summaries/*.json", "--exclude=*", "--",
		strings.TrimRight(localPath, "/") + "/", fmt.Sprintf("%s:%s/", hostSpec, base),
	}
	if out, errOut, err := runCommandCapture(pushCmd); err != nil {
		msg := strings.TrimSpace(errOut)
		if msg == "" {
			msg = strings.TrimSpace(out)
		}
		if msg == "" {
			msg = err.Error()
		}
		return SyncResult{}, roomErr("rsync push failed: %s", msg)
	}

	res.Transport = "ssh"
	return res, nil
}

func validateHTTPURL(baseURL string) (string, error) {
	if strings.ContainsAny(baseURL, "\n\r\x00") {
		return "", roomErrCoded("invalid_remote", "", "HTTP URL must not contain control characters")
	}
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return "", roomErrCoded("invalid_remote", "", "HTTP URL must be non-empty")
	}
	if err := checkRemoteAddress(trimmed); err != nil {
		return "", err
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		// Its text can quote the address.
		return "", roomErrCoded("invalid_remote", "", "%s", badAddress)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", roomErrCoded("invalid_remote", "", "invalid HTTP URL: expected http:// or https:// host:port")
	}
	return strings.TrimRight(trimmed, "/"), nil
}

func httpRequestJSONStatus(client *http.Client, targetURL, method string, payload any, token string) (int, map[string]any, error) {
	var bodyReader io.Reader
	if payload != nil {
		canon, err := CanonicalJSON(payload)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = strings.NewReader(canon)
	}
	req, err := http.NewRequest(method, targetURL, bodyReader)
	if err != nil {
		return 0, nil, roomErr("build HTTP request: %v", err)
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, roomErr("HTTP connection error for %s: %v", targetURL, err)
	}
	defer resp.Body.Close()

	limited := io.LimitReader(resp.Body, MaxHTTPBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return resp.StatusCode, nil, roomErr("read HTTP response from %s: %v", targetURL, err)
	}
	if len(raw) > MaxHTTPBodyBytes {
		return resp.StatusCode, nil, roomErrCoded("payload_too_large", "", "HTTP response exceeded 16 MiB size cap")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return resp.StatusCode, map[string]any{}, nil
	}
	decoded, err := decodeJSONUseNumber(trimmed)
	if err != nil {
		if resp.StatusCode >= 400 {
			snippet := trimmed
			if len(snippet) > 4096 {
				snippet = snippet[:4096]
			}
			return resp.StatusCode, map[string]any{"ok": false, "error": string(snippet)}, nil
		}
		return resp.StatusCode, nil, roomErr("invalid JSON response from %s: %v", targetURL, err)
	}
	obj, ok := decoded.(map[string]any)
	if !ok {
		return resp.StatusCode, nil, roomErr("invalid JSON response from %s: expected JSON object", targetURL)
	}
	return resp.StatusCode, obj, nil
}

func raiseForHTTPError(targetURL string, status int, doc map[string]any) error {
	msg := ""
	if e, ok := doc["error"]; ok && e != nil {
		msg = fmt.Sprint(e)
	}
	if msg == "" {
		if canon, err := CanonicalJSON(doc); err == nil {
			msg = canon
		}
	}
	code := fmt.Sprintf("http_%d", status)
	if c, ok := doc["code"].(string); ok && c != "" {
		code = c
	}
	hint, _ := doc["hint"].(string)
	return roomErrCoded(code, hint, "HTTP %d from %s: %s", status, targetURL, msg)
}

// NewPersistentHTTPClient returns an HTTP/1.1 keep-alive client tuned for room sync.
func NewPersistentHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   timeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     60 * time.Second,
		DisableKeepAlives:   false,
		DisableCompression:  true,
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}

// SyncHTTP syncs a Willow room with a self-hosted daisugi willow serve relay.
func SyncHTTP(localRoomDir, httpURL, token string, timeout time.Duration) (SyncResult, error) {
	client := NewPersistentHTTPClient(timeout)
	if tr, ok := client.Transport.(*http.Transport); ok {
		defer tr.CloseIdleConnections()
	}
	return SyncHTTPWithClient(client, localRoomDir, httpURL, token)
}

// SyncHTTPWithClient performs HTTP room sync reusing a caller-managed http.Client.
func SyncHTTPWithClient(client *http.Client, localRoomDir, httpURL, token string) (SyncResult, error) {
	localAbs, err := filepath.Abs(localRoomDir)
	if err != nil {
		return SyncResult{}, roomErr("resolve local room dir: %v", err)
	}
	localPath := resolveExistingPrefix(localAbs)
	localRoom, err := LoadRoom(localPath)
	if err != nil {
		return SyncResult{}, err
	}
	rid := localRoom.RoomID
	base, err := validateHTTPURL(httpURL)
	if err != nil {
		return SyncResult{}, err
	}
	if client == nil {
		client = NewPersistentHTTPClient(15 * time.Second)
	}

	beforeEvents := mapKeysSet(localRoom.Delivered)
	beforeSummaries := mapKeysSet(localRoom.Summaries)
	beforeRejEv := mapKeysSet(localRoom.Rejected)
	beforeRejSum := mapKeysSet(localRoom.RejectedSummaries)

	status, manifest, err := httpRequestJSONStatus(client, base+"/manifest", http.MethodGet, nil, token)
	if err != nil {
		return SyncResult{}, err
	}
	if status == http.StatusOK {
		if remoteRID, ok := manifest["room_id"]; ok && remoteRID != nil {
			if rs, ok := remoteRID.(string); !ok || rs != rid {
				return SyncResult{}, roomErrCoded("room_mismatch", "", "remote room_id %v does not match local %q", remoteRID, rid)
			}
		}
		if remoteDigest, ok := manifest["digest"].(string); ok && remoteDigest == localRoom.Digest() {
			return SyncResult{
				RoomID:            rid,
				Transport:         "http",
				QuarantinedEvents: len(localRoom.Quarantine),
				Digest:            localRoom.Digest(),
				Heads:             localRoom.Heads(),
			}, nil
		}

		rawEids, ok1 := manifest["event_ids"].([]any)
		rawSids, ok2 := manifest["summary_ids"].([]any)
		if manifest["event_ids"] == nil {
			rawEids, ok1 = []any{}, true
		}
		if manifest["summary_ids"] == nil {
			rawSids, ok2 = []any{}, true
		}
		if !ok1 || !ok2 {
			return SyncResult{}, roomErr("remote /manifest must contain list fields 'event_ids' and 'summary_ids'")
		}
		remoteEids := make(map[string]struct{}, len(rawEids))
		for _, x := range rawEids {
			remoteEids[fmt.Sprint(x)] = struct{}{}
		}
		remoteSids := make(map[string]struct{}, len(rawSids))
		for _, x := range rawSids {
			remoteSids[fmt.Sprint(x)] = struct{}{}
		}

		toPushEvents := make([]map[string]any, 0)
		for _, ev := range localRoom.OrderedEvents() {
			if _, exists := remoteEids[ev.EventID]; !exists {
				toPushEvents = append(toPushEvents, ev.ToMap())
			}
		}
		toPushSummaries := make([]map[string]any, 0)
		for _, sid := range sortedKeys(localRoom.Summaries) {
			if _, exists := remoteSids[sid]; !exists {
				toPushSummaries = append(toPushSummaries, localRoom.Summaries[sid].ToMap())
			}
		}

		syncReq := map[string]any{
			"have_events":    sortedKeys(localRoom.Delivered),
			"have_summaries": sortedKeys(localRoom.Summaries),
			"events":         toPushEvents,
			"summaries":      toPushSummaries,
		}
		syncStatus, syncResp, err := httpRequestJSONStatus(client, base+"/sync", http.MethodPost, syncReq, token)
		if err != nil {
			return SyncResult{}, err
		}
		if syncStatus != http.StatusOK {
			return SyncResult{}, raiseForHTTPError(base+"/sync", syncStatus, syncResp)
		}

		missingEv, okEv := syncResp["missing_events"].([]any)
		missingSum, okSum := syncResp["missing_summaries"].([]any)
		if syncResp["missing_events"] == nil {
			missingEv, okEv = []any{}, true
		}
		if syncResp["missing_summaries"] == nil {
			missingSum, okSum = []any{}, true
		}
		if !okEv || !okSum {
			return SyncResult{}, roomErr("remote /sync response must contain 'missing_events' and 'missing_summaries'")
		}

		for _, item := range missingEv {
			localRoom.IngestRawEvent(item, "")
		}
		pulledEvents := 0
		for _, eid := range sortedDiffKeys(localRoom.Delivered, beforeEvents) {
			if _, err := PersistEvent(localPath, localRoom.Delivered[eid]); err != nil {
				return SyncResult{}, err
			}
			pulledEvents++
		}

		for _, item := range missingSum {
			localRoom.IngestRawSummary(item, "")
		}
		pulledSummaries := 0
		for _, sid := range sortedDiffKeys(localRoom.Summaries, beforeSummaries) {
			if _, err := PersistSummary(localPath, localRoom.Summaries[sid]); err != nil {
				return SyncResult{}, err
			}
			pulledSummaries++
		}

		pushedEvents := len(toPushEvents)
		if v, exists := syncResp["accepted_events"]; exists && v != nil {
			if n, nerr := extractNonNegInt(v, "accepted_events"); nerr == nil {
				pushedEvents = int(n)
			}
		}
		pushedSummaries := len(toPushSummaries)
		if v, exists := syncResp["accepted_summaries"]; exists && v != nil {
			if n, nerr := extractNonNegInt(v, "accepted_summaries"); nerr == nil {
				pushedSummaries = int(n)
			}
		}

		return SyncResult{
			RoomID:            rid,
			Transport:         "http",
			PulledEvents:      pulledEvents,
			PushedEvents:      pushedEvents,
			PulledSummaries:   pulledSummaries,
			PushedSummaries:   pushedSummaries,
			RejectedEvents:    len(sortedDiffKeys(localRoom.Rejected, beforeRejEv)),
			RejectedSummaries: len(sortedDiffKeys(localRoom.RejectedSummaries, beforeRejSum)),
			QuarantinedEvents: len(localRoom.Quarantine),
			Digest:            localRoom.Digest(),
			Heads:             localRoom.Heads(),
		}, nil
	}

	if status != http.StatusNotFound {
		return SyncResult{}, raiseForHTTPError(base+"/manifest", status, manifest)
	}

	evStatus, remoteDoc, err := httpRequestJSONStatus(client, base+"/events", http.MethodGet, nil, token)
	if err != nil {
		return SyncResult{}, err
	}
	if evStatus != http.StatusOK {
		return SyncResult{}, raiseForHTTPError(base+"/events", evStatus, remoteDoc)
	}
	if remoteRID, ok := remoteDoc["room_id"]; ok && remoteRID != nil {
		if rs, ok := remoteRID.(string); !ok || rs != rid {
			return SyncResult{}, roomErrCoded("room_mismatch", "", "remote room_id %v does not match local %q", remoteRID, rid)
		}
	}

	var remoteEventsRaw []any
	if rawEv, exists := remoteDoc["events"]; exists && rawEv != nil {
		list, ok := rawEv.([]any)
		if !ok {
			return SyncResult{}, roomErr("remote /events must contain list fields 'events' and 'summaries'")
		}
		remoteEventsRaw = list
	}
	var remoteSummariesRaw []any
	if rawSum, exists := remoteDoc["summaries"]; exists && rawSum != nil {
		list, ok := rawSum.([]any)
		if !ok {
			return SyncResult{}, roomErr("remote /events must contain list fields 'events' and 'summaries'")
		}
		remoteSummariesRaw = list
	}

	remoteEventIDs := make(map[string]struct{}, len(remoteEventsRaw))
	for _, item := range remoteEventsRaw {
		if m, ok := item.(map[string]any); ok {
			if eid, ok := m["event_id"].(string); ok {
				remoteEventIDs[eid] = struct{}{}
			}
		}
		localRoom.IngestRawEvent(item, "")
	}

	pulledEvents := 0
	for _, eid := range sortedDiffKeys(localRoom.Delivered, beforeEvents) {
		if _, err := PersistEvent(localPath, localRoom.Delivered[eid]); err != nil {
			return SyncResult{}, err
		}
		pulledEvents++
	}

	remoteSummaryIDs := make(map[string]struct{}, len(remoteSummariesRaw))
	for _, item := range remoteSummariesRaw {
		if m, ok := item.(map[string]any); ok {
			if sid, ok := m["summary_id"].(string); ok {
				remoteSummaryIDs[sid] = struct{}{}
			}
		}
		localRoom.IngestRawSummary(item, "")
	}

	pulledSummaries := 0
	for _, sid := range sortedDiffKeys(localRoom.Summaries, beforeSummaries) {
		if _, err := PersistSummary(localPath, localRoom.Summaries[sid]); err != nil {
			return SyncResult{}, err
		}
		pulledSummaries++
	}

	pushedEvents := 0
	for _, ev := range localRoom.OrderedEvents() {
		if _, exists := remoteEventIDs[ev.EventID]; exists {
			continue
		}
		pStatus, pDoc, err := httpRequestJSONStatus(client, base+"/events", http.MethodPost, ev.ToMap(), token)
		if err != nil {
			return SyncResult{}, err
		}
		if pStatus != http.StatusOK {
			return SyncResult{}, raiseForHTTPError(base+"/events", pStatus, pDoc)
		}
		pushedEvents++
	}

	pushedSummaries := 0
	for _, sid := range sortedKeys(localRoom.Summaries) {
		if _, exists := remoteSummaryIDs[sid]; exists {
			continue
		}
		pStatus, pDoc, err := httpRequestJSONStatus(client, base+"/events", http.MethodPost, localRoom.Summaries[sid].ToMap(), token)
		if err != nil {
			return SyncResult{}, err
		}
		if pStatus != http.StatusOK {
			return SyncResult{}, raiseForHTTPError(base+"/events", pStatus, pDoc)
		}
		pushedSummaries++
	}

	return SyncResult{
		RoomID:            rid,
		Transport:         "http",
		PulledEvents:      pulledEvents,
		PushedEvents:      pushedEvents,
		PulledSummaries:   pulledSummaries,
		PushedSummaries:   pushedSummaries,
		RejectedEvents:    len(sortedDiffKeys(localRoom.Rejected, beforeRejEv)),
		RejectedSummaries: len(sortedDiffKeys(localRoom.RejectedSummaries, beforeRejSum)),
		QuarantinedEvents: len(localRoom.Quarantine),
		Digest:            localRoom.Digest(),
		Heads:             localRoom.Heads(),
	}, nil
}

// SyncWithRemote dispatches room sync using a validated RemoteConfig.
func SyncWithRemote(localRoomDir string, remote RemoteConfig, timeout time.Duration) (SyncResult, error) {
	cfg, err := ValidateRemoteConfig(remote.Transport, remote.Target, remote.Branch, remote.AuthToken)
	if err != nil {
		return SyncResult{}, err
	}
	switch cfg.Transport {
	case "git":
		br := cfg.Branch
		if br == "" {
			br = "main"
		}
		return SyncGit(localRoomDir, cfg.Target, br, 4)
	case "ssh":
		return SyncSSH(localRoomDir, cfg.Target)
	case "dir":
		return SyncDir(localRoomDir, cfg.Target)
	default:
		return SyncHTTP(localRoomDir, cfg.Target, cfg.AuthToken, timeout)
	}
}

// JoinRoom initializes a room from a willow:// invite URI, saves its default
// remote into room.json, and syncs it immediately.
func JoinRoom(uri, root string, timeout time.Duration, getenv func(string) string, home string) (string, SyncResult, *WillowRoom, error) {
	parsed, err := ParseInviteURI(uri)
	if err != nil {
		return "", SyncResult{}, nil, err
	}
	rdir, err := InitRoom(parsed.RoomID, root, nil, getenv, home)
	if err != nil {
		return "", SyncResult{}, nil, err
	}
	remoteCfg, err := SaveRoomRemote(rdir, parsed.Transport, parsed.Target, parsed.Branch, parsed.AuthToken)
	if err != nil {
		return "", SyncResult{}, nil, err
	}
	res, err := SyncWithRemote(rdir, remoteCfg, timeout)
	if err != nil {
		return "", SyncResult{}, nil, err
	}
	rm, err := LoadRoom(rdir)
	if err != nil {
		return "", SyncResult{}, nil, err
	}
	return rdir, res, rm, nil
}
