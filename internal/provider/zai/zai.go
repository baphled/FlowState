// Package zai implements the Z.ai provider adapter against the
// provider port (M1-PROVIDER). Z.ai exposes an OpenAI-compatible
// chat-completions API; this adapter owns transport/auth only and
// keeps provider-specific logic out of the engine per
// M1-CORE-REQUIREMENTS §3.
package zai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/baphled/flowstate/internal/provider"
)

// DefaultBaseURL is the Z.ai OpenAI-compatible endpoint.
const DefaultBaseURL = "https://api.z.ai/api/paas/v4"

// DefaultModel is the current delivery-route model (owner direction
// 2026-11-03: glm-5.3 flagship, glm-4.5-flash free fallback).
const DefaultModel = "glm-5.3"

// ErrUnauthorized marks Z.ai authentication failures so callers can
// branch without string matching; other failures stay generic per
// the no-silent-retry failure path.
var ErrUnauthorized = errors.New("zai: unauthorized")

// New returns a provider bound to an explicit API key.
func New(apiKey string, opts ...Option) *Provider {
	p := &Provider{
		apiKey:  apiKey,
		baseURL: DefaultBaseURL,
		model:   DefaultModel,
		client:  http.DefaultClient,
	}
	for _, o := range opts {
		o(p)
	}
	return p
}

// The coding-plan routes live in coding.go: the OpenAI-compatible
// endpoint (default) and the Anthropic-compatible endpoint (route
// "anthropic").

// WithCoding switches the provider onto the coding-plan delivery
// route. Default wire format is the OpenAI-compatible endpoint
// https://api.z.ai/api/coding/paas/v4 (live-verified 2026-11-03:
// HTTP 200 for glm-5.3 with a coding-plan key). Use WithCodingRoute
// ("anthropic") for the Anthropic-compatible endpoint, which is also
// live-verified. An explicitly set base URL (ZAI_BASE_URL /
// WithBaseURL, e.g. providers.zai.host) still wins for the host.
func WithCoding() Option {
	return func(p *Provider) {
		p.coding = true
		if p.codingRoute == "" {
			p.codingRoute = codingRouteOpenAI
		}
	}
}

// WithCodingRoute selects the coding-plan wire format: "openai"
// (default) or "anthropic". Unknown values fall back to openai.
func WithCodingRoute(route string) Option {
	return func(p *Provider) {
		switch route {
		case codingRouteAnthropic:
			p.codingRoute = codingRouteAnthropic
		default:
			p.codingRoute = codingRouteOpenAI
		}
	}
}

// NewFromEnv builds the provider from ZAI_API_KEY, matching the
// existing provider conventions (per-adapter env var).
func NewFromEnv() (*Provider, error) {
	key := os.Getenv("ZAI_API_KEY")
	if key == "" {
		return nil, errors.New("zai: ZAI_API_KEY is not set")
	}
	opts := []Option{}
	if u := os.Getenv("ZAI_BASE_URL"); u != "" {
		opts = append(opts, WithBaseURL(u))
	}
	if os.Getenv("ZAI_PLAN") == "coding" {
		opts = append(opts, WithCoding())
	}
	if r := os.Getenv("ZAI_CODING_ROUTE"); r != "" {
		opts = append(opts, WithCodingRoute(r))
	}
	return New(key, opts...), nil
}

// WithBaseURL overrides the API base URL.
func WithBaseURL(u string) Option {
	return func(p *Provider) {
		p.baseURL = strings.TrimRight(u, "/")
		p.baseURLSet = true
	}
}

// MaxTokensMax is the largest max_tokens the Z.ai Anthropic-
// compatible endpoint accepts; values outside [1,131072] fail
// with 400 error 1210 (evidence 2026-11-03).
const MaxTokensMax = 131072

// MaxTokensDefault is the limit sent when a turn leaves
// max_tokens unset (zero or negative): glm-5.x reasoning models
// spend hidden reasoning tokens against the same budget, so a small
// provider default starves the answer and streaming completes empty
// (live evidence 2026-11-03, both coding surfaces). It is a default
// for an unset limit only, never a floor on an explicit one.
const MaxTokensDefault = 8192

// ClampMaxTokens resolves the max_tokens to send on every route: an
// unset limit (n <= 0) becomes MaxTokensDefault, and an explicit
// positive limit is sent as given, capped at MaxTokensMax so it never
// triggers error 1210. There is no floor: an explicit small limit is
// honoured. Caveat: with a reasoning model a small explicit limit can
// be consumed by hidden reasoning before any visible text, so the turn
// ends truncated (finish reason "length") rather than being silently
// raised.
func ClampMaxTokens(n int64) int64 {
	if n <= 0 {
		return MaxTokensDefault
	}
	if n > MaxTokensMax {
		return MaxTokensMax
	}
	return n
}

// WithAnthropicSystem makes the anthropic coding route send system-role
// messages as the top-level Messages API "system" field instead of as
// messages, which api.anthropic.com rejects. It is off by default so the
// z.ai route is unchanged.
func WithAnthropicSystem() Option { return func(p *Provider) { p.systemTopLevel = true } }

// WithAnthropicTools makes the anthropic coding route carry structured tools:
// the request advertises tools with input_schema, assistant calls and tool
// results use tool_use and tool_result blocks, and tool_use blocks in the reply
// become tool calls. Off by default, so the z.ai anthropic route keeps refusing.
func WithAnthropicTools() Option { return func(p *Provider) { p.anthropicTools = true } }

// WithFinishEvents makes a completed stream on every route end with one finish
// event whose reason maps the wire reason: OpenAI finish_reason, or the
// anthropic message_delta.stop_reason (end_turn and stop_sequence: "stop";
// max_tokens: "length"; other values unchanged; absent: "stop"). It is off by
// default so a plain provider emits no finish event.
func WithFinishEvents() Option { return func(p *Provider) { p.anthropicFinish = true } }

// WithAnthropicFinish is WithFinishEvents under its original name.
func WithAnthropicFinish() Option { return WithFinishEvents() }

// WithModel overrides the default model.
func WithModel(m string) Option { return func(p *Provider) { p.model = m } }

// WithClient overrides the HTTP client.
func WithClient(c *http.Client) Option { return func(p *Provider) { p.client = c } }

// Name identifies the provider in session records and attribution.
func (p *Provider) Name() string { return "z.ai" }

// Coding reports whether the provider is on the coding-plan route.
func (p *Provider) Coding() bool { return p.coding }

// Models lists models offered by the current delivery route.
func (p *Provider) Models() []string { return []string{DefaultModel, "glm-4.5"} }

// Error implements error for the typed provider failure; see
// types.go for the declaration.
func (e *APIError) Error() string {
	return fmt.Sprintf("zai: api error %d code=%s: %s", e.Status, e.Code, e.Message)
}

// Unwrap maps auth failures onto ErrUnauthorized and a context overflow (see contextOverflow)
// onto provider.ErrContextOverflow.
func (e *APIError) Unwrap() error {
	if e.contextOverflow() {
		return provider.ErrContextOverflow
	}
	if e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden {
		return ErrUnauthorized
	}
	return nil
}

// Chat performs one non-streaming turn.
func (p *Provider) Chat(ctx context.Context, req *provider.ChatRequest) (*provider.ChatResponse, error) {
	if p.coding {
		return p.codingChat(ctx, req)
	}
	body, err := p.post(ctx, req, false)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var resp response
	if err := json.NewDecoder(body).Decode(&resp); err != nil {
		return nil, fmt.Errorf("zai: decode response: %w", err)
	}
	if len(resp.Choices) == 0 {
		return nil, errors.New("zai: empty choices in response")
	}
	usage, err := resp.Usage.neutral()
	if err != nil {
		return nil, err
	}
	return &provider.ChatResponse{Content: resp.Choices[0].Message.Content, Usage: usage}, nil
}

// Stream performs one streaming turn, emitting content deltas in
// order. The channel closes after the stream ends or a terminal
// error event is emitted; ctx cancellation stops the stream. A stream that
// hits EOF after content without the [DONE] terminator ends with a transport
// provider.Failure (on the plain and coding OpenAI-style routes).
func (p *Provider) Stream(ctx context.Context, req *provider.ChatRequest) <-chan provider.StreamEvent {
	if p.coding {
		return p.codingStream(ctx, req)
	}
	out := make(chan provider.StreamEvent)
	go func() {
		defer close(out)
		body, err := p.post(ctx, req, true)
		if err != nil {
			codingSend(ctx, out, provider.StreamEvent{Err: err})
			return
		}
		defer body.Close()
		rd := bufio.NewReader(body)
		state := &sseState{}
		for {
			line, err := rd.ReadString('\n')
			if line != "" {
				if done := p.emitSSELine(ctx, out, line, state); done {
					return
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					p.endEOF(ctx, out, state)
				} else {
					select {
					case out <- provider.StreamEvent{Err: fmt.Errorf("zai: stream read: %w", err)}:
					case <-ctx.Done():
					}
				}
				return
			}
		}
	}()
	return out
}

// endEOF handles EOF without [DONE]: after content or a finish_reason the stream was cut, which
// is a transport failure; a cancelled run context or a stream with neither is left as it was.
func (p *Provider) endEOF(ctx context.Context, out chan<- provider.StreamEvent, state *sseState) {
	if ctx.Err() != nil || (!state.content && state.finish == "") {
		return
	}
	select {
	case out <- provider.StreamEvent{Err: truncatedStream()}:
	case <-ctx.Done():
	}
}

// emitSSELine parses one SSE line and emits any content delta, remembering the
// wire finish_reason and usage in *state; at [DONE] it emits the one finish
// event, carrying the usage. It reports true when the stream is complete.
func (p *Provider) emitSSELine(ctx context.Context, out chan<- provider.StreamEvent, line string, state *sseState) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "data:") {
		return false
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	if payload == "[DONE]" {
		if p.anthropicFinish {
			select {
			case out <- provider.StreamEvent{Kind: provider.StreamEventFinish, FinishReason: wireFinishReason(state.finish), Usage: state.usage}:
			case <-ctx.Done():
			}
		}
		return true
	}
	var chunk streamChunk
	if jerr := json.Unmarshal([]byte(payload), &chunk); jerr != nil {
		codingSend(ctx, out, provider.StreamEvent{Err: fmt.Errorf("zai: bad stream chunk: %w", jerr)})
		return true
	}
	usage, uerr := chunk.Usage.neutral()
	if uerr != nil {
		codingSend(ctx, out, provider.StreamEvent{Err: uerr})
		return true
	}
	if usage != nil {
		state.usage = usage
	}
	for _, c := range chunk.Choices {
		// "length" is sticky: a truncation on any choice must not be hidden by
		// a later choice or chunk ending "stop".
		if c.FinishReason != "" && state.finish != provider.FinishLength {
			state.finish = c.FinishReason
		}
		if c.Delta.Content != "" {
			state.content = true
			select {
			case out <- provider.StreamEvent{Content: c.Delta.Content}:
			case <-ctx.Done():
				return true
			}
		}
	}
	return false
}

// post sends one request and returns the response body, converting
// non-2xx statuses into a typed APIError.
func (p *Provider) post(ctx context.Context, req *provider.ChatRequest, stream bool) (io.ReadCloser, error) {
	if p.apiKey == "" {
		return nil, errors.New("zai: empty API key")
	}
	model := req.Model
	if model == "" {
		model = p.model
	}
	buf, err := json.Marshal(request{Model: model, Messages: req.Messages, MaxTokens: ClampMaxTokens(req.MaxTokens), Stream: stream})
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")
	if stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, transportFailure(fmt.Errorf("zai: request: %w", err))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		apiErr := &APIError{Status: resp.StatusCode}
		var body struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if jerr := json.NewDecoder(resp.Body).Decode(&body); jerr == nil && body.Error.Message != "" {
			apiErr.Code = body.Error.Code
			apiErr.Message = body.Error.Message
		} else {
			apiErr.Message = resp.Status
		}
		if apiErr.Message == "" {
			apiErr.Message = resp.Status
		}
		return nil, apiFailure(resp, apiErr)
	}
	return resp.Body, nil
}

// zaiPromptTooLongCode is the Z.ai error code of a prompt over the model's context. RECALLED,
// unverified against the live API: a miss only means the reactive overflow net does not fire.
const zaiPromptTooLongCode = "1261"

// anthropicTooLongPrefix starts the message of the Messages API's invalid_request_error for a
// prompt over the context. RECALLED from Anthropic's behaviour, unverified against the live
// API (the API-key route and the Z.ai Anthropic-compatible route share it): a miss only means
// the reactive overflow net does not fire.
const anthropicTooLongPrefix = "prompt is too long"

// contextOverflow reports whether the failure is the provider saying the prompt does not fit
// the context window: HTTP 413 on any route, or a 400 with one exact known signature. It is
// deliberately narrow (an exact code or an exact message prefix, never a substring such as
// "limit"), because a wrong yes compacts a session for nothing.
func (e *APIError) contextOverflow() bool {
	switch {
	case e.Status == http.StatusRequestEntityTooLarge:
		return true
	case e.Status != http.StatusBadRequest:
		return false
	case e.Code == zaiPromptTooLongCode:
		return true
	}
	return e.Code == "invalid_request_error" && strings.HasPrefix(e.Message, anthropicTooLongPrefix)
}
