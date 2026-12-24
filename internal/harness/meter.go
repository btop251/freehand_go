package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type Price struct {
	Input, Cached, Output float64
}

// 未配置价格或缺少用量时不猜测费用。缓存输入已计入总输入。
func (p Price) estimate(u *Usage) *float64 {
	if u == nil || p.Input < 0 || p.Output < 0 || (u.Details.Cached > 0 && p.Cached < 0) {
		return nil
	}
	cost := (float64(u.Input-u.Details.Cached)*p.Input + float64(u.Details.Cached)*p.Cached +
		float64(u.Output)*p.Output) / 1e6
	return &cost
}

type Sample struct {
	Turn         int      `json:"turn"`
	ModelID      string   `json:"requested_model,omitempty"`
	HistoryBytes int      `json:"history_bytes"`
	ElapsedMS    int64    `json:"elapsed_ms"`
	Usage        *Usage   `json:"usage"`
	Cost         *float64 `json:"estimated_usd"`
}

func (s Sample) String() string {
	text := fmt.Sprintf("第 %d 轮 | 历史 %d 字节 | 已用 %d ms", s.Turn, s.HistoryBytes, s.ElapsedMS)
	if s.Usage != nil {
		text += fmt.Sprintf(" | 本轮 token 输入 %d，缓存 %d，输出 %d", s.Usage.Input, s.Usage.Details.Cached, s.Usage.Output)
	}
	if s.Cost != nil {
		text += fmt.Sprintf(" | 本轮估算 $%.6f", *s.Cost)
	}
	return text
}

type Totals struct {
	Requests  int     `json:"requests"`
	WithUsage int     `json:"with_usage"`
	Input     int     `json:"input"`
	Cached    int     `json:"cached"`
	Output    int     `json:"output"`
	Priced    int     `json:"priced"`
	Cost      float64 `json:"estimated_usd"`
}

func (t *Totals) Add(dir string) error {
	f, err := os.Open(filepath.Join(dir, "metrics.jsonl"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	for dec.More() {
		var s Sample
		if err := dec.Decode(&s); err != nil {
			return err
		}
		t.Requests++
		if s.Usage != nil {
			t.WithUsage++
			t.Input += s.Usage.Input
			t.Cached += s.Usage.Details.Cached
			t.Output += s.Usage.Output
		}
		if s.Cost != nil {
			t.Priced++
			t.Cost += *s.Cost
		}
	}
	return nil
}
func (t Totals) String() string {
	text := fmt.Sprintf("成功请求 %d · 有用量 %d · 输入 %d · 缓存 %d · 输出 %d", t.Requests, t.WithUsage, t.Input, t.Cached, t.Output)
	if t.Priced > 0 {
		text += fmt.Sprintf(" · %d 次估算 $%.6f", t.Priced, t.Cost)
	}
	return text
}
