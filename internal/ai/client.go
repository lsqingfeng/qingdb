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
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

var providerHTTP = &http.Client{
	// Keep configured credentials at the origin explicitly selected by the user.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type completionRequest struct {
	Model       string           `json:"model"`
	Messages    []wireMessage    `json:"messages"`
	Stream      bool             `json:"stream"`
	Temperature *float64         `json:"temperature,omitempty"`
	MaxTokens   int              `json:"max_tokens"`
	Tools       []toolDefinition `json:"tools,omitempty"`
	ToolChoice  string           `json:"tool_choice,omitempty"`
}

type wireMessage struct {
	Role             string         `json:"role"`
	Content          string         `json:"content"`
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	ToolCalls        []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string         `json:"tool_call_id,omitempty"`
}

type wireToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function wireToolFunction `json:"function"`
}

type wireToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func TestConnection(ctx context.Context, cfg Config) TestResult {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	err := testConnection(ctx, cfg)
	result := TestResult{Success: err == nil, Message: "Connected to AI provider.", LatencyMs: time.Since(start).Milliseconds()}
	if err != nil {
		result.Message = err.Error()
	}
	return result
}

func testConnection(ctx context.Context, cfg Config) error {
	base, err := providerURL(cfg)
	if err != nil {
		return err
	}
	resp, err := providerRequest(ctx, cfg, http.MethodGet, base.JoinPath("models"), nil)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		resp.Body.Close()
	} else {
		models, err := readModelsResponse(resp, cfg.APIKey)
		if err != nil {
			return err
		}
		if len(models) == 0 || slices.Contains(models, strings.TrimSpace(cfg.Model)) {
			return nil
		}
	}

	resp, err = providerRequest(ctx, cfg, http.MethodPost, base.JoinPath("chat", "completions"), &completionRequest{
		Model: strings.TrimSpace(cfg.Model), Messages: []wireMessage{{Role: "user", Content: "Hi"}}, MaxTokens: 1,
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return statusError(resp, cfg.APIKey)
}

func FetchModels(ctx context.Context, cfg Config) ([]string, error) {
	base, err := providerBaseURL(cfg)
	if err != nil {
		return nil, err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}

	resp, err := providerRequest(ctx, cfg, http.MethodGet, base.JoinPath("models"), nil)
	if err != nil {
		return nil, err
	}
	return readModelsResponse(resp, cfg.APIKey)
}

func readModelsResponse(resp *http.Response, apiKey string) ([]string, error) {
	defer resp.Body.Close()
	if err := statusError(resp, apiKey); err != nil {
		return nil, err
	}

	const maxModelResponseBytes = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("could not read AI provider model list: %w", err)
	}
	if len(body) > maxModelResponseBytes {
		return nil, errors.New("AI provider model list exceeds 1 MiB")
	}
	var result struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, errors.New("invalid JSON in AI provider model list")
	}

	models := make([]string, 0)
	seen := make(map[string]struct{})
	for _, entry := range result.Data {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; !exists {
			models = append(models, id)
			seen[id] = struct{}{}
		}
	}
	sort.Strings(models)
	return models, nil
}

const maxToolRounds = 6

func StreamChat(ctx context.Context, cfg Config, messages []ChatMessage, onChunk func(text string)) error {
	return StreamChatWithTools(ctx, cfg, messages, nil, StreamCallbacks{OnChunk: onChunk})
}

func StreamChatWithTools(ctx context.Context, cfg Config, messages []ChatMessage, executor ToolExecutor, callbacks StreamCallbacks) error {
	base, err := providerURL(cfg)
	if err != nil {
		return err
	}
	request := completionRequest{
		Model: strings.TrimSpace(cfg.Model), Stream: true,
		Temperature: &cfg.Temperature, MaxTokens: cfg.MaxTokens,
		Messages: make([]wireMessage, 0, len(messages)),
	}
	for _, message := range messages {
		request.Messages = append(request.Messages, wireMessage{Role: message.Role, Content: message.Content})
	}
	if executor != nil {
		request.Tools, request.ToolChoice = chatTools, "auto"
	}
	endpoint := base.JoinPath("chat", "completions")
	var target ChatCompletion
	step := 0
	hasContent := false
	for round := 0; ; round++ {
		resp, err := providerRequest(ctx, cfg, http.MethodPost, endpoint, &request)
		if err != nil {
			return err
		}
		if round == 0 && len(request.Tools) != 0 &&
			(resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity) {
			resp.Body.Close()
			request.Tools, request.ToolChoice = nil, ""
			continue
		}
		if err := statusError(resp, cfg.APIKey); err != nil {
			resp.Body.Close()
			return err
		}
		firstChunk := true
		assistant, err := readCompletion(ctx, resp.Body, func(chunk string) {
			if callbacks.OnChunk != nil {
				if firstChunk && hasContent {
					callbacks.OnChunk("\n\n")
				}
				callbacks.OnChunk(chunk)
			}
			firstChunk, hasContent = false, true
		})
		resp.Body.Close()
		if err != nil {
			return err
		}
		if len(assistant.ToolCalls) == 0 || len(request.Tools) == 0 {
			if callbacks.OnComplete != nil {
				callbacks.OnComplete(target)
			}
			return nil
		}
		request.Messages = append(request.Messages, assistant)
		for _, call := range assistant.ToolCalls {
			if err := ctx.Err(); err != nil {
				return err
			}
			step++
			event := ToolEvent{Step: step, Tool: call.Function.Name}
			emit := func(status string, meta ToolEventMeta) {
				if callbacks.OnTool != nil {
					event.Status, event.ToolEventMeta = status, meta
					callbacks.OnTool(event)
				}
			}
			result, meta, err := executeToolCall(ctx, executor, call.Function.Name, call.Function.Arguments, func(meta ToolEventMeta) {
				emit("running", meta)
			})
			if err != nil {
				emit("error", meta)
			} else {
				if meta.ConnID != "" {
					if meta.ConnID != target.TargetConnID || meta.Schema != "" {
						target = ChatCompletion{TargetConnID: meta.ConnID, TargetSchema: meta.Schema}
					}
					meta.Schema = target.TargetSchema
				}
				emit("done", meta)
			}
			request.Messages = append(request.Messages, wireMessage{Role: "tool", Content: result, ToolCallID: call.ID})
		}
		if round+1 == maxToolRounds {
			request.Tools, request.ToolChoice = nil, ""
		}
	}
}

func readCompletion(ctx context.Context, body io.Reader, onChunk func(text string)) (wireMessage, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 16*1024), 1024*1024)
	calls := make(map[int]wireToolCall)
	var content, reasoning strings.Builder
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return wireMessage{}, err
		}
		data, ok := bytes.CutPrefix(scanner.Bytes(), []byte("data:"))
		if !ok {
			continue
		}
		data = bytes.TrimSpace(data)
		if len(data) == 0 {
			continue
		}
		if bytes.Equal(data, []byte("[DONE]")) {
			message := wireMessage{Role: "assistant", Content: content.String(), ReasoningContent: reasoning.String()}
			indices := make([]int, 0, len(calls))
			for index := range calls {
				indices = append(indices, index)
			}
			sort.Ints(indices)
			for _, index := range indices {
				call := calls[index]
				if call.ID == "" || call.Function.Name == "" || call.Type != "function" {
					return wireMessage{}, errors.New("incomplete database tool call in AI stream")
				}
				message.ToolCalls = append(message.ToolCalls, call)
			}
			return message, nil
		}
		var event struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					ToolCalls        []struct {
						Index int `json:"index"`
						wireToolCall
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Error json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(data, &event); err != nil {
			return wireMessage{}, errors.New("invalid JSON in AI stream")
		}
		if len(event.Error) > 0 && !bytes.Equal(event.Error, []byte("null")) {
			return wireMessage{}, errors.New("AI provider reported a streaming error")
		}
		if len(event.Choices) == 0 {
			continue
		}
		delta := event.Choices[0].Delta
		content.WriteString(delta.Content)
		reasoning.WriteString(delta.ReasoningContent)
		if delta.Content != "" && onChunk != nil {
			onChunk(delta.Content)
		}
		for _, fragment := range delta.ToolCalls {
			call := calls[fragment.Index]
			call.ID += fragment.ID
			if fragment.Type != "" && call.Type != fragment.Type {
				call.Type += fragment.Type
			}
			call.Function.Name += fragment.Function.Name
			call.Function.Arguments += fragment.Function.Arguments
			calls[fragment.Index] = call
		}
	}
	if err := ctx.Err(); err != nil {
		return wireMessage{}, err
	}
	if scanner.Err() != nil {
		return wireMessage{}, errors.New("failed to read AI stream")
	}
	return wireMessage{}, errors.New("AI stream closed before completion")
}

func providerBaseURL(cfg Config) (*url.URL, error) {
	base, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Hostname() == "" || base.User != nil {
		return nil, errors.New("AI base URL must be an HTTP or HTTPS URL without credentials")
	}
	return base, nil
}

func providerURL(cfg Config) (*url.URL, error) {
	base, err := providerBaseURL(cfg)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, errors.New("AI model is required")
	}
	return base, nil
}

func providerRequest(ctx context.Context, cfg Config, method string, endpoint *url.URL, payload *completionRequest) (*http.Response, error) {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, errors.New("invalid AI request parameters")
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return nil, errors.New("could not create AI provider request")
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
		if payload.Stream {
			req.Header.Set("Accept", "text/event-stream")
		}
	}
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	resp, err := providerHTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("could not connect to AI provider")
	}
	return resp, nil
}

const providerTokenPatterns = "sk" + `-[A-Za-z0-9_-]{6,}|(?i:bearer\s+[A-Za-z0-9._~+/=-]+)`

var bearerSecret = regexp.MustCompile(`^(?i:bearer\s+[A-Za-z0-9._~+/=-]+)$`)

func statusError(resp *http.Response, apiKey string) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var payload struct {
		Error   json.RawMessage `json:"error"`
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(body, &payload) == nil {
		var detail struct {
			Message string `json:"message"`
		}
		var msg string
		if json.Unmarshal(payload.Error, &detail) == nil {
			msg = detail.Message
		} else {
			_ = json.Unmarshal(payload.Error, &msg)
		}
		if strings.TrimSpace(msg) == "" {
			_ = json.Unmarshal(payload.Message, &msg)
		}
		secrets := providerTokenPatterns
		if apiKey != "" {
			secrets += "|" + regexp.QuoteMeta(apiKey)
		}
		pattern := regexp.MustCompile(secrets)
		pattern.Longest()
		msg = pattern.ReplaceAllStringFunc(msg, func(secret string) string {
			if bearerSecret.MatchString(secret) {
				return "Bearer [REDACTED]"
			}
			return "[REDACTED]"
		})
		msg = strings.Join(strings.Fields(msg), " ")
		if runes := []rune(msg); len(runes) > 200 {
			msg = string(runes[:200]) + "..."
		}
		if msg != "" {
			return fmt.Errorf("AI provider returned HTTP %d: %s", resp.StatusCode, msg)
		}
	}
	return fmt.Errorf("AI provider returned HTTP %d", resp.StatusCode)
}
