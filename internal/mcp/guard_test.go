package mcp

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCutTextNeverSplitsARune(t *testing.T) {
	s := strings.Repeat("ä", 100) // 2 bytes each
	for max := 1; max < 50; max++ {
		got := cutText(s, max)
		if !utf8.ValidString(got) || len(got) > max {
			t.Fatalf("cutText(max=%d) = %q (len %d)", max, got, len(got))
		}
	}
}

func TestCutTextPrefersLineBoundary(t *testing.T) {
	s := strings.Repeat("x", 70) + "\n" + strings.Repeat("y", 70)
	if got := cutText(s, 100); got != strings.Repeat("x", 70)+"\n" {
		t.Fatalf("cutText = %q", got)
	}
}

func TestGuardToolResultCapsTotalAndKeepsLinks(t *testing.T) {
	res := &ToolCallResult{Content: []Content{
		TextContent(strings.Repeat("a\n", 600)),
		TextContent(strings.Repeat("b\n", 600)),
		ResourceLink("zosmf://S/spool/J/1", "SYSPRINT", "d", "text/plain", 1),
	}}
	if !GuardToolResult(res, 1000) {
		t.Fatal("expected truncation")
	}
	text, links := 0, 0
	for _, c := range res.Content {
		if c.Type == "resource_link" {
			links++
			continue
		}
		if !strings.Contains(c.Text, "zosmf-mcp: output truncated") {
			text += len(c.Text)
		}
	}
	if text > 1000 {
		t.Errorf("inline text %d bytes exceeds cap", text)
	}
	if links != 1 {
		t.Errorf("resource_link dropped: %d links", links)
	}
	last := res.Content[len(res.Content)-1]
	if !strings.Contains(last.Text, "of 2400 bytes shown") {
		t.Errorf("missing truncation note: %q", last.Text)
	}
}

func TestGuardToolResultSmallIsUntouched(t *testing.T) {
	res := &ToolCallResult{Content: []Content{TextContent("ok\n")}}
	if GuardToolResult(res, 1000) || res.Content[0].Text != "ok\n" || len(res.Content) != 1 {
		t.Fatalf("small result changed: %+v", res)
	}
}
