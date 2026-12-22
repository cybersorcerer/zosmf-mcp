package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const cancelLine = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`
const callLine = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"slow"}}`

// slowHandler blocks tools/call until its context is cancelled or release is
// closed, and answers everything else at once.
type slowHandler struct {
	started   chan struct{}
	cancelled chan struct{}
	release   chan struct{}
}

func newSlowHandler() *slowHandler {
	return &slowHandler{make(chan struct{}, 8), make(chan struct{}, 8), make(chan struct{})}
}

func (h *slowHandler) handle(ctx context.Context, msg *JSONRPCMessage) *JSONRPCMessage {
	if msg.Method == "tools/call" {
		h.started <- struct{}{}
		select {
		case <-ctx.Done():
			h.cancelled <- struct{}{}
		case <-h.release:
		}
	}
	return echoHandler(ctx, msg)
}

func expect(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting: %s", what)
	}
}

func expectNot(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatal(what)
	case <-time.After(150 * time.Millisecond):
	}
}

type stdioClient struct {
	in    *io.PipeWriter
	lines chan string
	done  <-chan error
}

func startStdio(t *testing.T, handler MessageHandler) *stdioClient {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &stdioClient{in: inW, lines: make(chan string, 16), done: runStdio(context.Background(), inR, outW, handler)}
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			c.lines <- sc.Text()
		}
	}()
	t.Cleanup(func() { _ = inW.Close(); _ = outR.Close() })
	return c
}

func (c *stdioClient) send(line string) { go func() { _, _ = io.WriteString(c.in, line+"\n") }() }

func (c *stdioClient) next(t *testing.T) string {
	t.Helper()
	select {
	case l := <-c.lines:
		return l
	case <-time.After(2 * time.Second):
		t.Fatal("no response")
		return ""
	}
}

func TestStdioAnswersPingDuringAToolCall(t *testing.T) {
	h := newSlowHandler()
	defer close(h.release)
	c := startStdio(t, h.handle)

	c.send(callLine)
	expect(t, h.started, "tool call to start")
	c.send(`{"jsonrpc":"2.0","id":3,"method":"ping"}`)

	if got := c.next(t); !strings.Contains(got, `"id":3`) {
		t.Errorf("first response = %s, want the ping", got)
	}
}

// Both lines arrive in one write, so the cancellation must find the request
// even when its goroutine has not run yet. The spec asks for no response.
func TestStdioCancelStopsTheCallAndDropsItsResponse(t *testing.T) {
	h := newSlowHandler()
	defer close(h.release)
	c := startStdio(t, h.handle)

	c.send(callLine + "\n" + cancelLine)
	expect(t, h.cancelled, "tool call to be cancelled")
	c.send(`{"jsonrpc":"2.0","id":3,"method":"ping"}`)

	if got := c.next(t); !strings.Contains(got, `"id":3`) {
		t.Errorf("got %s, want no response to the cancelled call", got)
	}
}

func TestStdioCancelLeavesOtherCallsAlone(t *testing.T) {
	h := newSlowHandler()
	c := startStdio(t, h.handle)

	c.send(strings.Replace(callLine, `"id":2`, `"id":7`, 1) + "\n" + cancelLine)
	expect(t, h.started, "tool call to start")
	expectNot(t, h.cancelled, "cancelling request 2 stopped request 7")
	close(h.release)

	if got := c.next(t); !strings.Contains(got, `"id":7`) {
		t.Errorf("got %s", got)
	}
}

func TestStdioFinishesRunningCallsWhenStdinCloses(t *testing.T) {
	h := newSlowHandler()
	c := startStdio(t, h.handle)
	c.send(callLine)
	expect(t, h.started, "tool call to start")

	_ = c.in.Close()
	time.Sleep(50 * time.Millisecond)
	close(h.release)

	if got := c.next(t); !strings.Contains(got, `"id":2`) {
		t.Errorf("got %s, want the response of the running call", got)
	}
	if err := waitStopped(t, c.done); err != nil {
		t.Errorf("Run: %v", err)
	}
}

func TestStdioCancelReachesACallInABatch(t *testing.T) {
	h := newSlowHandler()
	defer close(h.release)
	c := startStdio(t, h.handle)

	c.send("[" + callLine + `,{"jsonrpc":"2.0","id":3,"method":"ping"}]` + "\n" + cancelLine)

	expect(t, h.cancelled, "batched call to be cancelled")
	if got := c.next(t); strings.Contains(got, `"id":2`) || !strings.Contains(got, `"id":3`) {
		t.Errorf("batch response = %s, want only id 3", got)
	}
}

func postAsync(t *testing.T, ctx context.Context, tr *HTTPTransport, body, sessionID string) <-chan struct{} {
	t.Helper()
	done := make(chan struct{}, 1)
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Mcp-Session-Id", sessionID)
	go func() { tr.handleMCP(httptest.NewRecorder(), req); done <- struct{}{} }()
	return done
}

func TestHTTPCancelIsLimitedToTheSession(t *testing.T) {
	for _, body := range []string{callLine, "[" + callLine + "]"} {
		t.Run(body[:1], func(t *testing.T) {
			h := newSlowHandler()
			defer close(h.release)
			tr := newTestTransport(t, h.handle)
			mine, other := openSession(t, tr), openSession(t, tr)
			done := postAsync(t, context.Background(), tr, body, mine)
			expect(t, h.started, "tool call to start")

			post(t, tr, cancelLine, other)
			expectNot(t, h.cancelled, "another session cancelled the call")

			post(t, tr, cancelLine, mine)
			expect(t, h.cancelled, "tool call to be cancelled")
			expect(t, done, "the POST to end")
		})
	}
}

// The spec: a disconnect is not a cancellation. Work on z/OS must not stop
// halfway because a connection dropped.
func TestHTTPDisconnectDoesNotCancel(t *testing.T) {
	h := newSlowHandler()
	defer close(h.release)
	tr := newTestTransport(t, h.handle)
	ctx, disconnect := context.WithCancel(context.Background())
	postAsync(t, ctx, tr, callLine, openSession(t, tr))
	expect(t, h.started, "tool call to start")

	disconnect()

	expectNot(t, h.cancelled, "a disconnect cancelled the call")
}

func TestFinishedRequestsAreForgotten(t *testing.T) {
	tr := newTestTransport(t, echoHandler)
	id := openSession(t, tr)
	for i := range 5 {
		post(t, tr, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call"}`, i), id)
	}
	if n := len(tr.running.cancels); n != 0 {
		t.Errorf("%d finished requests still registered", n)
	}
}

func TestMalformedCancelIsIgnored(t *testing.T) {
	var r runningRequests
	for _, params := range []string{``, `{}`, `[]`, `{"requestId":99}`} {
		r.cancel("", json.RawMessage(params)) // must not panic
	}
}
