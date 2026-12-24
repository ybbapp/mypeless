package llm

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func anthropic(cfg domain.LLMConfig) bool {
	return cfg.Protocol == domain.ProtocolAnthropic || cfg.Provider == "anthropic"
}

type anthropicUsage struct {
	Input      int64 `json:"input_tokens"`
	Output     int64 `json:"output_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
}

type messageBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}
type anthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type messageEvent struct {
	Type    string         `json:"type"`
	Content []messageBlock `json:"content"`
	Delta   messageBlock   `json:"delta"`
	Usage   anthropicUsage `json:"usage"`
	Message struct {
		Usage anthropicUsage `json:"usage"`
	} `json:"message"`
}

func (c *OpenAIClient) messages(ctx context.Context, cfg domain.LLMConfig, base, key string, chat chatCompletionRequest, onDelta func(string)) (string, error) {
	started := time.Now()
	payload := struct {
		Model     string             `json:"model"`
		System    string             `json:"system,omitempty"`
		Messages  []anthropicMessage `json:"messages"`
		MaxTokens int                `json:"max_tokens"`
		Stream    bool               `json:"stream"`
	}{Model: chat.Model, MaxTokens: chat.MaxTokens, Stream: chat.Stream}
	if payload.MaxTokens <= 0 {
		payload.MaxTokens = 4096
	}
	var system []string
	for _, msg := range chat.Messages {
		if msg.Role == "system" {
			system = append(system, msg.Content)
		} else {
			if len(msg.Images) == 0 {
				payload.Messages = append(payload.Messages, anthropicMessage{Role: msg.Role, Content: msg.Content})
				continue
			}
			blocks := []map[string]any{{"type": "text", "text": msg.Content}}
			for _, img := range msg.Images {
				media := img.MIME
				if media == "" {
					media = "image/jpeg"
				}
				blocks = append(blocks, map[string]any{"type": "image", "source": map[string]string{"type": "base64", "media_type": media, "data": base64.StdEncoding.EncodeToString(img.Data)}})
			}
			payload.Messages = append(payload.Messages, anthropicMessage{Role: msg.Role, Content: blocks})
		}
	}
	payload.System = strings.Join(system, "\n\n")
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	accept := "application/json"
	if chat.Stream {
		accept = "text/event-stream"
	}
	resp, err := c.doWithV1Fallback(ctx, cfg, http.MethodPost, base, "/messages", accept, key, body)
	if err != nil {
		return "", redactErr(err, key)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", parseHTTPErrorAt(resp, key, c.clock())
	}
	var text strings.Builder
	var usage anthropicUsage
	emit := func(part string) {
		text.WriteString(part)
		if onDelta != nil {
			onDelta(part)
		}
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(nil, 4<<20)
		done := false
		for scanner.Scan() {
			data, ok := strings.CutPrefix(scanner.Text(), "data:")
			if !ok {
				continue
			}
			var e messageEvent
			if json.Unmarshal([]byte(data), &e) != nil {
				return "", ErrUpstream
			}
			switch e.Type {
			case "message_start":
				usage = e.Message.Usage
			case "content_block_delta":
				if e.Delta.Type == "text_delta" {
					emit(e.Delta.Text)
				}
			case "message_delta":
				usage.Output = e.Usage.Output
			case "error":
				return "", ErrUpstream
			case "message_stop":
				done = true
			}
			if done {
				break
			}
		}
		if !done {
			return "", fmt.Errorf("%w: incomplete messages stream", ErrUpstream)
		}
	} else {
		var e messageEvent
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&e); err != nil {
			return "", ErrUpstream
		}
		usage = e.Usage
		for _, block := range e.Content {
			if block.Type == "text" {
				emit(block.Text)
			}
		}
	}
	if text.Len() == 0 {
		return "", ErrUpstream
	}
	duration := time.Since(started).Milliseconds()
	domain.EmitLLMUsage(ctx, domain.LLMCallUsage{Provider: cfg.Provider, Model: chat.Model, DurationMS: duration, InputTokens: usage.Input, OutputTokens: usage.Output, CacheReadTokens: usage.CacheRead, CacheWriteTokens: usage.CacheWrite, TokensPerSec: domain.TokenRate(usage.Output, duration)})
	return strings.TrimSpace(text.String()), nil
}
