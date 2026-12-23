package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cybersorcerer/zosmf-mcp/internal/mcp"
	"github.com/cybersorcerer/zosmf-mcp/internal/resources"
	"github.com/cybersorcerer/zosmf-mcp/internal/zosmf"
)

// --- List USS Files ---

type listUSSFilesTool struct {
	clients *zosmf.ClientRegistry
}

type listUSSFilesArgs struct {
	System string `json:"system"`
	Path   string `json:"path"`
}

func NewListUSSFilesTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &listUSSFilesTool{clients: clients}
}

func (t *listUSSFilesTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_list_uss_files",
		Description: "List files and directories in a z/OS Unix System Services (USS) directory. " +
			"Returns for each entry: name, permission mode string, size in bytes, owning UID and user name, " +
			"owning GID and group name, last modification time, and for symlinks the link target. " +
			"Entries are not listed recursively.",
		Annotations: readOnlyTool("List USS Directory"),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system": systemProperty(t.clients.SystemNames()),
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute USS path to list (e.g. '/u/ibmuser', '/usr/lpp')",
				},
			},
			"required": []string{"system", "path"},
		}),
	}
}

func (t *listUSSFilesTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args listUSSFilesArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	files, err := client.ListUSSFiles(ctx, args.Path)
	if err != nil {
		return mcp.ErrorResult("failed to list USS files: " + err.Error()), nil
	}

	data, _ := json.MarshalIndent(files, "", "  ")
	return mcp.TextResult(string(data)), nil
}

// --- Read USS File ---

type readUSSFileTool struct {
	clients   *zosmf.ClientRegistry
	inlineMax int
}

type readUSSFileArgs struct {
	System string `json:"system"`
	Path   string `json:"path"`
	Tag    string `json:"tag,omitempty"`
}

func NewReadUSSFileTool(clients *zosmf.ClientRegistry, inlineMax int) mcp.ToolHandler {
	return &readUSSFileTool{clients: clients, inlineMax: inlineMax}
}

func (t *readUSSFileTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_read_uss_file",
		Description: "Read the content of a z/OS USS file as text. The content is converted according to the " +
			"file's tag, so this is for text files — binary content will come back corrupted.",
		Annotations: readOnlyTool("Read USS File"),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system": systemProperty(t.clients.SystemNames()),
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute USS file path (e.g. '/u/ibmuser/.profile')",
				},
				"tag": map[string]any{
					"type":        "string",
					"description": "Overrides the file's own tag for the conversion, e.g. 't IBM-1047', 't UTF-8' or 'b' (binary). Normally omit it: the tag is looked up, and an untagged file counts as EBCDIC (IBM-1047).",
				},
			},
			"required": []string{"system", "path"},
		}),
	}
}

func (t *readUSSFileTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args readUSSFileArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	content, err := client.ReadUSSFile(ctx, args.Path, args.Tag)
	if err != nil {
		return mcp.ErrorResult("failed to read USS file: " + err.Error()), nil
	}

	link := mcp.ResourceLink(
		resources.USSURI(args.System, args.Path),
		args.Path,
		"full file content",
		"text/plain",
		int64(len(content)),
	)
	return mcp.ToolCallResult{Content: textOrLink(content, t.inlineMax, link)}, nil
}

// --- Write USS File ---

type writeUSSFileTool struct {
	clients *zosmf.ClientRegistry
}

type writeUSSFileArgs struct {
	System  string `json:"system"`
	Path    string `json:"path"`
	Content string `json:"content"`
	Tag     string `json:"tag,omitempty"`
}

func NewWriteUSSFileTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &writeUSSFileTool{clients: clients}
}

func (t *writeUSSFileTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_write_uss_file",
		Description: "Write text content to a z/OS USS file. WARNING: Overwrites the existing content — " +
			"there is no append mode and no backup. The file is created if it does not exist. " +
			"Content is converted to EBCDIC, unless the file is tagged as ASCII, UTF-8 or binary.",
		Annotations: writeTool("Write USS File", true, true, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system": systemProperty(t.clients.SystemNames()),
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute USS file path (e.g. '/u/ibmuser/myscript.sh')",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Text content to write to the file",
				},
				"tag": map[string]any{
					"type":        "string",
					"description": "Overrides the file's own tag for the conversion, e.g. 't IBM-1047', 't UTF-8' or 'b' (binary). Normally omit it: the tag is looked up, and an untagged file counts as EBCDIC (IBM-1047).",
				},
			},
			"required": []string{"system", "path", "content"},
		}),
	}
}

func (t *writeUSSFileTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args writeUSSFileArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	if err := client.WriteUSSFile(ctx, args.Path, args.Content, args.Tag); err != nil {
		return mcp.ErrorResult("failed to write USS file: " + err.Error()), nil
	}

	return mcp.TextResult(fmt.Sprintf("Successfully wrote to %s", args.Path)), nil
}

// --- Create USS File/Directory ---

type createUSSFileTool struct {
	clients *zosmf.ClientRegistry
}

type createUSSFileArgs struct {
	System   string `json:"system"`
	Path     string `json:"path"`
	FileType string `json:"file_type"`
	Mode     string `json:"mode,omitempty"`
}

func NewCreateUSSFileTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &createUSSFileTool{clients: clients}
}

func (t *createUSSFileTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_create_uss_file",
		Description: "Create a new, empty z/OS USS file or directory. Fails if the path already exists. " +
			"The parent directory must exist. To create a file with content in one step, " +
			"use zosmf_write_uss_file instead.",
		Annotations: writeTool("Create USS File or Directory", false, false, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system": systemProperty(t.clients.SystemNames()),
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute USS path for the new file or directory",
				},
				"file_type": map[string]any{
					"type":        "string",
					"description": "Type to create: 'file' or 'dir'",
					"enum":        []string{"file", "dir"},
				},
				"mode": map[string]any{
					"type":        "string",
					"description": "Permissions string (e.g. 'rwxr-xr-x'). Defaults to 'rw-r--r--' for files, 'rwxr-xr-x' for directories.",
				},
			},
			"required": []string{"system", "path", "file_type"},
		}),
	}
}

func (t *createUSSFileTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args createUSSFileArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	if err := client.CreateUSSFile(ctx, args.Path, args.FileType, args.Mode); err != nil {
		return mcp.ErrorResult("failed to create USS file: " + err.Error()), nil
	}

	return mcp.TextResult(fmt.Sprintf("Successfully created %s %s", args.FileType, args.Path)), nil
}

// --- Delete USS File ---

type deleteUSSFileTool struct {
	clients *zosmf.ClientRegistry
}

type deleteUSSFileArgs struct {
	System    string `json:"system"`
	Path      string `json:"path"`
	Recursive bool   `json:"recursive,omitempty"`
}

func NewDeleteUSSFileTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &deleteUSSFileTool{clients: clients}
}

func (t *deleteUSSFileTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name:        "zosmf_delete_uss_file",
		Description: "Delete a z/OS USS file or directory. WARNING: Permanent deletion.",
		Annotations: writeTool("Delete USS File or Directory", true, true, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system": systemProperty(t.clients.SystemNames()),
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute USS path to delete",
				},
				"recursive": map[string]any{
					"type":        "boolean",
					"description": "If true, delete non-empty directories recursively. Default: false.",
				},
			},
			"required": []string{"system", "path"},
		}),
	}
}

func (t *deleteUSSFileTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args deleteUSSFileArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	if err := client.DeleteUSSFile(ctx, args.Path, args.Recursive); err != nil {
		return mcp.ErrorResult("failed to delete USS file: " + err.Error()), nil
	}

	return mcp.TextResult(fmt.Sprintf("Successfully deleted %s", args.Path)), nil
}
