package tools

import (
	"github.com/cybersorcerer/zosmf-mcp/internal/config"
	"github.com/cybersorcerer/zosmf-mcp/internal/mcp"
	"github.com/cybersorcerer/zosmf-mcp/internal/zosmf"
)

// RegisterAll registers all available MCP tools with the given registry.
// ZOAU tools are only registered if sshReg is non-nil (i.e. ssh_systems is configured).
func RegisterAll(registry *mcp.ToolRegistry, clients *zosmf.ClientRegistry, cfg *config.Config, sshReg *zosmf.SSHClientRegistry) error {
	handlers := []mcp.ToolHandler{
		// Auth tools
		NewSetPasswordTool(clients),
		// Jobs tools
		NewListJobsTool(clients),
		NewGetJobTool(clients),
		NewWaitForJobTool(clients),
		NewGetJobOutputTool(clients),
		NewGetSpoolContentTool(clients, cfg.Resources.InlineMaxBytes),
		NewGetAllSpoolsTool(clients, cfg.Resources.InlineMaxBytes),
		NewSubmitJobTool(clients),
		NewCancelJobTool(clients),
		NewPurgeJobTool(clients),
		NewHoldJobTool(clients),
		NewReleaseJobTool(clients),
		// SMP/E tools
		NewQueryCSITool(clients, cfg),
		// Dataset tools
		NewListDatasetsTool(clients),
		NewListMembersTool(clients),
		NewReadDatasetTool(clients, cfg.Resources.InlineMaxBytes),
		NewWriteDatasetTool(clients),
		NewAcquireDatasetEnqTool(clients),
		NewReleaseDatasetEnqTool(clients),
		// Filesystem tools
		NewListFilesystemsTool(clients),
		NewMountFilesystemTool(clients),
		NewUnmountFilesystemTool(clients),
		NewCreateZFSTool(clients),
		NewDeleteZFSTool(clients),
		// Console tools
		NewIssueCommandTool(clients, nil),
		NewGetHardcopyLogTool(clients),
		// USS Files tools
		NewListUSSFilesTool(clients),
		NewReadUSSFileTool(clients, cfg.Resources.InlineMaxBytes),
		NewWriteUSSFileTool(clients),
		NewCreateUSSFileTool(clients),
		NewDeleteUSSFileTool(clients),
		// Extended Dataset tools
		NewCreateDatasetTool(clients),
		NewDeleteDatasetTool(clients),
		// TSO tool
		NewTSOCommandTool(clients, cfg),
		// Parmlib tools
		NewParmlibValidateTool(clients),
	}

	if sshReg != nil {
		handlers = append(handlers,
			NewZOAUPllTool(sshReg),
			NewZOAUZinfoTool(sshReg),
			NewZOAULlwhenceTool(sshReg),
			NewZOAUParmgrepTool(sshReg),
			NewZOAUParmwhenceTool(sshReg),
			NewZOAUPprocTool(sshReg),
			NewZOAUProcgrepTool(sshReg),
			NewZOAUProcwhenceTool(sshReg),
			NewZOAUVersionTool(sshReg),
			NewZOAUVtoclsTool(sshReg),
			NewZOAUExecTool(sshReg),
		)
	}

	guard := newReadOnlyGuard(cfg)
	for _, h := range handlers {
		h, listed := guard.wrap(requireArguments(h))
		register := registry.Register
		if !listed {
			register = registry.RegisterHidden
		}
		if err := register(h); err != nil {
			return err
		}
	}

	return nil
}
