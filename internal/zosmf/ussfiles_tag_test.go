package zosmf

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// tagServer answers the chtag request with the given status and body. It
// records the data type of the actual read or write and counts all requests.
func tagServer(t *testing.T, status int, body string) (c *Client, dataType *string, requests *int) {
	t.Helper()
	dataType, requests = new(string), new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*requests++
		content, _ := io.ReadAll(r.Body)
		if strings.Contains(string(content), `"chtag"`) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
			return
		}
		*dataType = r.Header.Get("X-IBM-Data-Type")
	}))
	t.Cleanup(srv.Close)
	return newBasicAuthTestClient(srv, "secret"), dataType, requests
}

// z/OSMF ignores the tag of a file when it converts, so the client looks it up.
// The answers are those of a real system.
func TestUSSFilesAreConvertedByTheirTag(t *testing.T) {
	tests := []struct {
		name         string
		status       int
		body         string
		tag          string // passed by the caller
		wantDataType string
		wantRequests int
	}{
		{"utf-8", 200, `{"stdout":["t UTF-8       T=on  /u/x/f"]}`, "", "binary", 2},
		{"ebcdic", 200, `{"stdout":["t IBM-1047    T=on  /u/x/f"]}`, "", "text", 2},
		{"german ebcdic", 200, `{"stdout":["t IBM-1141    T=on  /u/x/f"]}`, "", "text;fileEncoding=IBM-1141", 2},
		{"binary", 200, `{"stdout":["b binary      T=off /u/x/f"]}`, "", "binary", 2},
		{"untagged", 200, `{"stdout":["- untagged    T=off /u/x/f"]}`, "", "text", 2},
		{"new file", 404, `{"category":1,"rc":8,"reason":9}`, "", "text", 2},
		{"tag given", 200, `{"stdout":["t IBM-1047    T=on  /u/x/f"]}`, "t UTF-8", "binary", 1},
	}
	actions := map[string]func(*Client, string) error{
		"read": func(c *Client, tag string) error {
			_, err := c.ReadUSSFile(context.Background(), "/u/x/f", tag)
			return err
		},
		"write": func(c *Client, tag string) error {
			return c.WriteUSSFile(context.Background(), "/u/x/f", "x", tag)
		},
	}
	for action, run := range actions {
		for _, tt := range tests {
			t.Run(action+" "+tt.name, func(t *testing.T) {
				c, dataType, requests := tagServer(t, tt.status, tt.body)
				if err := run(c, tt.tag); err != nil {
					t.Fatal(err)
				}
				if *dataType != tt.wantDataType || *requests != tt.wantRequests {
					t.Errorf("data type %q after %d requests, want %q after %d", *dataType, *requests, tt.wantDataType, tt.wantRequests)
				}
			})
		}
	}
}

// A second attempt with a wrong password would bring the user ID closer to
// being revoked.
func TestUSSTagLookupStopsAtAWrongPassword(t *testing.T) {
	c, _, requests := tagServer(t, http.StatusUnauthorized, "")
	_, err := c.ReadUSSFile(context.Background(), "/u/x/f", "")
	if err == nil || !strings.Contains(err.Error(), "AUTH_FAILED") || *requests != 1 {
		t.Errorf("err = %v after %d requests, want AUTH_FAILED after 1", err, *requests)
	}
}
