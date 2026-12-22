package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/cybersorcerer/zosmf-mcp/internal/config"
	"github.com/cybersorcerer/zosmf-mcp/internal/mcp"
)

// readOnlyGuard refuses writing tools on systems configured with read_only.
type readOnlyGuard struct {
	// The read-only names in upper case, by the argument that names the
	// system: "system" for z/OSMF, "ssh_system" for SSH.
	names map[string][]string
}

func newReadOnlyGuard(cfg *config.Config) *readOnlyGuard {
	names := make(map[string][]string)
	for _, s := range cfg.Systems {
		if s.ReadOnly {
			names["system"] = append(names["system"], strings.ToUpper(s.Name))
		}
	}
	for _, s := range cfg.SSHSystems {
		if s.ReadOnly {
			names["ssh_system"] = append(names["ssh_system"], strings.ToUpper(s.Name))
		}
	}
	return &readOnlyGuard{names: names}
}

// wrap puts the guard in front of a tool that can change a system. Every tool
// not annotated as read-only counts as one, so a new tool is covered without
// further work. listed is false when no writable system is left for the tool.
func (g *readOnlyGuard) wrap(h mcp.ToolHandler) (handler mcp.ToolHandler, listed bool) {
	def := h.Definition()
	// zosmf_set_password changes this server, not z/OS.
	if (def.Annotations != nil && def.Annotations.ReadOnlyHint) || def.Name == "zosmf_set_password" {
		return h, true
	}

	var schema map[string]any
	if err := json.Unmarshal(def.InputSchema, &schema); err != nil {
		panic(fmt.Sprintf("tool %s: invalid input schema: %v", def.Name, err))
	}
	properties, _ := schema["properties"].(map[string]any)
	param := "system"
	if _, ok := properties["ssh_system"]; ok {
		param = "ssh_system"
	}
	readOnly := g.names[param]
	if len(readOnly) == 0 {
		return h, true
	}

	guarded := &guardedTool{ToolHandler: h, def: def, param: param, readOnly: readOnly}
	property, _ := properties[param].(map[string]any)
	offered, _ := property["enum"].([]any)
	writable := slices.DeleteFunc(offered, func(name any) bool {
		s, _ := name.(string)
		return slices.Contains(readOnly, s)
	})
	if len(writable) == 0 {
		return guarded, false
	}
	property["enum"] = writable
	guarded.def.InputSchema = mustJSON(schema)
	return guarded, true
}

// guardedTool is a writing tool that refuses calls for read-only systems.
type guardedTool struct {
	mcp.ToolHandler
	def      mcp.Tool
	param    string
	readOnly []string
}

func (t *guardedTool) Definition() mcp.Tool { return t.def }

func (t *guardedTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	// Decoded the way the tools do it: encoding/json ignores the case of keys,
	// and the last of several equal keys wins.
	var args struct {
		System    string `json:"system"`
		SSHSystem string `json:"ssh_system"`
		Target    string `json:"target"` // where zosmf_issue_command routes the command
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}
	names := []string{args.System, args.Target}
	if t.param == "ssh_system" {
		names = []string{args.SSHSystem}
	}
	for _, name := range names {
		if name = strings.ToUpper(name); slices.Contains(t.readOnly, name) {
			return mcp.ErrorResult(fmt.Sprintf(
				"system %s is read-only in the server configuration (read_only: true); %s is not allowed there",
				name, t.def.Name)), nil
		}
	}
	return t.ToolHandler.Execute(ctx, arguments)
}
