package tools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cybersorcerer/zosmf-mcp/internal/mcp"
)

func serveBody(t *testing.T, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// listEntries decodes the first content item. Applications parse it, so it
// has to stay a plain JSON array whatever else the result says.
func listEntries(t *testing.T, res mcp.ToolCallResult) []map[string]any {
	t.Helper()
	if res.IsError {
		t.Fatalf("unexpected error result: %s", resultText(res))
	}
	var entries []map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].Text), &entries); err != nil {
		t.Fatalf("first content item is not a JSON array: %v", err)
	}
	return entries
}

// z/OSMF stops at 1000 members and says so only in moreRows. Without a note
// the model concludes that a member it does not see does not exist.
func TestListMembersSaysWhenIncomplete(t *testing.T) {
	url := serveBody(t, `{"items":[{"member":"A"},{"member":"B"}],"returnedRows":2,"moreRows":true}`)

	res := execTool(t, NewListMembersTool(newToolTestClients(t, url)), `{"system":"S0W1","dataset":"SYS1.MACLIB"}`)

	if got := len(listEntries(t, res)); got != 2 {
		t.Errorf("entries = %d, want 2", got)
	}
	if len(res.Content) != 2 || !strings.Contains(res.Content[1].Text, "INCOMPLETE") {
		t.Fatalf("no note about the missing members: %+v", res.Content[1:])
	}
}

func TestListDatasetsSaysWhenIncomplete(t *testing.T) {
	url := serveBody(t, `{"items":[{"dsname":"SYS1.A"},{"dsname":"SYS1.B"}],"returnedRows":2,"moreRows":true}`)

	res := execTool(t, NewListDatasetsTool(newToolTestClients(t, url)), `{"system":"S0W1","dslevel":"SYS1.**"}`)

	if got := len(listEntries(t, res)); got != 2 {
		t.Errorf("entries = %d, want 2", got)
	}
	if len(res.Content) != 2 || !strings.Contains(res.Content[1].Text, "INCOMPLETE") {
		t.Fatalf("no note about the missing datasets: %+v", res.Content[1:])
	}
	if !strings.Contains(res.Content[1].Text, "'start'") {
		t.Errorf("note does not say how to continue: %q", res.Content[1].Text)
	}
}

// 1000 datasets are always larger than the result cap, so a note the guard
// drops would never be seen.
func TestIncompleteNoteSurvivesTheResultCap(t *testing.T) {
	url := serveBody(t, `{"items":[`+strings.Repeat(`{"dsname":"SYS1.A"},`, 200)+`{"dsname":"SYS1.B"}],"moreRows":true}`)
	res := execTool(t, NewListDatasetsTool(newToolTestClients(t, url)), `{"system":"S0W1","dslevel":"SYS1.**"}`)

	if !mcp.GuardToolResult(&res, 1024) {
		t.Fatal("test data is too small to trigger the guard")
	}
	if !strings.Contains(resultText(res), "INCOMPLETE") {
		t.Error("the guard dropped the note")
	}
}

func jobsBody(n int) string {
	jobs := make([]string, n)
	for i := range jobs {
		jobs[i] = fmt.Sprintf(`{"jobname":"J","jobid":"JOB%05d"}`, i)
	}
	return "[" + strings.Join(jobs, ",") + "]"
}

// The jobs service gives no sign that it stopped at its limit of 1000, so
// exactly that many jobs is the only hint there is.
func TestListJobsSaysWhenLimitReached(t *testing.T) {
	for _, tc := range []struct {
		n        int
		wantNote bool
	}{{999, false}, {1000, true}} {
		t.Run(fmt.Sprint(tc.n), func(t *testing.T) {
			url := serveBody(t, jobsBody(tc.n))

			res := execTool(t, NewListJobsTool(newToolTestClients(t, url)), `{"system":"S0W1","owner":"*"}`)

			if got := len(listEntries(t, res)); got != tc.n {
				t.Errorf("entries = %d, want %d", got, tc.n)
			}
			if got := len(res.Content) > 1; got != tc.wantNote {
				t.Errorf("note present = %v, want %v", got, tc.wantNote)
			}
		})
	}
}

func TestCompleteListsCarryNoNote(t *testing.T) {
	url := serveBody(t, `{"items":[{"member":"A","dsname":"SYS1.A"}],"returnedRows":1}`)
	clients := newToolTestClients(t, url)

	for name, res := range map[string]mcp.ToolCallResult{
		"members":  execTool(t, NewListMembersTool(clients), `{"system":"S0W1","dataset":"SYS1.MACLIB"}`),
		"datasets": execTool(t, NewListDatasetsTool(clients), `{"system":"S0W1","dslevel":"SYS1.**"}`),
	} {
		if len(res.Content) != 1 {
			t.Errorf("%s: complete list has %d content items, want 1", name, len(res.Content))
		}
	}
}
