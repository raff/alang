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

// Command alang runs alang programs and the interactive REPL.
//
//	alang            start the REPL
//	alang dir        run a program: every .al file in dir
//	alang file.al    the same, for the folder that holds file.al
//
// Agents ask on the terminal before tool calls that need approval. The
// --allow-bypass flag lets agents use permissions="bypass".
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/peterh/liner"
	"golang.org/x/term"

	"github.com/agentlanguage/alang/internal/llm"
	"github.com/agentlanguage/alang/lang"
)

const help = `alang REPL — a mini functional Python for agents

  :help            show this help
  :env             list global names
  :load FOLDER     run every .al file in a folder in this session
  :trace on|off    show agent tool calls (default on)
  :models          list the models agents can use (* marks the default)
  :cancel          cancel background tasks started with spawn
  :quit            exit (or exit(), Ctrl-D)

Blocks (lines ending in ':') continue until a blank line.
Ctrl-C cancels a running evaluation. Tasks started with spawn keep
running after their line finishes; await them later or :cancel them.

  writer = agent(instructions="You write haiku.")
  writer("autumn rain")
`

func main() {
	// models named gemini-* run on Gemini, openai/* on an OpenAI-compatible
	// server, everything else on Claude
	provider := llm.NewRouter(llm.NewAnthropic()).
		Route("gemini-", llm.NewGemini(nil)).
		Route(llm.OpenAIPrefix, openai).
		Only(append(slices.Clip(llm.Models), llm.OpenAIPrefix)...)
	in := lang.New(provider)
	in.Model = defaultModel()
	tracing := true
	in.Trace = func(e lang.Event) {
		if tracing {
			trace(e)
		}
	}
	in.Approve = terminalApprover()
	defer in.Close()

	var args []string
	for _, a := range os.Args[1:] {
		switch a {
		case "-h", "--help":
			fmt.Print(usage + help)
			return
		case "--allow-bypass":
			in.AllowBypass = true
		case "-models", "--models":
			printModels(os.Stdout, in.Model)
			return
		default:
			if strings.HasPrefix(a, "-") {
				fatal(fmt.Errorf("unknown flag %s\n\n%s", a, usage))
			}
			args = append(args, a)
		}
	}
	if len(args) > 1 {
		fatal(fmt.Errorf("expected one folder or file\n\n%s", usage))
	}
	if len(args) == 1 {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		err := in.Run(ctx, args[0])
		stop()
		var exit *lang.ExitError
		switch {
		case errors.As(err, &exit):
			in.Close()
			os.Exit(exit.Code)
		case err != nil:
			in.Close()
			fatal(err) // already names the file
		}
		return
	}
	if code := repl(in, &tracing); code != 0 {
		in.Close()
		os.Exit(code)
	}
}

const usage = `usage: alang [--allow-bypass] [folder | file.al]
       alang --models

A program is a folder: every .al file in it runs as one unit.

  --allow-bypass   let agents use permissions="bypass", which skips
                   approval for every tool call
  --models         list the models agents can use (* marks the default)

`

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

func trace(e lang.Event) {
	const dim, reset = "\x1b[2m", "\x1b[0m"
	switch e.Kind {
	case llm.EventToolCall:
		fmt.Fprintf(os.Stderr, "%s  ↳ %s → %s(%s)%s\n", dim, e.Agent, e.Tool, clip(e.Input, 120), reset)
	case llm.EventToolResult:
		if e.IsError {
			fmt.Fprintf(os.Stderr, "%s  ↳ %s ← %s failed: %s%s\n", dim, e.Agent, e.Tool, clip(e.Output, 120), reset)
		}
	case llm.EventText:
		fmt.Fprintf(os.Stderr, "%s  ↳ %s: %s%s\n", dim, e.Agent, clip(e.Output, 160), reset)
	case lang.EventPermission:
		fmt.Fprintf(os.Stderr, "%s  ↳ %s: %s %s%s\n", dim, e.Agent, e.Tool, e.Output, reset)
	}
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// lineReader abstracts liner (interactive) and bufio (piped input).
type lineReader interface {
	Prompt(prompt string) (string, error)
	AppendHistory(string)
	Close() error
}

type plainReader struct {
	r   *bufio.Reader
	tty bool
}

func (p *plainReader) Prompt(prompt string) (string, error) {
	if p.tty {
		fmt.Print(prompt)
	}
	line, err := p.r.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
func (p *plainReader) AppendHistory(string) {}
func (p *plainReader) Close() error         { return nil }

type linerReader struct {
	*liner.State
	histFile string
}

func (l *linerReader) Close() error {
	if f, err := os.Create(l.histFile); err == nil {
		l.WriteHistory(f)
		f.Close()
	}
	return l.State.Close()
}

func repl(in *lang.Interp, tracing *bool) (exitCode int) {
	interactive := term.IsTerminal(int(os.Stdin.Fd()))
	var rd lineReader
	if interactive {
		// liner keeps the terminal in raw mode (no echo, Enter sends \r)
		// for the whole session. Lines read while code runs, by input()
		// or a permission prompt, need the normal line mode back.
		cooked, err := liner.TerminalMode()
		if err == nil {
			read := lang.ReadLine
			lang.ReadLine = func() (string, error) {
				if raw, err := liner.TerminalMode(); err == nil {
					cooked.ApplyMode()
					defer raw.ApplyMode()
				}
				return read()
			}
		}
		st := liner.NewLiner()
		st.SetCtrlCAborts(true)
		hist := filepath.Join(os.TempDir(), ".alang_history")
		if home, err := os.UserHomeDir(); err == nil {
			hist = filepath.Join(home, ".alang_history")
		}
		if f, err := os.Open(hist); err == nil {
			st.ReadHistory(f)
			f.Close()
		}
		rd = &linerReader{State: st, histFile: hist}
		fmt.Printf("alang %s (model %s) — :help for help\n", lang.Version, in.Model)
	} else {
		rd = &plainReader{r: bufio.NewReader(os.Stdin)}
	}
	defer rd.Close()

	// Ctrl-C while evaluating cancels the evaluation, not the REPL.
	var mu sync.Mutex
	var cancel context.CancelFunc
	var background []context.CancelFunc
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	go func() {
		for range sig {
			mu.Lock()
			if cancel != nil {
				cancel()
			}
			mu.Unlock()
		}
	}()

	for {
		src, err := readChunk(rd)
		if errors.Is(err, liner.ErrPromptAborted) {
			continue
		}
		if err != nil {
			if err == io.EOF && interactive {
				fmt.Println()
			}
			return
		}
		if strings.TrimSpace(src) == "" {
			continue
		}
		rd.AppendHistory(src)

		if cmd, ok := strings.CutPrefix(strings.TrimSpace(src), ":"); ok {
			if strings.TrimSpace(cmd) == "cancel" {
				for _, c := range background {
					c()
				}
				background = nil
				fmt.Println("cancelled background tasks")
				continue
			}
			if command(in, cmd, tracing) {
				return
			}
			continue
		}

		ctx, c := context.WithCancel(context.Background())
		mu.Lock()
		cancel = c
		mu.Unlock()
		v, err := in.Eval(ctx, src)
		mu.Lock()
		cancel = nil
		mu.Unlock()
		// keep the context alive: tasks spawned on this line may still be
		// running in the background; :cancel stops them
		background = append(background, c)
		var exit *lang.ExitError
		switch {
		case errors.As(err, &exit):
			return exit.Code
		case errors.Is(err, context.Canceled):
			fmt.Fprintln(os.Stderr, "interrupted")
		case err != nil:
			fmt.Fprintln(os.Stderr, "error:", err)
		case v != nil:
			fmt.Println(lang.Repr(v))
		}
	}
}

// readChunk reads one logical input: a single line, or a block that
// continues while it is incomplete (open brackets/strings) or until a blank
// line after a line ending in ':'.
func readChunk(rd lineReader) (string, error) {
	line, err := rd.Prompt(">>> ")
	if err != nil {
		return "", err
	}
	lines := []string{line}
	block := strings.HasSuffix(strings.TrimSpace(line), ":") || strings.HasPrefix(line, "@")
	for block || incomplete(strings.Join(lines, "\n")) {
		next, err := rd.Prompt("... ")
		if errors.Is(err, liner.ErrPromptAborted) {
			return "", nil
		}
		if err != nil {
			break
		}
		if strings.TrimSpace(next) == "" && !incomplete(strings.Join(lines, "\n")) {
			break
		}
		inString := incomplete(strings.Join(lines, "\n"))
		lines = append(lines, next)
		if !inString && strings.HasSuffix(strings.TrimSpace(next), ":") {
			block = true
		}
	}
	return strings.Join(lines, "\n"), nil
}

// incomplete reports whether src has unclosed brackets or strings.
func incomplete(src string) bool {
	depth := 0
	for i := 0; i < len(src); i++ {
		switch c := src[i]; c {
		case '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '"', '\'':
			if strings.HasPrefix(src[i:], strings.Repeat(string(c), 3)) {
				end := strings.Index(src[i+3:], strings.Repeat(string(c), 3))
				if end < 0 {
					return true
				}
				i += 3 + end + 2
				continue
			}
			for i++; i < len(src) && src[i] != c && src[i] != '\n'; i++ {
				if src[i] == '\\' {
					i++
				}
			}
		}
	}
	return depth > 0 || strings.HasSuffix(strings.TrimRight(src, " \t"), "\\")
}

func command(in *lang.Interp, cmd string, tracing *bool) (quit bool) {
	name, arg, _ := strings.Cut(strings.TrimSpace(cmd), " ")
	arg = strings.TrimSpace(arg)
	switch name {
	case "q", "quit", "exit":
		return true
	case "h", "help":
		fmt.Print(help)
	case "env":
		names := in.Globals.Names()
		sort.Strings(names)
		for _, n := range names {
			v, _ := in.Globals.Get(n)
			fmt.Printf("  %-16s %s\n", n, clip(lang.Repr(v), 60))
		}
	case "load":
		// same as load(arg)
		if _, err := in.Eval(context.Background(), "load("+strconv.Quote(arg)+")"); err != nil {
			fmt.Fprintln(os.Stderr, "error:", lang.Message(err))
		}
	case "models":
		printModels(os.Stdout, in.Model)
	case "trace":
		switch arg {
		case "on":
			*tracing = true
		case "off":
			*tracing = false
		default:
			fmt.Printf("trace is %v\n", map[bool]string{true: "on", false: "off"}[*tracing])
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown command :%s (try :help)\n", name)
	}
	return false
}
