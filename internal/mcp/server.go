package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"
)

type serverState int

const (
	stateUninitialized serverState = iota
	stateInitializing
	stateReady
)

const ServerName = "zosmf-mcp"

// ServerVersion is what a client reads from serverInfo.version in the
// initialize response. main sets it to the version baked into the binary;
// it stays "dev" for a build without ldflags. It was a constant once, which
// meant every release after 0.3.0 announced 0.3.0 to its clients.
var ServerVersion = "dev"

// ResourceProvider is the narrow view the server needs of a resource
// registry. Defined here so internal/mcp does not import the resources
// package, which would create a cycle.
type ResourceProvider interface {
	List() []Resource
	Templates() []ResourceTemplate
	Read(ctx context.Context, uri string) (ResourceContents, error)
}

// Transport defines how the server sends and receives messages.
type Transport interface {
	// Run starts the transport, reading messages and passing them to the handler.
	// It blocks until the transport is closed or the context is cancelled.
	Run(ctx context.Context, handler MessageHandler) error
}

// MessageHandler processes an incoming JSON-RPC message and returns a response.
// For notifications, it returns nil.
type MessageHandler func(ctx context.Context, msg *JSONRPCMessage) *JSONRPCMessage

// Server is the MCP server that manages lifecycle, tools, and message dispatch.
type Server struct {
	mu        sync.RWMutex
	state     serverState
	registry  *ToolRegistry
	resources ResourceProvider
	logger    *log.Logger
	httpMode  bool // when true, initialize resets state per-call (HTTP transport is session-aware)

	maxResultBytes int // cap for one tools/call result; 0 = no cap
}

func NewServer(registry *ToolRegistry, logger *log.Logger) *Server {
	return &Server{
		state:    stateUninitialized,
		registry: registry,
		logger:   logger,
	}
}

func NewHTTPServer(registry *ToolRegistry, logger *log.Logger) *Server {
	return &Server{
		state:    stateReady, // HTTP transport manages session state itself
		registry: registry,
		logger:   logger,
		httpMode: true,
	}
}

// SetResourceProvider attaches a resource registry. When nil, the three
// resources/* methods return method-not-found.
func (s *Server) SetResourceProvider(p ResourceProvider) {
	s.resources = p
}

// SetMaxResultBytes caps the text of every tools/call result at n bytes
// (all content items together). n <= 0 disables the cap.
func (s *Server) SetMaxResultBytes(n int) {
	s.maxResultBytes = n
}

// HandleMessage is the main message dispatcher.
func (s *Server) HandleMessage(ctx context.Context, msg *JSONRPCMessage) *JSONRPCMessage {
	// Handle batch messages
	if msg == nil {
		return NewErrorResponse(nil, ErrCodeInvalidRequest, "empty message")
	}

	// Notifications don't get responses
	if msg.IsNotification() {
		s.handleNotification(msg)
		return nil
	}

	// Responses are ignored (we don't send requests to clients yet)
	if msg.IsResponse() {
		return nil
	}

	// Must be a request
	if !msg.IsRequest() {
		return NewErrorResponse(msg.ID, ErrCodeInvalidRequest, "invalid message")
	}

	return s.handleRequest(ctx, msg)
}

func (s *Server) handleRequest(ctx context.Context, msg *JSONRPCMessage) *JSONRPCMessage {
	s.logger.Printf("--> request id=%s method=%s", msg.ID, msg.Method)

	s.mu.RLock()
	state := s.state
	s.mu.RUnlock()

	// ping is always allowed
	if msg.Method == "ping" {
		resp, err := NewResponse(msg.ID, PingResult{})
		if err != nil {
			return NewErrorResponse(msg.ID, ErrCodeInternal, err.Error())
		}
		return resp
	}

	// In HTTP mode the transport manages session state — initialize is always valid
	if s.httpMode {
		switch msg.Method {
		case "initialize":
			return s.handleInitialize(msg)
		case "tools/list":
			return s.handleToolsList(msg)
		case "tools/call":
			return s.handleToolsCall(ctx, msg)
		case "resources/list":
			return s.handleResourcesList(msg)
		case "resources/templates/list":
			return s.handleResourceTemplatesList(msg)
		case "resources/read":
			return s.handleResourcesRead(ctx, msg)
		default:
			return NewErrorResponse(msg.ID, ErrCodeMethodNotFound,
				fmt.Sprintf("unknown method: %s", msg.Method))
		}
	}

	// Before initialization, only initialize is allowed
	if state == stateUninitialized {
		if msg.Method != "initialize" {
			return NewErrorResponse(msg.ID, ErrCodeInvalidRequest,
				"server not initialized — send 'initialize' first")
		}
		return s.handleInitialize(msg)
	}

	// During initialization (waiting for initialized notification), reject other requests
	if state == stateInitializing {
		return NewErrorResponse(msg.ID, ErrCodeInvalidRequest,
			"server waiting for 'notifications/initialized'")
	}

	// Server is ready — dispatch to method handlers
	switch msg.Method {
	case "initialize":
		return NewErrorResponse(msg.ID, ErrCodeInvalidRequest, "server already initialized")
	case "tools/list":
		return s.handleToolsList(msg)
	case "tools/call":
		return s.handleToolsCall(ctx, msg)
	case "resources/list":
		return s.handleResourcesList(msg)
	case "resources/templates/list":
		return s.handleResourceTemplatesList(msg)
	case "resources/read":
		return s.handleResourcesRead(ctx, msg)
	default:
		return NewErrorResponse(msg.ID, ErrCodeMethodNotFound,
			fmt.Sprintf("unknown method: %s", msg.Method))
	}
}

func (s *Server) handleNotification(msg *JSONRPCMessage) {
	switch msg.Method {
	case "notifications/initialized":
		s.mu.Lock()
		if s.state == stateInitializing {
			s.state = stateReady
			s.logger.Println("server initialized and ready")
		}
		s.mu.Unlock()
	case "notifications/cancelled":
		// The transport stops the request; it knows which session it belongs to.
		s.logger.Printf("received cancellation notification")
	default:
		s.logger.Printf("unknown notification: %s", msg.Method)
	}
}

func (s *Server) handleInitialize(msg *JSONRPCMessage) *JSONRPCMessage {
	var params InitializeParams
	if msg.Params != nil {
		if err := json.Unmarshal(msg.Params, &params); err != nil {
			return NewErrorResponse(msg.ID, ErrCodeInvalidParams, "invalid initialize params")
		}
	}

	s.logger.Printf("initialize request from %s %s (protocol %s)",
		params.ClientInfo.Name, params.ClientInfo.Version, params.ProtocolVersion)

	s.mu.Lock()
	s.state = stateInitializing
	s.mu.Unlock()

	result := InitializeResult{
		ProtocolVersion: ProtocolVersion,
		Capabilities: ServerCapabilities{
			Tools: &ToolsCapability{
				ListChanged: true,
			},
			Resources: &ResourcesCapability{},
		},
		ServerInfo: Implementation{
			Name:    ServerName,
			Version: ServerVersion,
		},
		Instructions: "z/OSMF MCP Server — provides access to z/OS systems via z/OSMF REST API. " +
			"Tools cover jobs and spool output, datasets, USS files, mounted filesystems, console commands and " +
			"the hardcopy log, TSO commands, parmlib checks and SMP/E CSI queries, plus ZOAU and USS commands when " +
			"SSH is configured. They act on a live system with the configured user's authority: prefer read-only " +
			"tools, and use a specific filter, because large results are cut.",
	}

	resp, err := NewResponse(msg.ID, result)
	if err != nil {
		return NewErrorResponse(msg.ID, ErrCodeInternal, err.Error())
	}
	return resp
}

func (s *Server) handleToolsList(msg *JSONRPCMessage) *JSONRPCMessage {
	result, err := s.registry.HandleList(msg.Params)
	if err != nil {
		return NewErrorResponse(msg.ID, ErrCodeInternal, err.Error())
	}

	resp, err := NewResponse(msg.ID, result)
	if err != nil {
		return NewErrorResponse(msg.ID, ErrCodeInternal, err.Error())
	}
	return resp
}

func (s *Server) handleToolsCall(ctx context.Context, msg *JSONRPCMessage) *JSONRPCMessage {
	if msg.Params == nil {
		return NewErrorResponse(msg.ID, ErrCodeInvalidParams, "missing params")
	}

	var p ToolCallParams
	if err := json.Unmarshal(msg.Params, &p); err == nil {
		s.logger.Printf("tool call: %s args=%s", p.Name, formatArgs(p.Arguments))
	}

	start := time.Now()
	result, err := s.registry.HandleCall(ctx, msg.Params)
	elapsed := time.Since(start).Round(time.Millisecond)
	if err != nil {
		s.logger.Printf("<-- tool %s failed in %s: %v", p.Name, elapsed, err)
		return NewErrorResponse(msg.ID, ErrCodeInternal, err.Error())
	}

	status := "ok"
	if result.IsError {
		status = "error"
	}
	rawSize := resultSize(result)
	if s.maxResultBytes > 0 && GuardToolResult(result, s.maxResultBytes) {
		s.logger.Printf("<-- tool %s result truncated: %d -> %d bytes", p.Name, rawSize, resultSize(result))
	}
	s.logger.Printf("<-- tool %s %s in %s (%d bytes)", p.Name, status, elapsed, resultSize(result))

	resp, err := NewResponse(msg.ID, result)
	if err != nil {
		return NewErrorResponse(msg.ID, ErrCodeInternal, err.Error())
	}
	return resp
}

func (s *Server) handleResourcesList(msg *JSONRPCMessage) *JSONRPCMessage {
	if s.resources == nil {
		return NewErrorResponse(msg.ID, ErrCodeMethodNotFound, "resources are not enabled")
	}
	resp, err := NewResponse(msg.ID, ResourcesListResult{Resources: s.resources.List()})
	if err != nil {
		return NewErrorResponse(msg.ID, ErrCodeInternal, err.Error())
	}
	return resp
}

func (s *Server) handleResourceTemplatesList(msg *JSONRPCMessage) *JSONRPCMessage {
	if s.resources == nil {
		return NewErrorResponse(msg.ID, ErrCodeMethodNotFound, "resources are not enabled")
	}
	resp, err := NewResponse(msg.ID, ResourceTemplatesListResult{
		ResourceTemplates: s.resources.Templates(),
	})
	if err != nil {
		return NewErrorResponse(msg.ID, ErrCodeInternal, err.Error())
	}
	return resp
}

func (s *Server) handleResourcesRead(ctx context.Context, msg *JSONRPCMessage) *JSONRPCMessage {
	if s.resources == nil {
		return NewErrorResponse(msg.ID, ErrCodeMethodNotFound, "resources are not enabled")
	}

	var params ResourcesReadParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		return NewErrorResponse(msg.ID, ErrCodeInvalidParams, "invalid resources/read params")
	}
	if params.URI == "" {
		return NewErrorResponse(msg.ID, ErrCodeInvalidParams, "uri is required")
	}

	contents, err := s.resources.Read(ctx, params.URI)
	if err != nil {
		return NewErrorResponse(msg.ID, resourceErrorCode(err), err.Error())
	}

	resp, err := NewResponse(msg.ID, ResourcesReadResult{Contents: []ResourceContents{contents}})
	if err != nil {
		return NewErrorResponse(msg.ID, ErrCodeInternal, err.Error())
	}
	return resp
}
