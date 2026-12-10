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

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentlanguage/alang/internal/llm"
)

func TestDefaultModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[{"id":"m1"},{"id":"m2"}]}`)
	}))
	defer srv.Close()
	saved := openai
	defer func() { openai = saved }()

	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{}, llm.DefaultModel},
		{map[string]string{"ALANG_MODEL": "x", "ANTHROPIC_API_KEY": "k"}, "x"},
		{map[string]string{"ANTHROPIC_API_KEY": "k", "GEMINI_API_KEY": "k", "OPENAI_BASE_URL": srv.URL}, llm.DefaultModel},
		{map[string]string{"GEMINI_API_KEY": "k", "OPENAI_BASE_URL": srv.URL}, llm.DefaultGeminiModel},
		{map[string]string{"OPENAI_BASE_URL": srv.URL}, "openai/m1"},
	} {
		for _, n := range []string{"ALANG_MODEL", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_GENAI_USE_VERTEXAI", "OPENAI_BASE_URL", "OPENAI_API_KEY"} {
			t.Setenv(n, tc.env[n])
		}
		openai = &llm.OpenAI{BaseURL: srv.URL}
		if got := defaultModel(); got != tc.want {
			t.Errorf("%v: got %q, want %q", tc.env, got, tc.want)
		}
	}

	var b strings.Builder
	printModels(&b, "openai/m2")
	if !strings.Contains(b.String(), "  "+llm.DefaultModel+"\n") || !strings.HasSuffix(b.String(), "  openai/m1\n* openai/m2\n") {
		t.Errorf("printModels:\n%s", b.String())
	}
}
