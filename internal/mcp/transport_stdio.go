package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"sync"
)

// StdioTransport implements the MCP stdio transport.
// It reads newline-delimited JSON from stdin and writes responses to stdout.
type StdioTransport struct {
	reader  io.Reader
	writer  io.Writer
	logger  *log.Logger
	mu      sync.Mutex // protects writer
	running runningRequests
}

func NewStdioTransport(logger *log.Logger) *StdioTransport {
	return &StdioTransport{
		reader: os.Stdin,
		writer: os.Stdout,
		logger: logger,
	}
}

// NewStdioTransportWithIO creates a stdio transport with custom reader/writer (for testing).
func NewStdioTransportWithIO(reader io.Reader, writer io.Writer, logger *log.Logger) *StdioTransport {
	return &StdioTransport{
		reader: reader,
		writer: writer,
		logger: logger,
	}
}

// maxMessageBytes limits one message from a client, on every transport. It
// leaves room for large file content.
const maxMessageBytes = 10 * 1024 * 1024

// Run returns as soon as ctx is cancelled, even while a read on stdin or a
// tool call is still blocking; the process is about to exit then.
func (t *StdioTransport) Run(ctx context.Context, handler MessageHandler) error {
	done := make(chan error, 1)
	go func() { done <- t.serve(ctx, handler) }()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// isSlow reports whether a request may wait for z/OS. Such requests run
// concurrently, so that a ping or a cancellation is not stuck behind them.
func isSlow(msg *JSONRPCMessage) bool {
	return msg.Method == "tools/call" || msg.Method == "resources/read"
}

func (t *StdioTransport) serve(ctx context.Context, handler MessageHandler) error {
	var calls sync.WaitGroup
	defer calls.Wait() // stdin may close before the last response is written

	scanner := bufio.NewScanner(t.reader)
	scanner.Buffer(make([]byte, 0, 64*1024), maxMessageBytes)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		// Try to parse as a batch (array) first
		if line[0] == '[' {
			t.handleBatch(ctx, &calls, line, handler)
			continue
		}

		// Single message
		var msg JSONRPCMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			t.logger.Printf("failed to parse message: %v", err)
			errResp := NewErrorResponse(nil, ErrCodeParse, "parse error")
			t.writeMessage(errResp)
			continue
		}

		if msg.Method == "notifications/cancelled" {
			t.running.cancel("", msg.Params)
		}
		if !isSlow(&msg) {
			if resp := handler(ctx, &msg); resp != nil {
				t.writeMessage(resp)
			}
			continue
		}
		reqCtx, done := t.running.start(ctx, "", &msg)
		calls.Go(func() {
			defer done()
			// The client expects no response to a request it cancelled.
			if resp := handler(reqCtx, &msg); resp != nil && reqCtx.Err() == nil {
				t.writeMessage(resp)
			}
		})
	}

	if err := scanner.Err(); err != nil {
		return fmt.Errorf("stdin read error: %w", err)
	}

	// EOF on stdin — clean shutdown
	t.logger.Println("stdin closed, stdio transport ended")
	return nil
}

func (t *StdioTransport) handleBatch(ctx context.Context, calls *sync.WaitGroup, data []byte, handler MessageHandler) {
	var batch []JSONRPCMessage
	if err := json.Unmarshal(data, &batch); err != nil {
		t.logger.Printf("failed to parse batch: %v", err)
		errResp := NewErrorResponse(nil, ErrCodeParse, "parse error")
		t.writeMessage(errResp)
		return
	}

	// Register every request before the first one runs, so that a
	// cancellation finds those still waiting for their turn, too.
	type request struct {
		ctx  context.Context
		done func()
	}
	requests := make([]request, len(batch))
	slow := false
	for i := range batch {
		if batch[i].Method == "notifications/cancelled" {
			t.running.cancel("", batch[i].Params)
		}
		requests[i].ctx, requests[i].done = t.running.start(ctx, "", &batch[i])
		slow = slow || isSlow(&batch[i])
	}

	run := func() {
		var responses []*JSONRPCMessage
		for i, req := range requests {
			if resp := handler(req.ctx, &batch[i]); resp != nil && req.ctx.Err() == nil {
				responses = append(responses, resp)
			}
			req.done()
		}
		if len(responses) > 0 {
			t.writeBatch(responses)
		}
	}
	if slow {
		calls.Go(run)
	} else {
		run()
	}
}

func (t *StdioTransport) writeMessage(msg *JSONRPCMessage) {
	data, err := json.Marshal(msg)
	if err != nil {
		t.logger.Printf("failed to marshal response: %v", err)
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	_, _ = fmt.Fprintf(t.writer, "%s\n", data)
}

func (t *StdioTransport) writeBatch(msgs []*JSONRPCMessage) {
	data, err := json.Marshal(msgs)
	if err != nil {
		t.logger.Printf("failed to marshal batch response: %v", err)
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	_, _ = fmt.Fprintf(t.writer, "%s\n", data)
}
