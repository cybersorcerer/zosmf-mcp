package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/cybersorcerer/zosmf-mcp/internal/mcp"
)

// requiredTool refuses calls that lack an argument the tool's input schema
// lists as required. Without it the argument would silently be empty, and
// zosmf_write_dataset, for example, would empty the dataset.
type requiredTool struct {
	mcp.ToolHandler
	system   string   // the argument that names the system
	required []string // the other required arguments
}

func requireArguments(h mcp.ToolHandler) mcp.ToolHandler {
	def := h.Definition()
	// zosmf_set_password makes this check itself, with a text of its own.
	if def.Name == "zosmf_set_password" {
		return h
	}
	var schema struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(def.InputSchema, &schema); err != nil {
		panic(fmt.Sprintf("tool %s: invalid input schema: %v", def.Name, err))
	}
	t := &requiredTool{ToolHandler: h}
	for _, name := range schema.Required {
		if name == "system" || name == "ssh_system" {
			t.system = name
		} else {
			t.required = append(t.required, name)
		}
	}
	return t
}

func (t *requiredTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args map[string]any
	// The tool itself reports arguments that are not an object and a missing
	// system, before it sends anything.
	if err := json.Unmarshal(arguments, &args); err != nil || !hasArgument(args, t.system) {
		return t.ToolHandler.Execute(ctx, arguments)
	}

	missing := slices.DeleteFunc(slices.Clone(t.required), func(name string) bool {
		return hasArgument(args, name)
	})
	switch len(missing) {
	case 0:
		return t.ToolHandler.Execute(ctx, arguments)
	case 1:
		return mcp.ErrorResult("missing required argument: " + missing[0]), nil
	default:
		return mcp.ErrorResult("missing required arguments: " + strings.Join(missing, ", ")), nil
	}
}

// hasArgument reports whether args has a value for name. An empty string is
// one, null is not. The case of keys is ignored, as encoding/json does it when
// the tool decodes the arguments.
func hasArgument(args map[string]any, name string) bool {
	for key, value := range args {
		if value != nil && strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}
