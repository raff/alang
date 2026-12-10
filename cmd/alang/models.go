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
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/agentlanguage/alang/internal/llm"
)

var openai = llm.NewOpenAI()

func anyEnv(names ...string) bool {
	for _, n := range names {
		if os.Getenv(n) != "" {
			return true
		}
	}
	return false
}

func openaiConfigured() bool { return anyEnv("OPENAI_BASE_URL", "OPENAI_API_KEY") }

// defaultModel returns ALANG_MODEL, or else a model of the first provider
// whose credentials are in the environment: Claude, Gemini, then the first
// model an OpenAI-compatible server lists.
func defaultModel() string {
	if m := os.Getenv("ALANG_MODEL"); m != "" {
		return m
	}
	switch {
	case anyEnv("ANTHROPIC_API_KEY"):
		return llm.DefaultModel
	case anyEnv("GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_GENAI_USE_VERTEXAI"):
		return llm.DefaultGeminiModel
	case openaiConfigured():
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if models, err := openai.Models(ctx); err == nil && len(models) > 0 {
			return llm.OpenAIPrefix + models[0]
		}
	}
	// Claude may still find credentials elsewhere (an `ant auth login` profile)
	return llm.DefaultModel
}

// printModels lists the models agents can use, marking current with "*".
func printModels(w io.Writer, current string) {
	show := func(m string) {
		mark := " "
		if m == current {
			mark = "*"
		}
		fmt.Fprintf(w, "%s %s\n", mark, m)
	}
	for _, m := range llm.Models {
		show(m)
	}
	if !openaiConfigured() {
		fmt.Fprintln(w, "  (set OPENAI_BASE_URL or OPENAI_API_KEY to list openai/ models)")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	models, err := openai.Models(ctx)
	if err != nil {
		fmt.Fprintf(w, "  (openai/ models: %v)\n", err)
		return
	}
	for _, m := range models {
		show(llm.OpenAIPrefix + m)
	}
}
