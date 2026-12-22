package mcp

import (
	"context"
	"encoding/json"
	"sync"
)

// runningRequests tracks the requests a transport is working on, so that
// notifications/cancelled can stop one of them.
type runningRequests struct {
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

func requestKey(session string, id json.RawMessage) string { return session + " " + string(id) }

// start registers a request and returns its context. The caller calls done
// when the request is finished.
//
// The context is detached from the parent's cancellation: a dropped HTTP
// connection is not a cancellation, says the MCP specification, and work on
// z/OS must not stop halfway because of one.
func (r *runningRequests) start(parent context.Context, session string, msg *JSONRPCMessage) (ctx context.Context, done func()) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	if !msg.IsRequest() {
		return ctx, cancel
	}

	key := requestKey(session, msg.ID)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancels == nil {
		r.cancels = make(map[string]context.CancelFunc)
	}
	r.cancels[key] = cancel
	return ctx, func() {
		r.mu.Lock()
		delete(r.cancels, key)
		r.mu.Unlock()
		cancel()
	}
}

// cancel stops the request named in the params of a notifications/cancelled
// message. An unknown or finished request is ignored, as the specification asks.
func (r *runningRequests) cancel(session string, params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return
	}
	r.mu.Lock()
	cancel := r.cancels[requestKey(session, p.RequestID)]
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
