package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// connection is kept outside the project and never included in session state.
type connection struct {
	Provider string `json:"provider"`
	BaseURL  string `json:"base_url,omitempty"`
	Model    string `json:"model,omitempty"`
	APIKey   string `json:"api_key,omitempty"`
}

func settingsPath() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "go-freehand", "connection.json"), nil
}
func normalizeBase(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		raw = "https://api.openai.com/v1"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost"))) {
		return "", errors.New("接口地址必须是 HTTPS，或者是本机回环 HTTP 地址，不能包含凭据、查询或片段")
	}
	return raw, nil
}
func readConnection() (connection, error) {
	var c connection
	path, err := settingsPath()
	if err != nil {
		return c, err
	}
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 {
		return c, errors.New("模型连接文件权限不安全，请将其设为 0600 并确保它是普通文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	dec := json.NewDecoder(io.LimitReader(f, 64<<10))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&c); err != nil {
		return c, errors.New("模型连接文件格式无效")
	}
	if dec.Decode(new(any)) != io.EOF {
		return c, errors.New("模型连接文件格式无效")
	}
	if c.Provider != "openai" && c.Provider != "magpie" {
		return c, errors.New("模型连接文件中的供应商无效")
	}
	if c.Provider == "openai" {
		c.BaseURL, err = normalizeBase(c.BaseURL)
		if err != nil {
			return c, err
		}
	}
	return c, nil
}
func writeConnection(c connection) error {
	path, err := settingsPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return errors.New("模型配置目录必须为仅当前用户可访问的普通目录")
	}
	if fi.Mode().Perm()&0077 != 0 {
		if err = os.Chmod(dir, 0700); err != nil {
			return errors.New("无法保护模型配置目录，请检查目录权限")
		}
	}
	if old, err := os.Lstat(path); err == nil && !old.Mode().IsRegular() {
		return errors.New("模型连接文件必须是普通文件")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(dir, ".connection-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	data, err := json.MarshalIndent(c, "", "  ")
	if err == nil {
		_, err = f.Write(append(data, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return errors.New("无法保存模型连接")
	}
	if closeErr != nil {
		return errors.New("无法保存模型连接")
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("保存模型连接失败: %w", err)
	}
	return nil
}

// apiConnection never forwards a stored key to a different endpoint.
// Explicit environment variables remain available for terminal workflows.
func (o options) apiConnection() (string, string, error) {
	base := o.BaseURL
	if value := os.Getenv("OPENAI_BASE_URL"); value != "" {
		base = value
	}
	base, err := normalizeBase(base)
	if err != nil {
		return "", "", err
	}
	key := os.Getenv("OPENAI_API_KEY")
	if key == "" && o.connection.APIKey != "" && o.connection.BaseURL == base {
		key = o.connection.APIKey
	}
	return base, key, nil
}
