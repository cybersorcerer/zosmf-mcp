package mcp

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func runStdio(ctx context.Context, in io.Reader, out io.Writer, handler MessageHandler) <-chan error {
	done := make(chan error, 1)
	go func() { done <- NewStdioTransportWithIO(in, out, discardLogger()).Run(ctx, handler) }()
	return done
}

func waitStopped(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("transport still running")
		return nil
	}
}

// SIGTERM cancels the context while the client keeps stdin open. The read
// on stdin blocks, so the transport must not wait for it.
func TestStdioStopsOnCancelWhileStdinIsOpen(t *testing.T) {
	stdin, client := io.Pipe()
	defer func() { _ = client.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	done := runStdio(ctx, stdin, io.Discard, echoHandler)

	cancel()

	_ = waitStopped(t, done)
}

func TestStdioStopsOnCancelDuringAToolCall(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	done := runStdio(ctx, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`+"\n"), io.Discard,
		func(context.Context, *JSONRPCMessage) *JSONRPCMessage {
			close(started)
			<-release
			return nil
		})
	<-started

	cancel()

	_ = waitStopped(t, done)
}

func TestStdioAnswersEverythingBeforeStdinCloses(t *testing.T) {
	var out strings.Builder
	in := `{"jsonrpc":"2.0","id":1,"method":"a"}` + "\n" + `[{"jsonrpc":"2.0","id":2,"method":"b"}]` + "\n"

	if err := waitStopped(t, runStdio(context.Background(), strings.NewReader(in), &out, echoHandler)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"id":1`) || !strings.HasPrefix(lines[1], "[") {
		t.Errorf("output = %q", out.String())
	}
}
