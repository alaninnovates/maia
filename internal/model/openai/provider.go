// Package openai implements the model.Provider interface for OpenAI-compatible
// LLM APIs.
//
// This provider speaks the OpenAI Chat Completions protocol:
//   - POST /v1/chat/completions for invoke
//   - POST /v1/chat/completions with stream=true for streaming
//
// The provider is intentionally generic — no OpenAI-specific SDK dependency.
// We use net/http directly so that the provider works with any OpenAI-compatible
// endpoint (vLLM, Ollama, etc.).
package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/alaninnovates/maia/internal/message"
	"github.com/alaninnovates/maia/internal/model"
)

// Provider implements model.Provider for OpenAI-compatible endpoints.
type Provider struct {
	client         *http.Client
	baseURL        string
	apiKey         string
	model          string
	defaultHeaders map[string]string
	quirks         Quirks
}

// Quirks captures known behavioural differences between OpenAI-compatible
// providers.  Most providers work out-of-the-box, but some require small
// workarounds (e.g. DeepSeek returns tool_calls under a different finish
// reason, vLLM doesn't support streaming tool calls in some versions).
type Quirks struct {
	// Name is a human-readable identifier for diagnostics.
	Name string

	// ToolCallsFinishReason is the finish_reason value that indicates tool
	// calls.  OpenAI uses "tool_calls"; some providers use "stop" even when
	// tool calls are present.  If empty, both "tool_calls" and the presence
	// of tool_calls in the response are checked.
	ToolCallsFinishReason string

	// ForceToolChoice forces "tool_choice": "auto" in every request that has
	// tools.  Some providers (e.g. older vLLM) ignore tools unless this is set.
	ForceToolChoice bool

	// SkipStreamToolCalls disables tool call streaming.  Some providers don't
	// support streaming tool calls and return them only in the final chunk.
	SkipStreamToolCalls bool

	// UseResponsesAPI switches from the Chat Completions protocol to the
	// OpenAI Codex Responses API protocol.  When true:
	//   - The endpoint changes from /chat/completions to /codex/responses
	//   - Messages are converted to instructions + input_items format
	//   - Responses contain output items with types: message, function_call, reasoning
	//   - Extra headers are set: ChatGPT-Account-ID, originator
	//   - Reasoning effort can be configured
	UseResponsesAPI bool

	// ReasoningEffort is the reasoning effort level for the Responses API.
	// Valid values: "none", "low", "medium", "high".  Empty = provider default.
	ReasoningEffort string

	// AccountID is the ChatGPT account ID header for the Responses API.
	// When using Codex CLI credentials, this comes from ~/.codex/auth.json.
	AccountID string
}

// Well-known provider quirks.
var (
	QuirkOpenAI   = Quirks{Name: "openai"}
	QuirkDeepSeek = Quirks{Name: "deepseek", ToolCallsFinishReason: "stop"}
	QuirkVLLM     = Quirks{Name: "vllm", ForceToolChoice: true, SkipStreamToolCalls: true}
	QuirkOllama   = Quirks{Name: "ollama", SkipStreamToolCalls: true}
	QuirkMiniMax  = Quirks{Name: "minimax"}
	QuirkStepFun  = Quirks{Name: "stepfun"}
	QuirkMimo     = Quirks{Name: "mimo"}
	QuirkCodex    = Quirks{Name: "codex", UseResponsesAPI: true, ReasoningEffort: "medium"}
)

// LoadCodexCredentials loads Codex CLI credentials from ~/.codex/auth.json or
// the path specified by the CODEX_AUTH_PATH environment variable.  Returns the
// access token and account ID, or empty strings if not found.
func LoadCodexCredentials() (accessToken, accountID string) {
	credPath := os.Getenv("CODEX_AUTH_PATH")
	if credPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", ""
		}
		credPath = filepath.Join(home, ".codex", "auth.json")
	}

	data, err := os.ReadFile(credPath)
	if err != nil {
		return "", ""
	}

	var authFile struct {
		AccessToken string `json:"access_token"`
		Token       string `json:"token"`
		AccountID   string `json:"account_id"`
		Tokens      struct {
			AccessToken string `json:"access_token"`
			AccountID   string `json:"account_id"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(data, &authFile); err != nil {
		return "", ""
	}

	accessToken = authFile.AccessToken
	if accessToken == "" {
		accessToken = authFile.Token
	}
	if accessToken == "" {
		accessToken = authFile.Tokens.AccessToken
	}

	accountID = authFile.AccountID
	if accountID == "" {
		accountID = authFile.Tokens.AccountID
	}

	return accessToken, accountID
}

// Option configures a Provider.
type Option func(*Provider)

// WithHTTPClient sets a custom HTTP client (useful for testing).
func WithHTTPClient(client *http.Client) Option {
	return func(p *Provider) { p.client = client }
}

// WithDefaultHeaders sets extra HTTP headers sent with every request.
func WithDefaultHeaders(headers map[string]string) Option {
	return func(p *Provider) { p.defaultHeaders = headers }
}

// WithQuirks sets provider-specific behavioural quirks.
func WithQuirks(quirks Quirks) Option {
	return func(p *Provider) { p.quirks = quirks }
}

// NewProvider creates a new OpenAI-compatible provider.
// baseURL must be a valid URL (e.g. https://api.openai.com/v1); if empty,
// all requests will fail with "unsupported protocol scheme".
func NewProvider(baseURL, apiKey, modelName string, opts ...Option) *Provider {
	p := &Provider{
		client:  http.DefaultClient,
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		model:   modelName,
	}
	for _, opt := range opts {
		opt(p)
	}
	if p.baseURL == "" {
		slog.Warn("openai provider created with empty base_url — set model.base_url in config.yaml or LLM_BASE_URL in .env")
	}
	return p
}

// ---------------------------------------------------------------------------
// Request/response types (OpenAI Chat Completions format)
// ---------------------------------------------------------------------------

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Tools       []chatTool    `json:"tools,omitempty"`
	ToolChoice  *string       `json:"tool_choice,omitempty"`
	Temperature *float64      `json:"temperature,omitempty"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
	Stream      bool          `json:"stream,omitempty"`
}

type chatMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	Name       string          `json:"name,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	ToolCalls  []chatToolCall  `json:"tool_calls,omitempty"`
}

type chatToolCall struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Function chatToolCallFn `json:"function"`
}

type chatToolCallFn struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type chatTool struct {
	Type     string       `json:"type"`
	Function chatToolFunc `json:"function"`
}

type chatToolFunc struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type chatResponse struct {
	ID      string       `json:"id"`
	Choices []chatChoice `json:"choices"`
	Usage   chatUsage    `json:"usage"`
}

type chatChoice struct {
	Index        int         `json:"index"`
	Message      chatMessage `json:"message"`
	FinishReason string      `json:"finish_reason"`
}

type chatUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// SSE stream chunk
type streamChunk struct {
	ID      string         `json:"id"`
	Choices []streamChoice `json:"choices"`
}

type streamChoice struct {
	Index        int         `json:"index"`
	Delta        streamDelta `json:"delta"`
	FinishReason *string     `json:"finish_reason"`
}

type streamDelta struct {
	Role      string          `json:"role,omitempty"`
	Content   string          `json:"content,omitempty"`
	ToolCalls []deltaToolCall `json:"tool_calls,omitempty"`
}

type deltaToolCall struct {
	Index    int             `json:"index"`
	ID       string          `json:"id,omitempty"`
	Type     string          `json:"type,omitempty"`
	Function deltaToolCallFn `json:"function"`
}

type deltaToolCallFn struct {
	Name      string          `json:"name,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// ---------------------------------------------------------------------------
// Provider implementation
// ---------------------------------------------------------------------------

// Invoke implements model.Provider.
func (p *Provider) Invoke(ctx context.Context, req *model.Request) (*model.Response, error) {
	if p.quirks.UseResponsesAPI {
		return p.invokeResponses(ctx, req)
	}
	return p.invokeChat(ctx, req)
}

// invokeChat calls the standard Chat Completions API.
func (p *Provider) invokeChat(ctx context.Context, req *model.Request) (*model.Response, error) {
	chatReq := p.buildChatRequest(req, false)

	body, err := json.Marshal(chatReq)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	p.setHeaders(httpReq)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		if p.baseURL == "" {
			return nil, fmt.Errorf("http request: model.base_url is empty — set model.base_url in config.yaml or LLM_BASE_URL in .env: %w", err)
		}
		return nil, fmt.Errorf("http request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		slog.Warn("openai api error", "status", resp.StatusCode, "response", string(respBody))
		return nil, fmt.Errorf("api error (status %d): %s", resp.StatusCode, string(respBody))
	}

	var chatResp chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return p.parseResponse(&chatResp)
}

// Stream implements model.Provider.
func (p *Provider) Stream(ctx context.Context, req *model.Request) (<-chan model.StreamEvent, error) {
	if p.quirks.UseResponsesAPI {
		return p.streamResponses(ctx, req)
	}
	return p.streamChat(ctx, req)
}

// streamChat calls the standard Chat Completions streaming API.
func (p *Provider) streamChat(ctx context.Context, req *model.Request) (<-chan model.StreamEvent, error) {
	chatReq := p.buildChatRequest(req, true)

	body, err := json.Marshal(chatReq)
	slog.Debug("openai request body", "body", string(body))
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	p.setHeaders(httpReq)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		if p.baseURL == "" {
			return nil, fmt.Errorf("http request: model.base_url is empty — set model.base_url in config.yaml or LLM_BASE_URL in .env: %w", err)
		}
		return nil, fmt.Errorf("http request: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		slog.Warn("openai stream api error", "status", resp.StatusCode, "response", string(respBody))
		return nil, fmt.Errorf("api error (status %d): %s", resp.StatusCode, string(respBody))
	}

	ch := make(chan model.StreamEvent, 64)
	go p.drainStream(resp.Body, ch)
	return ch, nil
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

func (p *Provider) setHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	if p.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	for k, v := range p.defaultHeaders {
		req.Header.Set(k, v)
	}
}

func (p *Provider) buildChatRequest(req *model.Request, stream bool) *chatRequest {
	cr := &chatRequest{
		Model:    p.model,
		Messages: make([]chatMessage, 0, len(req.Messages)+1),
		Stream:   stream,
	}

	// System prompt as first message.
	if req.System != "" {
		cr.Messages = append(cr.Messages, chatMessage{
			Role:    "system",
			Content: json.RawMessage(`"` + jsonEscape(req.System) + `"`),
		})
	}

	// Convert messages.
	for i, m := range req.Messages {
		cm := p.convertMessage(m)
		if cm.Name == "" && cm.Role == "tool" {
			slog.Warn("openai: tool result message with empty name", "index", i, "tool_call_id", cm.ToolCallID)
		}
		cr.Messages = append(cr.Messages, cm)
	}

	// Tools.
	if len(req.Tools) > 0 {
		cr.Tools = make([]chatTool, len(req.Tools))
		for i, td := range req.Tools {
			params, _ := json.Marshal(td.Parameters)
			cr.Tools[i] = chatTool{
				Type: "function",
				Function: chatToolFunc{
					Name:        td.Name,
					Description: td.Description,
					Parameters:  params,
				},
			}
		}
		// Some providers (vLLM) require explicit tool_choice.
		if p.quirks.ForceToolChoice {
			auto := "auto"
			cr.ToolChoice = &auto
		}
	}

	if req.Temperature != nil {
		cr.Temperature = req.Temperature
	}
	if req.MaxTokens > 0 {
		cr.MaxTokens = req.MaxTokens
	}

	// Override model name if specified in request.
	if req.Model != "" {
		cr.Model = req.Model
	}

	return cr
}

func (p *Provider) convertMessage(m message.Message) chatMessage {
	cm := chatMessage{
		Role:       string(m.Role),
		ToolCallID: m.ToolCallID,
		Name:       m.Name,
	}

	// Simple text content.
	if !m.HasToolCalls() && m.ToolCallID == "" {
		cm.Content = json.RawMessage(`"` + jsonEscape(m.Text()) + `"`)
		return cm
	}

	// Tool result — just text content with tool_call_id.
	if m.ToolCallID != "" {
		cm.Content = json.RawMessage(`"` + jsonEscape(m.Text()) + `"`)
		return cm
	}

	// Assistant with tool calls — set content and tool_calls.
	if m.Text() != "" {
		cm.Content = json.RawMessage(`"` + jsonEscape(m.Text()) + `"`)
	} else {
		cm.Content = json.RawMessage("null")
	}

	calls := m.ToolCalls()
	cm.ToolCalls = make([]chatToolCall, len(calls))
	for i, tc := range calls {
		args, _ := json.Marshal(tc.Input)
		cm.ToolCalls[i] = chatToolCall{
			ID:   tc.ID,
			Type: "function",
			Function: chatToolCallFn{
				Name:      tc.Name,
				Arguments: args,
			},
		}
	}

	return cm
}

func (p *Provider) parseResponse(resp *chatResponse) (*model.Response, error) {
	if len(resp.Choices) == 0 {
		return nil, fmt.Errorf("no choices in response")
	}

	choice := resp.Choices[0]
	msg := choice.Message

	var blocks []message.ContentBlock
	if len(msg.Content) > 0 && string(msg.Content) != "null" {
		var text string
		if err := json.Unmarshal(msg.Content, &text); err == nil {
			if text != "" {
				blocks = append(blocks, message.TextBlock(text))
			}
		}
	}

	for _, tc := range msg.ToolCalls {
		var input any
		if err := json.Unmarshal(tc.Function.Arguments, &input); err != nil {
			input = map[string]any{}
		}
		blocks = append(blocks, message.ToolUseContentBlock(tc.ID, tc.Function.Name, input))
	}

	// Normalise finish_reason: some providers (DeepSeek) use "stop" even
	// when tool calls are present.  Detect this and fix it.
	finishReason := choice.FinishReason
	if len(msg.ToolCalls) > 0 && finishReason != "tool_calls" {
		finishReason = "tool_calls"
	}

	return &model.Response{
		Message:      message.NewAssistantMessage(blocks...),
		Usage:        model.Usage{InputTokens: resp.Usage.PromptTokens, OutputTokens: resp.Usage.CompletionTokens},
		FinishReason: finishReason,
	}, nil
}

func (p *Provider) drainStream(body io.ReadCloser, ch chan<- model.StreamEvent) {
	defer close(ch)
	defer body.Close()

	// Accumulate tool calls across streaming chunks.  In the OpenAI
	// streaming protocol a single tool call is delivered as multiple
	// delta chunks: the first carries id + name + partial arguments,
	// and subsequent chunks carry more argument fragments.  We must
	// buffer and emit only the final assembled tool call.
	type pendingToolCall struct {
		ID   string
		Name string
		// Args accumulates the raw argument string fragments.
		// Each streaming chunk delivers a JSON string fragment; we
		// unquote it and concatenate so the final result is a valid
		// JSON object string like {"command":"ls"}.
		Args strings.Builder
	}
	pending := make(map[int]*pendingToolCall)

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	sentDone := false

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			// Flush any remaining pending tool calls.
			for idx, tc := range pending {
				var input any
				argStr := tc.Args.String()
				if argStr != "" {
					if err := json.Unmarshal([]byte(argStr), &input); err != nil {
						slog.Warn("openai: failed to unmarshal tool call args (DONE)",
							"index", idx, "name", tc.Name, "args", argStr, "error", err)
					}
				}
				if input == nil {
					input = map[string]any{}
				}
				ch <- model.StreamEvent{
					Type: model.StreamEventToolUse,
					ToolCall: &message.ToolUseBlock{
						ID:    tc.ID,
						Name:  tc.Name,
						Input: input,
					},
				}
				delete(pending, idx)
			}
			if !sentDone {
				ch <- model.StreamEvent{Type: model.StreamEventDone}
			}
			return
		}

		var chunk streamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}

		for _, choice := range chunk.Choices {
			delta := choice.Delta
			if delta.Content != "" {
				ch <- model.StreamEvent{Type: model.StreamEventContent, Delta: delta.Content}
			}
			for _, tc := range delta.ToolCalls {
				entry := pending[tc.Index]
				if entry == nil {
					entry = &pendingToolCall{}
					pending[tc.Index] = entry
				}
				if tc.ID != "" {
					entry.ID = tc.ID
				}
				if tc.Function.Name != "" {
					entry.Name = tc.Function.Name
				}
				// Append the argument fragment.  The Arguments field
				// is a json.RawMessage that contains a JSON string
				// (with surrounding quotes and escape sequences).
				// We unmarshal it as a Go string so that escape
				// sequences like \" are resolved, then concatenate
				// the plain-text fragments.  The final concatenated
				// string is a valid JSON object that we can unmarshal
				// into the arguments map at flush time.
				if len(tc.Function.Arguments) > 0 {
					var frag string
					if err := json.Unmarshal(tc.Function.Arguments, &frag); err == nil {
						entry.Args.WriteString(frag)
					} else {
						// Fallback: write raw bytes (should not happen
						// with well-formed providers, but avoids data loss).
						slog.Warn("openai: failed to unmarshal tool call arg fragment",
							"index", tc.Index, "raw", string(tc.Function.Arguments), "error", err)
						entry.Args.WriteString(string(tc.Function.Arguments))
					}
				}
			}
			if choice.FinishReason != nil {
				// Flush all accumulated tool calls on finish.
				for idx, tc := range pending {
					var input any
					argStr := tc.Args.String()
					if argStr != "" {
						if err := json.Unmarshal([]byte(argStr), &input); err != nil {
							slog.Warn("openai: failed to unmarshal tool call args",
								"index", idx, "name", tc.Name, "args", argStr, "error", err)
						}
					}
					if input == nil {
						input = map[string]any{}
					}
					ch <- model.StreamEvent{
						Type: model.StreamEventToolUse,
						ToolCall: &message.ToolUseBlock{
							ID:    tc.ID,
							Name:  tc.Name,
							Input: input,
						},
					}
					delete(pending, idx)
				}
				ch <- model.StreamEvent{Type: model.StreamEventDone, FinishReason: *choice.FinishReason}
				sentDone = true
			}
		}
	}
}

// jsonEscape does minimal JSON string escaping.
func jsonEscape(s string) string {
	// Use json.Marshal for proper escaping.
	b, err := json.Marshal(s)
	if err != nil {
		return s
	}
	// Strip surrounding quotes.
	return string(b[1 : len(b)-1])
}

// ---------------------------------------------------------------------------
// OpenAI Codex Responses API protocol
// ---------------------------------------------------------------------------

// responsesRequest is the request body for the Codex Responses API.
type responsesRequest struct {
	Model        string               `json:"model"`
	Instructions string               `json:"instructions"`
	Input        []responsesInputItem `json:"input"`
	Tools        []responsesTool      `json:"tools,omitempty"`
	Store        bool                 `json:"store"`
	Stream       bool                 `json:"stream"`
	Reasoning    *responsesReasoning  `json:"reasoning,omitempty"`
}

type responsesInputItem struct {
	Role    string `json:"role,omitempty"`    // "user" or "assistant"
	Content string `json:"content,omitempty"` // text content

	// For function_call type.
	Type   string `json:"type,omitempty"`      // "function_call"
	Name   string `json:"name,omitempty"`      // tool name
	CallID string `json:"call_id,omitempty"`   // tool call ID
	Args   string `json:"arguments,omitempty"` // JSON args

	// For function_call_output type.
	Output string `json:"output,omitempty"` // tool result
}

type responsesTool struct {
	Type        string          `json:"type"` // "function"
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type responsesReasoning struct {
	Effort  string `json:"effort"`
	Summary string `json:"summary,omitempty"` // "detailed", "auto", etc.
}

// responsesAPIResponse is the completed response from the Codex Responses API.
type responsesAPIResponse struct {
	ID     string                `json:"id"`
	Model  string                `json:"model"`
	Output []responsesOutputItem `json:"output"`
	Usage  responsesUsage        `json:"usage"`
}

type responsesOutputItem struct {
	Type string `json:"type"` // "message", "function_call", "reasoning"

	// For type="message".
	Content []responsesContentPart `json:"content,omitempty"`

	// For type="function_call".
	Name      string `json:"name,omitempty"`
	CallID    string `json:"call_id,omitempty"`
	Arguments string `json:"arguments,omitempty"`

	// For type="reasoning".
	Summary []responsesReasoningSummary `json:"summary,omitempty"`
}

type responsesContentPart struct {
	Type string `json:"type"` // "output_text"
	Text string `json:"text,omitempty"`
}

type responsesReasoningSummary struct {
	Type string `json:"type"` // "summary_text"
	Text string `json:"text,omitempty"`
}

type responsesUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

// buildResponsesRequest converts a model.Request to a Codex Responses API request.
func (p *Provider) buildResponsesRequest(req *model.Request, stream bool) *responsesRequest {
	var instructions string
	var inputItems []responsesInputItem

	// System prompt → instructions.
	if req.System != "" {
		instructions = req.System
	}

	// Convert messages to input items.
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if instructions == "" {
				instructions = m.Text()
			} else {
				instructions += "\n\n" + m.Text()
			}
		case "user":
			inputItems = append(inputItems, responsesInputItem{
				Role:    "user",
				Content: m.Text(),
			})
		case "assistant":
			// Text content.
			if m.Text() != "" {
				inputItems = append(inputItems, responsesInputItem{
					Role:    "assistant",
					Content: m.Text(),
				})
			}
			// Tool calls → function_call items.
			for _, tc := range m.ToolCalls() {
				args, _ := json.Marshal(tc.Input)
				inputItems = append(inputItems, responsesInputItem{
					Type:   "function_call",
					Name:   tc.Name,
					CallID: tc.ID,
					Args:   string(args),
				})
			}
		case "tool":
			// Tool result → function_call_output item.
			inputItems = append(inputItems, responsesInputItem{
				Type:   "function_call_output",
				CallID: m.ToolCallID,
				Output: m.Text(),
			})
		}
	}

	if instructions == "" {
		instructions = "You are a helpful assistant."
	}

	rr := &responsesRequest{
		Model:        p.model,
		Instructions: instructions,
		Input:        inputItems,
		Store:        false,
		Stream:       stream,
	}

	// Tools.
	if len(req.Tools) > 0 {
		rr.Tools = make([]responsesTool, len(req.Tools))
		for i, td := range req.Tools {
			params, _ := json.Marshal(td.Parameters)
			rr.Tools[i] = responsesTool{
				Type:        "function",
				Name:        td.Name,
				Description: td.Description,
				Parameters:  params,
			}
		}
	}

	// Reasoning effort.
	if p.quirks.ReasoningEffort != "" && p.quirks.ReasoningEffort != "none" {
		rr.Reasoning = &responsesReasoning{
			Effort:  p.quirks.ReasoningEffort,
			Summary: "detailed",
		}
	}

	// Override model name if specified in request.
	if req.Model != "" {
		rr.Model = req.Model
	}

	return rr
}

// setResponsesHeaders sets headers specific to the Responses API.
func (p *Provider) setResponsesHeaders(req *http.Request) {
	p.setHeaders(req)
	if p.quirks.AccountID != "" {
		req.Header.Set("ChatGPT-Account-ID", p.quirks.AccountID)
	}
	req.Header.Set("originator", "codex_cli_rs")
	req.Header.Set("Accept", "text/event-stream")
}

// invokeResponses calls the Codex Responses API synchronously (streaming internally).
func (p *Provider) invokeResponses(ctx context.Context, req *model.Request) (*model.Response, error) {
	respReq := p.buildResponsesRequest(req, true) // Codex requires stream=true

	body, err := json.Marshal(respReq)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	endpoint := p.baseURL + "/codex/responses"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	p.setResponsesHeaders(httpReq)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		if p.baseURL == "" {
			return nil, fmt.Errorf("http request: model.base_url is empty — set model.base_url in config.yaml or LLM_BASE_URL in .env: %w", err)
		}
		return nil, fmt.Errorf("http request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		slog.Warn("codex api error", "status", resp.StatusCode, "response", string(respBody))
		return nil, fmt.Errorf("codex api error (status %d): %s", resp.StatusCode, string(respBody))
	}

	// Parse the SSE stream to collect the complete response.
	completed, err := p.collectResponsesStream(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("collect codex stream: %w", err)
	}

	return p.parseResponsesResponse(completed), nil
}

// streamResponses calls the Codex Responses API and relays events as model.StreamEvents.
func (p *Provider) streamResponses(ctx context.Context, req *model.Request) (<-chan model.StreamEvent, error) {
	respReq := p.buildResponsesRequest(req, true)

	body, err := json.Marshal(respReq)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	endpoint := p.baseURL + "/codex/responses"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	p.setResponsesHeaders(httpReq)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		if p.baseURL == "" {
			return nil, fmt.Errorf("http request: model.base_url is empty — set model.base_url in config.yaml or LLM_BASE_URL in .env: %w", err)
		}
		return nil, fmt.Errorf("http request: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		slog.Warn("codex stream api error", "status", resp.StatusCode, "response", string(respBody))
		return nil, fmt.Errorf("codex api error (status %d): %s", resp.StatusCode, string(respBody))
	}

	ch := make(chan model.StreamEvent, 64)
	go p.drainResponsesStream(resp.Body, ch)
	return ch, nil
}

// collectResponsesStream reads the SSE stream from the Codex API and returns
// the assembled responsesAPIResponse.
func (p *Provider) collectResponsesStream(body io.ReadCloser) (*responsesAPIResponse, error) {
	defer body.Close()

	var completed *responsesAPIResponse
	streamedOutputItems := make(map[int]responsesOutputItem)

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		rawData := strings.TrimPrefix(line, "data:")
		rawData = strings.TrimSpace(rawData)
		if rawData == "" || rawData == "[DONE]" {
			continue
		}

		var data map[string]json.RawMessage
		if err := json.Unmarshal([]byte(rawData), &data); err != nil {
			continue
		}

		var eventType string
		if raw, ok := data["type"]; ok {
			json.Unmarshal(raw, &eventType)
		}

		switch eventType {
		case "response.output_item.done":
			var outputIndex int
			if raw, ok := data["output_index"]; ok {
				json.Unmarshal(raw, &outputIndex)
			}
			var item responsesOutputItem
			if raw, ok := data["item"]; ok {
				json.Unmarshal(raw, &item)
			}
			if item.Type != "" {
				streamedOutputItems[outputIndex] = item
			}

		case "response.completed":
			var resp responsesAPIResponse
			if raw, ok := data["response"]; ok {
				json.Unmarshal(raw, &resp)
			}
			completed = &resp
		}
	}

	if completed == nil {
		return nil, fmt.Errorf("codex stream ended without response.completed event")
	}

	// Merge streamed output items into the response (Codex may not include
	// them in the response.completed event's output array).
	if len(streamedOutputItems) > 0 {
		mergedOutput := completed.Output
		if mergedOutput == nil {
			mergedOutput = []responsesOutputItem{}
		}

		maxIndex := 0
		for idx := range streamedOutputItems {
			if idx > maxIndex {
				maxIndex = idx
			}
		}
		for len(mergedOutput) <= maxIndex {
			mergedOutput = append(mergedOutput, responsesOutputItem{})
		}
		for idx, item := range streamedOutputItems {
			mergedOutput[idx] = item
		}
		completed.Output = mergedOutput
	}

	return completed, nil
}

// drainResponsesStream reads the SSE stream from the Codex API and emits
// model.StreamEvents. Content from "message" output items is streamed as
// StreamEventContent. Tool calls from "function_call" items are emitted as
// StreamEventToolUse. The final event is StreamEventDone.
func (p *Provider) drainResponsesStream(body io.ReadCloser, ch chan<- model.StreamEvent) {
	defer close(ch)
	defer body.Close()

	pendingToolCalls := make(map[int]responsesOutputItem)
	var textContent string
	sentDone := false

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		rawData := strings.TrimPrefix(line, "data:")
		rawData = strings.TrimSpace(rawData)
		if rawData == "" || rawData == "[DONE]" {
			if !sentDone {
				// Flush any pending tool calls.
				for _, tc := range pendingToolCalls {
					ch <- responsesToolCallToStreamEvent(tc)
				}
				ch <- model.StreamEvent{Type: model.StreamEventDone}
			}
			return
		}

		var data map[string]json.RawMessage
		if err := json.Unmarshal([]byte(rawData), &data); err != nil {
			continue
		}

		var eventType string
		if raw, ok := data["type"]; ok {
			json.Unmarshal(raw, &eventType)
		}

		switch eventType {
		case "response.output_text.delta":
			// Streaming text content delta.
			var delta string
			if raw, ok := data["delta"]; ok {
				json.Unmarshal(raw, &delta)
			}
			if delta != "" {
				textContent += delta
				ch <- model.StreamEvent{Type: model.StreamEventContent, Delta: delta}
			}

		case "response.output_item.done":
			var outputIndex int
			if raw, ok := data["output_index"]; ok {
				json.Unmarshal(raw, &outputIndex)
			}
			var item responsesOutputItem
			if raw, ok := data["item"]; ok {
				json.Unmarshal(raw, &item)
			}
			if item.Type == "function_call" {
				pendingToolCalls[outputIndex] = item
			}

		case "response.completed":
			// Flush pending tool calls.
			for _, tc := range pendingToolCalls {
				ch <- responsesToolCallToStreamEvent(tc)
			}
			pendingToolCalls = nil

			if !sentDone {
				ch <- model.StreamEvent{Type: model.StreamEventDone}
				sentDone = true
			}
		}
	}
}

// responsesToolCallToStreamEvent converts a Responses API function_call output
// item to a model.StreamEvent.
func responsesToolCallToStreamEvent(item responsesOutputItem) model.StreamEvent {
	var input any
	if item.Arguments != "" {
		if err := json.Unmarshal([]byte(item.Arguments), &input); err != nil {
			slog.Warn("codex: failed to parse function_call arguments",
				"name", item.Name, "args", item.Arguments, "error", err)
			input = map[string]any{}
		}
	}
	if input == nil {
		input = map[string]any{}
	}
	return model.StreamEvent{
		Type: model.StreamEventToolUse,
		ToolCall: &message.ToolUseBlock{
			ID:    item.CallID,
			Name:  item.Name,
			Input: input,
		},
	}
}

// parseResponsesResponse converts a completed Responses API response to a model.Response.
func (p *Provider) parseResponsesResponse(resp *responsesAPIResponse) *model.Response {
	var blocks []message.ContentBlock
	var reasoningContent string

	for _, item := range resp.Output {
		switch item.Type {
		case "reasoning":
			for _, s := range item.Summary {
				if s.Type == "summary_text" {
					reasoningContent += s.Text
				}
			}
		case "message":
			for _, part := range item.Content {
				if part.Type == "output_text" && part.Text != "" {
					blocks = append(blocks, message.TextBlock(part.Text))
				}
			}
		case "function_call":
			var input any
			if item.Arguments != "" {
				if err := json.Unmarshal([]byte(item.Arguments), &input); err != nil {
					slog.Warn("codex: failed to parse function_call arguments",
						"name", item.Name, "args", item.Arguments, "error", err)
					input = map[string]any{}
				}
			}
			if input == nil {
				input = map[string]any{}
			}
			blocks = append(blocks, message.ToolUseContentBlock(item.CallID, item.Name, input))
		}
	}

	// If we have reasoning content, prepend it as a separate text block
	// (the agent can use it for context but it's not directly shown).
	if reasoningContent != "" && len(blocks) > 0 {
		// Don't add reasoning to the visible content — it's metadata.
		// We could add it to AdditionalKV but for now just log it.
		slog.Debug("codex: reasoning", "length", len(reasoningContent))
	}

	return &model.Response{
		Message: message.NewAssistantMessage(blocks...),
		Usage: model.Usage{
			InputTokens:  resp.Usage.InputTokens,
			OutputTokens: resp.Usage.OutputTokens,
		},
		FinishReason: "stop",
	}
}
