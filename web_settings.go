package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/btop251/freehand_go/internal/model"
)

//go:embed settings.html
var settingsHTML string
var settingsPage = template.Must(template.New("settings").Parse(settingsHTML))

type settingsView struct {
	Token, Provider, BaseURL, Model, Notice, Error string
	HasKey, EnvKey, EnvBase, EnvModel              bool
	Models                                         []string
}

func (a *webApp) currentOptions() options { a.mu.Lock(); defer a.mu.Unlock(); return a.options }
func (a *webApp) showSettings(w http.ResponseWriter, notice, problem string, ids []string) error {
	o := a.currentOptions()
	base := o.BaseURL
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	v := settingsView{Token: a.token, Provider: o.Provider, BaseURL: base, Model: o.Model, Notice: notice, Error: problem, HasKey: o.connection.APIKey != "", EnvKey: os.Getenv("OPENAI_API_KEY") != "", EnvBase: os.Getenv("OPENAI_BASE_URL") != "", EnvModel: os.Getenv("OPENAI_MODEL") != "", Models: ids}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	return settingsPage.Execute(w, v)
}
func (a *webApp) saveSettings(w http.ResponseWriter, r *http.Request) error {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	o := a.currentOptions()
	provider := r.PostForm.Get("provider")
	if provider != "openai" && provider != "magpie" {
		return errors.New("供应商无效")
	}
	name := strings.TrimSpace(r.PostForm.Get("model"))
	if len(name) > 256 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errors.New("模型名称无效")
	}
	c := o.connection
	c.Provider = provider
	c.Model = name
	key := r.PostForm.Get("api_key")
	if len(key) > 8192 || strings.IndexFunc(key, unicode.IsControl) >= 0 || strings.TrimSpace(key) != key {
		return errors.New("API Key 格式无效")
	}
	if r.PostForm.Get("clear_key") == "yes" && key != "" {
		return errors.New("请只选择更换或删除密钥")
	}
	if r.PostForm.Get("clear_key") == "yes" {
		c.APIKey = ""
	}
	if provider == "magpie" && key != "" {
		return errors.New("Magpie 使用网关管理凭据，请勿在此输入 API Key")
	}
	if provider == "openai" {
		base, err := normalizeBase(r.PostForm.Get("base_url"))
		if err != nil {
			return err
		}
		if c.BaseURL != base {
			c.APIKey = ""
		}
		c.BaseURL = base
		if key != "" {
			c.APIKey = key
		}
	}
	if err := writeConnection(c); err != nil {
		return err
	}
	a.mu.Lock()
	a.options.connection = c
	a.options.Provider = c.Provider
	a.options.Model = c.Model
	a.options.BaseURL = c.BaseURL
	a.mu.Unlock()
	http.Redirect(w, r, "/settings?saved=1", http.StatusSeeOther)
	return nil
}
func (a *webApp) listSettingsModels(w http.ResponseWriter, r *http.Request) error {
	o := a.currentOptions()
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var ids []string
	var err error
	if o.Provider == "magpie" {
		_, ids, err = model.Catalog(ctx)
	} else {
		base, key, e := o.apiConnection()
		if e != nil {
			return a.showSettings(w, "", e.Error(), nil)
		}
		var api model.API
		api, err = model.OpenConfigured(ctx, "openai", "catalog", base, key)
		if err == nil {
			ids, err = api.Models(ctx)
		}
	}
	if err != nil {
		return a.showSettings(w, "", err.Error(), nil)
	}
	if len(ids) == 0 {
		return a.showSettings(w, "", "服务没有返回模型，请手动填写模型 ID。", nil)
	}
	return a.showSettings(w, fmt.Sprintf("已获取 %d 个模型。选中后请保存设置。", len(ids)), "", ids)
}
