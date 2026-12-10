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

package lang

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agentlanguage/alang/internal/llm"
)

func eval(t *testing.T, in *Interp, src string) Value {
	t.Helper()
	v, err := in.Eval(context.Background(), src)
	if err != nil {
		t.Fatalf("eval %q: %v", src, err)
	}
	return v
}

func TestExpressions(t *testing.T) {
	tests := []struct{ src, want string }{
		{"1 + 2 * 3", "7"},
		{"2 ** 3 ** 2", "512"},
		{"-7 // 2, -7 % 3, 7 / 2", "[-4, 2, 3.5]"},
		{"1 < 2 < 3, 3 > 2 > 2", "[True, False]"},
		{`"a" + "b" * 2`, `"abb"`},
		{"[1, 2, 3][-1], [1, 2, 3][1:], 'hello'[::-1]", `[3, [2, 3], "olleh"]`},
		{"x if False else 'no' if 0 else 'yes'", `"yes"`},
		{"not 1 or 0 and 2", "0"},
		{"3 in [1, 2, 3], 'z' not in 'abc', None is None", "[True, True, True]"},
		{"{'a': 1} | {'b': 2, 'a': 3}", `{"a": 3, "b": 2}`},
		{"[*[1, 2], 3, *[4]]", "[1, 2, 3, 4]"},
		{"{**{'a': 1}, 'b': 2}", `{"a": 1, "b": 2}`},
		{"[x * x for x in range(6) if x % 2]", "[1, 9, 25]"},
		{"{k: v for k, v in [['a', 1], ['b', 2]]}", `{"a": 1, "b": 2}`},
		{"sum(x for x in range(4))", "6"},
		{"[1, 2, 3] |> map(lambda x: x + 1) |> sum", "9"},
		{"range(5) |> filter(lambda x: x > 2)", "[3, 4]"},
		{"map(lambda x: x * 2, [1, 2])", "[2, 4]"},
		{"reduce([1, 2, 3], lambda a, b: a * b)", "6"},
		{"sorted(['bb', 'a', 'ccc'], key=len, reverse=True)", `["ccc", "bb", "a"]`},
		{"zip([1, 2], 'ab') |> list", `[[1, "a"], [2, "b"]]`},
		{"enumerate(['x'], start=1)", `[[1, "x"]]`},
		{"'a,b' |> split(',') |> join('-')", `"a-b"`},
		{"' Hi '.strip().upper(), 'a b'.split()", `["HI", ["a", "b"]]`},
		{"{'a': 1}.a, {'a': 1}.get('b', 2), keys({'x': 0})", `[1, 2, ["x"]]`},
		{"json({'b': [1, 2.5, None, True], 'a': 'x'})", `'{"b":[1,2.5,null,true],"a":"x"}'`},
		{`parse_json('{"z": 1, "a": [1.5]}')`, `{"z": 1, "a": [1.5]}`},
		{"partial(lambda a, b: a - b, 10)(3)", "7"},
		{"max([3, 9, 2]), min(4, 1, 7), abs(-2), round(2.5), round(2.5, 0), round(3.5, 0), round(1.25, 1)", "[9, 1, 2, 2, 2.0, 4.0, 1.2]"},
		{"len('héllo'), str(1.0), int('42'), int(True), float('1.5'), float(True), bool([])", `[5, "1.0", 42, 1, 1.5, 1.0, False]`},
		{"f'{1 + 1}{{x}}'", `"2{x}"`},
		{`f"{'q'!r}"`, `'"q"'`},
	}
	for _, tt := range tests {
		in := New(nil)
		v, err := in.Eval(context.Background(), tt.src)
		if err != nil {
			t.Errorf("%s: %v", tt.src, err)
			continue
		}
		if got := Repr(v); got != tt.want {
			t.Errorf("%s = %s, want %s", tt.src, got, tt.want)
		}
	}
}

func TestStatements(t *testing.T) {
	in := New(nil)
	var out bytes.Buffer
	in.Out = &out
	eval(t, in, `
def fact(n):
    """Factorial."""
    return 1 if n <= 1 else n * fact(n - 1)

def classify(n):
    if n < 0:
        return "neg"
    elif n == 0:
        return "zero"
    return "pos"

def swap(p):
    a, b = p
    return b, a

def total(*xs, scale=1):
    return sum(xs) * scale

def shout(s):
    print(s.upper(), end=";")

compose = lambda f, g: lambda x: g(f(x))
inc = lambda x: x + 1
for i in range(3):
    print(i, classify(i - 1), end=";")
print()
print(fact(10), swap([1, 2]), total(1, 2, 3, scale=2), compose(inc, inc)(0), shout("x"))
print(fact.doc)
`)
	want := "0 neg;1 zero;2 pos;\nX;3628800 [2, 1] 12 2 None\nFactorial.\n"
	if out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

func TestErrors(t *testing.T) {
	tests := []struct{ src, want string }{
		{"x.y = 1", "immutable"},
		{"undefined", `name "undefined" is not defined`},
		{"1 + 'a'", "line 1:"},
		{"return 1", "outside function"},
		{"def f(a): return a\nf()", "missing"},
		{"def f(a):\n    a + 1", "function f ends with a value that is thrown away; use return"},
		{"def f(a):\n    if a:\n        return 1\n    else:\n        2", "use return"},
		{"[1][5]", "out of range"},
		{"def f():\nreturn 1", "indented block"},
		{"assert(1 == 2, 'math')", "assertion failed: math"},
		{"{1: 'a'}", "dict keys must be strings, got int"},
		{"{'a': 1}[1]", "dict keys must be strings, got int"},
		{"True + 1", "unsupported operand types"},
		{"1 - False", "unsupported operand types"},
		{"round(True)", "round() expects a number"},
		{"a = agent(sytem='x')", `unknown field "sytem"`},
		{"a = agent('x')", "keyword arguments or a dict"},
	}
	for _, tt := range tests {
		_, err := New(nil).Eval(context.Background(), tt.src)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%q: got error %v, want it to contain %q", tt.src, err, tt.want)
		}
	}
}

func TestTemplates(t *testing.T) {
	in := New(nil)
	v := eval(t, in, `
docs = [{"title": "A", "tags": ["x"]}, {"title": "B", "tags": []}]
user = "ada"
f"""
    Hello {user}!
    {for i, d in enumerate(docs)}
    {i + 1}. {d.title}{if d.tags} [{join(d.tags, ", ")}]{end}
    {end}
    {if len(docs) > 5}
    many
    {elif docs}
    some
    {else}
    none
    {end}
    """
`)
	want := "Hello ada!\n1. A [x]\n2. B\nsome\n"
	if v != want {
		t.Errorf("got %q, want %q", v, want)
	}
}

func TestToolSchema(t *testing.T) {
	in := New(nil)
	eval(t, in, `
@tool
def search(query: str, limit: int | None = 5, tags: list[str] = []) -> str | None:
    """Search the docs.

    Args:
        query: what to look for
        limit: max results
    """
    return f"{query}:{limit}"
`)
	v, _ := in.Globals.Get("search")
	tool := v.(*Tool)
	if tool.Description != "Search the docs." {
		t.Errorf("description = %q", tool.Description)
	}
	got, _ := json.Marshal(tool.Schema)
	want := `{"properties":{"limit":{"description":"max results","type":"integer"},"query":{"description":"what to look for","type":"string"},"tags":{"items":{},"type":"array"}},"required":["query"],"type":"object"}`
	if string(got) != want {
		t.Errorf("schema:\n got %s\nwant %s", got, want)
	}
	if r := eval(t, in, `search("go", limit=2)`); r != "go:2" {
		t.Errorf("direct call = %v", r)
	}
	eval(t, in, `
@tool
def lookup(query: "search terms"):
    return query
`)
	lv, _ := in.Globals.Get("lookup")
	if got, _ := json.Marshal(lv.(*Tool).Schema); !strings.Contains(string(got), `"description":"search terms"`) {
		t.Errorf("string-literal annotation schema = %s", got)
	}
	for _, src := range []string{
		"@tool\ndef bad(n: interger):\n    return n",
		"def bad(n: interger):\n    return n\nagent(tools=[bad])",
	} {
		if _, err := in.Eval(context.Background(), src); err == nil || !strings.Contains(err.Error(), `unknown type "interger"`) {
			t.Errorf("%q: err = %v, want unknown type", src, err)
		}
	}
}

func TestAgentConstruction(t *testing.T) {
	in := New(nil)
	got := eval(t, in, `
base = {"model": "m1", "effort": "high"}
writer = agent(base, description="Writes haiku.", effort="low")
critic = agent(base | {"instructions": "harsh"})
fixed = agent(name="explicit")
alias = writer
fast = writer.copy(model="m2")
studio = swarm(agents=[writer, critic], mode="parallel")
chain = swarm(agents=[writer, critic], mode="pipeline")

[writer.name, writer.description, writer.model, writer.effort, critic.name, critic.instructions,
 fixed.name, alias.name, fast.name, studio.name, chain.name, swarm(agents=[writer, critic], mode="parallel").name,
 agent().name]
`)
	want := `["writer", "Writes haiku.", "m1", "low", "critic", "harsh", "explicit", "writer", "fast", "studio", "chain", "parallel", "agent"]`
	if Repr(got) != want {
		t.Errorf("got  %s\nwant %s", Repr(got), want)
	}
}

// fakeLLM is a scripted provider. Lines of the form "call TOOL {json}"
// in the prompt make it call those tools and report the results;
// anything else is echoed back with the system prompt.
func fakeLLM(log *[]llm.Request, mu *sync.Mutex) llm.Provider {
	return llm.ProviderFunc(func(ctx context.Context, req llm.Request) (*llm.Result, error) {
		mu.Lock()
		*log = append(*log, req)
		mu.Unlock()
		turns, _ := req.State.([]llm.Turn)
		turns = append(turns, llm.Turn{Role: "user", Text: req.Prompt})
		var said []string
		for line := range strings.Lines(req.Prompt) {
			rest, ok := strings.CutPrefix(strings.TrimSpace(line), "call ")
			if !ok {
				continue
			}
			name, input, _ := strings.Cut(rest, " ")
			var tool *llm.Tool
			for i := range req.Tools {
				if req.Tools[i].Name == name {
					tool = &req.Tools[i]
				}
			}
			if tool == nil {
				return nil, fmt.Errorf("no tool %s", name)
			}
			if req.OnEvent != nil {
				req.OnEvent(llm.Event{Kind: llm.EventToolCall, Tool: name, Input: input})
			}
			out, err := tool.Run(ctx, json.RawMessage(input))
			if err != nil {
				out = "error: " + err.Error()
			}
			said = append(said, out)
		}
		reply := fmt.Sprintf("[%s] %s (turn %d)", req.System, req.Prompt, len(turns))
		if said != nil {
			reply = "tool said: " + strings.Join(said, "; ")
		}
		turns = append(turns, llm.Turn{Role: "assistant", Text: reply})
		return &llm.Result{Text: reply, State: turns, Transcript: turns}, nil
	})
}

func TestAgents(t *testing.T) {
	var log []llm.Request
	var mu sync.Mutex
	in := New(fakeLLM(&log, &mu))
	var events []Event
	in.Trace = func(e Event) { events = append(events, e) }

	eval(t, in, `
@tool
def add(a: int, b: int) -> int:
    "Adds two numbers."
    return a + b

def persona(prompt):
    return f"You are terse. Task length: {len(prompt)}"

calc = agent(
    description="Does arithmetic.",
    instructions="calc",
    tools=[add],
    model="gemini-4-neon",
)

writer = agent(instructions=persona)
`)
	if v := eval(t, in, `calc('call add {"a": 2, "b": 3}')`); v != "tool said: 5" {
		t.Errorf("tool call: %v", v)
	}
	if len(events) != 3 || events[0].Kind != llm.EventStart || events[1].Agent != "calc" || events[1].Tool != "add" ||
		events[2].Kind != llm.EventDone || events[2].Output != "tool said: 5" {
		t.Errorf("events = %+v", events)
	}
	if log[0].Model != "gemini-4-neon" || log[0].Tools[0].Description != "Adds two numbers." {
		t.Errorf("request = %+v", log[0])
	}
	if v := eval(t, in, `writer("hi")`); v != "[You are terse. Task length: 2] hi (turn 1)" {
		t.Errorf("callable instructions: %v", v)
	}
	if v := eval(t, in, `writer("draft", topic="cats")`); v != "[You are terse. Task length: 28] draft\n\n<topic>\ncats\n</topic> (turn 1)" {
		t.Errorf("kwargs prompt: %q", v)
	}

	// chat keeps history; plain calls don't
	eval(t, in, `writer.chat("one")`)
	if v := eval(t, in, `writer.chat("two")`); !strings.HasSuffix(Str(v), "(turn 3)") {
		t.Errorf("chat: %v", v)
	}
	if v := eval(t, in, `len(writer.history)`); v != int64(4) {
		t.Errorf("history len = %v", v)
	}
	eval(t, in, `writer.reset()`)
	if v := eval(t, in, `writer.chat("again")`); !strings.HasSuffix(Str(v), "(turn 1)") {
		t.Errorf("after reset: %v", v)
	}

	// functional update
	if v := eval(t, in, `writer.copy(instructions="other")("x")`); v != "[other] x (turn 1)" {
		t.Errorf("with: %v", v)
	}
	if v := eval(t, in, `calc.instructions`); v != "calc" {
		t.Errorf("with mutated original: %v", v)
	}
	if v := eval(t, in, `calc.description`); v != "Does arithmetic." {
		t.Errorf("description: %v", v)
	}

	if _, err := in.Eval(context.Background(), `agent(tools=[print])`); err == nil || !strings.Contains(err.Error(), "builtin") {
		t.Errorf("expected an error for a builtin tool, got %v", err)
	}
}

func TestSwarms(t *testing.T) {
	var log []llm.Request
	var mu sync.Mutex
	in := New(fakeLLM(&log, &mu))
	eval(t, in, `
a = agent(instructions="A")
b = agent(instructions="B")
boss = agent(instructions="boss", tools=[a, b])
chain = swarm(agents=[a, b], mode="pipeline")
both = swarm(agents=[a, b], mode="parallel")
merged = swarm(agents=[a, b], mode="parallel", combine=lambda r: join(values(r), " | "))
`)
	if v := eval(t, in, `chain("x")`); v != "[B] [A] x (turn 1) (turn 1)" {
		t.Errorf("pipeline: %v", v)
	}
	if v := Repr(eval(t, in, `both("x")`)); v != `{"a": "[A] x (turn 1)", "b": "[B] x (turn 1)"}` {
		t.Errorf("parallel: %v", v)
	}
	if v := eval(t, in, `merged("y")`); v != "[A] y (turn 1) | [B] y (turn 1)" {
		t.Errorf("combine: %v", v)
	}

	// an agent delegates to agents it has as tools
	if v := eval(t, in, `boss('call a {"task": "research"}')`); v != "tool said: [A] research (turn 1)" {
		t.Errorf("delegation: %v", v)
	}
}

func TestDistribute(t *testing.T) {
	var log []llm.Request
	var mu sync.Mutex
	in := New(fakeLLM(&log, &mu))
	var events []Event
	var emu sync.Mutex
	in.Trace = func(e Event) { emu.Lock(); events = append(events, e); emu.Unlock() }
	eval(t, in, `
w = agent(instructions="W")
v = agent(instructions="V", description="Checks facts.")
planner = agent(instructions="plan")
one = swarm(agents=[w], mode="distribute", lead=planner, max_agents=2)
two = swarm(agents=[w, v], mode="distribute", lead=planner, combine=lambda rs: join([r.agent + ":" + r.output for r in rs], " | "))
split = swarm(agents=[w], mode="distribute", lead=lambda s: s.split(","), max_concurrency=1)
auto = swarm(agents=[w], mode="distribute")
digest = swarm(agents=[w], mode="distribute", lead=lambda s: s.split(","), combine=agent(instructions="S"))
`)
	got := eval(t, in, `one("""Research.
call assign {"task": "part 1"}
call assign {"task": "part 2"}
call assign {"task": "part 3"}""")`)
	if Repr(got) != `[{"agent": "w", "task": "part 1", "output": "[W] part 1 (turn 1)"}, {"agent": "w", "task": "part 2", "output": "[W] part 2 (turn 1)"}]` {
		t.Errorf("distribute: %s", Repr(got))
	}
	plan := log[0]
	if plan.System != "plan" || !strings.Contains(plan.Prompt, "at most 2") || plan.Tools[0].Name != "assign" {
		t.Errorf("planner request = %+v", plan)
	}

	log = nil
	got = eval(t, in, `two("""Write.
call assign {"task": "draft", "agent": "w"}
call assign {"task": "check", "agent": "v"}""")`)
	if got != "w:[W] draft (turn 1) | v:[V] check (turn 1)" {
		t.Errorf("distribute to two agents: %v", got)
	}
	if !strings.Contains(log[0].Prompt, "- v: Checks facts.") {
		t.Errorf("planner prompt lists no agents: %s", log[0].Prompt)
	}

	if v := eval(t, in, `[r.output for r in split("a,b,c")]`); Repr(v) != `["[W] a (turn 1)", "[W] b (turn 1)", "[W] c (turn 1)"]` {
		t.Errorf("function lead: %s", Repr(v))
	}

	// a planner that assigns nothing hands the whole task to the first member
	events = nil
	if v := eval(t, in, `auto("whole")[0].output`); v != "[W] whole (turn 1)" {
		t.Errorf("no subtasks: %v", v)
	}
	if events[0].Agent != "planner" {
		t.Errorf("default planner events = %+v", events)
	}

	// an agent combine gets every subtask's result
	if v := Str(eval(t, in, `digest("a,b")`)); !strings.HasPrefix(v, "[S] Task:\na,b") ||
		!strings.Contains(v, `<result from="w" task="b">`+"\n[W] b (turn 1)") {
		t.Errorf("combine: %s", v)
	}

	for src, msg := range map[string]string{
		`swarm(agents=[w], mode="distribute", max_agents=0)`:                                "max_agents must be at least 1",
		`swarm(agents=[w], mode="parallel", max_agents=2)`:                                  "only applies to distribute",
		`swarm(agents=[w], mode="distribute", summarizer=w)`:                                `unknown field "summarizer"`,
		`swarm(agents=[w], mode="pipeline", combine=w)`:                                     "combine only applies to parallel and distribute",
		`swarm(agents=[w], mode="distribute", combine=1)`:                                   "combine must be an agent or a function",
		`swarm(agents=[w], mode="pipeline", max_concurrency=2)`:                             "only applies to parallel and distribute",
		`swarm(agents=[w], mode="distribute", lead=lambda s: [1, 2, 3], max_agents=2)("x")`: "max_agents is 2",
		`pipeline(w)`: "pipeline",
	} {
		_, err := in.Eval(context.Background(), src)
		if err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: err = %v, want %q", src, err, msg)
		}
	}
}

func TestMaxConcurrency(t *testing.T) {
	var running, peak atomic.Int64
	in := New(llm.ProviderFunc(func(ctx context.Context, req llm.Request) (*llm.Result, error) {
		n := running.Add(1)
		defer running.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		return &llm.Result{Text: req.Prompt}, nil
	}))
	eval(t, in, `
w = agent()
split = swarm(agents=[w], mode="distribute", lead=lambda s: s.split(","), max_concurrency=2)
`)
	if v := eval(t, in, `len(split("a,b,c,d,e,f"))`); v != int64(6) {
		t.Errorf("results = %v", v)
	}
	if p := peak.Load(); p != 2 {
		t.Errorf("peak concurrency = %d, want 2", p)
	}
}

func TestMCP(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	type greetArgs struct {
		Name string `json:"name" jsonschema:"who to greet"`
	}
	mcp.AddTool(server, &mcp.Tool{Name: "greet-user", Description: "Greets someone."},
		func(ctx context.Context, req *mcp.CallToolRequest, args greetArgs) (*mcp.CallToolResult, any, error) {
			text := "hello " + args.Name
			if subj, ok := req.Params.Meta["openai/subject"]; ok {
				text += fmt.Sprintf(" (%v)", subj)
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "export"},
		func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{
				Content:           []mcp.Content{&mcp.TextContent{Text: "done"}},
				StructuredContent: map[string]any{"download_url": "https://x/doc", "pages": 7},
			}, nil, nil
		})
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()

	var log []llm.Request
	var mu sync.Mutex
	in := New(fakeLLM(&log, &mu))
	defer in.Close()
	srv, err := in.connectTransport(ctx, "svc", ct)
	if err != nil {
		t.Fatal(err)
	}
	in.Globals.Set("svc", srv)

	if v := eval(t, in, `svc.greet_user(name="ada")`); v != "hello ada" {
		t.Errorf("direct call: %v", v)
	}
	if v := eval(t, in, `svc.export()["download_url"] + " " + str(svc.export()["pages"])`); v != "https://x/doc 7" {
		t.Errorf("structured content: %v", v)
	}
	if v := eval(t, in, `svc.only("greet-user") |> len`); v != int64(1) {
		t.Errorf("only: %v", v)
	}
	eval(t, in, `
greeter = agent(tools=[svc], approver=lambda req: req.tool == "greet-user")
`)
	if v := eval(t, in, `greeter('call greet-user {"name": "bob"}')`); v != "tool said: hello bob" {
		t.Errorf("agent via mcp: %v", v)
	}
	eval(t, in, `exporter = agent(tools=[svc.only("export")], approver=lambda req: True)`)
	if v, _ := eval(t, in, `exporter('call export {}')`).(string); !strings.Contains(v, `"download_url"`) || strings.Contains(v, "done") {
		t.Errorf("agent sees structured content as JSON: %v", v)
	}
	srv.meta = mcp.Meta{"openai/subject": "u-1"}
	if v := eval(t, in, `svc.greet_user(name="ada")`); v != "hello ada (u-1)" {
		t.Errorf("call with meta: %v", v)
	}
	if _, err := in.Eval(ctx, `mcp(url="http://127.0.0.1:1/mcp", meta="x")`); err == nil || !strings.Contains(err.Error(), "meta must be a dict") {
		t.Errorf("bad meta: %v", err)
	}
	var schema []byte
	for _, tool := range log[0].Tools {
		if tool.Name == "greet-user" {
			schema, _ = json.Marshal(tool.Schema)
		}
	}
	if !strings.Contains(string(schema), "who to greet") {
		t.Errorf("schema = %s", schema)
	}
}

func TestExamplesParse(t *testing.T) {
	files, _ := filepath.Glob("../examples/*/*.al")
	files = append(files, "../editors/vscode/sample.al")
	if len(files) == 0 {
		t.Fatal("no examples found")
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(string(src)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestTryExcept(t *testing.T) {
	tests := []struct{ src, want string }{
		{"try:\n    r = 1 + 1\nexcept:\n    r = 0\nr", "2"},
		{"try:\n    error('boom', 42)\nexcept e:\n    r = 'caught ' + e\nr", `"caught boom 42"`},
		{"try: r = 1 / 0\nexcept: r = 'fallback'\nr", `"fallback"`},
		{"try:\n    r = parse_json('{')\n\nexcept:\n    r = {}\nr", "{}"},
		{"try:\n    error('x')\nexcept e:\n    pass\ne", `"x"`},
		// try and if are statements, not values
		{"try:\n    1\nexcept:\n    2", "None"},
		{"if True:\n    1", "None"},
		// return is not an error
		{"def f():\n    try:\n        return 1\n    except:\n        return 2\n    return 3\nf()", "1"},
		// errors raised in a handler reach the outer try
		{"try:\n    try:\n        error('a')\n    except e:\n        error('wrapped', e)\nexcept e:\n    r = e\nr", `"wrapped a"`},
		// errors inside called functions are caught too
		{"def f(n):\n    return n / 0\ntry:\n    f(1)\nexcept e:\n    r = 'zero' in e\nr", "True"},
	}
	for _, tt := range tests {
		v, err := New(nil).Eval(context.Background(), tt.src)
		if err != nil {
			t.Errorf("%q: %v", tt.src, err)
			continue
		}
		if got := Repr(v); got != tt.want {
			t.Errorf("%q = %s, want %s", tt.src, got, tt.want)
		}
	}

	for src, want := range map[string]string{
		"try:\n    error('a')\nexcept:\n    error('b')": "b",
		"try:\n    1\n":                   "expected except",
		"try:\n    1\nexcept 'e':\n    2": "expected name",
	} {
		_, err := New(nil).Eval(context.Background(), src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", src, err, want)
		}
	}

	// cancellation is not caught
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := New(nil).Eval(ctx, "try:\n    1\nexcept:\n    2"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: err = %v", err)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// a.al uses names from b.al and c.al at load time: like a Go package,
	// file order doesn't matter
	write("lib/a.al", "team = [editor, critic]\nreport = summary()\nlog = log_line('a')\n")
	write("lib/b.al", "editor = 'editor'\ndef summary():\n    return f'{len(team)} members, limit {LIMIT}'\nlog2 = log_line('b')\n")
	write("lib/c.al", "critic = 'critic'\nLIMIT = 3\ndef log_line(s):\n    return s + '!'\n")
	// mutual recursion across files
	write("lib/d.al", "def is_even(n):\n    return True if n == 0 else is_odd(n - 1)\n")
	write("lib/e.al", "def is_odd(n):\n    return False if n == 0 else is_even(n - 1)\n")
	write("lib/notes.txt", "not alang (\n")
	write("lib/sub/c.al", "error('subfolders are not loaded')\n")
	write("single.al", "greeting = 'hi'\n")
	write("empty/readme.md", "nothing here\n")
	write("bad/x.al", "1 / 0\n")
	// a parse error anywhere stops the folder before anything runs
	write("broken/a.al", "ran = True\n")
	write("broken/b.al", "def (\n")

	in := New(nil)
	q := func(p string) string { return strconv.Quote(filepath.Join(dir, p)) }
	v := eval(t, in, "load("+q("lib")+")\n[team, report, log, log2, is_even(10)]")
	if want := `[["editor", "critic"], "2 members, limit 3", "a!", "b!", True]`; Repr(v) != want {
		t.Errorf("folder: got %s, want %s", Repr(v), want)
	}
	if _, err := in.Eval(context.Background(), "load("+q("single.al")+")"); err == nil || !strings.Contains(err.Error(), "load takes a folder") {
		t.Errorf("file: err = %v, want a folder-only error", err)
	}
	for path, want := range map[string]string{
		"empty":   "no .al files",
		"bad":     filepath.Join("bad", "x.al"),
		"broken":  filepath.Join("broken", "b.al"),
		"missing": "no such file",
	} {
		_, err := in.Eval(context.Background(), "load("+q(path)+")")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("load(%s): err = %v, want %q", path, err, want)
		}
	}
	if _, ok := in.Globals.Get("ran"); ok {
		t.Error("broken folder: a.al ran despite a parse error in b.al")
	}
}

func TestInitOrder(t *testing.T) {
	// print order follows file order when there are no dependencies
	in := New(nil)
	var out bytes.Buffer
	in.Out = &out
	dir := t.TempDir()
	for name, src := range map[string]string{
		"1.al": "print('one', two)\n",
		"2.al": "print('two')\ntwo = 2\n",
		"3.al": "print('three')\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	eval(t, in, "load("+strconv.Quote(dir)+")")
	if want := "two\none 2\nthree\n"; out.String() != want {
		t.Errorf("output = %q, want %q", out.String(), want)
	}

	// locals that share a global's name don't create dependencies, and a
	// name defined twice refers to the nearest earlier definition
	for name, src := range map[string]string{
		"main.al": `
def load_user(raw):
    try:
        return parse_json(raw)
    except e:
        error("bad:", e)

def show(xs):
    return [x * 2 for x in xs]

print("first", load_user("{}"), show([1]))
try:
    load_user("{")
except e:
    print("second", e)
for x in [7]:
    print("third", x)
total = 1
print("fourth", total)
total = total + 1
print("fifth", total)
print(f"""sixth {for x in [1, 2]}{x}{end}""")
`,
	} {
		sub := filepath.Join(t.TempDir(), "p")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := in.Run(context.Background(), sub); err != nil {
			t.Fatal(err)
		}
		want := "first {} [2]\nsecond bad: parse_json: unexpected end of JSON input\nthird 7\nfourth 1\nfifth 2\nsixth 12\n"
		if out.String() != want {
			t.Errorf("shadowing: output =\n%s\nwant\n%s", out.String(), want)
		}
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	for name, src := range map[string]string{
		// main.al uses helpers.al without loading it
		"main.al":    "print(greet('ada'))\n",
		"helpers.al": "def greet(n):\n    return f'hi {n}, from {NAME}'\nNAME = 'helpers'\n",
		// loading the program's own folder again is harmless
		"z.al":     "load(" + strconv.Quote(dir) + ")\n",
		"notes.md": "not code\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// a program can be named by its folder or by any .al file in it
	for _, path := range []string{dir, filepath.Join(dir, "main.al"), filepath.Join(dir, "helpers.al")} {
		in := New(nil)
		var out bytes.Buffer
		in.Out = &out
		if err := in.Run(context.Background(), path); err != nil {
			t.Fatalf("Run(%s): %v", path, err)
		}
		if want := "hi ada, from helpers\n"; out.String() != want {
			t.Errorf("Run(%s) printed %q, want %q", path, out.String(), want)
		}
	}
	for path, want := range map[string]string{
		filepath.Join(dir, "notes.md"): "not an .al file",
		filepath.Join(dir, "missing"):  "no such file",
		t.TempDir():                    "no .al files",
	} {
		if err := New(nil).Run(context.Background(), path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Run(%s): err = %v, want %q", path, err, want)
		}
	}
}

func TestExit(t *testing.T) {
	in := New(nil)
	for src, code := range map[string]int{
		`exit()`:                               0,
		`exit(3)`:                              3,
		`exit(code=2)`:                         2,
		"try:\n    exit(4)\nexcept:\n    'no'": 4,
		"def f():\n    exit(5)\nf()":           5,
	} {
		_, err := in.Eval(context.Background(), src)
		var exit *ExitError
		if !errors.As(err, &exit) || exit.Code != code {
			t.Errorf("%q: err = %v, want exit(%d)", src, err, code)
		}
	}
	if _, err := in.Eval(context.Background(), `exit("x")`); err == nil || !strings.Contains(err.Error(), "integer") {
		t.Errorf("bad status: %v", err)
	}
}
