package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Options struct {
	BaseURL string
	APIKey  string
	Stream  bool
	Retries int
	Timeout time.Duration
	Session string
	Delta   func(string)
	Retry   func(attempt int, delay time.Duration)
}

func (api API) Chat(ctx context.Context, messages []Message) (Reply, error) {
	return api.Complete(ctx, messages, Options{})
}

// Only retry before a successful response. A broken stream must never replay a tool call.
func (api API) Complete(ctx context.Context, messages []Message, opt Options) (Reply, error) {
	body := map[string]any{"model": api.Name, "messages": messages, "tools": tools}
	if opt.Stream {
		body["stream"] = true
		body["stream_options"] = map[string]bool{"include_usage": true}
	}
	data, err := json.Marshal(body)
	if err != nil {
		return Reply{}, err
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, opt.Timeout)
	defer cancel()
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(api.Base, "/")+"/chat/completions", bytes.NewReader(data))
		if err != nil {
			return Reply{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		if opt.Session != "" && strings.HasPrefix(api.Key, "magpie-") {
			req.Header.Set("X-Magpie-Session", opt.Session)
		}
		res, err := api.send(req)
		if err == nil && res.StatusCode == 200 {
			defer res.Body.Close()
			return decodeResponse(res, opt.Delta)
		}
		delay := time.Second << min(attempt, 4)
		if err == nil {
			res.Body.Close()
			code := res.StatusCode
			if code == 400 || code == 422 {
				return Reply{}, fmt.Errorf("%w (%s)", ErrRejected, res.Status)
			}
			err = fmt.Errorf("模型接口返回 %s", res.Status)
			if code != 408 && code != 429 && code < 500 {
				return Reply{}, err
			}
			if raw := res.Header.Get("Retry-After"); raw != "" {
				if n, e := strconv.Atoi(raw); e == nil && n >= 0 && n < 86400 {
					delay = time.Duration(n) * time.Second
				} else if at, e := http.ParseTime(raw); e == nil {
					delay = max(0, time.Until(at))
				}
			}
		}
		if ctx.Err() != nil {
			return Reply{}, ctx.Err()
		}
		if attempt >= opt.Retries {
			return Reply{}, err
		}
		if opt.Retry != nil {
			opt.Retry(attempt+1, delay)
		}
		select {
		case <-ctx.Done():
			return Reply{}, ctx.Err()
		case <-time.After(delay):
		}
	}
}

type chunk struct {
	Choices []struct {
		Index   int     `json:"index"`
		Message Message `json:"message"`
		Delta   struct {
			Content string `json:"content"`
			Calls   []struct {
				Index int `json:"index"`
				ToolCall
			} `json:"tool_calls"`
		} `json:"delta"`
		Finish string `json:"finish_reason"`
	} `json:"choices"`
	Usage *Usage          `json:"usage"`
	Error json.RawMessage `json:"error"`
}

func decodeResponse(res *http.Response, delta func(string)) (Reply, error) {
	r := bufio.NewReader(io.LimitReader(res.Body, 16<<20))
	var reply Reply
	var finish string
	// Some compatible servers ignore stream, or omit the event-stream header.
	first, _ := r.Peek(5)
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") || string(first) == "data:" {
		var err error
		reply, finish, err = readStream(r, delta)
		if err != nil {
			return Reply{}, err
		}
	} else {
		var c chunk
		if err := json.NewDecoder(r).Decode(&c); err != nil {
			return Reply{}, err
		}
		if len(c.Choices) == 0 {
			return Reply{}, errors.New("模型未返回候选消息")
		}
		reply = Reply{c.Choices[0].Message, c.Usage}
		finish = c.Choices[0].Finish
	}
	if !(finish == "stop" && len(reply.Message.Calls) == 0 || finish == "tool_calls" && len(reply.Message.Calls) > 0) {
		return Reply{}, fmt.Errorf("模型未正常完成，finish_reason=%q", finish)
	}
	return reply, nil
}

func readStream(r io.Reader, delta func(string)) (Reply, string, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	reply := Reply{Message: Message{Role: "assistant"}}
	var text strings.Builder
	var finish string
	var arguments [64]strings.Builder
	for scanner.Scan() {
		line, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "[DONE]" {
			reply.Message.Content = text.String()
			for i := range reply.Message.Calls {
				reply.Message.Calls[i].Function.Arguments = arguments[i].String()
			}
			return reply, finish, nil
		}
		var c chunk
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			return Reply{}, "", fmt.Errorf("解析流式响应，%w", err)
		}
		if len(c.Error) > 0 && string(c.Error) != "null" {
			return Reply{}, "", errors.New("模型在生成过程中报错")
		}
		if c.Usage != nil {
			reply.Usage = c.Usage
		}
		for _, choice := range c.Choices {
			if choice.Index != 0 {
				continue
			}
			d := choice.Delta
			if finish != "" && (d.Content != "" || len(d.Calls) > 0) {
				return Reply{}, "", errors.New("模型完成后又返回了内容")
			}
			if d.Content != "" {
				text.WriteString(d.Content)
				if delta != nil {
					delta(d.Content)
				}
			}
			for _, part := range d.Calls {
				if part.Index < 0 || part.Index >= len(arguments) {
					return Reply{}, "", errors.New("无效的工具索引")
				}
				for len(reply.Message.Calls) <= part.Index {
					reply.Message.Calls = append(reply.Message.Calls, ToolCall{})
				}
				call := &reply.Message.Calls[part.Index]
				if part.ID != "" {
					call.ID = part.ID
				}
				if part.Type != "" {
					call.Type = part.Type
				}
				call.Function.Name += part.Function.Name
				arguments[part.Index].WriteString(part.Function.Arguments)
			}
			if choice.Finish != "" {
				finish = choice.Finish
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return Reply{}, "", err
	}
	return Reply{}, "", errors.New("模型响应流提前结束，未执行未完成的命令")
}
