package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cybersorcerer/zosmf-mcp/internal/config"
	"github.com/cybersorcerer/zosmf-mcp/internal/mcp"
	"github.com/cybersorcerer/zosmf-mcp/internal/zosmf"
)

// z/OSMF answers HTTP 200 also when the action failed. Only "status" tells;
// it is a string in IBM's documentation and a number on some systems.
func TestJobActionsReportTheStatusOfTheJobFeedback(t *testing.T) {
	tools := []struct {
		newTool       func(*zosmf.ClientRegistry) mcp.ToolHandler
		success, fail string
	}{
		{NewCancelJobTool, "Job J (JOB1) cancelled successfully", "failed to cancel job: "},
		{NewPurgeJobTool, "Job J (JOB1) purged successfully", "failed to purge job: "},
		{NewHoldJobTool, "Job J (JOB1) placed on hold", "failed to hold job: "},
		{NewReleaseJobTool, "Job J (JOB1) released", "failed to release job: "},
	}
	answers := []struct {
		name, body, wantError string
	}{
		{"number 0", `{"jobid":"JOB1","status":0}`, ""},
		{"string 0", `{"jobid":"JOB1","status":"0"}`, ""},
		{"no body", ``, ""},
		{"number 156", `{"status":156,"message":"Job not cancellable or purgeable."}`, "Job not cancellable or purgeable. (status 156)"},
		{"string 156", `{"status":"156","message":"Job not cancellable or purgeable."}`, "Job not cancellable or purgeable. (status 156)"},
		{"no message", `{"status":8}`, "z/OSMF reported status 8"},
	}
	for _, tool := range tools {
		for _, answer := range answers {
			t.Run(tool.fail+answer.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte(answer.body))
				}))
				defer srv.Close()
				client, err := zosmf.NewClient(config.SystemConfig{Name: "MAIN", Host: srv.URL,
					Auth: config.AuthConfig{Type: "basic", Username: "IBMUSER", Password: "test-only"}})
				if err != nil {
					t.Fatal(err)
				}
				clients := zosmf.NewClientRegistry()
				clients.Register("MAIN", client)

				res, err := tool.newTool(clients).Execute(context.Background(),
					json.RawMessage(`{"system":"MAIN","job_name":"J","job_id":"JOB1"}`))
				if err != nil {
					t.Fatal(err)
				}
				want := tool.success
				if answer.wantError != "" {
					want = tool.fail + answer.wantError
				}
				if res.IsError != (answer.wantError != "") || resultText(res) != want {
					t.Errorf("IsError = %v, text = %q, want %q", res.IsError, resultText(res), want)
				}
			})
		}
	}
}
