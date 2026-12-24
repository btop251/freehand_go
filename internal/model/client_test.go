package model

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 测试使用临时 CLI 和回环 HTTP 服务，不要求安装 Magpie，也不用真实额度。
func fakeMagpie(t *testing.T, address string, running bool) {
	t.Helper()
	dir := t.TempDir()
	status, _ := json.Marshal(map[string]any{"running": running, "url": address})
	script := "#!/bin/sh\n[ \"$*\" = 'status --json' ] || exit 1\necho '" + string(status) + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "magpie"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestMagpieWorkBuddy(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "only-for-direct-api")
	t.Setenv("OPENAI_BASE_URL", "https://unused.invalid/v1")
	t.Setenv("OPENAI_MODEL", "unused")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer magpie-go-freehand" {
			t.Error("Magpie 只允许发送本机应用标识")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			fmt.Fprint(w, `{"data":[{"id":"workbuddy/deepseek-v4.1-flash"},{"id":"workbuddy/deepseek-v4-pro"}]}`)
		case "POST /v1/chat/completions":
			var req struct{ Model string }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "workbuddy/deepseek-v4.1-flash" {
				t.Errorf("默认模型不正确 %q", req.Model)
			}
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	fakeMagpie(t, server.URL, true)
	ctx := context.Background()
	api, err := Open(ctx, "magpie", "")
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := api.Chat(ctx, []Message{{Role: "user", Content: "hi"}}); err != nil || reply.Message.Content != "ok" {
		t.Fatalf("调用失败 %v", err)
	}
	api, err = Open(ctx, "magpie", "workbuddy/deepseek-v4-pro")
	if err != nil || api.Name != "workbuddy/deepseek-v4-pro" {
		t.Fatalf("切换模型失败 %v", err)
	}
	if _, err := Open(ctx, "magpie", "workbuddy/missing"); err == nil {
		t.Fatal("模型不可用时不应自动更换模型")
	}
}

func TestMagpieUnavailable(t *testing.T) {
	for _, tc := range []struct {
		address string
		running bool
	}{{"http://127.0.0.1:3425", false}, {"https://example.invalid", true}, {"file:///tmp", true}} {
		fakeMagpie(t, tc.address, tc.running)
		if _, err := Open(context.Background(), "magpie", ""); err == nil {
			t.Fatalf("不应使用网关 %+v", tc)
		}
	}
}

func TestDirectAPISelection(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "only-for-direct-api")
	t.Setenv("OPENAI_BASE_URL", "https://example.invalid/v1")
	t.Setenv("OPENAI_MODEL", "custom")
	api, err := Open(context.Background(), "openai", "")
	if err != nil || api.Name != "custom" || api.Base != "https://example.invalid/v1" || api.Key != "only-for-direct-api" {
		t.Fatal("直连模式未沿用原环境变量")
	}
}

func TestDirectEndpointValidation(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-only")
	for _, base := range []string{"http://example.invalid", "https://bad:do-not-log@example.invalid", "https://example.invalid/v1?key=do-not-log", "https://example.invalid/v1#do-not-log", "file:///tmp/demo", "https:///v1"} {
		t.Setenv("OPENAI_BASE_URL", base)
		_, err := Open(context.Background(), "openai", "demo")
		if err == nil || strings.Contains(err.Error(), "do-not-log") {
			t.Error("unsafe endpoint or leaked configuration")
		}
	}
	for _, base := range []string{"https://example.invalid/v1", "http://127.0.0.1:8800/v1", "http://[::1]:8080"} {
		t.Setenv("OPENAI_BASE_URL", base)
		if _, err := Open(context.Background(), "openai", "demo"); err != nil {
			t.Error(err)
		}
	}
}

func TestLocalModelWithoutAPIKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("empty key should not add a bearer header")
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer server.Close()
	t.Setenv("OPENAI_BASE_URL", server.URL)
	api, err := Open(context.Background(), "openai", "local")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = api.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_BASE_URL", "https://example.invalid/v1")
	if _, err = Open(context.Background(), "openai", "remote"); err == nil {
		t.Fatal("remote endpoint should require a key")
	}
}
