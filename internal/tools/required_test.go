package tools

import (
	"encoding/json"
	"maps"
	"testing"
)

// sampleArguments returns a value for every required argument of a tool.
func sampleArguments(t *testing.T, tool string, inputSchema json.RawMessage) map[string]any {
	t.Helper()
	var schema struct {
		Properties map[string]struct {
			Type string `json:"type"`
			Enum []any  `json:"enum"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(inputSchema, &schema); err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	args := make(map[string]any)
	for _, name := range schema.Required {
		property := schema.Properties[name]
		switch {
		case len(property.Enum) > 0:
			args[name] = property.Enum[0]
		case property.Type == "string":
			args[name] = "X"
		case property.Type == "integer":
			args[name] = 1
		default:
			t.Fatalf("%s: no sample value for %s (type %q)", tool, name, property.Type)
		}
	}
	return args
}

// Leaves out each required argument of each tool in turn. "system" and
// "ssh_system" have an error text of their own, see TestMissingSystemKeepsItsError.
func TestMissingRequiredArgumentIsRefused(t *testing.T) {
	reg, requests := readOnlyRegistry(t, false)

	checked := 0
	for _, tool := range reg.List() {
		if tool.Name == "zosmf_set_password" {
			continue // has its own check and text
		}
		all := sampleArguments(t, tool.Name, tool.InputSchema)
		for name := range all {
			if name == "system" || name == "ssh_system" {
				continue
			}
			checked++
			args := maps.Clone(all)
			delete(args, name)
			res := callTool(t, reg, tool.Name, string(mustJSON(args)))
			if want := "missing required argument: " + name; !res.IsError || resultText(res) != want {
				t.Errorf("%s without %s: IsError = %v, text = %q, want %q", tool.Name, name, res.IsError, resultText(res), want)
			}
		}
	}
	if checked < 50 {
		t.Errorf("checked only %d arguments", checked)
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests reached z/OSMF, want none", n)
	}
}

func TestRequiredArgumentsPresence(t *testing.T) {
	tests := []struct {
		name, args, wantError string
	}{
		{"wrong key", `{"system":"MAIN","dataset":"A.B","text":"x"}`, "missing required argument: content"},
		{"null", `{"system":"MAIN","dataset":"A.B","content":null}`, "missing required argument: content"},
		{"several missing", `{"system":"MAIN"}`, "missing required arguments: dataset, content"},
		{"empty content", `{"system":"MAIN","dataset":"A.B","content":""}`, ""},
		{"other case", `{"System":"MAIN","DATASET":"A.B","Content":"x"}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg, requests := readOnlyRegistry(t, false)
			res := callTool(t, reg, "zosmf_write_dataset", tt.args)
			if tt.wantError == "" {
				if res.IsError || requests.Load() != 1 {
					t.Errorf("IsError = %v, text = %q, %d requests; want one successful write", res.IsError, resultText(res), requests.Load())
				}
				return
			}
			if !res.IsError || resultText(res) != tt.wantError || requests.Load() != 0 {
				t.Errorf("IsError = %v, text = %q, %d requests; want %q and no request", res.IsError, resultText(res), requests.Load(), tt.wantError)
			}
		})
	}
}

// Applications rely on these texts.
func TestMissingSystemKeepsItsError(t *testing.T) {
	reg, _ := readOnlyRegistry(t, false)
	for tool, want := range map[string]string{
		"zosmf_write_dataset": "unknown system: ",
		"zoau_exec":           "SSH system not found: ",
		"zosmf_set_password":  "system and password are required",
	} {
		if res := callTool(t, reg, tool, `{}`); !res.IsError || resultText(res) != want {
			t.Errorf("%s: IsError = %v, text = %q, want %q", tool, res.IsError, resultText(res), want)
		}
	}
}
