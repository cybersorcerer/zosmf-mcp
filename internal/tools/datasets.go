package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cybersorcerer/zosmf-mcp/internal/mcp"
	"github.com/cybersorcerer/zosmf-mcp/internal/resources"
	"github.com/cybersorcerer/zosmf-mcp/internal/zosmf"
)

// --- List Datasets ---

type listDatasetsTool struct {
	clients *zosmf.ClientRegistry
}

type listDatasetsArgs struct {
	System  string `json:"system"`
	DSLevel string `json:"dslevel"`
	VolSer  string `json:"volser,omitempty"`
	Start   string `json:"start,omitempty"`
}

func NewListDatasetsTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &listDatasetsTool{clients: clients}
}

func (t *listDatasetsTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_list_datasets",
		Description: "List z/OS datasets matching a pattern. Use standard z/OS dataset level patterns " +
			"(e.g. 'SYS1.PARM*', 'USER.**.JCL'). Returns dataset attributes: DSORG, RECFM, LRECL, BLKSIZE, " +
			"volume serial, creation/reference/expiry dates, used space, migration status, and dataset type (PDS, PDSE, etc.).",
		Annotations: readOnlyTool("List Datasets"),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system": systemProperty(t.clients.SystemNames()),
				"dslevel": map[string]any{
					"type":        "string",
					"description": "Dataset name pattern (e.g. 'SYS1.PARM*', 'USER.**'). Supports * and ** wildcards.",
				},
				"volser": map[string]any{
					"type":        "string",
					"description": "Optional volume serial (1-6 chars, no wildcards). If specified, searches uncatalogued datasets on that volume matching the dslevel pattern.",
				},
				"start": map[string]any{
					"type":        "string",
					"description": "Optional first dataset name to return (max 44 chars, no wildcards). Useful for pagination.",
				},
			},
			"required": []string{"system", "dslevel"},
		}),
	}
}

func (t *listDatasetsTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args listDatasetsArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	datasets, moreRows, err := client.ListDatasets(ctx, args.DSLevel, args.VolSer, args.Start)
	if err != nil {
		return mcp.ErrorResult("failed to list datasets: " + err.Error()), nil
	}

	data, _ := json.MarshalIndent(datasets, "", "  ")
	result := mcp.TextResult(string(data))
	if moreRows {
		result.Content = append(result.Content, mcp.NoteContent(fmt.Sprintf(
			"[zosmf-mcp: INCOMPLETE LIST, z/OSMF returned only the first %d matching datasets. "+
				"Use a more specific dslevel, or call again with 'start' set to the last dataset name shown.]", len(datasets))))
	}
	return result, nil
}

// --- List Members ---

type listMembersTool struct {
	clients *zosmf.ClientRegistry
}

type listMembersArgs struct {
	System  string `json:"system"`
	Dataset string `json:"dataset"`
}

func NewListMembersTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &listMembersTool{clients: clients}
}

func (t *listMembersTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_list_members",
		Description: "List members of a PDS or PDSE dataset on z/OS. Returns member statistics: " +
			"name, version, modification count, creation/modification date and time, " +
			"current/initial/modified line counts, last modifying user, and SCLM indicator.",
		Annotations: readOnlyTool("List PDS Members"),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system": systemProperty(t.clients.SystemNames()),
				"dataset": map[string]any{
					"type":        "string",
					"description": "PDS/PDSE dataset name (e.g. 'SYS1.PARMLIB')",
				},
			},
			"required": []string{"system", "dataset"},
		}),
	}
}

func (t *listMembersTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args listMembersArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	members, moreRows, err := client.ListMembers(ctx, args.Dataset)
	if err != nil {
		return mcp.ErrorResult("failed to list members: " + err.Error()), nil
	}

	data, _ := json.MarshalIndent(members, "", "  ")
	result := mcp.TextResult(string(data))
	if moreRows {
		result.Content = append(result.Content, mcp.NoteContent(fmt.Sprintf(
			"[zosmf-mcp: INCOMPLETE LIST, z/OSMF returned only the first %d members. A member that is not listed "+
				"may still exist: read it by name with zosmf_read_dataset to check.]", len(members))))
	}
	return result, nil
}

// --- Read Dataset ---

type readDatasetTool struct {
	clients   *zosmf.ClientRegistry
	inlineMax int
}

type readDatasetArgs struct {
	System        string `json:"system"`
	Dataset       string `json:"dataset"`
	Encoding      string `json:"encoding,omitempty"`
	Search        string `json:"search,omitempty"`
	Insensitive   *bool  `json:"insensitive,omitempty"`
	MaxReturnSize int    `json:"maxreturnsize,omitempty"`
}

func NewReadDatasetTool(clients *zosmf.ClientRegistry, inlineMax int) mcp.ToolHandler {
	return &readDatasetTool{clients: clients, inlineMax: inlineMax}
}

func (t *readDatasetTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_read_dataset",
		Description: "Read the content of a z/OS sequential dataset or PDS/PDSE member. " +
			"For a PDS member, use the format 'DATASET.NAME(MEMBER)'. " +
			"This takes no lock: to change the content afterwards, read it with zosmf_acquire_dataset_enq instead. " +
			"Optionally performs a server-side search via the z/OSMF search= query parameter; " +
			"when 'search' is supplied the response is a JSON object {content, found, first_match, num_records}.",
		Annotations: readOnlyTool("Read Dataset"),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system": systemProperty(t.clients.SystemNames()),
				"dataset": map[string]any{
					"type":        "string",
					"description": "Dataset name, e.g. 'SYS1.PARMLIB(IEASYS00)' or 'USER.DATA.SEQ'",
				},
				"encoding": map[string]any{
					"type":        "string",
					"description": "Optional EBCDIC code page for z/OSMF conversion, e.g. 'IBM-1141'. Omit to use z/OSMF default (IBM-1047).",
				},
				"search": map[string]any{
					"type":        "string",
					"description": "Optional substring. z/OSMF returns the content starting at the first record that contains the string (case-insensitive by default). Response becomes a JSON object {content, found, first_match, num_records}.",
				},
				"insensitive": map[string]any{
					"type":        "boolean",
					"description": "Default true. Set to false for case-sensitive search.",
				},
				"maxreturnsize": map[string]any{
					"type":        "integer",
					"description": "Max number of records to return when 'search' is set (z/OSMF default 100).",
				},
			},
			"required": []string{"system", "dataset"},
		}),
	}
}

func (t *readDatasetTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args readDatasetArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	if args.Search != "" {
		insensitive := true
		if args.Insensitive != nil {
			insensitive = *args.Insensitive
		}
		res, err := client.ReadDatasetEx(ctx, args.Dataset, args.Encoding, args.Search, insensitive, args.MaxReturnSize)
		if err != nil {
			return mcp.ErrorResult("failed to search dataset: " + err.Error()), nil
		}
		data, _ := json.Marshal(res)
		return mcp.TextResult(string(data)), nil
	}

	content, err := client.ReadDataset(ctx, args.Dataset, args.Encoding)
	if err != nil {
		return mcp.ErrorResult("failed to read dataset: " + err.Error()), nil
	}

	link := mcp.ResourceLink(
		resources.DatasetURI(args.System, args.Dataset),
		args.Dataset,
		"full dataset content",
		"text/plain",
		int64(len(content)),
	)
	return mcp.ToolCallResult{Content: textOrLink(content, t.inlineMax, link)}, nil
}

// --- Write Dataset ---

type writeDatasetTool struct {
	clients *zosmf.ClientRegistry
}

type writeDatasetArgs struct {
	System     string `json:"system"`
	Dataset    string `json:"dataset"`
	Content    string `json:"content"`
	SessionRef string `json:"session_ref"`
	Encoding   string `json:"encoding,omitempty"`
	ReleaseEnq bool   `json:"release_enq,omitempty"`
}

func NewWriteDatasetTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &writeDatasetTool{clients: clients}
}

func (t *writeDatasetTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_write_dataset",
		Description: "Write content to a z/OS sequential dataset or PDS/PDSE member. " +
			"WARNING: This overwrites the existing content. " +
			"For a PDS member, use the format 'DATASET.NAME(MEMBER)'. " +
			"To change existing content: (1) call zosmf_acquire_dataset_enq, which locks the dataset or member and " +
			"returns its current content, (2) edit that content, (3) write it with the session_ref from step 1 and, " +
			"on the last write, release_enq=true. Without these steps nothing is locked between reading and writing, " +
			"and changes that someone else saves in between are lost. " +
			"New content, such as a new member, can be written directly.",
		Annotations: writeTool("Write Dataset", true, true, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system": systemProperty(t.clients.SystemNames()),
				"dataset": map[string]any{
					"type":        "string",
					"description": "Dataset name, e.g. 'USER.JCL(MYJOB)' or 'USER.DATA.SEQ'",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Content to write to the dataset",
				},
				"session_ref": map[string]any{
					"type":        "string",
					"description": "The session_ref returned by zosmf_acquire_dataset_enq. Required when changing existing content under an ENQ; without it, a write fails while the ENQ is held.",
				},
				"encoding": map[string]any{
					"type":        "string",
					"description": "Optional EBCDIC code page for z/OSMF conversion, e.g. 'IBM-1141'. Omit to use z/OSMF default (IBM-1047).",
				},
				"release_enq": map[string]any{
					"type":        "boolean",
					"description": "Set to true on the last write to release the ENQ. Default false: the ENQ stays held for further writes. Only has an effect together with session_ref.",
				},
			},
			"required": []string{"system", "dataset", "content"},
		}),
	}
}

func (t *writeDatasetTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args writeDatasetArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	if err := client.WriteDataset(ctx, args.Dataset, args.Content, args.SessionRef, args.Encoding, args.ReleaseEnq); err != nil {
		return mcp.ErrorResult("failed to write dataset: " + err.Error()), nil
	}

	return mcp.TextResult(fmt.Sprintf("Successfully wrote to %s", args.Dataset)), nil
}

// --- Create Dataset ---

type createDatasetTool struct {
	clients *zosmf.ClientRegistry
}

type createDatasetArgs struct {
	System    string `json:"system"`
	Dataset   string `json:"dataset"`
	DSOrg     string `json:"dsorg"`
	AlcUnit   string `json:"alcunit"`
	Primary   int    `json:"primary"`
	Secondary int    `json:"secondary"`
	RecFm     string `json:"recfm"`
	LRecL     int    `json:"lrecl"`
	BlkSize   int    `json:"blksize,omitempty"`
	DirBlk    int    `json:"dirblk,omitempty"`
	VolSer    string `json:"volser,omitempty"`
	Unit      string `json:"unit,omitempty"`
	StorClass string `json:"storclass,omitempty"`
	MgmtClass string `json:"mgmtclass,omitempty"`
	DataClass string `json:"dataclass,omitempty"`
	DSNType   string `json:"dsntype,omitempty"`
}

func NewCreateDatasetTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &createDatasetTool{clients: clients}
}

func (t *createDatasetTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_create_dataset",
		Description: "Allocate a new z/OS dataset (sequential PS or partitioned PDS/PDSE). " +
			"Fails if the dataset already exists — this is not an overwrite. " +
			"Space is given in the unit selected by alcunit ('TRK' or 'CYL'); for a PDS/PDSE set dsorg to 'PO'.",
		Annotations: writeTool("Allocate Dataset", false, false, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":    systemProperty(t.clients.SystemNames()),
				"dataset":   map[string]any{"type": "string", "description": "Dataset name to create (e.g. 'USER.NEW.DATA')"},
				"dsorg":     map[string]any{"type": "string", "description": "Dataset organization: 'PS' (sequential) or 'PO' (partitioned)", "enum": []string{"PS", "PO"}},
				"alcunit":   map[string]any{"type": "string", "description": "Allocation unit: 'TRK' or 'CYL'", "enum": []string{"TRK", "CYL"}},
				"primary":   map[string]any{"type": "integer", "description": "Primary space allocation"},
				"secondary": map[string]any{"type": "integer", "description": "Secondary space allocation"},
				"recfm":     map[string]any{"type": "string", "description": "Record format: 'FB', 'VB', 'F', 'V', 'U'"},
				"lrecl":     map[string]any{"type": "integer", "description": "Logical record length (e.g. 80, 132, 0 for U)"},
				"blksize":   map[string]any{"type": "integer", "description": "Block size (optional, system will calculate if omitted)"},
				"dirblk":    map[string]any{"type": "integer", "description": "Number of directory blocks (required for PO datasets)"},
				"volser":    map[string]any{"type": "string", "description": "Volume serial (optional)"},
				"unit":      map[string]any{"type": "string", "description": "Unit type (optional)"},
				"storclass": map[string]any{"type": "string", "description": "DFSMS storage class (optional)"},
				"mgmtclass": map[string]any{"type": "string", "description": "DFSMS management class (optional)"},
				"dataclass": map[string]any{"type": "string", "description": "DFSMS data class (optional)"},
				"dsntype":   map[string]any{"type": "string", "description": "Dataset name type, e.g. 'EXTREQ' for PDSE (optional)"},
			},
			"required": []string{"system", "dataset", "dsorg", "alcunit", "primary", "secondary", "recfm", "lrecl"},
		}),
	}
}

func (t *createDatasetTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args createDatasetArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	req := zosmf.CreateDatasetRequest{
		DSOrg:     args.DSOrg,
		AlcUnit:   args.AlcUnit,
		Primary:   args.Primary,
		Secondary: args.Secondary,
		RecFm:     args.RecFm,
		LRecL:     args.LRecL,
		BlkSize:   args.BlkSize,
		DirBlk:    args.DirBlk,
		VolSer:    args.VolSer,
		Unit:      args.Unit,
		StorClass: args.StorClass,
		MgmtClass: args.MgmtClass,
		DataClass: args.DataClass,
		DSNType:   args.DSNType,
	}

	if err := client.CreateDataset(ctx, args.Dataset, req); err != nil {
		return mcp.ErrorResult("failed to create dataset: " + err.Error()), nil
	}

	return mcp.TextResult(fmt.Sprintf("Dataset %s created successfully", args.Dataset)), nil
}

// --- Delete Dataset ---

type deleteDatasetTool struct {
	clients *zosmf.ClientRegistry
}

type deleteDatasetArgs struct {
	System  string `json:"system"`
	Dataset string `json:"dataset"`
}

func NewDeleteDatasetTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &deleteDatasetTool{clients: clients}
}

func (t *deleteDatasetTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name:        "zosmf_delete_dataset",
		Description: "Delete a z/OS dataset or PDS member. WARNING: Permanent deletion. For a PDS member use 'DATASET.NAME(MEMBER)' format.",
		Annotations: writeTool("Delete Dataset", true, true, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":  systemProperty(t.clients.SystemNames()),
				"dataset": map[string]any{"type": "string", "description": "Dataset name or PDS member (e.g. 'USER.DATA' or 'USER.PDS(MEMBER)')"},
			},
			"required": []string{"system", "dataset"},
		}),
	}
}

func (t *deleteDatasetTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args deleteDatasetArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	if err := client.DeleteDataset(ctx, args.Dataset); err != nil {
		return mcp.ErrorResult("failed to delete dataset: " + err.Error()), nil
	}

	return mcp.TextResult(fmt.Sprintf("Dataset %s deleted successfully", args.Dataset)), nil
}

// --- Acquire Dataset ENQ ---

type acquireDatasetEnqTool struct {
	clients *zosmf.ClientRegistry
}

type acquireDatasetEnqArgs struct {
	System   string `json:"system"`
	Dataset  string `json:"dataset"`
	EnqType  string `json:"enq_type"`
	Encoding string `json:"encoding,omitempty"`
}

func NewAcquireDatasetEnqTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &acquireDatasetEnqTool{clients: clients}
}

func (t *acquireDatasetEnqTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_acquire_dataset_enq",
		Description: "Lock an existing z/OS dataset or PDS member for editing; also returns its content. " +
			"Call this before changing existing content. While the ENQ is held, other ISPF or z/OSMF users can " +
			"still read the data, but not edit or write it. " +
			"Returns JSON {session_ref, content}. Pass session_ref to zosmf_write_dataset, with release_enq=true on " +
			"the last write. To give up without writing, call zosmf_release_dataset_enq. " +
			"The ENQ lapses when session_ref is not used for 10 minutes; then acquire it again and start from the " +
			"new content. Fails if someone else is editing the data (e.g. 'Enqueue for QNAME=SPFEDIT failed'): " +
			"do not write in that case, tell the user.",
		Annotations: writeTool("Acquire Dataset ENQ", false, false, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":  systemProperty(t.clients.SystemNames()),
				"dataset": map[string]any{"type": "string", "description": "Dataset name, e.g. 'HLQ.PDS(MEMBER)' or 'HLQ.SEQ'"},
				"enq_type": map[string]any{
					"type":        "string",
					"description": "Lock type. 'exclusive' keeps other editors and writers out; reading stays possible.",
					"enum":        []string{"exclusive"},
				},
				"encoding": map[string]any{
					"type":        "string",
					"description": "Optional EBCDIC code page for z/OSMF conversion, e.g. 'IBM-1141'. Omit to use z/OSMF default (IBM-1047).",
				},
			},
			"required": []string{"system", "dataset", "enq_type"},
		}),
	}
}

func (t *acquireDatasetEnqTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args acquireDatasetEnqArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	content, sessionRef, err := client.AcquireDatasetEnq(ctx, args.Dataset, args.EnqType, args.Encoding)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	data, _ := json.Marshal(map[string]string{"session_ref": sessionRef, "content": content})
	return mcp.TextResult(string(data)), nil
}

// --- Release Dataset ENQ ---

type releaseDatasetEnqTool struct {
	clients *zosmf.ClientRegistry
}

type releaseDatasetEnqArgs struct {
	System     string `json:"system"`
	Dataset    string `json:"dataset"`
	SessionRef string `json:"session_ref"`
}

func NewReleaseDatasetEnqTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &releaseDatasetEnqTool{clients: clients}
}

func (t *releaseDatasetEnqTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name:        "zosmf_release_dataset_enq",
		Description: "Release an ENQ on a z/OS dataset without writing. Pass the session_ref returned by zosmf_acquire_dataset_enq. Not needed after a zosmf_write_dataset call with release_enq=true.",
		Annotations: writeTool("Release Dataset ENQ", false, true, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":      systemProperty(t.clients.SystemNames()),
				"dataset":     map[string]any{"type": "string", "description": "Same dataset name used when acquiring the ENQ"},
				"session_ref": map[string]any{"type": "string", "description": "Session reference returned by zosmf_acquire_dataset_enq"},
			},
			"required": []string{"system", "dataset", "session_ref"},
		}),
	}
}

func (t *releaseDatasetEnqTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args releaseDatasetEnqArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	if err := client.ReleaseDatasetEnq(ctx, args.Dataset, args.SessionRef); err != nil {
		// Non-fatal: log but don't error — ENQ will time out on z/OS
		w, _ := json.Marshal(map[string]string{"warning": "release ENQ failed (non-fatal): " + err.Error()})
		return mcp.TextResult(string(w)), nil
	}

	return mcp.TextResult(`{}`), nil
}
