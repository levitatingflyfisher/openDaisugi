package mcpwire

import "testing"

// toolsListBudgetBytes mirrors TOOLS_LIST_BUDGET_BYTES in
// tests/test_mcp_tools_size.py: every session that loads the tool schemas
// pays for these bytes, so the whole tools/list result stays under 6 KiB.
const toolsListBudgetBytes = 6144

func TestToolsListFitsTheByteBudget(t *testing.T) {
	if n := len(ToolsList); n > toolsListBudgetBytes {
		t.Fatalf("tools/list is %d bytes, budget %d", n, toolsListBudgetBytes)
	}
	if len(ToolNames) != 12 {
		t.Fatalf("want all 12 tools, got %d: %v", len(ToolNames), ToolNames)
	}
}
