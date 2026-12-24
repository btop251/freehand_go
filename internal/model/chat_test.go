package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStreamToolsAndUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream  bool
			Options struct {
				Include bool `json:"include_usage"`
			} `json:"stream_options"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || !body.Stream || !body.Options.Include || r.Header.Get("X-Magpie-Session") != "edit-1" {
			t.Error("缺少流式请求参数")
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		fmt.Fprint(w, `: heartbeat

data: {"choices":[{"delta":{"role":"assistant","content":"先"}}]}

data: {"choices":[{"delta":{"content":"检查","tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"ba","arguments":"{\"command\":"}},{"index":1,"id":"b","type":"function","function":{"name":"bash","arguments":"{}"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"sh","arguments":"\"ls\",\"timeout_s\":2}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":9}}

data: [DONE]

`)
	}))
	defer server.Close()
	var deltas []string
	api := API{Base: server.URL, Key: "magpie-test"}
	reply, err := api.Complete(context.Background(), nil, Options{Stream: true, Session: "edit-1", Delta: func(text string) { deltas = append(deltas, text) }})
	if err != nil || strings.Join(deltas, "/") != "先/检查" || reply.Message.Content != "先检查" || reply.Usage == nil || reply.Usage.Output != 9 {
		t.Fatalf("reply=%+v err=%v", reply, err)
	}
	calls := reply.Message.Calls
	if len(calls) != 2 || calls[0].Function.Name != "bash" || calls[0].Function.Arguments != `{"command":"ls","timeout_s":2}` || calls[1].ID != "b" || calls[1].Function.Arguments != "{}" {
		t.Fatalf("%+v", calls)
	}
}

func TestStreamStopsWithoutReplay(t *testing.T) {
	for _, body := range []string{
		`data: {"choices":[{"delta":{"content":"partial"}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"x","type":"function","function":{"name":"bash","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
		"data: {\"error\":{}}\n\ndata: [DONE]",
		"data: {\"choices\":[{\"finish_reason\":\"length\"}]}\n\ndata: [DONE]",
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":-1}]}}]}",
	} {
		var hits atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, body)
		}))
		reply, err := (API{Base: server.URL}).Complete(context.Background(), nil, Options{Stream: true, Retries: 2})
		server.Close()
		if err == nil || hits.Load() != 1 || len(reply.Message.Calls) != 0 {
			t.Errorf("不应执行或重试未完成的流 %v %v", reply, err)
		}
	}
}
func TestRetryAndCancellation(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch hits.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
		case 2:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
		case 3:
			w.WriteHeader(401)
		default:
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(503)
		}
	}))
	defer server.Close()
	api := API{Base: server.URL}
	opt := Options{Retries: 2, Timeout: time.Second}
	if reply, err := api.Complete(context.Background(), nil, opt); err != nil || reply.Message.Content != "ok" || hits.Load() != 2 {
		t.Fatal(reply, err)
	}
	if _, err := api.Complete(context.Background(), nil, opt); err == nil || hits.Load() != 3 {
		t.Fatal("401 不应重试")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opt.Retry = func(n int, delay time.Duration) {
		if n != 1 || delay != time.Minute {
			t.Error("未遵循 Retry-After")
		}
		cancel()
	}
	if _, err := api.Complete(ctx, nil, opt); !errors.Is(err, context.Canceled) || hits.Load() != 4 {
		t.Fatal("无法取消重试", err)
	}
}
