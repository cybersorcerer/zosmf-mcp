package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cybersorcerer/zosmf-mcp/internal/config"
	"github.com/cybersorcerer/zosmf-mcp/internal/mcp"
	"github.com/cybersorcerer/zosmf-mcp/internal/zosmf"
)

// readOnlyRegistry registers all tools for the systems MAIN and TEST and the
// SSH system MAIN. The counter tells how many requests reached z/OSMF.
func readOnlyRegistry(t *testing.T, mainReadOnly bool) (*mcp.ToolRegistry, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(srv.Close)

	auth := config.AuthConfig{Type: "basic", Username: "IBMUSER", Password: "test-only"}
	cfg := &config.Config{
		Systems: []config.SystemConfig{
			{Name: "MAIN", Host: srv.URL, Auth: auth, ReadOnly: mainReadOnly},
			{Name: "TEST", Host: srv.URL, Auth: auth},
		},
		SSHSystems: []config.SSHSystemConfig{
			{Name: "MAIN", Host: "main.invalid", Username: "user", Port: 22, ReadOnly: mainReadOnly},
		},
	}
	clients := zosmf.NewClientRegistry()
	for _, sys := range cfg.Systems {
		client, err := zosmf.NewClient(sys)
		if err != nil {
			t.Fatalf("NewClient(%s): %v", sys.Name, err)
		}
		clients.Register(sys.Name, client)
	}

	reg := mcp.NewToolRegistry()
	if err := RegisterAll(reg, clients, cfg, zosmf.NewSSHClientRegistry(cfg.SSHSystems)); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	return reg, &requests
}

func callTool(t *testing.T, reg *mcp.ToolRegistry, name, args string) mcp.ToolCallResult {
	t.Helper()
	params, err := json.Marshal(mcp.ToolCallParams{Name: name, Arguments: json.RawMessage(args)})
	if err != nil {
		t.Fatal(err)
	}
	res, err := reg.HandleCall(context.Background(), params)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return *res
}

func refusal(tool string) string {
	return fmt.Sprintf("system MAIN is read-only in the server configuration (read_only: true); %s is not allowed there", tool)
}

func listed(reg *mcp.ToolRegistry, name string) bool {
	return slices.ContainsFunc(reg.List(), func(tool mcp.Tool) bool { return tool.Name == name })
}

// The names come from a registry without a read-only system, so tools that are
// no longer listed are called as well.
func TestReadOnlyRefusesEveryWritingTool(t *testing.T) {
	all, _ := readOnlyRegistry(t, false)
	reg, requests := readOnlyRegistry(t, true)

	refused := 0
	for _, tool := range all.List() {
		if tool.Name == "zosmf_set_password" || (tool.Annotations != nil && tool.Annotations.ReadOnlyHint) {
			continue
		}
		refused++
		res := callTool(t, reg, tool.Name, `{"system":"MAIN","ssh_system":"MAIN"}`)
		if !res.IsError || resultText(res) != refusal(tool.Name) {
			t.Errorf("%s: IsError = %v, text = %q", tool.Name, res.IsError, resultText(res))
		}
	}
	if refused != 20 {
		t.Errorf("checked %d writing tools, want 20", refused)
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests reached z/OSMF, want none", n)
	}
}

// The handlers find the system in all of these spellings.
func TestReadOnlyRefusesOtherSpellings(t *testing.T) {
	reg, requests := readOnlyRegistry(t, true)

	for _, args := range []string{`{"system":"main"}`, `{"System":"MAIN"}`, `{"system":"TEST","SYSTEM":"MAIN"}`} {
		res := callTool(t, reg, "zosmf_submit_job", args)
		if !res.IsError || !strings.Contains(resultText(res), "is read-only in the server configuration") {
			t.Errorf("%s: IsError = %v, text = %q", args, res.IsError, resultText(res))
		}
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests reached z/OSMF, want none", n)
	}
}

func TestReadOnlyRefusesUndecodableArguments(t *testing.T) {
	reg, requests := readOnlyRegistry(t, true)

	res := callTool(t, reg, "zosmf_submit_job", `{"system":["MAIN"]}`)

	if !res.IsError || !strings.HasPrefix(resultText(res), "invalid arguments: ") {
		t.Errorf("IsError = %v, text = %q", res.IsError, resultText(res))
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests reached z/OSMF, want none", n)
	}
}

func TestReadOnlyLeavesOtherSystemsWritable(t *testing.T) {
	reg, requests := readOnlyRegistry(t, true)

	callTool(t, reg, "zosmf_issue_command", `{"system":"TEST","command":"D T"}`)

	if requests.Load() == 0 {
		t.Error("the command for TEST did not reach z/OSMF")
	}
}

func TestReadOnlyKeepsReadingAndSetPassword(t *testing.T) {
	reg, _ := readOnlyRegistry(t, true)

	for name, args := range map[string]string{
		"zosmf_list_jobs":    `{"system":"MAIN","owner":"*"}`,
		"zosmf_set_password": `{"system":"MAIN","password":"test-only"}`,
	} {
		if res := callTool(t, reg, name, args); res.IsError {
			t.Errorf("%s: %s", name, resultText(res))
		}
	}
}

func TestReadOnlySchemaOffersWritableSystemsOnly(t *testing.T) {
	reg, _ := readOnlyRegistry(t, true)

	for name, want := range map[string][]string{
		"zosmf_submit_job": {"TEST"},
		"zosmf_list_jobs":  {"MAIN", "TEST"},
	} {
		if got := systemEnum(t, findTool(t, reg, name), "system"); !slices.Equal(got, want) {
			t.Errorf("%s offers %v, want %v", name, got, want)
		}
	}
}

func TestReadOnlyHidesToolsWithoutAWritableSystem(t *testing.T) {
	reg, _ := readOnlyRegistry(t, true)

	if listed(reg, "zoau_exec") {
		t.Error("zoau_exec is listed although its only system is read-only")
	}
	if !listed(reg, "zoau_version") {
		t.Error("zoau_version is not listed")
	}
	res := callTool(t, reg, "zoau_exec", `{"ssh_system":"MAIN","command":"echo"}`)
	if !res.IsError || resultText(res) != refusal("zoau_exec") {
		t.Errorf("IsError = %v, text = %q", res.IsError, resultText(res))
	}
}

func TestWithoutReadOnlyNothingChanges(t *testing.T) {
	reg, _ := readOnlyRegistry(t, false)

	if n := len(reg.List()); n != 46 {
		t.Errorf("%d tools listed, want 46", n)
	}
	if got := systemEnum(t, findTool(t, reg, "zosmf_submit_job"), "system"); !slices.Equal(got, []string{"MAIN", "TEST"}) {
		t.Errorf("zosmf_submit_job offers %v, want both systems", got)
	}
}

// "target" sends an operator command on to another system of the sysplex.
func TestReadOnlyRefusesCommandsRoutedToTheSystem(t *testing.T) {
	reg, requests := readOnlyRegistry(t, true)

	res := callTool(t, reg, "zosmf_issue_command", `{"system":"TEST","command":"P CICS","target":"main"}`)

	if !res.IsError || resultText(res) != refusal("zosmf_issue_command") {
		t.Errorf("IsError = %v, text = %q", res.IsError, resultText(res))
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests reached z/OSMF, want none", n)
	}
}

// The member type becomes part of the URL of a PUT. Unchecked, it could lead
// this read-only tool to the jobs or the files service.
func TestParmlibValidateCannotLeaveItsService(t *testing.T) {
	reg, requests := readOnlyRegistry(t, true)

	for _, memberType := range []string{
		"../../%72%65%73%74%6A%6F%62%73/%6A%6F%62%73?", "../../restjobs/jobs?", "BPXPRM/x", "BPXPRM?", "BPXPRM#", "%2E%2E", "..", "",
	} {
		args, err := json.Marshal(map[string]string{"system": "MAIN", "member_type": memberType, "content": "//X JOB"})
		if err != nil {
			t.Fatal(err)
		}
		if res := callTool(t, reg, "zosmf_parmlib_validate", string(args)); !res.IsError {
			t.Errorf("%q: accepted", memberType)
		}
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests reached z/OSMF, want none", n)
	}

	callTool(t, reg, "zosmf_parmlib_validate", `{"system":"MAIN","member_type":"bpxprm"}`)
	if requests.Load() != 1 {
		t.Error("a valid member type did not reach z/OSMF")
	}
}
