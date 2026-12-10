// Copyright 2026 The Alang Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
)

// OpenAIPrefix routes a model to OpenAI: "openai/gpt-5.1" asks the server
// for "gpt-5.1".
const OpenAIPrefix = "openai/"

// OpenAI runs agents on any server that speaks the OpenAI Chat Completions
// API (OpenAI, LiteLLM, vLLM, Ollama, ...).
type OpenAI struct {
	BaseURL string // e.g. https://api.openai.com/v1
	APIKey  string // sent as a bearer token when not empty
	Client  *http.Client

	mu     sync.Mutex
	models []string // cached result of Models
}

// NewOpenAI returns a provider configured from OPENAI_BASE_URL (default
// https://api.openai.com/v1) and OPENAI_API_KEY.
func NewOpenAI() *OpenAI {
	base := os.Getenv("OPENAI_BASE_URL")
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	return &OpenAI{BaseURL: base, APIKey: os.Getenv("OPENAI_API_KEY"), Client: http.DefaultClient}
}

type openaiMessage struct {
	Role       string           `json:"role"`
	Content    *string          `json:"content"` // null on assistant turns with only tool calls
	ToolCalls  []openaiToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type openaiToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type openaiState struct {
	messages   []openaiMessage
	transcript []Turn
}

// openaiEfforts maps Request.Effort to reasoning_effort.
var openaiEfforts = map[string]string{
	"minimal": "minimal", "low": "low", "medium": "medium", "high": "high",
	"xhigh": "high", "max": "high", // highest level the API accepts
}

// Models returns the ids the server lists at /models, without the
// "openai/" prefix. A successful answer is cached.
func (o *OpenAI) Models(ctx context.Context) ([]string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.models != nil {
		return o.models, nil
	}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := o.do(ctx, "GET", "/models", nil, &out); err != nil {
		return nil, err
	}
	models := []string{}
	for _, m := range out.Data {
		models = append(models, m.ID)
	}
	o.models = models
	return models, nil
}

func (o *OpenAI) Run(ctx context.Context, req Request) (*Result, error) {
	model := strings.TrimPrefix(req.Model, OpenAIPrefix)
	// Catch typos early. Servers without /models accept any name here.
	if models, err := o.Models(ctx); err == nil && len(models) > 0 && !slices.Contains(models, model) {
		return nil, fmt.Errorf("model %q is not served by %s; run alang -models to list them", req.Model, o.BaseURL)
	}

	var st openaiState
	if prev, ok := req.State.(*openaiState); ok && prev != nil {
		// copy so a failed run doesn't corrupt the caller's state
		st.messages = append(st.messages, prev.messages...)
		st.transcript = append(st.transcript, prev.transcript...)
	}
	st.messages = append(st.messages, openaiMessage{Role: "user", Content: &req.Prompt})
	st.transcript = append(st.transcript, Turn{Role: "user", Text: req.Prompt})

	byName := make(map[string]Tool, len(req.Tools))
	var tools []map[string]any
	for _, t := range req.Tools {
		schema := t.Schema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.Description, "parameters": schema,
		}})
		byName[t.Name] = t
	}

	body := map[string]any{"model": model}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	if req.MaxTokens > 0 {
		body["max_completion_tokens"] = req.MaxTokens
	}
	if e, ok := openaiEfforts[req.Effort]; ok {
		body["reasoning_effort"] = e
	}

	maxTurns := req.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 20
	}
	for turn := 0; turn < maxTurns; turn++ {
		msgs := st.messages
		if req.System != "" {
			msgs = append([]openaiMessage{{Role: "system", Content: &req.System}}, msgs...)
		}
		body["messages"] = msgs
		msg, finish, err := o.complete(ctx, body)
		if err != nil {
			return nil, err
		}
		st.messages = append(st.messages, msg)

		text := ""
		if msg.Content != nil {
			text = *msg.Content
		}
		if text != "" {
			st.transcript = append(st.transcript, Turn{Role: "assistant", Text: text})
			if req.OnEvent != nil && len(msg.ToolCalls) > 0 {
				req.OnEvent(Event{Kind: EventText, Output: text})
			}
		}

		switch finish {
		case "content_filter":
			return nil, errors.New("model declined the request (content_filter)")
		case "length":
			if len(msg.ToolCalls) > 0 || text == "" {
				return nil, fmt.Errorf("response hit max_tokens (%d); raise max_tokens on the agent", req.MaxTokens)
			}
		}
		if len(msg.ToolCalls) == 0 {
			return &Result{Text: text, State: &st, Transcript: st.transcript}, nil
		}

		// Run all tool calls concurrently; each result is its own "tool"
		// message, in call order.
		results := make([]openaiMessage, len(msg.ToolCalls))
		var wg sync.WaitGroup
		for i, call := range msg.ToolCalls {
			wg.Go(func() {
				input := call.Function.Arguments
				if strings.TrimSpace(input) == "" {
					input = "{}"
				}
				if req.OnEvent != nil {
					req.OnEvent(Event{Kind: EventToolCall, Tool: call.Function.Name, Input: input})
				}
				out, isErr := runTool(ctx, byName, call.Function.Name, json.RawMessage(input))
				if req.OnEvent != nil {
					req.OnEvent(Event{Kind: EventToolResult, Tool: call.Function.Name, Output: out, IsError: isErr})
				}
				if isErr {
					out = "error: " + out
				}
				results[i] = openaiMessage{Role: "tool", Content: &out, ToolCallID: call.ID}
			})
		}
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		st.messages = append(st.messages, results...)
	}
	return nil, fmt.Errorf("agent exceeded max_turns (%d)", maxTurns)
}

// complete makes one chat completions call and returns the first choice.
func (o *OpenAI) complete(ctx context.Context, body map[string]any) (openaiMessage, string, error) {
	var out struct {
		Choices []struct {
			Message      openaiMessage `json:"message"`
			FinishReason string        `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := o.do(ctx, "POST", "/chat/completions", body, &out); err != nil {
		return openaiMessage{}, "", err
	}
	if len(out.Choices) == 0 {
		return openaiMessage{}, "", errors.New("openai: response has no choices")
	}
	msg := out.Choices[0].Message
	msg.Role = "assistant"
	for i := range msg.ToolCalls {
		msg.ToolCalls[i].Type = "function"
	}
	return msg, out.Choices[0].FinishReason, nil
}

// do sends body (if not nil) as JSON to the server and decodes the answer
// into out.
func (o *OpenAI) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(data)
	}
	hreq, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(o.BaseURL, "/")+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		hreq.Header.Set("Content-Type", "application/json")
	}
	if o.APIKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	client := o.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(hreq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	var e struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	json.Unmarshal(raw, &e)
	if resp.StatusCode/100 != 2 || e.Error != nil {
		detail := strings.TrimSpace(string(raw))
		if e.Error != nil && e.Error.Message != "" {
			detail = e.Error.Message
		}
		return fmt.Errorf("openai: %s: %s", resp.Status, detail)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("openai: decoding response: %w", err)
	}
	return nil
}
