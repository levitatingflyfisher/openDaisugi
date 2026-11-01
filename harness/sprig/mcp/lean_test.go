package mcp

import (
	"encoding/json"
	"testing"

	sprig "github.com/opendaisugi/sprig"
)

func TestServerLeanModeTrimsToolsListAndKeepsToolBehavior(t *testing.T) {
	exec := sprig.NewExecutor(sprig.DefaultTools(), sprig.AllowAll{})
	fullSrv := NewServer(exec)
	leanSrv := NewServer(exec)
	leanSrv.SetLean(true)

	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	fullResp, ok1 := fullSrv.Handle(req)
	leanResp, ok2 := leanSrv.Handle(req)
	if !ok1 || !ok2 {
		t.Fatal("tools/list must return a response")
	}
	if len(leanResp) >= len(fullResp) {
		t.Fatalf("lean tools/list (%d B) must be smaller than full (%d B)", len(leanResp), len(fullResp))
	}
	t.Logf("sprig-mcp tools/list: %d B -> %d B (-%d B)", len(fullResp), len(leanResp), len(fullResp)-len(leanResp))

	var doc struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(leanResp, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Result.Tools) != 4 {
		t.Fatalf("want 4 tools, got %d", len(doc.Result.Tools))
	}
	for _, tool := range doc.Result.Tools {
		if tool.Description == "" || tool.InputSchema["type"] != "object" {
			t.Fatalf("invalid lean tool schema: %+v", tool)
		}
	}

	// Call behavior stays identical.
	callReq := []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"bash","arguments":{"cmd":"echo lean-ok"}}}`)
	fullCall, _ := fullSrv.Handle(callReq)
	leanCall, _ := leanSrv.Handle(callReq)
	if string(fullCall) != string(leanCall) {
		t.Fatalf("call diverged: full=%s lean=%s", fullCall, leanCall)
	}
}
