package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"

	"github.com/InstaRobot/search-stat/internal/access"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
)

const maxCalls = 16

// Stateless SDK sessions cannot match a cancellation POST to an earlier POST.
// Keep only the handles for occupied slots. Each call owns its slot even if
// another client of the same agent happens to use the same JSON-RPC ID.
type activeCalls struct {
	shared bool
	mu     sync.Mutex
	calls  map[*callHandle]struct{}
}

type callHandle struct {
	agent  string
	id     jsonrpc.ID
	cancel context.CancelFunc
}

func (a *activeCalls) begin(ctx context.Context, req *jsonrpc.Request) (context.Context, func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.calls) >= maxCalls {
		return nil, nil
	}
	agent := access.AgentID(ctx)
	// A single principal cannot occupy the final slot on a shared server.
	if a.shared && len(a.calls) == maxCalls-1 {
		same := true
		for h := range a.calls {
			if h.agent != agent {
				same = false
				break
			}
		}
		if same {
			return nil, nil
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	h := &callHandle{agent: agent, cancel: cancel}
	if req != nil && req.Method == "tools/call" {
		h.id = req.ID
	}
	a.calls[h] = struct{}{}
	return ctx, func() {
		a.mu.Lock()
		delete(a.calls, h)
		a.mu.Unlock()
		cancel()
	}
}

// Capture the target before SDK validation so a later reuse of the ID cannot
// redirect the cancellation. Only an HTTP 202 from the SDK invokes the handle.
func (a *activeCalls) target(agent string, raw json.RawMessage) context.CancelFunc {
	var params map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&params) != nil {
		return nil
	}
	// The SDK acknowledges notifications before decoding their parameters.
	// Reject malformed optional fields here before acting on the requestId.
	if reason, exists := params["reason"]; exists {
		if _, ok := reason.(string); !ok {
			return nil
		}
	}
	if meta, exists := params["_meta"]; exists {
		if _, ok := meta.(map[string]any); !ok {
			return nil
		}
	}
	value := params["requestId"]
	if n, ok := value.(json.Number); ok {
		// MakeID falls back to float64 for non-integers and overflows.
		if _, err := n.Int64(); err != nil {
			return nil
		}
	}
	id, err := jsonrpc.MakeID(value)
	if err != nil || !id.IsValid() {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var cancel context.CancelFunc
	for h := range a.calls {
		if h.agent == agent && h.id == id {
			if cancel != nil {
				return nil // Ambiguous, never guess which call to interrupt.
			}
			cancel = h.cancel
		}
	}
	return cancel
}
