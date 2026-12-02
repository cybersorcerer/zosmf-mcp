package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGetSpoolContentSearchIsServerSide(t *testing.T) {
	var gotQuery, gotRange string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/files/3/records") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		gotQuery = r.URL.RawQuery
		gotRange = r.Header.Get("X-IBM-Record-Range")
		w.Header().Set("X-IBM-Record-Range", "1200,2")
		_, _ = w.Write([]byte("IEW2456E SYMBOL X UNRESOLVED\nIEW2008I DONE\n"))
	}))
	defer srv.Close()

	tool := NewGetSpoolContentTool(newToolTestClients(t, srv.URL), DefaultInlineMaxBytes)
	args, _ := json.Marshal(map[string]any{
		"system": "S0W1", "job_name": "MYJOB", "job_id": "JOB12345", "file_id": 3,
		"research": "IEW2456E|ABEND", "max_records": "20", "case_sensitive": true, "record_range": "1000-0",
	})
	res, err := tool.Execute(context.Background(), args)
	if err != nil || res.IsError {
		t.Fatalf("Execute: %v %+v", err, res)
	}
	for _, want := range []string{"research=IEW2456E%7CABEND", "maxreturnsize=20", "insensitive=false"} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q lacks %q", gotQuery, want)
		}
	}
	if gotRange != "1000-0" {
		t.Errorf("X-IBM-Record-Range = %q", gotRange)
	}
	var out struct {
		Content    string `json:"content"`
		Found      bool   `json:"found"`
		FirstMatch int    `json:"first_match"`
		NumRecords int    `json:"num_records"`
	}
	if err := json.Unmarshal([]byte(res.Content[0].Text), &out); err != nil {
		t.Fatalf("result not JSON: %v", err)
	}
	if !out.Found || out.FirstMatch != 1200 || out.NumRecords != 2 || !strings.Contains(out.Content, "IEW2456E") {
		t.Errorf("unexpected result: %+v", out)
	}
}

func TestGetSpoolContentRejectsBadArguments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("no request expected, got %s", r.URL)
	}))
	defer srv.Close()
	tool := NewGetSpoolContentTool(newToolTestClients(t, srv.URL), DefaultInlineMaxBytes)

	for name, extra := range map[string]map[string]any{
		"both searches":        {"search": "A", "research": "B"},
		"bad range":            {"record_range": "10-"},
		"range letters":        {"record_range": "a,5"},
		"case_sensitive alone": {"case_sensitive": true},
		"max_records alone":    {"max_records": 5},
		"max_records zero":     {"search": "A", "max_records": 0},
	} {
		a := map[string]any{"system": "S0W1", "job_name": "J", "job_id": "JOB1", "file_id": "2"}
		for k, v := range extra {
			a[k] = v
		}
		args, _ := json.Marshal(a)
		res, _ := tool.Execute(context.Background(), args)
		if !res.IsError {
			t.Errorf("%s: expected error, got %+v", name, res)
			continue
		}
		if strings.HasSuffix(name, "alone") && res.Content[0].Text != "case_sensitive and max_records require search or research" {
			t.Errorf("%s: error text = %q", name, res.Content[0].Text)
		}
	}
}

// spoolSearchResult runs a search against a z/OSMF stub that answers with
// the given X-IBM-Record-Range header ("" = none) and body, and returns the
// tool's raw result text.
func spoolSearchResult(t *testing.T, header, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if header != "" {
			w.Header().Set("X-IBM-Record-Range", header)
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	tool := NewGetSpoolContentTool(newToolTestClients(t, srv.URL), DefaultInlineMaxBytes)
	args, _ := json.Marshal(map[string]any{
		"system": "S0W1", "job_name": "J", "job_id": "JOB1", "file_id": 2, "search": "IEF",
	})
	res, err := tool.Execute(context.Background(), args)
	if err != nil || res.IsError {
		t.Fatalf("Execute: %v %+v", err, res)
	}
	return res.Content[0].Text
}

func TestGetSpoolContentSearchMatchInRecordZero(t *testing.T) {
	got := spoolSearchResult(t, "0,3", "a\nb\nc\n")
	for _, want := range []string{`"first_match":0`, `"found":true`} {
		if !strings.Contains(got, want) {
			t.Errorf("result %s lacks %s", got, want)
		}
	}
}

func TestGetSpoolContentSearchEmptyWithoutHeader(t *testing.T) {
	if got := spoolSearchResult(t, "", ""); !strings.Contains(got, `"found":false`) {
		t.Errorf("empty search without header: %s", got)
	}
}

func TestGetSpoolContentLargeSearchKeepsMetadata(t *testing.T) {
	record := "IEF142I MYJOB STEP1 - STEP WAS EXECUTED - COND CODE 0000" + strings.Repeat(" ", 76) + "\n" // 133 bytes
	got := spoolSearchResult(t, "1200,2000", strings.Repeat(record, 2000))
	if len(got) > 2*DefaultInlineMaxBytes {
		t.Errorf("result is %d bytes, above the %d byte result cap", len(got), 2*DefaultInlineMaxBytes)
	}
	var out struct {
		Content    string `json:"content"`
		Found      bool   `json:"found"`
		FirstMatch int    `json:"first_match"`
		NumRecords int    `json:"num_records"`
		Truncated  bool   `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(got), &out); err != nil {
		t.Fatalf("result is not valid JSON: %v", err)
	}
	if !out.Found || out.FirstMatch != 1200 || out.NumRecords != 2000 || !out.Truncated {
		t.Errorf("metadata lost: found=%v first_match=%d num_records=%d truncated=%v",
			out.Found, out.FirstMatch, out.NumRecords, out.Truncated)
	}
	if len(out.Content) > DefaultInlineMaxBytes || !strings.HasSuffix(out.Content, "\n") {
		t.Errorf("content not cut at a line within inline_max_bytes: %d bytes", len(out.Content))
	}
}

func TestGetSpoolContentNullMaxRecordsIsUnset(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("x\n"))
	}))
	defer srv.Close()
	tool := NewGetSpoolContentTool(newToolTestClients(t, srv.URL), DefaultInlineMaxBytes)
	args := []byte(`{"system":"S0W1","job_name":"J","job_id":"JOB1","file_id":2,"search":null,"max_records":null}`)
	res, err := tool.Execute(context.Background(), args)
	if err != nil || res.IsError {
		t.Fatalf("null max_records rejected: %v %+v", err, res)
	}
}

func TestGetSpoolContentSearchUnparsableHeader(t *testing.T) {
	if got := spoolSearchResult(t, "abc", "x\n"); !strings.Contains(got, `"found":true`) {
		t.Errorf("unparsable header with content: %s", got)
	}
}
