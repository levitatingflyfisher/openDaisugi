package sprig

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const mcpHTTPProtocolVersion = "2025-03-26"

var mcpEnvRefRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expandMCPHeaderValue resolves ${ENV_VAR} placeholders in a header value
// without logging secrets, returning the expanded string and any referenced
// env variable names so sprig can scrub them from child processes.
func expandMCPHeaderValue(raw string, getenv func(string) string) (string, []string) {
	if getenv == nil {
		getenv = os.Getenv
	}
	var refs []string
	seen := map[string]bool{}
	expanded := mcpEnvRefRe.ReplaceAllStringFunc(raw, func(match string) string {
		sub := mcpEnvRefRe.FindStringSubmatch(match)
		if len(sub) != 2 {
			return match
		}
		name := sub[1]
		if !seen[name] {
			seen[name] = true
			refs = append(refs, name)
		}
		return getenv(name)
	})
	sort.Strings(refs)
	return expanded, refs
}

func validateMCPHTTPURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("invalid url: %v", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("url scheme %q not allowed; want http or https", u.Scheme)
	}
	if u.Host == "" {
		return "", errors.New("url is missing host")
	}
	return u.String(), nil
}

// mcpHTTPServer speaks the MCP Streamable HTTP transport: JSON-RPC 2.0 over
// HTTP POST supporting both application/json and text/event-stream responses,
// with Mcp-Session-Id propagation and HTTP DELETE on close.
type mcpHTTPServer struct {
	name     string
	endpoint string
	headers  map[string]string
	secrets  []string
	client   *http.Client

	mu              sync.Mutex
	sessionID       string
	protocolVersion string
	next            int
	closed          bool
}

func startMCPHTTPServer(spec MCPServerSpec) (*mcpHTTPServer, error) {
	endpoint, err := validateMCPHTTPURL(spec.URL)
	if err != nil {
		return nil, err
	}
	hdrs := make(map[string]string, len(spec.Headers))
	var secrets []string
	for k, v := range spec.Headers {
		if KeyHasControl(k) || KeyHasControl(v) {
			return nil, fmt.Errorf("header %q contains a control character", k)
		}
		hdrs[k] = v
		low := strings.ToLower(k)
		if strings.Contains(low, "auth") || strings.Contains(low, "token") || strings.Contains(low, "key") || strings.Contains(low, "secret") {
			if strings.TrimSpace(v) != "" {
				secrets = append(secrets, v)
				if _, tok, ok := strings.Cut(strings.TrimSpace(v), " "); ok && strings.TrimSpace(tok) != "" {
					secrets = append(secrets, strings.TrimSpace(tok))
				}
			}
		}
	}
	return &mcpHTTPServer{
		name:            spec.Name,
		endpoint:        endpoint,
		headers:         hdrs,
		secrets:         secrets,
		client:          &http.Client{},
		protocolVersion: mcpHTTPProtocolVersion,
	}, nil
}

func (s *mcpHTTPServer) redactSecrets(text string) string {
	out := text
	for _, sec := range s.secrets {
		out = Redact(out, sec)
	}
	return out
}

func (s *mcpHTTPServer) applyHeaders(req *http.Request) {
	// Apply user headers in deterministic sorted order first.
	keys := make([]string, 0, len(s.headers))
	for k := range s.headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		req.Header.Set(k, s.headers[k])
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	s.mu.Lock()
	sid := s.sessionID
	ver := s.protocolVersion
	s.mu.Unlock()
	if sid != "" {
		req.Header.Set("Mcp-Session-Id", sid)
	}
	if ver != "" {
		req.Header.Set("MCP-Protocol-Version", ver)
	}
}

func (s *mcpHTTPServer) captureSession(resp *http.Response) {
	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		s.mu.Lock()
		s.sessionID = sid
		s.mu.Unlock()
	}
}

func (s *mcpHTTPServer) notify(method string, params any) error {
	payload := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		payload["params"] = params
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), mcpCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	s.applyHeaders(req)
	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("the server gave no answer in 30 s")
		}
		return errors.New(s.redactSecrets(err.Error()))
	}
	defer resp.Body.Close()
	s.captureSession(resp)
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d on notification %s", resp.StatusCode, method)
	}
	return nil
}

func (s *mcpHTTPServer) request(method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("the server is closed")
	}
	s.next++
	id := s.next
	s.mu.Unlock()

	reqDoc := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	body, err := json.Marshal(reqDoc)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), mcpCallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	s.applyHeaders(req)

	resp, err := s.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errors.New("the server gave no answer in 30 s")
		}
		return nil, errors.New(s.redactSecrets(err.Error()))
	}
	defer resp.Body.Close()
	s.captureSession(resp)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		msg := strings.TrimSpace(s.redactSecrets(string(errBody)))
		if msg != "" {
			return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
		}
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	ct := resp.Header.Get("Content-Type")
	mediaType, _, parseErr := mime.ParseMediaType(ct)
	if parseErr != nil {
		mediaType = strings.TrimSpace(strings.Split(ct, ";")[0])
	}

	var result json.RawMessage
	switch strings.ToLower(mediaType) {
	case "application/json", "":
		raw, err := readBoundedHTTPBody(resp.Body)
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, errors.New("the server gave no answer in 30 s")
			}
			return nil, err
		}
		result, err = decodeMCPJSONRPCResponse(raw, id)
		if err != nil {
			return nil, err
		}
	case "text/event-stream":
		result, err = readMCPSSEStream(resp.Body, id)
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, errors.New("the server gave no answer in 30 s")
			}
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported Content-Type %q", ct)
	}

	if method == "initialize" {
		var initRes struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(result, &initRes) == nil && initRes.ProtocolVersion != "" {
			s.mu.Lock()
			s.protocolVersion = initRes.ProtocolVersion
			s.mu.Unlock()
		}
	}
	return result, nil
}

func (s *mcpHTTPServer) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	sid := s.sessionID
	s.mu.Unlock()

	if sid == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.endpoint, nil)
	if err != nil {
		return
	}
	s.applyHeaders(req)
	resp, err := s.client.Do(req)
	if err == nil && resp != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
	}
}

func readBoundedHTTPBody(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, mcpMaxMessage+1))
	if err != nil {
		return nil, err
	}
	if len(data) > mcpMaxMessage {
		return nil, errors.New("a message is larger than 32 MiB")
	}
	return data, nil
}

type mcpRPCEnvelope struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeMCPJSONRPCResponse(raw []byte, wantID int) (json.RawMessage, error) {
	var m mcpRPCEnvelope
	if err := json.Unmarshal(bytes.TrimSpace(raw), &m); err != nil {
		return nil, errors.New("the server broke the protocol: unreadable JSON-RPC response")
	}
	if len(m.ID) > 0 && string(bytes.TrimSpace(m.ID)) != fmt.Sprint(wantID) {
		return nil, fmt.Errorf("the server broke the protocol: mismatched id %s (want %d)", string(m.ID), wantID)
	}
	if m.Error != nil {
		if m.Error.Message != "" {
			return nil, errors.New(m.Error.Message)
		}
		return nil, fmt.Errorf("JSON-RPC error %d", m.Error.Code)
	}
	return m.Result, nil
}

// readMCPSSEStream parses a Streamable HTTP text/event-stream response,
// skipping SSE comments and JSON-RPC notifications until it receives the
// JSON-RPC response matching wantID, bounded strictly by mcpMaxMessage.
func readMCPSSEStream(r io.Reader, wantID int) (json.RawMessage, error) {
	lr := &io.LimitedReader{R: r, N: mcpMaxMessage + 1}
	br := bufio.NewReaderSize(lr, 64<<10)
	var dataLines []string

	dispatch := func() (json.RawMessage, bool, error) {
		if len(dataLines) == 0 {
			return nil, false, nil
		}
		payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
		if payload == "" {
			return nil, false, nil
		}
		var m mcpRPCEnvelope
		if err := json.Unmarshal([]byte(payload), &m); err != nil {
			return nil, false, nil
		}
		if len(m.ID) == 0 || m.Method != "" {
			return nil, false, nil // server notification or request; skip
		}
		if string(bytes.TrimSpace(m.ID)) != fmt.Sprint(wantID) {
			return nil, false, nil
		}
		if m.Error != nil {
			if m.Error.Message != "" {
				return nil, true, errors.New(m.Error.Message)
			}
			return nil, true, fmt.Errorf("JSON-RPC error %d", m.Error.Code)
		}
		return m.Result, true, nil
	}

	for {
		line, err := readBoundedSSELine(br, lr)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if lr.N <= 0 {
			return nil, errors.New("a message is larger than 32 MiB")
		}
		if errors.Is(err, io.EOF) {
			if len(line) > 0 {
				if v, ok := parseSSEDataField(line); ok {
					dataLines = append(dataLines, v)
				}
			}
			if res, done, derr := dispatch(); done || derr != nil {
				return res, derr
			}
			return nil, errors.New("the server broke the protocol: SSE stream ended without a matching response")
		}
		if line == "" {
			if res, done, derr := dispatch(); done || derr != nil {
				return res, derr
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue // SSE comment
		}
		if v, ok := parseSSEDataField(line); ok {
			dataLines = append(dataLines, v)
		}
	}
}

func readBoundedSSELine(br *bufio.Reader, lr *io.LimitedReader) (string, error) {
	var buf []byte
	for {
		part, err := br.ReadSlice('\n')
		buf = append(buf, part...)
		if len(buf) > mcpMaxMessage || lr.N <= 0 {
			return "", errors.New("a message is larger than 32 MiB")
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		trimmed := strings.TrimRight(string(buf), "\r\n")
		if err != nil {
			return trimmed, err
		}
		return trimmed, nil
	}
}

func parseSSEDataField(line string) (string, bool) {
	if !strings.HasPrefix(line, "data:") {
		return "", false
	}
	v := line[len("data:"):]
	if strings.HasPrefix(v, " ") {
		v = v[1:]
	}
	return v, true
}
