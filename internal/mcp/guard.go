package mcp

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Every byte a tool returns ends up in the model's context and is re-sent
// with every later request of the conversation. A single oversized result can
// therefore break the whole session on the client side (seen with Claude
// Code: "400 The request body is not valid JSON"). The guard below is the
// last line of defence, applied centrally to every tools/call response,
// independent of what the individual tool does.

// The cap is set per server with SetMaxResultBytes (twice inline_max_bytes).
// Tools that know their data (spool, datasets, USS files) already switch to
// preview + resource_link at inline_max_bytes; this cap catches everything
// else: console and TSO output, hardcopy log, list operations, SMP/E queries.

// cutText shortens s to at most max bytes, at a line boundary when one lies
// in the second half of the allowed range, and never inside a UTF-8 sequence.
func cutText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 0 {
		return ""
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	head := s[:cut]
	if i := strings.LastIndexByte(head, '\n'); i >= max/2 {
		head = head[:i+1]
	}
	return head
}

func truncationNote(shown, total int) string {
	return fmt.Sprintf("\n[zosmf-mcp: output truncated, %d of %d bytes shown. "+
		"Narrow the request (search/research, record_range, a more specific "+
		"filter or pattern, a shorter time window) instead of repeating it.]\n", shown, total)
}

// GuardToolResult enforces max over all content items of a tool result
// together. It reports whether anything was truncated.
func GuardToolResult(result *ToolCallResult, max int) bool {
	if result == nil {
		return false
	}
	total := 0
	for _, c := range result.Content {
		total += len(c.Text) + len(c.Data)
	}
	if total <= max {
		return false
	}

	budget := max
	shown := 0
	kept := result.Content[:0]
	for _, c := range result.Content {
		size := len(c.Text) + len(c.Data)
		switch {
		case c.note:
			// Notes are short and say how to read the rest of the result.
			kept = append(kept, c)
			shown += size
		case size <= budget:
			kept = append(kept, c)
			budget -= size
			shown += size
		case c.Type == "text" && budget > 0:
			c.Text = cutText(c.Text, budget)
			kept = append(kept, c)
			shown += len(c.Text)
			budget = 0
		case c.Type == "resource_link":
			// Links are tiny pointers; keep them so the data stays reachable.
			kept = append(kept, c)
		}
	}
	kept = append(kept, TextContent(truncationNote(shown, total)))
	result.Content = kept
	return true
}
