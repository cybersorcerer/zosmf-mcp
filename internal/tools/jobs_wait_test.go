package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cybersorcerer/zosmf-mcp/internal/mcp"
	"github.com/cybersorcerer/zosmf-mcp/internal/zosmf"
)

// jobStatusServer reports the statuses in order, one per request, and repeats
// the last one.
func jobStatusServer(t *testing.T, statuses ...string) (*zosmf.ClientRegistry, *atomic.Int32) {
	t.Helper()
	old := zosmf.JobPollInterval
	zosmf.JobPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { zosmf.JobPollInterval = old })

	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := int(requests.Add(1))
		status := statuses[min(n, len(statuses))-1]
		retcode := `null`
		if status == "OUTPUT" {
			retcode = `"CC 0000"`
		}
		_, _ = fmt.Fprintf(w, `{"jobid":"JOB00042","jobname":"MYJOB","status":%q,"retcode":%s}`, status, retcode)
	}))
	t.Cleanup(srv.Close)
	return newToolTestClients(t, srv.URL), &requests
}

func jobStatus(t *testing.T, res mcp.ToolCallResult) string {
	t.Helper()
	var job zosmf.Job
	if err := json.Unmarshal([]byte(res.Content[0].Text), &job); err != nil {
		t.Fatalf("first content item is not a job: %v: %q", err, res.Content[0].Text)
	}
	return job.Status
}

func TestWaitForJobReturnsWhenTheJobHasEnded(t *testing.T) {
	clients, requests := jobStatusServer(t, "INPUT", "ACTIVE", "OUTPUT")

	res := execTool(t, NewWaitForJobTool(clients), `{"system":"S0W1","job_name":"MYJOB","job_id":"JOB00042"}`)

	if res.IsError || jobStatus(t, res) != "OUTPUT" || len(res.Content) != 1 {
		t.Errorf("IsError = %v, content = %+v", res.IsError, res.Content)
	}
	if n := requests.Load(); n != 3 {
		t.Errorf("%d requests, want 3", n)
	}
}

// Running out of time is not a failure: the job goes on, and the client can
// call again.
func TestWaitForJobSaysWhenTheJobIsStillRunning(t *testing.T) {
	clients, _ := jobStatusServer(t, "ACTIVE")

	start := time.Now()
	res := execTool(t, NewWaitForJobTool(clients), `{"system":"S0W1","job_name":"MYJOB","job_id":"JOB00042","timeout_seconds":1}`)

	if res.IsError || jobStatus(t, res) != "ACTIVE" {
		t.Errorf("IsError = %v, content = %+v", res.IsError, res.Content)
	}
	if len(res.Content) != 2 || !strings.Contains(res.Content[1].Text, "has not ended") {
		t.Errorf("no note that the job has not ended: %+v", res.Content)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("returned after %s, want about 1s", d)
	}
}

func TestWaitForJobRejectsATimeoutOutOfRange(t *testing.T) {
	clients, requests := jobStatusServer(t, "OUTPUT")

	for _, timeout := range []int{-1, 601} {
		res := execTool(t, NewWaitForJobTool(clients),
			fmt.Sprintf(`{"system":"S0W1","job_name":"MYJOB","job_id":"JOB00042","timeout_seconds":%d}`, timeout))
		if !res.IsError || !strings.Contains(resultText(res), "timeout_seconds") {
			t.Errorf("%d: IsError = %v, text = %q", timeout, res.IsError, resultText(res))
		}
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
}

func TestWaitForJobStopsOnCancellation(t *testing.T) {
	clients, requests := jobStatusServer(t, "ACTIVE")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	res, err := NewWaitForJobTool(clients).Execute(ctx, json.RawMessage(`{"system":"S0W1","job_name":"MYJOB","job_id":"JOB00042"}`))

	if err != nil || !res.IsError || time.Since(start) > time.Second {
		t.Errorf("err = %v, IsError = %v after %s", err, res.IsError, time.Since(start))
	}
	if requests.Load() == 0 {
		t.Error("the job was never queried")
	}
}

// The job is queried once more when the time is up, even if a full pause no
// longer fits in.
func TestWaitForJobUsesTheWholeTimeout(t *testing.T) {
	clients, requests := jobStatusServer(t, "ACTIVE", "OUTPUT")
	zosmf.JobPollInterval = time.Minute

	res := execTool(t, NewWaitForJobTool(clients), `{"system":"S0W1","job_name":"MYJOB","job_id":"JOB00042","timeout_seconds":1}`)

	if jobStatus(t, res) != "OUTPUT" || requests.Load() != 2 {
		t.Errorf("status = %s after %d requests, want OUTPUT after 2", jobStatus(t, res), requests.Load())
	}
}
