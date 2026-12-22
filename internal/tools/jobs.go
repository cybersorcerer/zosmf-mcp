package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cybersorcerer/zosmf-mcp/internal/mcp"
	"github.com/cybersorcerer/zosmf-mcp/internal/resources"
	"github.com/cybersorcerer/zosmf-mcp/internal/zosmf"
)

// --- List Jobs ---

type listJobsTool struct {
	clients *zosmf.ClientRegistry
}

type listJobsArgs struct {
	System   string `json:"system"`
	Owner    string `json:"owner,omitempty"`
	Prefix   string `json:"prefix,omitempty"`
	JobID    string `json:"jobid,omitempty"`
	Status   string `json:"status,omitempty"`
	ExecData bool   `json:"exec_data,omitempty"`
}

// listJobsLimit is how many jobs z/OSMF returns when a request sets no
// max-jobs. It is also the highest value max-jobs accepts.
const listJobsLimit = 1000

func NewListJobsTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &listJobsTool{clients: clients}
}

func (t *listJobsTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_list_jobs",
		Description: "List z/OS jobs on a system. Filter by owner, job name prefix, job ID, and/or status (ACTIVE, OUTPUT, INPUT). " +
			"To list ALL jobs (not just your own), set owner and prefix to '*'. " +
			"Set exec_data=true to include execution timestamps (exec-started, exec-ended, exec-submitted, exec-system, exec-member).",
		Annotations: readOnlyTool("List Jobs"),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system": systemProperty(t.clients.SystemNames()),
				"owner": map[string]any{
					"type":        "string",
					"description": "Job owner (TSO user ID). Use '*' for all owners. Supports wildcards (e.g. 'SYS*'). Defaults to the authenticated user if omitted.",
				},
				"prefix": map[string]any{
					"type":        "string",
					"description": "Job name prefix filter. Use '*' for all job names. Supports wildcards (e.g. 'IEF*'). Defaults to the authenticated user's prefix if omitted.",
				},
				"jobid": map[string]any{
					"type":        "string",
					"description": "Job ID filter (e.g. JOB12345). Mutually exclusive with user-correlator. Folded to uppercase.",
				},
				"status": map[string]any{
					"type":        "string",
					"description": "Job status filter: ACTIVE, OUTPUT, or INPUT. If omitted, all statuses are returned.",
					"enum":        []string{"ACTIVE", "OUTPUT", "INPUT"},
				},
				"exec_data": map[string]any{
					"type":        "boolean",
					"description": "If true, include exec-started, exec-ended, exec-member, exec-system fields in the response (adds exec-data=Y query parameter).",
				},
			},
			"required": []string{"system"},
		}),
	}
}

func (t *listJobsTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args listJobsArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	jobs, err := client.ListJobs(ctx, zosmf.ListJobsParams{
		Owner:    args.Owner,
		Prefix:   args.Prefix,
		JobID:    args.JobID,
		Status:   args.Status,
		ExecData: args.ExecData,
	})
	if err != nil {
		return mcp.ErrorResult("failed to list jobs: " + err.Error()), nil
	}

	data, _ := json.MarshalIndent(jobs, "", "  ")
	result := mcp.TextResult(string(data))
	if len(jobs) >= listJobsLimit {
		result.Content = append(result.Content, mcp.NoteContent(fmt.Sprintf(
			"[zosmf-mcp: LIST MAY BE INCOMPLETE, z/OSMF returns at most %d jobs and does not say whether more match. "+
				"Narrow the request with owner, prefix or status.]", listJobsLimit)))
	}
	return result, nil
}

// --- Get Job ---

type getJobTool struct {
	clients *zosmf.ClientRegistry
}

type getJobArgs struct {
	System  string `json:"system"`
	JobName string `json:"job_name"`
	JobID   string `json:"job_id"`
}

func NewGetJobTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &getJobTool{clients: clients}
}

func (t *getJobTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name:        "zosmf_get_job",
		Description: "Get details of a specific z/OS job including status, return code, execution data (exec-system, exec-member, exec-submitted, exec-started, exec-ended) and step data (step name, number, completion code) for all completed steps.",
		Annotations: readOnlyTool("Get Job Details"),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":   systemProperty(t.clients.SystemNames()),
				"job_name": map[string]any{"type": "string", "description": "Job name (e.g. MYJOB1)"},
				"job_id":   map[string]any{"type": "string", "description": "Job ID (e.g. JOB12345)"},
			},
			"required": []string{"system", "job_name", "job_id"},
		}),
	}
}

func (t *getJobTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args getJobArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	job, err := client.GetJob(ctx, args.JobName, args.JobID)
	if err != nil {
		return mcp.ErrorResult("failed to get job: " + err.Error()), nil
	}

	data, _ := json.MarshalIndent(job, "", "  ")
	return mcp.TextResult(string(data)), nil
}

// --- Wait for Job ---

// Many MCP clients give up on a tool call after 60 seconds, so the default
// stays below that.
const (
	defaultJobWaitSeconds = 50
	maxJobWaitSeconds     = 600
)

type waitForJobTool struct {
	clients *zosmf.ClientRegistry
}

type waitForJobArgs struct {
	System         string `json:"system"`
	JobName        string `json:"job_name"`
	JobID          string `json:"job_id"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

func NewWaitForJobTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &waitForJobTool{clients: clients}
}

func (t *waitForJobTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_wait_for_job",
		Description: "Wait until a z/OS job has ended and return the same details as zosmf_get_job. " +
			"Use this after zosmf_submit_job instead of polling zosmf_get_job. " +
			"The job has ended when status is OUTPUT; retcode then tells how (e.g. 'CC 0000', 'ABEND S0C4', 'JCL ERROR'). " +
			"If the job is still waiting or running after timeout_seconds, its current state is returned with a note; " +
			"the job is not affected, and the tool can be called again.",
		Annotations: readOnlyTool("Wait for Job"),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":   systemProperty(t.clients.SystemNames()),
				"job_name": map[string]any{"type": "string", "description": "Job name (e.g. MYJOB1)"},
				"job_id":   map[string]any{"type": "string", "description": "Job ID (e.g. JOB12345)"},
				"timeout_seconds": map[string]any{
					"type":    "integer",
					"minimum": 1,
					"maximum": maxJobWaitSeconds,
					"description": fmt.Sprintf("How long to wait, up to %d. Default %d, because many MCP clients give up on a call after 60 seconds.",
						maxJobWaitSeconds, defaultJobWaitSeconds),
				},
			},
			"required": []string{"system", "job_name", "job_id"},
		}),
	}
}

func (t *waitForJobTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args waitForJobArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}
	if args.TimeoutSeconds < 0 || args.TimeoutSeconds > maxJobWaitSeconds {
		return mcp.ErrorResult(fmt.Sprintf("timeout_seconds must be between 1 and %d", maxJobWaitSeconds)), nil
	}
	if args.TimeoutSeconds == 0 {
		args.TimeoutSeconds = defaultJobWaitSeconds
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	job, err := client.WaitForJob(ctx, args.JobName, args.JobID, time.Duration(args.TimeoutSeconds)*time.Second)
	if err != nil {
		return mcp.ErrorResult("failed to wait for job: " + err.Error()), nil
	}

	data, _ := json.MarshalIndent(job, "", "  ")
	res := mcp.TextResult(string(data))
	if job.Status != "OUTPUT" {
		res.Content = append(res.Content, mcp.NoteContent(fmt.Sprintf(
			"[zosmf-mcp: the job has not ended after %d seconds, its status is %s. Call zosmf_wait_for_job again to keep waiting.]",
			args.TimeoutSeconds, job.Status)))
	}
	return res, nil
}

// --- Get Job Output (spool file list) ---

type getJobOutputTool struct {
	clients *zosmf.ClientRegistry
}

func NewGetJobOutputTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &getJobOutputTool{clients: clients}
}

func (t *getJobOutputTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name:        "zosmf_get_job_output",
		Description: "List spool files (DD names) of a z/OS job. Use zosmf_get_spool_content to read individual spool file contents.",
		Annotations: readOnlyTool("List Job Spool Files"),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":   systemProperty(t.clients.SystemNames()),
				"job_name": map[string]any{"type": "string", "description": "Job name"},
				"job_id":   map[string]any{"type": "string", "description": "Job ID"},
			},
			"required": []string{"system", "job_name", "job_id"},
		}),
	}
}

func (t *getJobOutputTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args getJobArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	files, err := client.GetJobFiles(ctx, args.JobName, args.JobID)
	if err != nil {
		return mcp.ErrorResult("failed to get job files: " + err.Error()), nil
	}

	data, _ := json.MarshalIndent(files, "", "  ")
	return mcp.TextResult(string(data)), nil
}

// --- Get Spool Content ---

type getSpoolContentTool struct {
	clients   *zosmf.ClientRegistry
	inlineMax int
}

type getSpoolContentArgs struct {
	System  string          `json:"system"`
	JobName string          `json:"job_name"`
	JobID   string          `json:"job_id"`
	FileID  json.RawMessage `json:"file_id"`

	Search        string          `json:"search,omitempty"`
	Research      string          `json:"research,omitempty"`
	CaseSensitive bool            `json:"case_sensitive,omitempty"`
	MaxRecords    json.RawMessage `json:"max_records,omitempty"`
	RecordRange   string          `json:"record_range,omitempty"`
}

func NewGetSpoolContentTool(clients *zosmf.ClientRegistry, inlineMax int) mcp.ToolHandler {
	return &getSpoolContentTool{clients: clients, inlineMax: inlineMax}
}

func (t *getSpoolContentTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_get_spool_content",
		Description: "Read the content of a specific spool file (DD) from a z/OS job. Use zosmf_get_job_output first to get available file IDs. " +
			"For large files (SYSPRINT, compile/link listings) prefer a server-side filter: 'search' or 'research' " +
			"returns records starting at the first match (up to 'max_records', default 100); 'record_range' reads only a slice.",
		Annotations: readOnlyTool("Read Spool File"),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":   systemProperty(t.clients.SystemNames()),
				"job_name": map[string]any{"type": "string", "description": "Job name"},
				"job_id":   map[string]any{"type": "string", "description": "Job ID"},
				"file_id":  map[string]any{"type": "string", "description": "Spool file ID (from zosmf_get_job_output)"},
				"search": map[string]any{"type": "string",
					"description": "Substring; return records starting at the first matching record. Cannot be combined with 'research'."},
				"research": map[string]any{"type": "string",
					"description": "Extended regular expression, e.g. 'ABEND|IEF142I'; return records starting at the first match."},
				"case_sensitive": map[string]any{"type": "boolean",
					"description": "Match search/research case-sensitively (default: case-insensitive). Requires search or research."},
				"max_records": map[string]any{"type": "integer",
					"description": "Maximum records returned with search/research (z/OSMF default 100). Requires search or research."},
				"record_range": map[string]any{"type": "string",
					"description": "Records to read: 'SSS-EEE' (0-based, inclusive; EEE=0 means to the end) or 'SSS,NNN' (start, count). " +
						"With search/research it limits the range searched."},
			},
			"required": []string{"system", "job_name", "job_id", "file_id"},
		}),
	}
}

func (t *getSpoolContentTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args getSpoolContentArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	var fileID int
	// file_id may arrive as integer or quoted string — handle both
	raw := string(args.FileID)
	raw = strings.Trim(raw, `"`)
	if _, err := fmt.Sscanf(raw, "%d", &fileID); err != nil {
		return mcp.ErrorResult("invalid file_id: " + err.Error()), nil
	}

	opts := zosmf.SpoolReadOptions{
		Search:        args.Search,
		Research:      args.Research,
		CaseSensitive: args.CaseSensitive,
		RecordRange:   strings.TrimSpace(args.RecordRange),
	}
	if string(args.MaxRecords) == "null" {
		args.MaxRecords = nil // some clients send null for unset optional parameters
	}
	if len(args.MaxRecords) > 0 {
		// max_records may arrive as integer or quoted string — handle both
		if _, err := fmt.Sscanf(strings.Trim(string(args.MaxRecords), `"`), "%d", &opts.MaxReturnSize); err != nil {
			return mcp.ErrorResult("invalid max_records: " + err.Error()), nil
		}
		if opts.MaxReturnSize < 1 {
			return mcp.ErrorResult("invalid max_records: must be a positive integer"), nil
		}
	}
	if opts.Search == "" && opts.Research == "" && (opts.CaseSensitive || len(args.MaxRecords) > 0) {
		return mcp.ErrorResult("case_sensitive and max_records require search or research"), nil
	}
	if opts.RecordRange != "" && !validRecordRange(opts.RecordRange) {
		return mcp.ErrorResult("invalid record_range: use 'SSS-EEE' or 'SSS,NNN' with non-negative integers"), nil
	}
	if !opts.IsZero() {
		res, err := client.GetJobFileContentEx(ctx, args.JobName, args.JobID, fileID, opts)
		if err != nil {
			return mcp.ErrorResult("failed to get spool content: " + err.Error()), nil
		}
		if opts.Search != "" || opts.Research != "" {
			// Cut the records here, not in the central result cap: that cap
			// would cut the JSON mid-string and drop the match fields after it.
			if len(res.Content) > t.inlineMax {
				head := res.Content[:t.inlineMax]
				if i := strings.LastIndexByte(head, '\n'); i > 0 {
					head = head[:i+1]
				}
				res.Content, res.Truncated = head, true
			}
			data, _ := json.Marshal(res)
			return mcp.TextResult(string(data)), nil
		}
		return mcp.TextResult(res.Content), nil
	}

	content, err := client.GetJobFileContent(ctx, args.JobName, args.JobID, fileID)
	if err != nil {
		return mcp.ErrorResult("failed to get spool content: " + err.Error()), nil
	}

	link := mcp.ResourceLink(
		resources.SpoolURI(args.System, args.JobName, args.JobID, fileID),
		fmt.Sprintf("%s.%s.spool.%d", args.JobName, args.JobID, fileID),
		"full spool file content",
		"text/plain",
		int64(len(content)),
	)
	return mcp.ToolCallResult{Content: textOrLink(content, t.inlineMax, link)}, nil
}

// --- Get All Spools ---

type getAllSpoolsTool struct {
	clients   *zosmf.ClientRegistry
	inlineMax int
}

func NewGetAllSpoolsTool(clients *zosmf.ClientRegistry, inlineMax int) mcp.ToolHandler {
	return &getAllSpoolsTool{clients: clients, inlineMax: inlineMax}
}

func (t *getAllSpoolsTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name:        "zosmf_get_all_spools",
		Description: "Read the spool files of a z/OS job. Small files are returned in full; files that would not fit are returned as resource links which can be read individually.",
		Annotations: readOnlyTool("Read All Spool Files"),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":   systemProperty(t.clients.SystemNames()),
				"job_name": map[string]any{"type": "string", "description": "Job name"},
				"job_id":   map[string]any{"type": "string", "description": "Job ID"},
			},
			"required": []string{"system", "job_name", "job_id"},
		}),
	}
}

func (t *getAllSpoolsTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args getJobArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	files, err := client.GetJobFiles(ctx, args.JobName, args.JobID)
	if err != nil {
		return mcp.ErrorResult("failed to get job files: " + err.Error()), nil
	}

	var contents []mcp.Content
	budget := t.inlineMax

	for _, f := range files {
		uri := resources.SpoolURI(args.System, args.JobName, args.JobID, f.ID)
		desc := fmt.Sprintf("%s (step: %s)", f.DDName, f.StepName)

		// z/OSMF already reported the size in the directory call, so a file
		// that cannot fit need not be pulled over the wire at all. The size
		// is omitempty and unreliable while a job is still running, so an
		// absent byte-count falls back to fetch-then-measure; a file that
		// still fits is fetched; and an oversized *first* file is fetched
		// anyway, because the preview below needs its content.
		if f.ByteCount > 0 && f.ByteCount > int64(budget) && len(contents) > 0 {
			contents = append(contents, mcp.ResourceLink(uri, f.DDName, desc, "text/plain", f.ByteCount))
			continue
		}

		content, err := client.GetJobFileContent(ctx, args.JobName, args.JobID, f.ID)
		if err != nil {
			contents = append(contents, mcp.TextContent(
				fmt.Sprintf("--- %s ---\n(error: %s)\n\n", desc, err.Error())))
			continue
		}

		link := mcp.ResourceLink(uri, f.DDName, desc, "text/plain", int64(len(content)))

		switch {
		case len(content) <= budget:
			contents = append(contents, mcp.TextContent(
				fmt.Sprintf("--- %s ---\n%s\n\n", desc, content)))
			budget -= len(content)

		case len(contents) == 0:
			// Nothing inline yet — emit a preview so the result is never a
			// bare pointer, then the link.
			contents = append(contents,
				mcp.TextContent(fmt.Sprintf("--- %s (truncated) ---\n%s\n\n", desc, preview(content))),
				link)
			budget = 0

		default:
			contents = append(contents, link)
		}
	}

	return mcp.ToolCallResult{Content: contents}, nil
}

// --- Submit Job ---

type submitJobTool struct {
	clients *zosmf.ClientRegistry
}

type submitJobArgs struct {
	System  string `json:"system"`
	JCL     string `json:"jcl,omitempty"`
	Dataset string `json:"dataset,omitempty"`
}

func NewSubmitJobTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &submitJobTool{clients: clients}
}

func (t *submitJobTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_submit_job",
		Description: "Submit a z/OS job. Provide either inline JCL or a dataset name containing the JCL. " +
			"Returns the job name and job ID immediately — the job is not finished at that point. " +
			"Call zosmf_wait_for_job with the returned job_name and job_id until status is OUTPUT, " +
			"then read the result with zosmf_get_all_spools.",
		Annotations: writeTool("Submit Job", false, false, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":  systemProperty(t.clients.SystemNames()),
				"jcl":     map[string]any{"type": "string", "description": "Inline JCL to submit"},
				"dataset": map[string]any{"type": "string", "description": "Dataset name containing JCL (e.g. USER.JCL(MYJOB))"},
			},
			"required": []string{"system"},
		}),
	}
}

func (t *submitJobTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args submitJobArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	if args.JCL == "" && args.Dataset == "" {
		return mcp.ErrorResult("either 'jcl' or 'dataset' must be provided"), nil
	}
	if args.JCL != "" && args.Dataset != "" {
		return mcp.ErrorResult("provide either 'jcl' or 'dataset', not both"), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	var job *zosmf.Job
	if args.JCL != "" {
		job, err = client.SubmitJobJCL(ctx, args.JCL)
	} else {
		job, err = client.SubmitJobDataset(ctx, args.Dataset)
	}
	if err != nil {
		return mcp.ErrorResult("failed to submit job: " + err.Error()), nil
	}

	data, _ := json.MarshalIndent(job, "", "  ")
	return mcp.TextResult(fmt.Sprintf("Job submitted successfully:\n%s", string(data))), nil
}

// --- Cancel Job ---

type cancelJobTool struct {
	clients *zosmf.ClientRegistry
}

func NewCancelJobTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &cancelJobTool{clients: clients}
}

func (t *cancelJobTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_cancel_job",
		Description: "Cancel a running z/OS job. WARNING: This interrupts work in progress — the job stops at " +
			"an arbitrary point and may leave partial output or held resources behind. " +
			"The job stays on the spool; use zosmf_purge_job to remove it.",
		Annotations: writeTool("Cancel Job", true, true, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":   systemProperty(t.clients.SystemNames()),
				"job_name": map[string]any{"type": "string", "description": "Job name"},
				"job_id":   map[string]any{"type": "string", "description": "Job ID"},
			},
			"required": []string{"system", "job_name", "job_id"},
		}),
	}
}

func (t *cancelJobTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args getJobArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	if err := client.CancelJob(ctx, args.JobName, args.JobID); err != nil {
		return mcp.ErrorResult("failed to cancel job: " + err.Error()), nil
	}

	return mcp.TextResult(fmt.Sprintf("Job %s (%s) cancelled successfully", args.JobName, args.JobID)), nil
}

// --- Purge Job ---

type purgeJobTool struct {
	clients *zosmf.ClientRegistry
}

func NewPurgeJobTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &purgeJobTool{clients: clients}
}

func (t *purgeJobTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_purge_job",
		Description: "Purge (delete) a z/OS job's output from the spool. WARNING: Permanent — the job's spool " +
			"files cannot be read afterwards. Read anything you need with zosmf_get_all_spools first.",
		Annotations: writeTool("Purge Job", true, true, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":   systemProperty(t.clients.SystemNames()),
				"job_name": map[string]any{"type": "string", "description": "Job name"},
				"job_id":   map[string]any{"type": "string", "description": "Job ID"},
			},
			"required": []string{"system", "job_name", "job_id"},
		}),
	}
}

func (t *purgeJobTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args getJobArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	if err := client.PurgeJob(ctx, args.JobName, args.JobID); err != nil {
		return mcp.ErrorResult("failed to purge job: " + err.Error()), nil
	}

	return mcp.TextResult(fmt.Sprintf("Job %s (%s) purged successfully", args.JobName, args.JobID)), nil
}

// --- Hold Job ---

type holdJobTool struct {
	clients *zosmf.ClientRegistry
}

func NewHoldJobTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &holdJobTool{clients: clients}
}

func (t *holdJobTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_hold_job",
		Description: "Place a z/OS job on hold. A held job stays in the queue and does not run until it is " +
			"released with zosmf_release_job.",
		Annotations: writeTool("Hold Job", false, true, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":   systemProperty(t.clients.SystemNames()),
				"job_name": map[string]any{"type": "string", "description": "Job name"},
				"job_id":   map[string]any{"type": "string", "description": "Job ID"},
			},
			"required": []string{"system", "job_name", "job_id"},
		}),
	}
}

func (t *holdJobTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args getJobArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	if err := client.HoldJob(ctx, args.JobName, args.JobID); err != nil {
		return mcp.ErrorResult("failed to hold job: " + err.Error()), nil
	}

	return mcp.TextResult(fmt.Sprintf("Job %s (%s) placed on hold", args.JobName, args.JobID)), nil
}

// --- Release Job ---

type releaseJobTool struct {
	clients *zosmf.ClientRegistry
}

func NewReleaseJobTool(clients *zosmf.ClientRegistry) mcp.ToolHandler {
	return &releaseJobTool{clients: clients}
}

func (t *releaseJobTool) Definition() mcp.Tool {
	return mcp.Tool{
		Name: "zosmf_release_job",
		Description: "Release a held z/OS job so it becomes eligible to run again. " +
			"Use this to undo a zosmf_hold_job, or to release a job submitted with TYPRUN=HOLD.",
		Annotations: writeTool("Release Job", false, true, false),
		InputSchema: mustJSON(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"system":   systemProperty(t.clients.SystemNames()),
				"job_name": map[string]any{"type": "string", "description": "Job name"},
				"job_id":   map[string]any{"type": "string", "description": "Job ID"},
			},
			"required": []string{"system", "job_name", "job_id"},
		}),
	}
}

func (t *releaseJobTool) Execute(ctx context.Context, arguments json.RawMessage) (mcp.ToolCallResult, error) {
	var args getJobArgs
	if err := json.Unmarshal(arguments, &args); err != nil {
		return mcp.ErrorResult("invalid arguments: " + err.Error()), nil
	}

	client, err := t.clients.Get(args.System)
	if err != nil {
		return mcp.ErrorResult(err.Error()), nil
	}

	if err := client.ReleaseJob(ctx, args.JobName, args.JobID); err != nil {
		return mcp.ErrorResult("failed to release job: " + err.Error()), nil
	}

	return mcp.TextResult(fmt.Sprintf("Job %s (%s) released", args.JobName, args.JobID)), nil
}

// --- Helpers ---

func mustJSON(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

// validRecordRange accepts the two X-IBM-Record-Range forms documented by
// z/OSMF: "SSS-EEE" and "SSS,NNN", both with non-negative integers.
func validRecordRange(s string) bool {
	sep := strings.IndexAny(s, "-,")
	if sep <= 0 || sep == len(s)-1 {
		return false
	}
	for _, part := range []string{s[:sep], s[sep+1:]} {
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}
