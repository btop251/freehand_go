package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/btop251/freehand_go/internal/harness"
)

func TestWebSettingsPersistenceAndModelUse(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configDir)
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv("OPENAI_MODEL", "")
	const secret = "private-test-secret-do-not-print"
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("missing expected authorization")
		}
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"model-a"},{"id":"model-b"}]}`)
		case "/v1/chat/completions":
			var body struct {
				Model string `json:"model"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "model-a" {
				t.Error("wrong requested model")
			}
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
		default:
			t.Error("wrong endpoint")
		}
	}))
	defer server.Close()
	a := testWeb(t)
	data := url.Values{"csrf": {a.token}, "provider": {"openai"}, "base_url": {server.URL + "/v1"}, "model": {"model-a"}, "api_key": {secret}}
	res := request(a, "POST", "/settings", data)
	if res.Code != http.StatusSeeOther {
		t.Fatalf("save failed: %d %s", res.Code, res.Body.String())
	}
	path, err := settingsPath()
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0600 {
		t.Fatal("permissions", err)
	}
	res = request(a, "GET", "/settings", nil)
	if res.Code != 200 || strings.Contains(res.Body.String(), secret) || !strings.Contains(res.Body.String(), "已保存") {
		t.Fatal("key shown in settings")
	}
	res = request(a, "POST", "/settings/models", url.Values{"csrf": {a.token}})
	if res.Code != 200 || !strings.Contains(res.Body.String(), "model-b") || strings.Contains(res.Body.String(), secret) {
		t.Fatal("catalog", res.Code, res.Body.String())
	}
	o, err := parse([]string{"--home", a.options.Root, "-p", "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Provider != "openai" || o.Model != "model-a" || o.BaseURL != server.URL+"/v1" {
		t.Fatal("settings not restored")
	}
	var events []harness.Event
	id, err := o.execute(context.Background(), "hello", func(e harness.Event) { events = append(events, e) })
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(events)
	if strings.Contains(string(raw), secret) {
		t.Fatal("key leaked in events")
	}
	for _, name := range []string{"state.json", "transcript.json", "journal.jsonl", "metrics.jsonl"} {
		body, err := os.ReadFile(filepath.Join(o.Root, id, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), secret) {
			t.Fatalf("key leaked in %s", name)
		}
	}
	res = request(a, "POST", "/run", url.Values{"csrf": {a.token}, "task": {"web hello"}, "model": {"model-a"}})
	if res.Code != 303 {
		t.Fatal("web task failed to start", res.Code)
	}
	a.wg.Wait()
	page := request(a, "GET", strings.Split(res.Header().Get("Location"), "#")[0], nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), "done") || strings.Contains(page.Body.String(), secret) {
		t.Fatal("web task result or credential safety failed")
	}
	if requests != 3 {
		t.Fatalf("unexpected request count %d", requests)
	}
}

func TestSettingsProtectKeyWhenChangingEndpoint(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENAI_BASE_URL", "")
	a := testWeb(t)
	save := func(base, key string, clear bool) int {
		form := url.Values{"csrf": {a.token}, "provider": {"openai"}, "base_url": {base}, "model": {"local"}, "api_key": {key}}
		if clear {
			form.Set("clear_key", "yes")
		}
		return request(a, "POST", "/settings", form).Code
	}
	if save("https://first.invalid/v1", "private-test-key", false) != 303 {
		t.Fatal("first save")
	}
	if save("https://first.invalid/v1", "", false) != 303 {
		t.Fatal("preserve")
	}
	c, err := readConnection()
	if err != nil || c.APIKey != "private-test-key" {
		t.Fatal("not retained")
	}
	if save("https://second.invalid/v1", "", false) != 303 {
		t.Fatal("second save")
	}
	c, err = readConnection()
	if err != nil || c.APIKey != "" {
		t.Fatal("key reused at different endpoint")
	}
	if save("http://third.invalid/v1", "bad", false) != 400 {
		t.Fatal("insecure endpoint accepted")
	}
	if save("https://first.invalid/v1", "private-test-key", false) != 303 || save("https://first.invalid/v1", "", true) != 303 {
		t.Fatal("clear failed")
	}
	c, err = readConnection()
	if err != nil || c.APIKey != "" {
		t.Fatal("key not removed")
	}
}

func TestRejectSessionEndpointChangeAndCrossOrigin(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENAI_BASE_URL", "")
	a := testWeb(t)
	r := httptest.NewRequest("POST", "http://"+a.host+"/settings", strings.NewReader(url.Values{"csrf": {a.token}}.Encode()))
	r.AddCookie(&http.Cookie{Name: "freehand", Value: a.token})
	r.Header.Set("Origin", "http://attacker.invalid")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cross-origin settings accepted")
	}
	s, err := harness.New(a.options.Root, "openai", "m", "edit", "")
	if err != nil {
		t.Fatal(err)
	}
	s.BaseURL = "https://first.invalid/v1"
	s.Turns = []harness.Turn{{Task: "sensitive", History: []harness.Message{{Role: "assistant", Content: "response"}}, Done: true}}
	// Simulate a persisted session with an established endpoint.
	raw, _ := json.Marshal(s)
	dir := filepath.Join(a.options.Root, s.ID)
	if err = os.WriteFile(filepath.Join(dir, "state.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	o := a.options
	o.Resume = s.ID
	o.BaseURL = "https://second.invalid/v1"
	_, err = o.execute(context.Background(), "next", func(harness.Event) {})
	if err == nil || !strings.Contains(err.Error(), "不同的接口地址") {
		t.Fatal("session was not bound to original endpoint", err)
	}
}

func TestSettingsEnvironmentAndUnsafePermissions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv("OPENAI_API_KEY", "")
	c := connection{Provider: "openai", BaseURL: "https://saved.invalid/v1", Model: "m", APIKey: "saved-test-key"}
	if err := writeConnection(c); err != nil {
		t.Fatal(err)
	}
	o, err := parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	base, key, err := o.apiConnection()
	if err != nil || base != c.BaseURL || key != c.APIKey {
		t.Fatal("stored connection not selected")
	}
	t.Setenv("OPENAI_BASE_URL", "https://env.invalid/v1")
	base, key, err = o.apiConnection()
	if err != nil || base != "https://env.invalid/v1" || key != "" {
		t.Fatal("stored key sent to different environment endpoint")
	}
	t.Setenv("OPENAI_API_KEY", "env-test-key")
	_, key, err = o.apiConnection()
	if err != nil || key != "env-test-key" {
		t.Fatal("environment override not applied")
	}
	path, _ := settingsPath()
	if err = os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = readConnection(); err == nil {
		t.Fatal("world-readable key file accepted")
	}
}

func TestSettingsModelListDoesNotFollowRedirect(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv("OPENAI_API_KEY", "")
	redirected := false
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected = true }))
	defer dest.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, dest.URL, http.StatusFound) }))
	defer source.Close()
	a := testWeb(t)
	form := url.Values{"csrf": {a.token}, "provider": {"openai"}, "base_url": {source.URL}, "model": {"m"}, "api_key": {"secret-test-key"}}
	if request(a, "POST", "/settings", form).Code != 303 {
		t.Fatal("save")
	}
	res := request(a, "POST", "/settings/models", url.Values{"csrf": {a.token}})
	if redirected || strings.Contains(res.Body.String(), "secret-test-key") || !strings.Contains(res.Body.String(), "请求失败") {
		t.Fatal("redirect handling or output unsafe")
	}
}

func TestSwitchToMagpiePreservesDirectCredential(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("OPENAI_BASE_URL", "")
	a := testWeb(t)
	direct := url.Values{"csrf": {a.token}, "provider": {"openai"}, "base_url": {"https://api.example.invalid/v1"}, "model": {"m"}, "api_key": {"saved-test-key"}}
	if request(a, "POST", "/settings", direct).Code != 303 {
		t.Fatal("direct save")
	}
	magpie := url.Values{"csrf": {a.token}, "provider": {"magpie"}, "model": {"workbuddy/test"}}
	if request(a, "POST", "/settings", magpie).Code != 303 {
		t.Fatal("magpie save")
	}
	c, err := readConnection()
	if err != nil || c.Provider != "magpie" || c.APIKey != "saved-test-key" {
		t.Fatal("switch lost existing direct credential", err)
	}
	o, err := parse(nil)
	if err != nil || o.Provider != "magpie" || o.Model != "workbuddy/test" {
		t.Fatal("provider not restored", err)
	}
	magpie.Set("clear_key", "yes")
	if request(a, "POST", "/settings", magpie).Code != 303 {
		t.Fatal("delete while using Magpie failed")
	}
	c, err = readConnection()
	if err != nil || c.APIKey != "" {
		t.Fatal("saved key was not deleted", err)
	}
}

func TestSettingsRejectInsecureDirectoryAndSymlink(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "go-freehand")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	c := connection{Provider: "openai", BaseURL: "https://example.invalid/v1", APIKey: "key"}
	if err := writeConnection(c); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("directory not protected", err)
	}
	path, _ := settingsPath()
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "victim")
	if err = os.WriteFile(target, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err = writeConnection(c); err == nil {
		t.Fatal("symlink accepted")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "unchanged" {
		t.Fatal("symlink target modified")
	}
}
