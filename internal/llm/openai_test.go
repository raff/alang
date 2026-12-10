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
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestOpenAIToolLoop(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	var auth []string
	responses := []string{
		`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"Let me add.","tool_calls":[
		    {"id":"c1","type":"function","function":{"name":"add","arguments":"{\"a\":2,\"b\":3}"}},
		    {"id":"c2","type":"function","function":{"name":"add","arguments":"{\"a\":1,\"b\":1}"}}]}}]}`,
		`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"5 and 2"}}]}`,
		`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"again"}}]}`,
	}
	var modelCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			mu.Lock()
			modelCalls++
			mu.Unlock()
			io.WriteString(w, `{"object":"list","data":[{"id":"gpt-x"},{"id":"other"}]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		json.Unmarshal(b, &body)
		mu.Lock()
		bodies = append(bodies, body)
		auth = append(auth, r.Header.Get("Authorization"))
		n := len(bodies)
		mu.Unlock()
		if r.URL.Path != "/v1/chat/completions" || n > len(responses) {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"unexpected request"}}`)
			return
		}
		io.WriteString(w, responses[n-1])
	}))
	defer srv.Close()

	o := &OpenAI{BaseURL: srv.URL + "/v1/", APIKey: "k"}
	add := Tool{Name: "add", Run: func(ctx context.Context, in json.RawMessage) (string, error) {
		var a struct{ A, B int }
		json.Unmarshal(in, &a)
		return fmt.Sprint(a.A + a.B), nil
	}}
	var events []string
	res, err := o.Run(context.Background(), Request{
		Model: "openai/gpt-x", System: "be brief", Prompt: "add", Tools: []Tool{add},
		MaxTokens: 100, Effort: "max",
		OnEvent: func(e Event) {
			mu.Lock()
			events = append(events, string(e.Kind))
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "5 and 2" || len(res.Transcript) != 3 {
		t.Fatalf("got %q, transcript %v", res.Text, res.Transcript)
	}
	if auth[0] != "Bearer k" {
		t.Errorf("auth %q", auth[0])
	}
	first := bodies[0]
	if first["model"] != "gpt-x" || first["reasoning_effort"] != "high" || first["max_completion_tokens"] != 100.0 {
		t.Errorf("first request: %v", first)
	}
	msgs := bodies[1]["messages"].([]any)
	// system, user, assistant with tool calls, two tool results in order
	if len(msgs) != 5 {
		t.Fatalf("second request has %d messages: %v", len(msgs), msgs)
	}
	for i, want := range []string{"system", "user", "assistant", "tool", "tool"} {
		if role := msgs[i].(map[string]any)["role"]; role != want {
			t.Errorf("message %d role %v, want %s", i, role, want)
		}
	}
	if m := msgs[3].(map[string]any); m["tool_call_id"] != "c1" || m["content"] != "5" {
		t.Errorf("tool result %v", m)
	}
	if m := msgs[4].(map[string]any); m["tool_call_id"] != "c2" || m["content"] != "2" {
		t.Errorf("tool result %v", m)
	}
	// tools run concurrently, so only the first event's position is fixed
	if len(events) != 5 || events[0] != "text" || strings.Count(strings.Join(events, ","), "tool_result") != 2 {
		t.Errorf("events %v", events)
	}

	// continuing the conversation sends the earlier turns once
	res2, err := o.Run(context.Background(), Request{Model: "openai/gpt-x", Prompt: "again?", State: res.State})
	if err != nil || res2.Text != "again" {
		t.Fatalf("%q, %v", res2.Text, err)
	}
	if n := len(bodies[2]["messages"].([]any)); n != 6 {
		t.Errorf("third request has %d messages, want 6", n)
	}

	// unknown models fail before a chat call; /models was fetched once
	if _, err := o.Run(context.Background(), Request{Model: "openai/gtp-x", Prompt: "x"}); err == nil || !strings.Contains(err.Error(), "alang -models") {
		t.Errorf("typo: %v", err)
	}
	if models, _ := o.Models(context.Background()); strings.Join(models, ",") != "gpt-x,other" || modelCalls != 1 {
		t.Errorf("models %v, fetched %d times", models, modelCalls)
	}

	// server errors come back with the server's message
	if _, err := o.Run(context.Background(), Request{Model: "openai/gpt-x", Prompt: "x"}); err == nil || !strings.Contains(err.Error(), "unexpected request") {
		t.Errorf("error %v", err)
	}
}

func TestRouterOnlyPrefix(t *testing.T) {
	ok := ProviderFunc(func(ctx context.Context, req Request) (*Result, error) { return &Result{Text: req.Model}, nil })
	r := NewRouter(ok).Only("claude-opus-5", OpenAIPrefix)
	for model, allowed := range map[string]bool{"claude-opus-5": true, "openai/gpt-5.1": true, "openai": false, "gpt-5.1": false, "": true} {
		_, err := r.Run(context.Background(), Request{Model: model})
		if (err == nil) != allowed {
			t.Errorf("%q: err %v, want allowed=%v", model, err, allowed)
		}
	}
}

func TestOpenAINoModelsEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer srv.Close()
	o := &OpenAI{BaseURL: srv.URL}
	if res, err := o.Run(context.Background(), Request{Model: "openai/anything", Prompt: "x"}); err != nil || res.Text != "ok" {
		t.Fatalf("%v, %v", res, err)
	}
}
