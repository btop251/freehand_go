package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestACPConversation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ACP works"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	t.Setenv("OPENAI_API_KEY", "test")
	t.Setenv("OPENAI_BASE_URL", server.URL)
	t.Setenv("OPENAI_MODEL", "local")
	o := options{config: defaults(), Root: t.TempDir()}
	o.Provider = "openai"
	o.Model = "local"
	in, send := io.Pipe()
	recv, out := io.Pipe()
	done := make(chan error, 1)
	go func() { err := serveACP(context.Background(), o, in, out); out.Close(); done <- err }()
	enc := json.NewEncoder(send)
	scan := bufio.NewScanner(recv)
	read := func() map[string]json.RawMessage {
		t.Helper()
		if !scan.Scan() {
			t.Fatal("connection closed", scan.Err())
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(scan.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": 1}}); err != nil {
		t.Fatal(err)
	}
	if m := read(); string(m["id"]) != "1" || len(m["result"]) == 0 {
		t.Fatal(m)
	}
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/new", "params": map[string]any{"cwd": t.TempDir(), "mcpServers": []any{}}}); err != nil {
		t.Fatal(err)
	}
	var created struct {
		SessionID string `json:"sessionId"`
	}
	m := read()
	if err := json.Unmarshal(m["result"], &created); err != nil || created.SessionID == "" {
		t.Fatal(m, err)
	}
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/prompt", "params": map[string]any{"sessionId": created.SessionID, "prompt": []map[string]string{{"type": "text", "text": "hello"}}}}); err != nil {
		t.Fatal(err)
	}
	update := read()
	if string(update["method"]) != `"session/update"` || !strings.Contains(string(update["params"]), "ACP works") {
		t.Fatal(update)
	}
	result := read()
	if string(result["id"]) != "3" || !strings.Contains(string(result["result"]), "end_turn") {
		t.Fatal(result)
	}
	if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "session/prompt", "params": map[string]any{"sessionId": created.SessionID, "prompt": []map[string]string{{"type": "image", "data": "x"}}}}); err != nil {
		t.Fatal(err)
	}
	if m := read(); len(m["error"]) == 0 {
		t.Fatal("unsupported content accepted")
	}
	send.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ACP did not exit")
	}
	_ = os.RemoveAll(o.Root)
}

func TestACPToolEvents(t *testing.T) {
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap unavailable")
	}
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"call1","type":"function","function":{"name":"bash","arguments":"{\"command\":\"echo ok\",\"timeout_s\":5}"}}]}}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
	}))
	defer server.Close()
	t.Setenv("OPENAI_API_KEY", "test")
	t.Setenv("OPENAI_BASE_URL", server.URL)
	t.Setenv("OPENAI_MODEL", "local")
	o := options{config: defaults(), Root: t.TempDir()}
	o.Provider = "openai"
	o.Model = "local"
	in, send := io.Pipe()
	recv, out := io.Pipe()
	done := make(chan error, 1)
	go func() { err := serveACP(context.Background(), o, in, out); out.Close(); done <- err }()
	enc := json.NewEncoder(send)
	scan := bufio.NewScanner(recv)
	read := func() map[string]json.RawMessage {
		t.Helper()
		if !scan.Scan() {
			t.Fatal(scan.Err())
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(scan.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "session/new", "params": map[string]any{"cwd": t.TempDir()}})
	var session struct {
		ID string `json:"sessionId"`
	}
	m := read()
	if err := json.Unmarshal(m["result"], &session); err != nil || session.ID == "" {
		t.Fatal(m, err)
	}
	enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/prompt", "params": map[string]any{"sessionId": session.ID, "prompt": []map[string]string{{"type": "text", "text": "run"}}}})
	var updates []string
	for {
		m := read()
		if string(m["id"]) == "2" {
			if !strings.Contains(string(m["result"]), "end_turn") {
				t.Fatal(m)
			}
			break
		}
		updates = append(updates, string(m["params"]))
	}
	text := strings.Join(updates, "\n")
	if !strings.Contains(text, `"sessionUpdate":"tool_call"`) || !strings.Contains(text, `"sessionUpdate":"tool_call_update"`) || !strings.Contains(text, "exit=0") {
		t.Fatal(text)
	}
	send.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
