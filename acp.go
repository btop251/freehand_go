package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/btop251/freehand_go/internal/harness"
)

// acpServer uses newline-delimited JSON-RPC over stdin/stdout. A single
// connection may have multiple sessions; each session can run one prompt.
type acpServer struct {
	options options
	ctx     context.Context
	out     io.Writer
	writeMu sync.Mutex
	mu      sync.Mutex
	active  map[string]context.CancelFunc
	wg      sync.WaitGroup
}
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (s *acpServer) send(v any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return json.NewEncoder(s.out).Encode(v)
}
func (s *acpServer) respond(id json.RawMessage, result any, err error) {
	if len(id) == 0 {
		return
	}
	msg := map[string]any{"jsonrpc": "2.0", "id": id}
	if err != nil {
		msg["error"] = map[string]any{"code": -32602, "message": err.Error()}
	} else {
		msg["result"] = result
	}
	_ = s.send(msg)
}
func (s *acpServer) update(id, kind, text string) {
	_ = s.send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": id, "update": map[string]any{"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": text}}}})
}
func (s *acpServer) toolUpdate(sessionID string, update map[string]any) {
	_ = s.send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sessionID, "update": update}})
}
func serveACP(ctx context.Context, o options, in io.Reader, out io.Writer) error {
	s := &acpServer{ctx: ctx, options: o, out: out, active: map[string]context.CancelFunc{}}
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 4096), 2<<20)
	for scan.Scan() {
		var req rpcRequest
		if err := json.Unmarshal(scan.Bytes(), &req); err != nil {
			_ = s.send(map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "invalid JSON"}})
			continue
		}
		s.handle(req)
	}
	s.mu.Lock()
	for _, cancel := range s.active {
		cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return scan.Err()
}
func (s *acpServer) handle(r rpcRequest) {
	if r.JSONRPC != "2.0" {
		s.respond(r.ID, nil, errors.New("invalid JSON-RPC version"))
		return
	}
	switch r.Method {
	case "initialize":
		var p struct {
			ProtocolVersion int `json:"protocolVersion"`
		}
		if json.Unmarshal(r.Params, &p) != nil || p.ProtocolVersion != 1 {
			s.respond(r.ID, nil, errors.New("protocol version 1 required"))
			return
		}
		s.respond(r.ID, map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true, "promptCapabilities": map[string]any{"image": false, "audio": false, "embeddedContext": false}}, "agentInfo": map[string]string{"name": "go-freehand", "version": "0.1.0"}, "authMethods": []any{}}, nil)
	case "session/new":
		var p struct {
			Cwd        string            `json:"cwd"`
			MCPServers []json.RawMessage `json:"mcpServers"`
		}
		if json.Unmarshal(r.Params, &p) != nil || !filepath.IsAbs(p.Cwd) || len(p.MCPServers) > 0 {
			s.respond(r.ID, nil, errors.New("an absolute cwd is required; MCP servers are not yet supported"))
			return
		}
		o := s.options
		o.Workspace = p.Cwd
		o.Resume = ""
		session, err := o.session()
		if err != nil {
			s.respond(r.ID, nil, err)
			return
		}
		s.respond(r.ID, map[string]any{"sessionId": session.ID}, nil)
	case "session/load":
		var p struct {
			SessionID  string            `json:"sessionId"`
			Cwd        string            `json:"cwd"`
			MCPServers []json.RawMessage `json:"mcpServers"`
		}
		if json.Unmarshal(r.Params, &p) != nil || !filepath.IsAbs(p.Cwd) || len(p.MCPServers) > 0 {
			s.respond(r.ID, nil, errors.New("invalid session/load parameters"))
			return
		}
		o := s.options
		o.Resume = p.SessionID
		o.Model = ""
		session, err := o.session()
		if err != nil {
			s.respond(r.ID, nil, err)
			return
		}
		for _, turn := range session.Turns {
			s.update(session.ID, "user_message_chunk", turn.Task)
			for _, m := range turn.History {
				if m.Role == "assistant" && m.Content != "" {
					s.update(session.ID, "agent_message_chunk", m.Content)
				}
			}
		}
		s.respond(r.ID, map[string]any{}, nil)
	case "session/prompt":
		var p struct {
			SessionID string `json:"sessionId"`
			Prompt    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"prompt"`
		}
		if json.Unmarshal(r.Params, &p) != nil || len(p.Prompt) == 0 {
			s.respond(r.ID, nil, errors.New("prompt must contain text"))
			return
		}
		var parts []string
		for _, c := range p.Prompt {
			if c.Type != "text" {
				s.respond(r.ID, nil, errors.New("only text prompts are supported"))
				return
			}
			parts = append(parts, c.Text)
		}
		task := strings.TrimSpace(strings.Join(parts, "\n"))
		if task == "" || len(task) > 1<<20 {
			s.respond(r.ID, nil, errors.New("prompt is empty or too long"))
			return
		}
		o := s.options
		o.Resume = p.SessionID
		o.Model = ""
		session, err := o.session()
		if err != nil {
			s.respond(r.ID, nil, err)
			return
		}
		s.mu.Lock()
		if _, exists := s.active[session.ID]; exists {
			s.mu.Unlock()
			s.respond(r.ID, nil, errors.New("session is busy"))
			return
		}
		ctx, cancel := context.WithCancel(s.ctx)
		s.active[session.ID] = cancel
		s.wg.Add(1)
		s.mu.Unlock()
		go func() {
			defer s.wg.Done()
			defer cancel()
			streamed := false
			toolNumber := 0
			var toolID string
			err := o.start(ctx, session, task, func(e harness.Event) {
				switch e.Type {
				case "command":
					toolNumber++
					toolID = fmt.Sprintf("bash-%d", toolNumber)
					s.toolUpdate(session.ID, map[string]any{"sessionUpdate": "tool_call", "toolCallId": toolID, "title": "Bash", "kind": "execute", "status": "in_progress", "rawInput": map[string]string{"command": e.Text}})
				case "output":
					if toolID != "" {
						s.toolUpdate(session.ID, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": toolID, "status": "completed", "rawOutput": e.Text})
						toolID = ""
					}
				case "delta":
					streamed = true
					s.update(session.ID, "agent_message_chunk", e.Text)
				case "assistant":
					if !streamed {
						s.update(session.ID, "agent_message_chunk", e.Text)
					}
					streamed = false
				case "final":
					if !streamed {
						s.update(session.ID, "agent_message_chunk", e.Text)
					}
				}
			})
			s.mu.Lock()
			delete(s.active, session.ID)
			s.mu.Unlock()
			if errors.Is(err, context.Canceled) {
				s.respond(r.ID, map[string]string{"stopReason": "cancelled"}, nil)
			} else if err != nil {
				s.respond(r.ID, nil, err)
			} else {
				s.respond(r.ID, map[string]string{"stopReason": "end_turn"}, nil)
			}
		}()
	case "session/cancel":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(r.Params, &p)
		s.mu.Lock()
		if cancel := s.active[p.SessionID]; cancel != nil {
			cancel()
		}
		s.mu.Unlock()
		s.respond(r.ID, map[string]any{}, nil)
	default:
		if len(r.ID) > 0 {
			_ = s.send(map[string]any{"jsonrpc": "2.0", "id": r.ID, "error": map[string]any{"code": -32601, "message": fmt.Sprintf("unsupported method: %s", r.Method)}})
		}
	}
}
func acp(ctx context.Context, o options) error { return serveACP(ctx, o, os.Stdin, os.Stdout) }
