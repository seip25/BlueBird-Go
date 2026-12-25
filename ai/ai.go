// Package ai provides a lightweight, zero-dependency LLM client for Gemini,
// OpenAI, and DeepSeek with streaming SSE support and automatic PII masking.
package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/seip25/bluebird-go/config"
)

// Supported provider identifiers.
const (
	ProviderGemini   = "gemini"
	ProviderOpenAI   = "openai"
	ProviderDeepSeek = "deepseek"
)

// Config configures a Client. API keys are read from environment variables by
// default (GEMINI_API_KEY, OPENAI_API_KEY, DEEPSEEK_API_KEY) and should never
// be hardcoded.
type Config struct {
	Provider   string // gemini | openai | deepseek (default from AI_PROVIDER or gemini)
	APIKey     string // optional override; defaults to provider env var
	Model      string // optional default model
	BaseURL    string // optional custom endpoint (useful for proxies/tests)
	MaskPII    bool   // redact emails, phones, cards, SSNs, IPs before sending
	HTTPClient *http.Client
}

// Message represents a chat message.
type Message struct {
	Role    string `json:"role"` // system | user | assistant
	Content string `json:"content"`
}

// Request configures a completion or stream call.
type Request struct {
	Model       string    `json:"model,omitempty"`
	System      string    `json:"system,omitempty"`
	Prompt      string    `json:"prompt,omitempty"`
	Messages    []Message `json:"messages,omitempty"`
	Temperature float64   `json:"temperature,omitempty"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
	MaskPII     *bool     `json:"-"`
}

// Response holds the completed text output.
type Response struct {
	Text     string `json:"text"`
	Model    string `json:"model"`
	Provider string `json:"provider"`
}

// Client calls Gemini, OpenAI, or DeepSeek APIs over standard net/http.
type Client struct {
	cfg Config
}

// New creates a Client with environment fallbacks.
func New(cfg ...Config) *Client {
	var c Config
	if len(cfg) > 0 {
		c = cfg[0]
	}
	if c.Provider == "" {
		c.Provider = strings.ToLower(strings.TrimSpace(config.Get("AI_PROVIDER", ProviderGemini)))
	}
	switch c.Provider {
	case ProviderOpenAI:
		if c.APIKey == "" {
			c.APIKey = config.Get("OPENAI_API_KEY")
		}
		if c.Model == "" {
			c.Model = config.Get("OPENAI_MODEL", "gpt-4o-mini")
		}
		if c.BaseURL == "" {
			c.BaseURL = "https://api.openai.com/v1"
		}
	case ProviderDeepSeek:
		if c.APIKey == "" {
			c.APIKey = config.Get("DEEPSEEK_API_KEY")
		}
		if c.Model == "" {
			c.Model = config.Get("DEEPSEEK_MODEL", "deepseek-chat")
		}
		if c.BaseURL == "" {
			c.BaseURL = "https://api.deepseek.com/v1"
		}
	default:
		c.Provider = ProviderGemini
		if c.APIKey == "" {
			c.APIKey = config.Get("GEMINI_API_KEY")
		}
		if c.Model == "" {
			c.Model = config.Get("GEMINI_MODEL", "gemini-2.5-flash")
		}
		if c.BaseURL == "" {
			c.BaseURL = "https://generativelanguage.googleapis.com/v1beta"
		}
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.HTTPClient == nil {
		c.HTTPClient = &http.Client{Timeout: 90 * time.Second}
	}
	return &Client{cfg: c}
}

func (c *Client) prepareMessages(req Request) (system string, msgs []Message, model string) {
	mask := c.cfg.MaskPII
	if req.MaskPII != nil {
		mask = *req.MaskPII
	}
	apply := func(s string) string {
		if mask {
			return MaskPII(s)
		}
		return s
	}
	model = req.Model
	if model == "" {
		model = c.cfg.Model
	}
	system = apply(req.System)
	for _, m := range req.Messages {
		if m.Role == "system" && system == "" {
			system = apply(m.Content)
			continue
		}
		msgs = append(msgs, Message{Role: m.Role, Content: apply(m.Content)})
	}
	if req.Prompt != "" {
		msgs = append(msgs, Message{Role: "user", Content: apply(req.Prompt)})
	}
	return system, msgs, model
}

// Complete sends a non-streaming chat completion request.
func (c *Client) Complete(ctx context.Context, req Request) (*Response, error) {
	if c.cfg.APIKey == "" {
		return nil, fmt.Errorf("ai: missing API key for provider %s", c.cfg.Provider)
	}
	system, msgs, model := c.prepareMessages(req)
	if len(msgs) == 0 {
		return nil, errors.New("ai: prompt or messages are required")
	}

	if c.cfg.Provider == ProviderGemini {
		return c.completeGemini(ctx, model, system, msgs, req)
	}
	return c.completeOpenAICompat(ctx, model, system, msgs, req)
}

// Stream sends a streaming completion request and invokes onChunk for each text delta.
func (c *Client) Stream(ctx context.Context, req Request, onChunk func(delta string) error) error {
	if c.cfg.APIKey == "" {
		return fmt.Errorf("ai: missing API key for provider %s", c.cfg.Provider)
	}
	system, msgs, model := c.prepareMessages(req)
	if len(msgs) == 0 {
		return errors.New("ai: prompt or messages are required")
	}
	if c.cfg.Provider == ProviderGemini {
		return c.streamGemini(ctx, model, system, msgs, req, onChunk)
	}
	return c.streamOpenAICompat(ctx, model, system, msgs, req, onChunk)
}

// StreamSSE streams model chunks directly to an HTTP client as Server-Sent Events
// (event: chunk with JSON {"text": "..."} and final event: done). When the
// provider fails the client gets a generic "error" event: the details (which may
// include the endpoint or the account) are in the returned error.
func (c *Client) StreamSSE(w http.ResponseWriter, r *http.Request, req Request) error {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w) // finds the Flusher behind middlewares
	_ = rc.SetWriteDeadline(time.Time{})
	_ = rc.SetReadDeadline(time.Time{})

	err := c.Stream(r.Context(), req, func(delta string) error {
		b, _ := json.Marshal(map[string]string{"text": delta})
		if _, err := fmt.Fprintf(w, "event: chunk\ndata: %s\n\n", b); err != nil {
			return err
		}
		_ = rc.Flush()
		return nil
	})
	if err != nil {
		b, _ := json.Marshal(map[string]string{"error": "the AI service is not available"})
		_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", b)
		_ = rc.Flush()
		return err
	}
	_, _ = fmt.Fprint(w, "event: done\ndata: {}\n\n")
	_ = rc.Flush()
	return nil
}

func (c *Client) geminiBody(system string, msgs []Message, req Request) map[string]any {
	contents := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		role := "user"
		if m.Role == "assistant" || m.Role == "model" {
			role = "model"
		}
		contents = append(contents, map[string]any{
			"role":  role,
			"parts": []map[string]string{{"text": m.Content}},
		})
	}
	body := map[string]any{"contents": contents}
	if system != "" {
		body["systemInstruction"] = map[string]any{
			"parts": []map[string]string{{"text": system}},
		}
	}
	genCfg := map[string]any{}
	if req.Temperature > 0 {
		genCfg["temperature"] = req.Temperature
	}
	if req.MaxTokens > 0 {
		genCfg["maxOutputTokens"] = req.MaxTokens
	}
	if len(genCfg) > 0 {
		body["generationConfig"] = genCfg
	}
	return body
}

func (c *Client) completeGemini(ctx context.Context, model, system string, msgs []Message, req Request) (*Response, error) {
	b, _ := json.Marshal(c.geminiBody(system, msgs, req))
	endpoint := fmt.Sprintf("%s/models/%s:generateContent", c.cfg.BaseURL, model)
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("x-goog-api-key", c.cfg.APIKey)

	resp, err := c.cfg.HTTPClient.Do(hreq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("ai/gemini: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	text := extractGeminiText(raw)
	return &Response{Text: text, Model: model, Provider: c.cfg.Provider}, nil
}

func (c *Client) streamGemini(ctx context.Context, model, system string, msgs []Message, req Request, onChunk func(string) error) error {
	b, _ := json.Marshal(c.geminiBody(system, msgs, req))
	endpoint := fmt.Sprintf("%s/models/%s:streamGenerateContent?alt=sse", c.cfg.BaseURL, model)
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("x-goog-api-key", c.cfg.APIKey)

	resp, err := c.cfg.HTTPClient.Do(hreq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("ai/gemini: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return readSSE(resp.Body, func(data []byte) error {
		if text := extractGeminiText(data); text != "" {
			return onChunk(text)
		}
		return nil
	})
}

func extractGeminiText(raw []byte) string {
	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Candidates) == 0 {
		return ""
	}
	var b strings.Builder
	for _, p := range parsed.Candidates[0].Content.Parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

func (c *Client) openAIBody(model, system string, msgs []Message, req Request, stream bool) map[string]any {
	all := make([]Message, 0, len(msgs)+1)
	if system != "" {
		all = append(all, Message{Role: "system", Content: system})
	}
	all = append(all, msgs...)
	body := map[string]any{
		"model":    model,
		"messages": all,
		"stream":   stream,
	}
	if req.Temperature > 0 {
		body["temperature"] = req.Temperature
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	return body
}

func (c *Client) completeOpenAICompat(ctx context.Context, model, system string, msgs []Message, req Request) (*Response, error) {
	b, _ := json.Marshal(c.openAIBody(model, system, msgs, req, false))
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)

	resp, err := c.cfg.HTTPClient.Do(hreq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("ai/%s: HTTP %d: %s", c.cfg.Provider, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	text := ""
	if len(parsed.Choices) > 0 {
		text = parsed.Choices[0].Message.Content
	}
	return &Response{Text: text, Model: model, Provider: c.cfg.Provider}, nil
}

func (c *Client) streamOpenAICompat(ctx context.Context, model, system string, msgs []Message, req Request, onChunk func(string) error) error {
	b, _ := json.Marshal(c.openAIBody(model, system, msgs, req, true))
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)

	resp, err := c.cfg.HTTPClient.Do(hreq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("ai/%s: HTTP %d: %s", c.cfg.Provider, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return readSSE(resp.Body, func(data []byte) error {
		if strings.TrimSpace(string(data)) == "[DONE]" {
			return nil
		}
		var parsed struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(data, &parsed); err == nil && len(parsed.Choices) > 0 {
			if delta := parsed.Choices[0].Delta.Content; delta != "" {
				return onChunk(delta)
			}
		}
		return nil
	})
}

func readSSE(r io.Reader, onData func([]byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		if err := onData([]byte(payload)); err != nil {
			return err
		}
	}
	return sc.Err()
}
