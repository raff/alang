# <img src="playground/logo.svg" alt="" width="40" align="top"> Alang

A small language for coding agents, so that they can compose agentic
execution. A coding agent writes the agents, their tools and how they work
together as a short program that is easy to read, check and run. It looks
like Python, but it is functional. Values never change, data flows through
pipes, and functions are values. It is not purely functional, though, since
side effects such as printing, file and shell access, and agent calls can
happen anywhere. Agents, tools, prompt templates and MCP servers are built
in.

[Getting started](#getting-started) ·
[The language](#the-language) ·
[Tools](#tools) ·
[Agents](#agents) ·
[Permissions](#permissions) ·
[Roadmap](#roadmap)

```python
@tool
def word_count(text: str) -> int:
    "Counts the words in a text."
    return len(text.split())

editor = agent(
    description="Tightens prose.",
    instructions="You are a meticulous editor.",
    tools=[word_count],
)

# text= is added to the prompt as a <text>...</text> section
editor("Rewrite the text in under 20 words.", text=read("draft.md"))
```

## Getting started

The [playground](https://agentlanguage.github.io/alang/) runs Alang in your
browser, with lessons and a trace of what each agent does. It works offline
with a demo model, or with your own API key.

```sh
go install github.com/agentlanguage/alang/cmd/alang@latest   # or: make install

export ANTHROPIC_API_KEY=...     # for Claude
export GEMINI_API_KEY=...        # for Gemini (optional)
export OPENAI_API_KEY=...        # for OpenAI-compatible servers (optional)
export OPENAI_BASE_URL=...       # default https://api.openai.com/v1
alang                            # start the REPL
alang examples/agents            # run a module (every .al file in the directory)
```

In the REPL, `:help` lists commands and `:trace on` shows every agent call.
Agents use `ALANG_MODEL`, or else a model of the first provider with
credentials set: `claude-opus-5`, `gemini-4-hydrogen`, or the first model of an
OpenAI-compatible server (OpenAI, LiteLLM, vLLM, Ollama, ...). Set `model` on
an agent to pick another: `claude-opus-5`, `gemini-4-hydrogen`,
`gemini-4-neon`, or `openai/<model>` (sent to
`$OPENAI_BASE_URL/chat/completions` without the prefix, and checked against
the server's `/models` list). `alang --models` (or `:models`) lists them all.
[editors/vscode](editors/vscode/README.md) has syntax highlighting for VS Code
and Antigravity.

## The language

A quick tour. See [SPEC.md](SPEC.md) for the full specification.

```python
def classify(n):
    if n < 0:
        return "negative"
    return "positive"                # functions need return; otherwise None

config = base | {"retries": 3}       # a new dict; base is unchanged
total = [1, 2, 3] |> map(lambda n: n * 2) |> sum    # x |> f(a) means f(x, a)

def load(text):
    try:
        return parse_json(text)
    except e:                        # e is the error message
        return {}
```

There is no `while`, `break` or class: use `for`, comprehensions and
recursion.

### Templates

f-strings can branch and loop, which makes them a natural way to build an
agent's context from data:

```python
def support_instructions(customer):
    return f"""
    You are a support agent for Acme. Customer: {customer.name}.
    {if customer.plan == "enterprise"}
    They have a 4-hour SLA.
    {end}
    {for o in customer.orders}
    - #{o.id}: {o.item} ({o.status})
    {end}
    """

support = agent(instructions=lambda: support_instructions(lookup(customer_id)))
```

Triple-quoted strings drop their common indentation, and lines that hold
only a tag disappear from the output. A function as `instructions` is called
before every run, so the context stays current.

### Concurrency

```python
summaries = await [spawn summarizer(d) for d in docs]

jobs = {t: spawn explainer(f"Explain {t}.") for t in ["tides", "auroras"]}
for topic, answer in as_completed(jobs):     # fastest first
    print(f"{topic}: {answer}")
```

If one task fails, the others are cancelled. `race` keeps the first to
finish (see [Patterns](#patterns)).

### Code structure

```
repo/
  textkit/          # a module of shared tools and agents
    tools.al        # @tool def word_count(text: str) -> int
    agents.al       # editor = agent(tools=[word_count])
  blog/             # the main module: alang blog
    main.al         # load("textkit")
                    # print(editor(read("draft.md")))
```

Each directory is a module. `alang blog` runs every `.al` file in the `blog`
module as one unit, in dependency order, so a name defined in one file can
be used in any other with no imports. `load("textkit")` adds another
module's names to the program. `load` paths are relative to where you run
`alang`, here `repo/`.

## Tools

Any function can be a tool. With `@tool`, the type hints and docstring
become the schema the model sees. The agent decides when to call its tools,
and how often:

```python
@tool
def lookup_order(order_id: str) -> dict:
    """Looks up an order by its ID.

    Args:
        order_id: the order ID, such as A-1001
    """
    return get(ORDERS, order_id, {"error": f"no order {order_id}"})

support = agent(instructions="Look orders up; never guess.", tools=[lookup_order])
support("Where is my order A-1001, and when will A-1002 arrive?")
```

Tools also come from files, the shell, MCP servers and other agents:

```python
fixer = agent(tools=[fs(".", write=True), bash])     # fs stays inside "."
archivist = agent(tools=[mcp(command="npx", args=["-y", "@modelcontextprotocol/server-memory"])])
```

`bash` isn't confined to a directory, so edits and shell commands ask first (see
[Permissions](#permissions)). Remote MCP servers take `url` instead of
`command`. Add `oauth=True` for servers that need a login (alang opens the
login page in your browser and saves the token), or
`oauth={"client_id": ..., "client_secret": ...}` for servers such as GitHub's
that need an app you register (callback `http://localhost:3142/callback`).
`meta={...}` is sent as `_meta` on every tool call. See [SPEC.md](SPEC.md) §12.2.

## Agents

Agents, swarms and functions are all values that take a prompt and return
text, so they plug into each other freely. An agent takes its name from the
variable it is assigned to.

```python
researcher = agent(
    description="Finds facts.",
    instructions="You are a careful researcher.",
    tools=[search],
    effort="high",
)

researcher("question")                            # runs a task; each call starts fresh
researcher.chat("...")                            # keeps the conversation going
gemini = researcher.copy(model="gemini-4-neon")   # changes some settings
```

### Swarms and delegation

```python
# each output feeds the next member; a plain function can be a step
swarm(agents=[drafter, fix], mode="pipeline")

# all run at once on the same input, and judge merges the results
swarm(agents=[security, style, perf], mode="parallel", combine=judge)

# a lead splits the task into subtasks, run two at a time, then combined
swarm(agents=[researcher], mode="distribute", lead=planner,
      max_concurrency=2, combine=writer)

# agents as tools: the editor decides who to call and when
agent(instructions="Plan, delegate, check.", tools=[researcher, writer])
```

A swarm can be a member of another swarm, or a tool of an agent.

### Patterns

Refine until a critic approves, with a budget:

```python
def refine(draft, rounds=3):
    verdict = critic("Reply APPROVED, or list what to fix.", draft=draft)
    if "APPROVED" in verdict or rounds == 0:
        return draft
    return refine(writer("Revise.", draft=draft, feedback=verdict), rounds - 1)
```

Map, then reduce, four at a time:

```python
digest = docs |> pmap(summarizer, limit=4) |> join("\n\n") |> analyst
```

Ask two models and keep whichever answers first:

```python
try:
    print(race(spawn analyst(q), spawn analyst.copy(model="gemini-4-neon")(q)))
except e:
    print("both models failed:", e)
```

## Permissions

Reading files and calling your own tools run freely. Writing files, running
shell commands, and calling MCP tools not marked read-only ask first:

```
fixer wants to use bash (edit):
  {"command": "go test ./..."}
Allow? [y]es, [n]o, [a]lways for bash:
```

A denied call doesn't run, and the agent is told so it can adapt. With no
terminal (CI, piped input), requests are denied. Mark your own tools with
`@tool(effect="edit")` to make them ask too. `permissions="bypass"` turns
asking off, but only when the person running Alang passes `--allow-bypass`.

An approver is an ordinary function, so an agent can screen requests and
only interrupt a person when something looks risky:

```python
guard = agent(instructions="Reply SAFE or UNSAFE for this shell command.")

def screened(req):
    if "UNSAFE" not in guard(req.input.command):
        return True
    return input(f"guard flagged {repr(req.input.command)}. Run? [y/N] ") == "y"

ops = agent(tools=[bash], approver=screened)
```

Every decision shows up in the trace. See [SPEC.md](SPEC.md) §10.4.

## What you can and can't build today

You can build tool-using assistants, coding agents that run tests and fix
failures, teams of agents (pipelines, parallel reviewers, planners,
delegation), agents that check their own work and retry or switch models,
parallel batch jobs with limits and timeouts, agents that ask a person or a
guard agent before acting, chats, shared libraries, and programs that mix
Claude, Gemini and OpenAI-compatible models.

You can't build yet:

* Direct web API calls. There is no HTTP client; use MCP or `bash`.
* Safe unattended shell access. `bash` is not sandboxed.
* Jobs that survive a restart. Runs can't be resumed.
* Long-term memory. Chat history is lost on exit; no vector search.
* Images, audio or PDFs. Everything is text.
* Streaming answers, or guaranteed structured output.

## Roadmap

* **Workspace directory** that `fs`, `bash`, `read`, `write` and `load`
  resolve paths against.
* **Custom storage** backends for `fs`, `read` and `write`.
* **HTTP client** with an allowlist of hosts, usable as a tool.
* **Sandboxed `fs` and `bash`**, enforced by the operating system, with
  resource limits.
* **Policy management**: one place to declare allowed tools, models, files,
  hosts, commands, spending limits and required approvals.
* **More human in the loop**: an `ask_human` tool, editing a call before
  allowing it, allow and deny rules, and approvals in the playground.
* **Run log and resume**: record every effect to a JSONL log, and
  `--resume` a run from it.

## History

Alang started as a tool for teaching the basics of agentic applications.
A second goal emerged along the way, which was improving the security of
agentic systems with a minimal runtime that is easy to audit and trace. It
is named after Alan Turing. The logo is a western jackdaw, inspired by a
visit to Uppsala, Sweden.

## License

Apache 2.0. See [LICENSE](LICENSE).
