package allotment

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// recordRig is a door with a recorder in front of a stand-in model server
// whose answer the test writes.
type recordRig struct {
	dir  string
	rec  *Recorder
	door *httptest.Server
	got  chan *http.Request
}

func newRecordRig(t *testing.T, ledger DoorLedger, answer http.HandlerFunc) *recordRig {
	t.Helper()
	r := &recordRig{dir: filepath.Join(t.TempDir(), "calls"), got: make(chan *http.Request, 8)}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.got <- q.Clone(q.Context())
		answer(w, q)
	}))
	t.Cleanup(up.Close)
	var d *Door
	var err error
	if ledger == nil {
		d, err = NewRecordDoor("bifrost", up.URL)
	} else {
		d, err = NewDoor(up.URL, ledger)
	}
	if err != nil {
		t.Fatal(err)
	}
	r.rec = NewRecorder(r.dir, func(string) {})
	d.Recorder = r.rec
	r.door = httptest.NewServer(d)
	t.Cleanup(r.door.Close)
	return r
}

func (r *recordRig) post(t *testing.T, path, body string, hdr ...string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", r.door.URL+path, strings.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// records closes the recorder, so every queued line is written, and
// reads the lines of every month file.
func (r *recordRig) records(t *testing.T) ([]CallRecord, string) {
	t.Helper()
	r.door.Close()
	r.rec.Close()
	files, _ := filepath.Glob(filepath.Join(r.dir, "*.jsonl"))
	var out []CallRecord
	var raw strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		raw.Write(b)
		sc := bufio.NewScanner(strings.NewReader(string(b)))
		sc.Buffer(nil, 4<<20)
		for sc.Scan() {
			var c CallRecord
			if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
				t.Fatalf("a line of the record is not JSON: %v: %s", err, sc.Text())
			}
			out = append(out, c)
		}
	}
	return out, raw.String()
}

func runsAll() *fakeDoorLedger {
	return &fakeDoorLedger{runs: map[string]bool{"m": true, "gemma3:4b": true}}
}

func TestTheDoorRecordsAnOllamaStreamJoined(t *testing.T) {
	r := newRecordRig(t, runsAll(), func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		for _, line := range []string{
			`{"model":"m","message":{"role":"assistant","content":"Hel"},"done":false}`,
			`{"model":"m","message":{"role":"assistant","content":"lo","tool_calls":[{"function":{"name":"look","arguments":{"q":"x"}}}]},"done":false}`,
			`{"model":"m","message":{"role":"assistant","content":""},"done":true,"done_reason":"stop","prompt_eval_count":12,"eval_count":3}`,
		} {
			io.WriteString(w, line+"\n")
			w.(http.Flusher).Flush()
		}
	})
	body := `{"model":"m","messages":[{"role":"system","content":"Be brief."},{"role":"user","content":"Say hello to 42"}]}`
	if code, _ := r.post(t, "/api/chat", body, DoorHolderHeader, "pando"); code != 200 {
		t.Fatalf("exit %d", code)
	}
	recs, _ := r.records(t)
	if len(recs) != 1 {
		t.Fatalf("%d records, want 1", len(recs))
	}
	c := recs[0]
	if c.Caller != "pando" || c.Door != "local" || c.Route != "/api/chat" || c.Model != "m" || c.Status != 200 {
		t.Fatalf("the record is %+v", c)
	}
	if c.Output != "Hello" || c.Stop != "stop" || c.TokensIn == nil || *c.TokensIn != 12 || c.TokensOut == nil || *c.TokensOut != 3 {
		t.Fatalf("the output was assembled as %+v", c)
	}
	if len(c.ToolCalls) != 1 || c.ToolCalls[0].Name != "look" || c.ToolCalls[0].Arguments != `{"q":"x"}` {
		t.Fatalf("the tool calls are %+v", c.ToolCalls)
	}
	if string(c.Request) != body {
		t.Fatalf("the request is %s", c.Request)
	}
	if c.Template != TemplateHash([]byte(body)) || len(c.Template) != 16 {
		t.Fatalf("the template hash is %q", c.Template)
	}
	if c.Time == "" || c.Seconds < 0 {
		t.Fatalf("time %q, seconds %v", c.Time, c.Seconds)
	}
}

func TestTheDoorRecordsAnOpenAIStreamWithToolCallsJoined(t *testing.T) {
	r := newRecordRig(t, runsAll(), func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range []string{
			`{"choices":[{"index":0,"delta":{"role":"assistant","content":"Thin"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"king"}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"read","arguments":"{\"pa"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":1}"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":7}}`,
			`[DONE]`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", ev)
			w.(http.Flusher).Flush()
		}
	})
	r.post(t, "/v1/chat/completions", `{"model":"gemma3:4b","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	recs, _ := r.records(t)
	if len(recs) != 1 {
		t.Fatalf("%d records", len(recs))
	}
	c := recs[0]
	if c.Caller != "door" || c.Output != "Thinking" || c.Stop != "tool_calls" || *c.TokensIn != 20 || *c.TokensOut != 7 {
		t.Fatalf("the record is %+v", c)
	}
	if len(c.ToolCalls) != 1 || c.ToolCalls[0].Name != "read" || c.ToolCalls[0].Arguments != `{"path":1}` {
		t.Fatalf("the tool calls are %+v", c.ToolCalls)
	}
}

func TestTheDoorRecordsAnAnswerThatIsNotStreamed(t *testing.T) {
	r := newRecordRig(t, runsAll(), func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Pretty-printed, as some servers answer.
		io.WriteString(w, "{\n  \"choices\": [{\"message\": {\"content\": \"Fine.\"}, \"finish_reason\": \"stop\"}],\n  \"usage\": {\"prompt_tokens\": 5, \"completion_tokens\": 2}\n}\n")
	})
	r.post(t, "/v1/chat/completions", `{"model":"m","messages":[{"role":"user","content":"How are you?"}]}`)
	recs, _ := r.records(t)
	if len(recs) != 1 || recs[0].Output != "Fine." || recs[0].Stop != "stop" || *recs[0].TokensOut != 2 {
		t.Fatalf("the records are %+v", recs)
	}
}

func TestTheDoorRecordsTheResponsesWire(t *testing.T) {
	r := newRecordRig(t, runsAll(), func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range []string{
			`{"type":"response.output_text.delta","delta":"Ye"}`,
			`{"type":"response.output_text.delta","delta":"s"}`,
			`{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"Yes"}]},{"type":"function_call","name":"f","arguments":"{}"}],"usage":{"input_tokens":9,"output_tokens":1}}}`,
		} {
			fmt.Fprintf(w, "event: x\ndata: %s\n\n", ev)
		}
	})
	r.post(t, "/v1/responses", `{"model":"m","instructions":"Answer yes.","input":"Is it 3?","stream":true}`)
	recs, _ := r.records(t)
	c := recs[0]
	if c.Output != "Yes" || c.Stop != "completed" || *c.TokensIn != 9 || len(c.ToolCalls) != 1 || c.ToolCalls[0].Name != "f" {
		t.Fatalf("the record is %+v", c)
	}
}

// The first chunk of a stream reaches the caller before the model server
// has written the last: the record does not hold the stream back.
func TestTheRecordingDoorStillStreamsTokenByToken(t *testing.T) {
	release := make(chan struct{})
	r := newRecordRig(t, runsAll(), func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		io.WriteString(w, `{"message":{"content":"one"},"done":false}`+"\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-time.After(5 * time.Second):
			return
		}
		io.WriteString(w, `{"message":{"content":" two"},"done":true,"done_reason":"stop"}`+"\n")
	})
	resp, err := http.Post(r.door.URL+"/api/chat", "application/json",
		strings.NewReader(`{"model":"m","stream":true,"messages":[{"role":"user","content":"x"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || !strings.Contains(line, `"one"`) {
		t.Fatalf("the first chunk did not come before the last was written: %q %v", line, err)
	}
	close(release)
	io.ReadAll(resp.Body)
	resp.Body.Close()
	recs, _ := r.records(t)
	if len(recs) != 1 || recs[0].Output != "one two" {
		t.Fatalf("the records are %+v", recs)
	}
}

const fakeKey = "sk-fake-0123456789abcdefKEYKEY"

// The record door passes the caller's key to the paid upstream untouched,
// claims nothing, and never writes the key down: not the header, not an
// api-key header, not a key in the query, not an upstream error that
// echoes it.
func TestTheRecordDoorPassesTheKeyAndNeverRecordsIt(t *testing.T) {
	r := newRecordRig(t, nil, func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v1/embeddings" {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":{"message":"bad key `+fakeKey+`"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})
	code, _ := r.post(t, "/v1/chat/completions?api_key="+fakeKey, `{"model":"gpt-x","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
		"Authorization", "Bearer "+fakeKey, "X-Api-Key", fakeKey, "Api-Key", fakeKey)
	if code != 200 {
		t.Fatalf("exit %d", code)
	}
	up := <-r.got
	if up.Header.Get("Authorization") != "Bearer "+fakeKey || up.Header.Get("X-Api-Key") != fakeKey {
		t.Fatalf("the upstream got the headers %v", up.Header)
	}
	if code, _ := r.post(t, "/v1/embeddings", `{"model":"emb","input":"x"}`, "Authorization", "Bearer "+fakeKey); code != 401 {
		t.Fatalf("the upstream's 401 came back as %d", code)
	}
	recs, raw := r.records(t)
	if strings.Contains(raw, fakeKey) || strings.Contains(raw, "Bearer") {
		t.Fatalf("the record holds the key:\n%s", raw)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].Route < recs[j].Route })
	if len(recs) != 2 || recs[0].Route != "/v1/chat/completions" || recs[0].Door != "bifrost" || recs[0].Output != "ok" ||
		recs[1].Route != "/v1/embeddings" || recs[1].Status != 401 {
		t.Fatalf("the records are %+v", recs)
	}
}

func TestTheRecordDoorRecordsAServerError(t *testing.T) {
	r := newRecordRig(t, nil, func(w http.ResponseWriter, q *http.Request) {
		w.WriteHeader(502)
		io.WriteString(w, "upstream down")
	})
	if code, _ := r.post(t, "/v1/chat/completions", `{"model":"gpt-x","messages":[]}`); code != 502 {
		t.Fatalf("exit %d", code)
	}
	recs, _ := r.records(t)
	if len(recs) != 1 || recs[0].Status != 502 || recs[0].Error != "upstream down" {
		t.Fatalf("the records are %+v", recs)
	}
}

func TestTheRecordDoorRecordsAnUpstreamItCannotReach(t *testing.T) {
	d, err := NewRecordDoor("bifrost", "http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "calls")
	d.Recorder = NewRecorder(dir, func(string) {})
	srv := httptest.NewServer(d)
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"x","messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	srv.Close()
	d.Recorder.Close()
	b, _ := os.ReadFile(CallsFile(dir, time.Now()))
	if resp.StatusCode != 502 || !strings.Contains(string(b), `"status":502`) {
		t.Fatalf("exit %d, record %s", resp.StatusCode, b)
	}
}

func TestTheRecordDoorClaimsNothing(t *testing.T) {
	d, err := NewRecordDoor("bifrost", "https://bifrost.example/openai")
	if err != nil || d.Ledger != nil {
		t.Fatalf("door %+v, err %v", d, err)
	}
	if _, err := NewRecordDoor("Bad Name", "https://x.example"); err == nil {
		t.Fatal("a name with a space was taken")
	}
}

func TestABodyOverTheCapIsRecordedTruncated(t *testing.T) {
	long := strings.Repeat("é", RecordBodyCap) // two bytes each
	r := newRecordRig(t, runsAll(), func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		b, _ := json.Marshal(map[string]any{"message": map[string]any{"content": long}, "done": true})
		w.Write(append(b, '\n'))
	})
	r.post(t, "/api/chat", `{"model":"m","messages":[{"role":"user","content":"`+long+`"}]}`)
	recs, raw := r.records(t)
	c := recs[0]
	if len(c.Truncated) != 2 || c.Truncated[0] != "request" || c.Truncated[1] != "output" {
		t.Fatalf("truncated %v", c.Truncated)
	}
	var req string
	if err := json.Unmarshal(c.Request, &req); err != nil || !strings.Contains(req, "[truncated:") {
		t.Fatalf("the request is not a truncated string: %v %.80s", err, c.Request)
	}
	if len(c.Output) > RecordBodyCap+100 || !strings.HasSuffix(c.Output, "]") || !strings.Contains(c.Output, "[truncated:") {
		t.Fatalf("the output is %d bytes, ends %q", len(c.Output), c.Output[len(c.Output)-40:])
	}
	if len(raw) > 3*RecordBodyCap {
		t.Fatalf("the line is %d bytes", len(raw))
	}
}

// A record that cannot be written is dropped and counted; the call goes
// on as if nothing happened.
func TestAWriteErrorDropsTheRecordAndNeverTheCall(t *testing.T) {
	r := newRecordRig(t, runsAll(), func(w http.ResponseWriter, q *http.Request) {
		io.WriteString(w, `{"response":"x","done":true}`)
	})
	// The calls folder is a file: every write fails, as on a full disk.
	if err := os.WriteFile(r.dir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if code, body := r.post(t, "/api/generate", `{"model":"m","prompt":"x"}`); code != 200 || body != `{"response":"x","done":true}` {
			t.Fatalf("exit %d %q", code, body)
		}
	}
	r.door.Close()
	r.rec.Close()
	st := r.rec.Counts()
	if st.Recorded != 0 || st.Dropped != 3 || st.LastError == "" {
		t.Fatalf("the counts are %+v", st)
	}
}

// The recorder never makes a call wait: a full queue drops the record.
func TestAFullQueueDropsTheRecordWithoutWaiting(t *testing.T) {
	rec := newRecorder(filepath.Join(t.TempDir(), "calls"), func(string) {}, 1)
	block := make(chan struct{})
	rec.write = func([]byte, time.Time) error { <-block; return nil }
	rec.start()
	start := time.Now()
	for i := 0; i < 10; i++ {
		rec.Add(CallRecord{Model: "m"}, nil)
	}
	if time.Since(start) > time.Second {
		t.Fatal("Add waited for the writer")
	}
	close(block)
	rec.Close()
	st := rec.Counts()
	if st.Dropped < 8 || st.Recorded+st.Dropped != 10 {
		t.Fatalf("the counts are %+v", st)
	}
}

func TestTheDoorShowsItsRecordCounts(t *testing.T) {
	r := newRecordRig(t, runsAll(), func(w http.ResponseWriter, q *http.Request) {
		io.WriteString(w, `{"response":"x","done":true}`)
	})
	r.post(t, "/api/generate", `{"model":"m","prompt":"x"}`)
	deadline := time.Now().Add(2 * time.Second)
	for r.rec.Counts().Recorded != 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	resp, err := http.Get(r.door.URL + DoorStatusPath)
	if err != nil {
		t.Fatal(err)
	}
	var st RecorderCounts
	json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if st.Recorded != 1 || st.Dropped != 0 {
		t.Fatalf("the door's status is %+v", st)
	}
	if got := <-r.got; got.URL.Path != "/api/generate" {
		t.Fatalf("the status call reached the model server: %s", got.URL.Path)
	}
}

func TestTheRecordFileIsPrivate(t *testing.T) {
	r := newRecordRig(t, runsAll(), func(w http.ResponseWriter, q *http.Request) {
		io.WriteString(w, `{"response":"x","done":true}`)
	})
	r.post(t, "/api/generate", `{"model":"m","prompt":"x"}`)
	r.records(t)
	fi, err := os.Stat(r.dir)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the folder is %v %v", fi.Mode(), err)
	}
	fi, err = os.Stat(CallsFile(r.dir, time.Now()))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the file is %v %v", fi.Mode(), err)
	}
	if want := time.Now().UTC().Format("2006-01") + ".jsonl"; filepath.Base(CallsFile(r.dir, time.Now())) != want {
		t.Fatalf("the file is named %s", CallsFile(r.dir, time.Now()))
	}
}

func TestAnUnloadAndARefusedCallAreNotRecorded(t *testing.T) {
	r := newRecordRig(t, runsAll(), func(w http.ResponseWriter, q *http.Request) {
		io.WriteString(w, `{}`)
	})
	r.post(t, "/api/generate", `{"model":"m","keep_alive":0}`)
	r.post(t, "/api/frob", `{"model":"m"}`)
	if recs, _ := r.records(t); len(recs) != 0 {
		t.Fatalf("records %+v", recs)
	}
}

// On TCP the door finds the calling process through /proc: the socket's
// inode in /proc/net/tcp, then the process that holds it.
func TestTheDoorNamesThePeerProcessOverTCP(t *testing.T) {
	if _, err := os.Stat("/proc/net/tcp"); err != nil {
		t.Skip("no /proc/net/tcp here")
	}
	r := newRecordRig(t, runsAll(), func(w http.ResponseWriter, q *http.Request) {
		// A model call takes a while; the lookup runs meanwhile, with
		// the caller's socket open.
		time.Sleep(300 * time.Millisecond)
		io.WriteString(w, `{"response":"x","done":true}`)
	})
	r.post(t, "/api/generate", `{"model":"m","prompt":"x"}`)
	recs, _ := r.records(t)
	comm, _ := os.ReadFile("/proc/self/comm")
	if want := strings.TrimSpace(string(comm)); len(recs) != 1 || recs[0].Peer != want {
		t.Fatalf("the peer is %q, want %q", recs[0].Peer, want)
	}
}

func TestTheTemplateHashIgnoresNumbersIdsAndQuotedText(t *testing.T) {
	a := `{"model":"m","messages":[{"role":"system","content":"Summarize the node."},` +
		`{"role":"user","content":"Node 1234 (id a1b2c3d4e5f6, run 3f2a9c1e-0d4b-4c7e-9a2b-1c2d3e4f5a6b) at 2026-11-22T10:00:00Z said \"hello there\" in 3.5 s."}]}`
	b := `{"model":"other","messages":[{"role":"system","content":"Summarize the node."},` +
		`{"role":"user","content":"Node 98 (id 0f9e8d7c6b, run 11111111-2222-3333-4444-555555555555) at 2025-01-02T03:04:05Z said \"something else entirely\" in 120 s."}]}`
	c := `{"model":"m","messages":[{"role":"system","content":"Translate the node."},` +
		`{"role":"user","content":"Node 1234 (id a1b2c3d4e5f6, run 3f2a9c1e-0d4b-4c7e-9a2b-1c2d3e4f5a6b) at 2026-11-22T10:00:00Z said \"hello there\" in 3.5 s."}]}`
	ha, hb, hc := TemplateHash([]byte(a)), TemplateHash([]byte(b)), TemplateHash([]byte(c))
	if ha != hb {
		t.Fatalf("a renumbered input changed the template: %s %s\n%q\n%q", ha, hb, TemplateText([]byte(a)), TemplateText([]byte(b)))
	}
	if ha == hc {
		t.Fatal("a new instruction kept the template")
	}
	// The same template on the other wires.
	gen := `{"model":"m","system":"Summarize the node.","prompt":"Node 7 (id deadbe01) said \"x\" in 1 s."}`
	gen2 := `{"model":"m","system":"Summarize the node.","prompt":"Node 77 (id 00ab12cd) said \"y z\" in 9 s."}`
	if TemplateHash([]byte(gen)) != TemplateHash([]byte(gen2)) {
		t.Fatal("the generate wire's template moved with its numbers")
	}
	parts := `{"model":"m","messages":[{"role":"system","content":"Summarize the node."},{"role":"user","content":[{"type":"text","text":"Node 98 (id 0f9e8d7c6b, run 11111111-2222-3333-4444-555555555555) at 2025-01-02T03:04:05Z said \"q\" in 1 s."},{"type":"image_url","image_url":{"url":"data:x"}}]}]}`
	if TemplateHash([]byte(parts)) != ha {
		t.Fatal("content parts give another template than plain content")
	}
	resp := `{"model":"m","instructions":"Summarize the node.","input":[{"role":"user","content":[{"type":"input_text","text":"Node 1 (id a1b2c3d4e5f6, run 3f2a9c1e-0d4b-4c7e-9a2b-1c2d3e4f5a6b) at 2026-11-22T10:00:00Z said \"hi\" in 3.5 s."}]}]}`
	if TemplateHash([]byte(resp)) != ha {
		t.Fatal("the responses wire gives another template")
	}
	if got := TemplateText([]byte(a)); !strings.Contains(got, "Summarize the node.") || strings.Contains(got, "1234") {
		t.Fatalf("the masked text is %q", got)
	}
}

// Month files older than the months kept move to a dated folder beside
// them; nothing is deleted.
func TestOldMonthFilesMoveAsideAndAreNeverDeleted(t *testing.T) {
	dir := t.TempDir()
	for _, m := range []string{"2026-07", "2026-08", "2026-09", "2026-10", "2026-11", "notes"} {
		os.WriteFile(filepath.Join(dir, m+".jsonl"), []byte(m+"\n"), 0o600)
	}
	now := time.Date(2026, 11, 22, 3, 0, 0, 0, time.UTC)
	moved, err := RetireCallFiles(dir, 3, now)
	if err != nil || strings.Join(moved, ",") != "2026-07.jsonl,2026-08.jsonl" {
		t.Fatalf("moved %v, err %v", moved, err)
	}
	for _, kept := range []string{"2026-09", "2026-10", "2026-11", "notes"} {
		if _, err := os.Stat(filepath.Join(dir, kept+".jsonl")); err != nil {
			t.Errorf("%s was not kept: %v", kept, err)
		}
	}
	for _, m := range []string{"2026-07", "2026-08"} {
		b, err := os.ReadFile(filepath.Join(dir, "aside-2026-11-22", m+".jsonl"))
		if err != nil || string(b) != m+"\n" {
			t.Errorf("%s aside: %q %v", m, b, err)
		}
	}
	// A second run the same night moves nothing more.
	if moved, err := RetireCallFiles(dir, 3, now); err != nil || len(moved) != 0 {
		t.Fatalf("moved %v, err %v", moved, err)
	}
	if _, err := RetireCallFiles(dir, 0, now); err == nil {
		t.Fatal("keep 0 was taken")
	}
	// No folder yet: nothing to do.
	if moved, err := RetireCallFiles(filepath.Join(dir, "none"), 3, now); err != nil || len(moved) != 0 {
		t.Fatalf("moved %v, err %v", moved, err)
	}
}
