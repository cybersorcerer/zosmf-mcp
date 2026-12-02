package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"strings"
	"testing"
)

// capTestTool returns a fixed text, as a normal or an error result.
type capTestTool struct {
	text  string
	isErr bool
}

func (c capTestTool) Definition() Tool { return Tool{Name: "big"} }

func (c capTestTool) Execute(context.Context, json.RawMessage) (ToolCallResult, error) {
	if c.isErr {
		return ErrorResult(c.text), nil
	}
	return TextResult(c.text), nil
}

// callBig runs tools/call "big" through a server with the given cap
// (0 = SetMaxResultBytes not called) and returns the decoded result.
func callBig(t *testing.T, tool capTestTool, max int) ToolCallResult {
	t.Helper()
	reg := NewToolRegistry()
	if err := reg.Register(tool); err != nil {
		t.Fatal(err)
	}
	s := NewHTTPServer(reg, log.New(io.Discard, "", 0))
	if max != 0 {
		s.SetMaxResultBytes(max)
	}
	resp := s.HandleMessage(context.Background(), &JSONRPCMessage{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`1`),
		Method:  "tools/call",
		Params:  json.RawMessage(`{"name":"big"}`),
	})
	if resp.Error != nil {
		t.Fatalf("tools/call failed: %+v", resp.Error)
	}
	var res ToolCallResult
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

const truncatedMark = "zosmf-mcp: output truncated"

func TestToolsCallHonoursMaxResultBytes(t *testing.T) {
	res := callBig(t, capTestTool{text: strings.Repeat("x\n", 2500)}, 1000)
	last := res.Content[len(res.Content)-1]
	if !strings.Contains(last.Text, truncatedMark) {
		t.Fatalf("no truncation note, last content: %.80q", last.Text)
	}
}

func TestToolsCallWithoutMaxResultBytesIsUncapped(t *testing.T) {
	text := strings.Repeat("x\n", 2500)
	res := callBig(t, capTestTool{text: text}, 0)
	if len(res.Content) != 1 || res.Content[0].Text != text {
		t.Fatalf("result changed without a cap: %d items", len(res.Content))
	}
}

func TestToolsCallAtExactCapIsUntouched(t *testing.T) {
	text := strings.Repeat("x\n", 500) // 1000 bytes
	res := callBig(t, capTestTool{text: text}, 1000)
	if len(res.Content) != 1 || res.Content[0].Text != text {
		t.Fatalf("result at the cap changed: %d items", len(res.Content))
	}
}

func TestToolsCallCapKeepsIsError(t *testing.T) {
	res := callBig(t, capTestTool{text: strings.Repeat("e\n", 2500), isErr: true}, 1000)
	if !res.IsError {
		t.Error("IsError lost by truncation")
	}
	if !strings.Contains(res.Content[len(res.Content)-1].Text, truncatedMark) {
		t.Error("error result not truncated")
	}
}

func TestToolsCallLargeInlineMaxIsNotCutAt64KiB(t *testing.T) {
	text := strings.Repeat("x\n", 50000) // 100 000 bytes
	res := callBig(t, capTestTool{text: text}, 2*100000)
	if len(res.Content) != 1 || res.Content[0].Text != text {
		t.Fatalf("result below the configured cap changed: %d items", len(res.Content))
	}
}
