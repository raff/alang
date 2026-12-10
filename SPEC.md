# The Alang Specification

This document defines the Alang language as implemented by this repository.
The README gives a tutorial introduction. Where they disagree, this document
and the implementation (`lang/`) are authoritative.

Alang is a small, dynamically typed language with
Python-like syntax. Values are immutable. Agents, swarms, tools, MCP servers
and prompt templates are built into the language.

## Contents

1. [Notation](#1-notation)
2. [Lexical structure](#2-lexical-structure)
3. [Grammar](#3-grammar)
4. [Values and types](#4-values-and-types)
5. [Evaluation](#5-evaluation)
6. [Expressions and operators](#6-expressions-and-operators)
7. [Functions](#7-functions)
8. [Templates](#8-templates)
9. [Tools](#9-tools)
10. [Agents](#10-agents)
11. [Swarms](#11-swarms)
12. [Toolsets: MCP, fs and bash](#12-toolsets-mcp-fs-and-bash)
13. [Concurrency](#13-concurrency)
14. [Errors](#14-errors)
15. [Builtins reference](#15-builtins-reference)
16. [Programs, the REPL and the environment](#16-programs-the-repl-and-the-environment)

---

## 1. Notation

The grammar uses EBNF. `{ x }` means zero or more repetitions of `x`, `[ x ]`
means `x` is optional, `|` separates alternatives, and quoted text is a
literal token. Upper-case names such as `NAME`, `NEWLINE`, `INDENT` and
`DEDENT` are tokens produced by the lexer.

## 2. Lexical structure

### 2.1 Source text

Source text is UTF-8. Lexical errors are reported as `line L:C: message`.

### 2.2 Lines and indentation

As in Python, a program is a sequence of logical lines, and indentation
delimits blocks.

* The lexer emits a `NEWLINE` token at the end of each non-blank logical line.
* Indentation is measured in columns. A tab counts as 4 columns.
* When a line is indented more deeply than the line before it, the lexer emits
  `INDENT`.
* When a line is indented less, the lexer emits one `DEDENT` for each
  enclosing level that is closed. A dedent to a column that matches no
  enclosing level is an error.
* Blank lines and comment-only lines produce no tokens.
* Newlines inside `( )`, `[ ]` or `{ }` are ignored, so bracketed
  expressions may span lines.
* A backslash immediately before a newline joins the two physical lines.

### 2.3 Comments

`#` starts a comment that runs to the end of the line, unless the `#` is
inside a string.

### 2.4 Identifiers and keywords

An identifier starts with a Unicode letter or `_`, followed by any number
of Unicode letters, digits or `_`.

These identifiers are reserved keywords:

```
def  lambda  if  elif  else  for  in  return  and  or  not
True  False  None  pass  is  spawn  try  except
```

`await` is a soft keyword. When it is followed by the start of an operand,
it is a prefix operator (§13.2). Otherwise it is the builtin function, as in
`await(x, timeout=5)`.

### 2.5 Numeric literals

```
int   = digit { digit | "_" }
float = int "." { digit | "_" } [ exponent ] | int exponent
exponent = ("e" | "E") [ "+" | "-" ] int
```

`_` may be used as a digit separator: `1_000`. Integers are signed 64-bit;
arithmetic that overflows wraps around. Floats are IEEE-754 doubles. A
leading `-` is not part of the literal; it is the unary minus operator.

### 2.6 String literals

A string is enclosed in `'` or `"`, or in `'''` or `"""` for a triple-quoted
string. Single-quoted strings may not span lines. Triple-quoted strings may.

A string may have a prefix:

* `f` or `F` makes the string a [template](#8-templates).
* `r` or `R` makes it raw. Backslashes are kept literally and escapes are not
  processed.

Escape sequences in non-raw strings:

| Escape | Meaning |
|---|---|
| `\n`, `\t`, `\r`, `\0` | newline, tab, carriage return, NUL |
| `\\`, `\'`, `\"` | backslash, single quote, double quote |
| `\` followed by a newline | line continuation; both characters are removed |
| any other `\c` | kept as is, backslash included |

**Dedenting.** A triple-quoted string is dedented after lexing, so it can be
indented along with the surrounding code:

1. If the first line is empty, it is removed.
2. The common leading whitespace of all non-blank lines is removed.
3. If the last line is blank, it is removed, but the newline before it is
   kept.

**Concatenation.** Adjacent string literals are concatenated, as in
`"a" "b"`. If any of them is an f-string, the result is a template.

Inside the `{...}` of an f-string, quotes of the other kind may appear
unescaped, as in `f"{d['key']}"`.

### 2.7 Operators and delimiters

```
**  //  ==  !=  <=  >=  |>  ->
+  -  *  /  %  <  >  =  |  @
(  )  [  ]  {  }  ,  :  .
```

## 3. Grammar

### 3.1 Programs and blocks

```
program    = { statement } ENDMARKER
block      = simple_stmt
           | NEWLINE INDENT statement { statement } DEDENT
statement  = compound_stmt | simple_stmt
simple_stmt = small_stmt NEWLINE
small_stmt = assignment | return_stmt | "pass" | expr_stmt
compound_stmt = def_stmt | decorated | if_stmt | for_stmt | try_stmt
```

A block after `:` may be written on the same line, as in `if x: y`.

### 3.2 Simple statements

```
assignment  = target_list "=" exprlist
target_list = NAME { "," NAME } [ "," ]
return_stmt = "return" [ exprlist ]
expr_stmt   = exprlist
exprlist    = expr { "," expr } [ "," ]
```

* Only names can be assigned. `xs[0] = 1` and `d.k = 1` are rejected with
  `can only assign to names (values are immutable)`.
* With several targets, the right-hand side must be a list (or other iterable
  value) of exactly that length, and it is destructured: `a, b = b, a`.
* An `exprlist` with a comma evaluates to a list, so `1, 2` is `[1, 2]`.
* Assigning an agent, swarm or MCP server that has no name to a single name
  gives it that name (§10.1).

### 3.3 Function definitions

```
decorated  = { "@" expr NEWLINE } def_stmt
def_stmt   = "def" NAME "(" [ params ] ")" [ "->" annotation ] ":" block
params     = param { "," param } [ "," ]
param      = "*" NAME | NAME [ ":" annotation ] [ "=" expr ]
annotation = STRING | NAME [ "[" { any token } "]" ] [ "|" ( "None" | annotation ) ]
```

Decorators may only precede `def`. Section 7 gives the semantics of
parameters, annotations and docstrings.

### 3.4 Control flow

```
if_stmt  = "if" expr ":" block { "elif" expr ":" block } [ "else" ":" block ]
for_stmt = "for" target_list "in" expr ":" block
try_stmt = "try" ":" block "except" [ NAME ] ":" block
```

Blank lines may separate `if` from its `elif`/`else` clauses, and `try` from
its `except` clause. There is no
`while`, `break`, `continue`, `class`, `import`, `finally`, `with`, `global` or
`del`. Use recursion, comprehensions and `load()` instead.

### 3.5 Expressions

From lowest to highest precedence:

```
expr       = pipe
pipe       = ternary { "|>" ternary }
ternary    = lambda | or_expr [ "if" or_expr "else" ternary ]
lambda     = "lambda" [ lparams ] ":" ternary
lparams    = lparam { "," lparam }
lparam     = "*" NAME | NAME [ "=" or_expr ]
or_expr    = and_expr { "or" and_expr }
and_expr   = not_expr { "and" not_expr }
not_expr   = "not" not_expr | comparison
comparison = bitor { comp_op bitor }
comp_op    = "==" | "!=" | "<" | "<=" | ">" | ">="
           | "in" | "not" "in" | "is" | "is" "not"
bitor      = sum { "|" sum }
sum        = term { ("+" | "-") term }
term       = unary { ("*" | "/" | "//" | "%") unary }
unary      = ("-" | "+") unary | "spawn" expr | "await" unary | power
power      = postfix [ "**" unary ]
postfix    = atom { call | index | "." NAME }
call       = "(" [ args ] ")"
args       = arg { "," arg } [ "," ] | expr comp_for
arg        = "*" expr | NAME "=" expr | expr
index      = "[" ( expr | [expr] ":" [expr] [ ":" [expr] ] ) "]"
atom       = NAME | NUMBER | STRING+ | "True" | "False" | "None"
           | "(" expr ")"
           | list | dict
list       = "[" [ litem { "," litem } [ "," ] ] "]"
           | "[" expr comp_for "]"
litem      = "*" expr | expr
dict       = "{" [ ditem { "," ditem } [ "," ] ] "}"
           | "{" expr ":" expr comp_for "}"
ditem      = "**" expr | expr ":" expr
comp_for   = "for" target_list "in" or_expr { "if" or_expr }
```

Precedence table, lowest first:

| Level | Operators | Associativity |
|---|---|---|
| 1 | `\|>` | left |
| 2 | `lambda`, `x if c else y` | right |
| 3 | `or` | left |
| 4 | `and` | left |
| 5 | `not` | prefix |
| 6 | `==` `!=` `<` `<=` `>` `>=` `in` `not in` `is` `is not` | chained |
| 7 | `\|` | left |
| 8 | `+` `-` | left |
| 9 | `*` `/` `//` `%` | left |
| 10 | unary `-` `+`, `spawn`, `await` | prefix |
| 11 | `**` | right; its right operand may be unary, so `2 ** -1` is valid |
| 12 | call, index/slice, `.attr` | left |

Notes:

* `|>` binds most loosely, so `xs |> len < 3` parses as `xs |> (len < 3)`.
  Write `len(xs) < 3` instead.
* `spawn` takes a whole `expr` to its right, pipes included. `spawn a |> b`
  runs `a |> b` in the background.
* Parentheses only group. There are no tuples: write lists, or a bare
  `exprlist` such as `a, b` in an assignment or `return`.
* A comprehension has exactly one `for` clause. A second `for` is rejected
  with `nested comprehension loops are not supported; compose with flatten()
  instead`.
* `f(x for x in xs)` passes a list built by the comprehension as the single
  argument.

## 4. Values and types

Every value has one of the types below. `type(v)` returns the name in the
first column.

| `type()` | Description | Literal or constructor |
|---|---|---|
| `None` | the absence of a value | `None` |
| `bool` | `True` or `False` | `True`, `bool(x)` |
| `int` | signed 64-bit integer | `42`, `int(x)` |
| `float` | IEEE-754 double | `1.5`, `1e3`, `float(x)` |
| `str` | immutable Unicode text | `"..."`, `str(x)` |
| `list` | ordered sequence | `[...]`, `list(x)` |
| `dict` | insertion-ordered map from string keys to values | `{...}`, `dict(...)` |
| `function` | user-defined function or lambda | `def`, `lambda` |
| `builtin` | built-in function or bound method | |
| `tool` | a callable with a JSON schema, offered to models | `tool(...)`, `@tool` |
| `agent` | an LLM agent | `agent(...)` |
| `swarm` | a group of agents | `swarm(...)` |
| `mcp` | a connected MCP server (a toolset) | `mcp(...)` |
| `toolset` | a named collection of tools | `fs(...)` |
| `future` | the eventual result of a spawned task | `spawn expr` |
| `stream` | a lazy sequence of results | `as_completed(...)` |

**Immutability.** No operation modifies a list, dict or string in place.
Operations build new values. Agents are the one stateful value (through
`.chat()`); MCP servers hold a connection.

**Dict keys.** Keys are strings; using any other type as a key is an error.
Iteration order is insertion order, and re-binding a key keeps its original
position.

### 4.1 Truthiness

`None`, `False`, `0`, `0.0`, `""`, `[]` and `{}` are false. All other values
are true.

### 4.2 Equality and identity

* `==` compares structurally: lists element by element, dicts by key set and
  values (ignoring order), and everything else by value. An `int` equals a
  `float` with the same numeric value. Other cross-type comparisons are
  false.
* `is` is value equality for `None`, bools, numbers and strings, and object
  identity for everything else. `[1] is [1]` is `False`.

### 4.3 Ordering

`<`, `<=`, `>` and `>=` are defined between numbers (ints and floats),
between strings (by byte order), and between lists (lexicographically).
Other combinations are errors. Comparisons chain: `a < b < c` means
`a < b and b < c`, and `b` is evaluated once.

### 4.4 Text forms

`str(v)` and `print` use a value's *display* form. `repr(v)` and the `!r`
template conversion use its *repr* form. The two differ only for strings:
display is the raw text, while repr is quoted.

* A string's repr uses double quotes, or single quotes when the string
  contains `"` but no `'`. Inside the quotes, `\\`, `\n`, `\t`, `\r` and the
  chosen quote character are escaped.
* Floats always show a fractional part or exponent (`1.0`, `1e+21`).
  Infinities and NaN print as `inf`, `-inf` and `nan`.
* Lists print as `[a, b]` and dicts as `{"k": v}`, with elements in repr
  form.
* `None`, `True` and `False` print as themselves.
* Functions, tools, agents and other objects print as `<kind name>`.

## 5. Evaluation

### 5.1 Scopes

Name resolution is lexical:

```
builtins  ←  globals  ←  function scope  ←  nested function scope ...
```

* The program's top level is the global scope. It is a child of the builtin
  scope, so a global may shadow a builtin.
* Each call to a function or lambda creates a new scope, whose parent is the
  scope where the function was defined (a closure).
* Comprehensions and template `{for}` loops create a scope for their loop
  variables.
* `if`, `for` and `try` statements do not create a scope. A variable assigned
  in their body is visible afterwards, and so is the name bound by `except`.
* Assignment always binds in the current scope. A function cannot rebind a
  variable of an enclosing scope; assigning creates a local that shadows it.
* Closures capture the enclosing scope by reference. A function sees later
  re-bindings of the globals it uses. `spawn` is the exception (§13.1).

Reading an unbound name is an error: `name 'x' is not defined`.

### 5.2 Return values

Statements, including `if`, `for` and `try`, have no value. A function
returns a value only through `return`; a function that ends without one
returns `None`:

```python
def sign(n):
    if n < 0:
        return -1
    return 1 if n > 0 else 0
```

`return` with no value returns `None`. `return a, b` returns a list. Using
`return` outside a function is an error.

A function body that ends in an expression whose value would be thrown
away, such as `n * 2` or a string, is a syntax error: write `return n * 2`.
This also applies to the last statement of each branch of a final `if` or
`try`. A call, pipe or `spawn` may end a body, since it can be run for its
effects; its value is discarded.

If the last statement of a program is an expression, the REPL and the
playground show its value unless it is `None`.

### 5.3 Evaluation order

Operands are evaluated left to right. Arguments are evaluated left to right
before the call. `and` and `or` short-circuit, and return the operand that
decided the result (as in Python). `x if c else y` evaluates only the taken
branch.

### 5.4 Programs and folders

A program is a folder. Its `.al` files (not those in subfolders) form one
unit: names defined in one file can be used
in any other, whatever the file order, without importing anything.
`alang FOLDER` and `alang FOLDER/FILE.al` both run the whole folder (§16.1).

`load(folder)` adds another folder to the running program the same way. What
it defines becomes global; there are no modules or namespaces. Relative
paths are resolved against the current directory. `load` only takes
folders; passing a file is an error.

The files of a folder run as follows:

1. Every file is parsed first. A syntax error in any file stops the program
   or the load before anything runs.
2. Top-level statements then run in dependency order: a statement runs after
   the statements that define the names it uses, directly or through the
   functions it calls. Statements with no such constraint run in file order
   (files sorted by name), so output order is predictable.
3. Statements that depend on each other in a cycle, such as mutually
   recursive functions, keep their file order.

* Only global names count. Parameters, names assigned inside a function, and
  comprehension or template loop variables are local, so a local that
  shares a global's name doesn't affect the order.
* Define each top-level name in only one file. If a name is defined more
  than once, a statement that uses it refers to the nearest earlier
  definition (or, if there is none, the later ones).
* Files that are already running are skipped, so loading the program's own
  folder, or a folder twice from within itself, does nothing.
* Errors are reported with the file they came from. The playground has no
  files, so `load` is not available there.

## 6. Expressions and operators

### 6.1 Arithmetic

| Expression | Result |
|---|---|
| `int + - * int` | int |
| `int / int` | float, always |
| `a // b` | floor division; int if both are ints, else a floored float |
| `a % b` | modulo with the sign of `b`, as in Python (`-7 % 3 == 2`) |
| `int ** int` | int if the exponent is non-negative, else float |
| mixed int and float | float |
| `-x`, `+x` | negation and identity, for numbers |

Booleans are not accepted in arithmetic; convert explicitly with `int()` or
`float()`.

Division, floor division and modulo by zero raise `division by zero`.

### 6.2 Sequences

| Expression | Result |
|---|---|
| `str + str` | concatenation |
| `list + list` | concatenation |
| `str * int`, `list * int` | repetition (int `* str` too); a count ≤ 0 gives an empty value |
| `a \| b` (dicts) | a new dict with the keys of `a`, then those of `b`, with `b` winning |
| `x in s` | substring test for strings, element test (`==`) for lists, key test for dicts |
| `x not in s` | `not (x in s)` |

### 6.3 Indexing and slicing

* `s[i]` works on strings and lists. A negative `i` counts from the end. An
  index out of range is an error. Strings index by Unicode code point.
* `d[k]` looks up a dict key. A missing key raises `key not found: "k"`.
* `obj["name"]` on an object with attributes (an agent, a toolset, and so on)
  is the same as `obj.name`.
* `s[lo:hi:step]` slices strings and lists with Python semantics: bounds are
  clamped, negative bounds count from the end, and a negative `step` walks
  backwards. A `step` of zero is an error.

### 6.4 Attributes

`x.name` resolves as follows:

* **dict**: one of the methods `get(k, default=None)`, `keys()`, `values()`
  or `items()`, or else the value of key `name`. A missing key is an error.
* **str**: one of the methods `upper`, `lower`, `title`, `capitalize`,
  `strip`, `lstrip`, `rstrip`, `isdigit`, `isalpha`, `isspace`,
  `split([sep])`, `splitlines`, `join(xs)`, `replace(old, new)`,
  `startswith(p)`, `endswith(p)`, `find(sub)` and `count(sub)`. These behave
  as in Python. `strip` family methods accept an optional set of characters.
* **list**: the methods `index(x)` and `count(x)`.
* **function**: `name` (also `__name__`) and `doc` (also `__doc__`).
* **tool, agent, swarm, toolset, mcp, future**: the attributes described in
  their sections.

Accessing any other attribute is an error.

### 6.5 Calls

`f(a, *xs, k=v)` calls `f` with positional arguments (a `*xs` argument is
spread in place) and keyword arguments. Keyword arguments must name
parameters, except where a callee accepts arbitrary keywords (for example
agents and `dict`). Functions, lambdas, builtins, tools, agents and swarms
are callable.

### 6.6 Pipe

`x |> f(args...)` is `f(x, args...)`, and `x |> f` is `f(x)`. The left side
is evaluated first. When the right side is a call, the left value is
prepended to its arguments; otherwise the right side is evaluated and called
with one argument.

```python
docs |> filter(lambda d: d.lang == "en") |> map(summarize) |> join("\n")
```

### 6.7 Literals with spreads

`[1, *xs, 2]` splices any iterable into a list. `{"a": 1, **d}` merges a dict
in place, and later keys win.

### 6.8 Comprehensions

`[e for x in xs if c1 if c2]` evaluates to a list, and
`{k: v for a, b in pairs if c}` to a dict. Loop targets may destructure. The
loop variables are local to the comprehension.

## 7. Functions

### 7.1 Definitions

```python
@decorator
def name(a, b: int, c: str = "x", *rest) -> str:
    """Docstring."""
    body
```

* **Defaults** are evaluated once, when the definition is evaluated. A
  parameter without a default must be supplied.
* **`*rest`** collects any remaining positional arguments into a list.
* **Annotations** have the restricted form `NAME [ "[" ... "]" ] { "|"
  (NAME | "None") }` or a string literal. They are not checked at call
  time. They are used to derive tool schemas (§9.2). A string annotation is
  taken as the parameter's description.
* **The return annotation** after `->` is parsed and ignored.
* **The docstring** is the first statement of the body, when it is a string
  literal. It becomes `f.doc`.
* **Decorators** are applied bottom-up: `@d1 @d2 def f` binds
  `f = d1(d2(f))`.

Calling a function with too many positional arguments, an unknown keyword, a
duplicate argument or a missing required argument is an error.

### 7.2 Lambdas

`lambda a, b=1, *rest: expr` creates an anonymous function whose body is a
single expression. Lambda parameters cannot be annotated. The body extends
as far right as possible (precedence level 2), so
`lambda x: x if x else 0` is one lambda.

### 7.3 Recursion

Functions may call themselves, and each other, through the scope where they
are defined. There is no tail-call optimization. Recursion depth is bounded
by the Go stack.

## 8. Templates

An f-string evaluates to a string built from literal text and tags:

| Tag | Meaning |
|---|---|
| `{expr}` | the display form of `expr` |
| `{expr!r}` | the repr form of `expr` |
| `{for x in xs}` … `{end}` | repeat the body for each element of `xs`; targets may destructure (`{for k, v in d.items()}`) |
| `{if c}` … `{elif c}` … `{else}` … `{end}` | conditional text |
| `{{`, `}}` | a literal `{` or `}` |

* `for`, `if`, `elif`, `else` and `end` are recognized only as the first
  word inside a tag.
* `{for}` and `{if}` blocks nest, and every one must be closed by `{end}`.
* A line that contains only a control tag (`{for}`, `{if}`, `{elif}`,
  `{else}`, `{end}`), possibly with surrounding whitespace, is removed
  together with its newline. Templates can therefore be laid out
  vertically without leaving blank lines.
* Template expressions are full expressions, evaluated in the scope where the
  f-string is evaluated. `{for}` loop variables are local to the loop.
* Because triple-quoted strings are dedented (§2.6), a template may be
  indented with the surrounding code.

```python
prompt = f"""
    Files to review:
    {for f in files}
    - {f.path} ({len(f.lines)} lines)
    {end}
    {if strict}
    Report every issue.
    {end}
    """
```

## 9. Tools

A tool is a callable with a name, a description and a JSON schema for its
input. Agents offer tools to the model. Programs may also call tools
directly.

### 9.1 Creating tools

| Form | Result |
|---|---|
| `@tool` above a `def` | a tool built from the function |
| `@tool("description")` | the same, with an explicit description |
| `@tool(effect="edit")` | the same, with an effect, so agents ask before calling it (§10.4) |
| `tool(fn, name=..., description=..., effect=...)` | a tool from any function, with overrides |

When a plain function, an agent or a swarm appears in an agent's `tools`, it
is converted automatically (§10.3).

Tool attributes are `name`, `description`, `schema` (a dict), `effect`
(`None` or a string, §10.4) and, for configurable built-in tools such as
`bash`, `copy(...)`.

### 9.2 Schema derivation

The schema is derived from the function as follows:

* **Name**: the function name, with characters outside `[A-Za-z0-9_-]`
  replaced by `_`, truncated to 64 characters.
* **Description**: the docstring up to any `Args:` section, or else the
  explicit description.
* **Parameters**: one property per parameter. `*rest` parameters are
  omitted. A parameter is listed in `required` if it has no default.
* **Types**, from the annotation:

  | Annotation | JSON type |
  |---|---|
  | `str` | `string` |
  | `int` | `integer` |
  | `float` | `number` |
  | `bool` | `boolean` |
  | `list`, `list[T]` | `array` (`T` is not checked) |
  | `dict` | `object` |
  | `T \| None`, `T \| U` | the schema of `T` |
  | `any`, or no annotation | no type constraint |
  | a string literal | `string`, with the annotation as the description |

  Any other annotation name is an error when building a tool.

  `string`, `integer`, `number`, `boolean`, `array` and `object` are
  accepted as synonyms.

* **Parameter descriptions**: from a Google-style section in the docstring:

  ```
  Args:
      query: what to look for
      limit: maximum number of results
  ```

### 9.3 Calling tools

When a model calls a tool, its JSON input is converted to Alang values (an
object becomes a dict, an array a list, numbers become int or float, and so
on) and passed as keyword arguments. The result is converted back to text
for the model:

* a string is passed through as is,
* `None` becomes the empty string,
* anything else is encoded as JSON, keeping dict key order.

If the tool raises an error, the error message is returned to the model as an
error result, and the agent continues.

A program calls a tool like a function: `t(a, b)` or `t(a=1)`.

## 10. Agents

### 10.1 Definition

```python
researcher = agent(
    description="Finds facts.",
    model="claude-opus-5",
    instructions="You are a careful researcher.",
    tools=[search],
    max_turns=20,
    max_tokens=16000,
    effort="high",
)
```

Agents, swarms and MCP servers are built by calling their constructor with
settings. Settings may be given in three ways:

* as keyword arguments: `agent(instructions="...", tools=[...])`,
* as one dict: `agent({"instructions": "...", "tools": [...]})`,
* as a dict followed by keywords, which override it:
  `agent(base, instructions="...")`.

A dict makes settings easy to share and compute:
`[agent(base | {"instructions": p}) for p in prompts]`.

**Naming.** When a constructor is called without `name`, the value is
unnamed. The first time an unnamed value is assigned to a single name, it
takes that name: after `researcher = agent(...)`, `researcher.name` is
`"researcher"`. Later assignments (`alias = researcher`) don't rename it. An
unnamed agent is called `agent` until it is assigned; an unnamed swarm is
called by its mode (`pipeline`, `parallel`, …). `a.copy(...)` returns an
unnamed copy that keeps `a`'s name until it is assigned.

The agent settings are:

| Field | Type | Default | Meaning |
|---|---|---|---|
| `name` | str | the variable it is assigned to | the name used in traces and when the agent is a tool |
| `description` | str | `""` | describes the agent when it is delegated to |
| `model` | str | the interpreter's default (§16.3) | model ID: `claude-opus-5`, `gemini-4-hydrogen` or `gemini-4-neon`; or `openai/<model>` for a model the OpenAI-compatible server lists (`OPENAI_BASE_URL`, `OPENAI_API_KEY`; any name if it has no `/models`); others raise an error when the agent runs. Names starting with `gemini-` use Gemini |
| `instructions` | str or function | `""` | what the agent should do; sent as the system prompt (see below) |
| `tools` | tool-like or list | none | see §10.3 |
| `max_turns` | int | `20` | maximum model calls in one run's tool loop |
| `max_tokens` | int | `16000` | maximum output tokens per model call |
| `effort` | str | `""` | `low`, `medium`, `high`, `xhigh` or `max` |
| `permissions` | str | `"ask"` | `ask` to ask before `edit` tool calls, or `bypass` (§10.4) |
| `approver` | function | none | decides tool calls that need approval (§10.4) |

An unknown field is an error. Tools are collected and validated when the
agent is created, so a bad tool or a duplicate tool name fails at definition
time.

If `instructions` is a function, it is called before every run, and its
result (a string, usually a template) becomes the system prompt. If its first
parameter has no default, the function receives the prompt.

### 10.2 Running

`a(*parts, **sections)` runs a task and returns the final text:

* The positional arguments are converted to display form and joined with
  newlines to form the prompt.
* Each keyword argument appends a section:

  ```
  <key>
  value
  </key>
  ```

* Every call starts a new conversation. The model may call tools repeatedly,
  up to `max_turns` model calls. Tool calls requested in a single model turn
  run concurrently.
* An API failure, a refusal or exceeding `max_turns` raises an error.

Agent attributes:

| Attribute | Meaning |
|---|---|
| `name`, `description`, `model`, `instructions`, `tools`, `max_turns`, `max_tokens`, `effort`, `permissions`, `approver` | the fields |
| `run(...)` | the same as calling the agent |
| `chat(...)` | runs the task on top of the agent's conversation and keeps the result: a stateful, multi-turn session |
| `history` | the chat transcript, as a list of `{"role": ..., "content": ...}` |
| `reset()` | clears the chat conversation |
| `copy(**fields)` | returns a new agent with the given fields replaced |

Calls to `chat` on the same agent are serialized.

### 10.3 Tools of an agent

`tools` may be a single value or a list. Lists are flattened. Each element
contributes tools as follows:

| Element | Contributes |
|---|---|
| `None` | nothing |
| `tool` | itself |
| `function` | a tool derived from it (§9.2) |
| `toolset` or `mcp` | all of its tools |
| `agent` or `swarm` | a delegation tool with the agent's name and description and one required parameter, `task: string`; calling it runs the agent on `task` |
| `builtin` | error: wrap the builtin in a `def` |

Two tools with the same name in one agent are an error.

### 10.4 Permissions

Some tool calls change the world, so an agent asks before making them.
Every tool has an effect:

| Effect | Tools |
|---|---|
| none | tools written in Alang (`@tool`, functions) that declare no effect, and agents and swarms used as tools |
| `read` | `fs` tools that read: `read_file`, `list_dir`, `find_files`, `grep`; MCP tools the server marks read-only (`readOnlyHint`) |
| `edit` | `fs` tools that write (`write_file`, `edit_file`), `bash`, and other MCP tools |

A tool written in Alang can declare an effect with `@tool(effect=...)`,
for example a tool that sends email: `@tool(effect="edit")`.

The agent's `permissions` decide which calls need approval:

| Mode | Needs approval |
|---|---|
| `ask` (default) | `edit` calls |
| `bypass` | nothing. Creating such an agent is an error unless the interpreter allows it (the CLI's `--allow-bypass`, §16.1) |

Only calls the model makes are checked. A program calling a tool directly,
as in `bash("ls")`, is not asked: the program's own code is trusted.

A call that needs approval waits while an approver decides. The approver is
the agent's `approver`, or else the host's: the CLI asks on the terminal
(§16.1). If there is neither, the call is denied. The approver is called
with a request dict:

| Key | Value |
|---|---|
| `id` | a random UUID that identifies this request, such as `"3f2b8c1e-9a4d-4e7f-b6a0-1c2d3e4f5a6b"` |
| `agent` | the agent's name |
| `tool` | the tool's name |
| `effect` | the tool's effect |
| `input` | the arguments, as a dict |

It returns `True` to allow the call, `False` to deny it, or a dict
`{"allow": bool, "message": str}` to deny it with a reason. A denied call
does not run; the model gets a failed tool result, `permission denied:
REASON`, and can adapt. If the approver raises an error or returns
anything else, the call is denied and the model sees the error. Each
decision is traced as a `permission` event that carries the request's
`id`.

```python
def review(req):
    if "rm " in req.input.command:
        return {"allow": False, "message": "Don't delete files."}
    return True

fixer = agent(tools=[fs(".", write=True), bash], approver=review)
```

### 10.5 One-shot completions

`llm(prompt, instructions="", model=default)` makes a single model call without
tools and returns the text.

## 11. Swarms

A swarm composes agents (or other swarms, or functions taking one argument)
into one callable. A swarm can be used anywhere an agent can, including as a
tool.

```python
review = swarm(
    description="Reviews code.",
    agents=[a, b, c],          # also accepted: members
    mode="pipeline",           # pipeline | parallel | distribute
    lead=planner,              # distribute mode, optional
    combine=merge,             # parallel and distribute modes, optional
    max_agents=10,             # distribute mode: most subtasks (default 10)
    max_concurrency=3,         # parallel and distribute modes: most members
                               # running at once (default: no limit)
)
```

Settings and naming work as for agents (§10.1).

Calling a swarm with `s(*parts, **sections)` builds the prompt as for agents
and then runs according to `mode`:

| Mode | Behavior |
|---|---|
| `pipeline` (default) | Runs each member in order. The first gets the prompt; each later member gets the previous member's output. Returns the last output. |
| `parallel` | Runs every member concurrently on the same prompt. The result is a dict from member name to output; duplicate names get the suffixes `_1`, `_2`, …. If `combine` is a function, returns `combine(results)`. If it is an agent or swarm, the results are formatted into a prompt as one section per member and passed to it. If any member fails, the others are cancelled and the error is raised. |
| `distribute` | Splits the prompt into at most `max_agents` independent subtasks and runs each on a member, at most `max_concurrency` at once. The result is a list with one dict per subtask, `{"agent": name, "task": subtask, "output": output}`, in the order they were planned. If there is a `combine`, its answer is returned instead; see below. |

In `distribute` mode, the plan comes from `lead`:

* If `lead` is an agent, it runs with an extra `assign(task, agent)` tool
  and a prompt asking it to split the task into self-contained subtasks.
  Each call to `assign` hands one subtask to a member; `agent` is required
  only when there are several members. Calls beyond `max_agents` fail.
* If `lead` is omitted, a default planner agent (named `planner`, using the
  default model) does the same.
* If `lead` is a function, it is called with the prompt and returns a list
  of subtasks: strings, which go to the first member, or dicts with `task`
  and `agent`. Returning more than `max_agents` is an error.

The optional `combine` is a final step, as in `parallel` mode. An agent or
swarm gets a prompt with the original task and one section per subtask
result, and its answer is the swarm's result. A function is called with the
list of results.

If the plan has no subtasks, the first member gets the whole prompt. Each
subtask is a fresh call, so one agent can work on several subtasks at once.
If any subtask fails, the others are cancelled and the error is raised.

```python
researcher = agent(instructions="Research the question. Cite sources.")
team = swarm(
    agents=[researcher],
    mode="distribute",
    max_agents=5,
    max_concurrency=2,
    combine=writer,
)
team("Compare the energy policies of France, Germany and Japan.")
```

Swarm attributes are `name`, `mode`, `agents`, `lead`, `combine`,
`max_agents`, `max_concurrency` and `run`.

## 12. Toolsets: MCP, fs and bash

### 12.1 Toolsets

A toolset is a named collection of tools. It has these attributes:

| Attribute | Meaning |
|---|---|
| `name` | the toolset name |
| `tools` | a list of its tools |
| `only(n1, n2, ...)` | a new toolset with only the named tools; an unknown name is an error |
| `<tool_name>` | the tool itself, so `ts.read_file("x")` calls it |

When looking up a tool by attribute, `_` in the attribute name also matches
`-` in the tool name, so a tool named `read-graph` can be called as
`ts.read_graph()`.

### 12.2 MCP servers

```python
memory = mcp(
    command="npx",                   # stdio transport ...
    args=["-y", "some-server"],
    env={"KEY": "value"},            # added to the inherited environment
    # url="https://host/mcp",        # ... or streamable HTTP
    # headers={"Authorization": "Bearer ..."},
    # oauth=True,                    # log in with OAuth (url only)
    # meta={"key": "value"},         # sent as _meta on every tool call
    description="...",
)
```

Settings and naming work as for agents (§10.1). `mcp(...)` connects at once. Exactly one of `command` and `url` must be given.
The result is a toolset (with `type()` `mcp`) containing the server's
tools, plus a `close()` method.

* MCP tools take keyword arguments, or a single dict argument.
* A tool's structured content is returned as a value (usually a dict) when
  the server provides it; otherwise its text content is returned as a
  string, with non-text content summarized. An agent's model sees a value
  as JSON, as for any tool. An error result raises an error with its text.
* All connections are closed when the interpreter closes.
* `meta` is sent as the MCP `_meta` of every tool call on the connection,
  including calls an agent's model makes, for servers that expect metadata
  there (e.g. `{"openai/subject": "<anonymous id>"}` for guest access).

`oauth=True` (with `url`) logs in with OAuth when the server answers 401:
alang discovers the authorization server, registers itself (dynamic client
registration), opens the login page in a browser (and prints its URL), and
receives the code on `http://localhost:3142/callback`. `oauth` can instead be
a dict with:

* `redirect_uri`: where the browser is sent back. A loopback URI is received
  by a local listener; for any other URI alang asks for the URL the browser
  ended up on to be pasted.
* `client_name`: the name sent at registration (default `"alang"`).
* `client_id`, `client_secret`: an app registered with the authorization
  server beforehand, for servers that do not support dynamic registration
  (GitHub, for one). The app's callback URL must match `redirect_uri`. The
  secret is not saved; it is read from these settings each run.

The token is saved, mode 0600, under the user config directory in
`alang/mcp-tokens/`, in a file named after the server's host and path, and
refreshed when it expires. Delete the file to log in again.

### 12.3 fs

`fs(root=".", write=False)` returns a toolset named `fs`. Every path is
resolved relative to `root` and confined to it: `..`, absolute paths outside
`root`, and symbolic links that lead outside are all rejected. With
`write=True`, `root` is created if it does not exist.

Read tools:

| Tool | Result |
|---|---|
| `read_file(path, start_line=, end_line=)` | file contents, optionally a 1-based inclusive line range. Output is cut off at 256 KiB. Binary files (a NUL byte in the first 8000 bytes) are refused. |
| `list_dir(path=".")` | sorted entry names, one per line; directories end in `/` |
| `find_files(pattern, path=".")` | paths matching a glob on the base name, at most 500; skips `.git` and `node_modules` |
| `grep(pattern, path=".", glob=)` | `path:line: text` for lines matching a regular expression (Go RE2 syntax), at most 200; skips files over 1 MiB and binary files |

Write tools, available only with `write=True`:

| Tool | Result |
|---|---|
| `write_file(path, content)` | creates or replaces a file, creating parent directories |
| `edit_file(path, old_text, new_text, replace_all=False)` | replaces `old_text`. It is an error if `old_text` is not found, or if it occurs more than once and `replace_all` is false. |

### 12.4 bash

`bash` is a built-in tool:

* `bash(command, timeout=)` runs `command` with `bash -c`, with no stdin, and
  returns its combined stdout and stderr.
  * A non-zero exit status appends `\n[exit status N]`.
  * A timeout kills the command's whole process group and appends
    `\n[killed: timed out after D]`.
  * Neither of these raises an error, so a model can react to the failure.
  * Output over 32 KiB keeps only its head and tail.
  * The default timeout is two minutes.
* `bash.copy(cwd=, timeout=)` returns a reconfigured copy. `cwd` must be an
  existing directory, and `timeout` is in seconds. Any other option is an
  error.

bash is not confined to a directory.

## 13. Concurrency

### 13.1 spawn

`spawn expr` starts evaluating `expr` in a new task and immediately returns a
`future`. The task evaluates in a snapshot of the current scope chain (up to
the globals), taken at the moment of the spawn. Re-bindings made after the
spawn are not visible to the task, so spawning inside a loop captures each
iteration's values. Because values are immutable, tasks cannot interfere with
each other's data.

Futures have these attributes:

| Attribute | Meaning |
|---|---|
| `done` | `True` once the task has finished |
| `cancel()` | cancels the task's context |

Tasks are cancelled when the evaluation that started them is cancelled. In
the REPL, a task outlives its line until `:cancel` stops it.

### 13.2 await

`await x` (prefix) or `await(x, timeout=secs)` (call):

* If `x` is a future, waits for it and returns its result, or raises its
  error.
* If `x` is a list or dict, waits for every future nested anywhere inside it,
  and returns the same structure with results in place of futures.
* Any other value is returned unchanged.

If one awaited task fails, the others in the same `await` are cancelled and
the first error is raised. When the timeout expires, the awaited tasks are
cancelled and `await timed out after D` is raised.

### 13.3 Other primitives

| Builtin | Meaning |
|---|---|
| `race(t1, t2, ...)` or `race([...])` | returns the first successful result and cancels the rest. If every task fails, raises `all tasks failed: ...`. |
| `as_completed(tasks)` | returns a `stream` that yields results in completion order. With a dict of tasks, it yields `[key, value]` pairs. The first failure cancels the remaining tasks and is raised from the iteration. |
| `pmap(xs, f, limit=0)` | `map` with up to `limit` concurrent calls (0 means no limit). Results keep the input order. The first failure cancels the rest. |

The tasks given to `race` and `as_completed` may be futures, or functions
taking no arguments, which are spawned.

Streams can be iterated with `for` or comprehensions, or collected with
`list()`. A stream can be consumed only once.

Output from `print` is serialized across tasks, so lines are not interleaved.

## 14. Errors

Every runtime error is a single kind of error with a message. An error stops
the program unless a `try` statement catches it.

* `error(*parts)` raises an error whose message is the parts in display form,
  joined with spaces.
* `assert(cond, msg="")` raises `assertion failed[: msg]` if `cond` is false.

```python
def load_config(text):
    try:
        return parse_json(text)
    except e:
        print("bad config:", e)
        return {}
```

* `try` runs its block. If the block finishes, the `except` block is
  skipped.
* If an error is raised anywhere in the block, including inside functions,
  agents and tasks it calls, the rest of the block is skipped and the `except`
  block runs.
* `except name:` binds the error message (a string, without the position) to
  `name` in the current scope. A bare `except:` binds nothing.
* An error raised in the `except` block propagates as usual. To add context
  and raise again, call `error(...)` there: `error("loading config:", e)`.
* Cancellation of the running code (Ctrl-C, `:cancel`, or a failed sibling
  task), `exit()` and `return` are not errors and pass through `try`
  uncaught. A timeout from `await(x, timeout=...)` is an ordinary error and
  can be caught.

In script mode, errors are reported on stderr as `error: FILE: line L:C:
message`, and the process exits with status 1.

`exit(code=0)` ends the program (or the REPL) with the given status.

## 15. Builtins reference

Arguments in brackets are optional. "Iterable" means a list, string (by
character), dict (by key) or stream.

### Output and conversion

| Builtin | Meaning |
|---|---|
| `print(*xs, sep=" ", end="\n")` | writes the display forms of `xs`; returns `None` |
| `repr(x)` | the repr form |
| `str(x)` | the display form |
| `int(x)` | from a number (truncating), bool or numeric string |
| `float(x)` | from a number, bool or numeric string |
| `bool(x)` | truthiness |
| `type(x)` | the type name (§4) |
| `len(x)` | the length of a string (in code points), list or dict |
| `list(x)` | a list from an iterable |
| `dict(x)`, `dict(pairs)`, `dict(**kw)` | a copy of a dict, a dict from `[k, v]` pairs, or from keywords |

### Sequences

| Builtin | Meaning |
|---|---|
| `range([start,] stop[, step])` | a list of ints |
| `map(xs, f)` / `map(f, xs)` | `[f(x) for x in xs]` |
| `filter(xs, f)` / `filter(f, xs)` | the elements for which `f` is truthy |
| `reduce(xs, f[, init])` / `reduce(f, xs[, init])` | a left fold |
| `pmap(xs, f, limit=0)` | parallel map (§13.3) |
| `sum(xs[, start])` | the sum of numbers |
| `min(...)`, `max(...)` | of several arguments or one iterable; `key=` |
| `sorted(xs, key=None, reverse=False)` | a stable sorted list |
| `enumerate(xs, start=0)` | `[[i, x], ...]` |
| `zip(*xss)` | lists of corresponding elements, stopping at the shortest |
| `any(xs)`, `all(xs)` | truthiness tests |
| `flatten(xss)` | concatenates one level of nested lists |
| `join(xs, sep="")` | joins display forms |
| `split(s[, sep])` | splits on `sep`, or on whitespace |
| `partial(f, *args, **kw)` | a function with leading arguments bound |

### Dicts

| Builtin | Meaning |
|---|---|
| `keys(d)`, `values(d)`, `items(d)` | lists; `items` yields `[k, v]` pairs |
| `get(c, k, default=None)` | a dict key or list index, or `default` if absent |

### Numbers

| Builtin | Meaning |
|---|---|
| `abs(x)` | absolute value |
| `round(x[, digits])` | rounds half to even; returns an int without `digits`, or a float with `digits` |

### Data and I/O

| Builtin | Meaning |
|---|---|
| `json(x, indent=0)` | JSON text, keeping dict key order; compact unless `indent` > 0 |
| `parse_json(s)` | parses JSON, tolerating surrounding Markdown code fences |
| `read(path)` | a file's contents as a string |
| `write(path, text)` | writes a file; returns `None` |
| `env(name[, default])` | an environment variable, or `default` (or `None`) |
| `now([layout])` | the local time, formatted with a Go time layout (default RFC 3339) |
| `sleep(secs)` | pauses; cancellable |
| `input([prompt])` | reads a line from stdin |
| `load(folder)` | evaluates every `.al` file in a folder, as one unit, in the global scope (§5.4); returns `None` |

Unlike `fs`, `read` and `write` are not confined to a directory, and they are
not tools.

### Control

`error`, `assert` and `exit` (§14).

### Agents and concurrency

`tool`, `agent`, `swarm`, `mcp`, `fs`, `bash`, `llm` (§9–§12), and `await`, `race`,
`as_completed`, `pmap` (§13).

## 16. Programs, the REPL and the environment

### 16.1 Script mode

`alang FOLDER` runs the program in a folder: every `.al` file in it, as one
unit (§5.4). `alang FILE.al` runs the folder that contains the file. It
exits with status 0 on
success, 1 on an error, or the code given to `exit()`. MCP connections and
background tasks are closed on exit.

When an agent without its own approver makes a tool call that needs
approval (§10.4), the CLI shows the request and asks `[y]es, [n]o, [a]lways`.
`a` allows that tool for that agent for the rest of the session. Requests
from concurrent agents are asked one at a time. When standard input is not a
terminal, such calls are denied.

`--allow-bypass` lets agents use `permissions="bypass"`. The flag is given
by the person running the program, so a program cannot turn off approval by
itself.

### 16.2 REPL

`alang` with no arguments starts an interactive session:

* Each input is evaluated in one persistent global scope, and a non-`None`
  result is printed in repr form.
* A line ending in `:`, or an unclosed bracket, starts a multi-line input,
  which ends at a blank line.
* Ctrl-C cancels the evaluation in progress. Ctrl-D or `exit()` leaves the
  REPL.
* Agents' tool calls are traced to stderr.

REPL commands:

| Command | Meaning |
|---|---|
| `:help` | show help |
| `:env` | list the global bindings |
| `:load FILE` | evaluate a file into the session |
| `:trace on\|off` | toggle tracing of tool calls |
| `:cancel` | cancel all background tasks |
| `:quit` | leave the REPL |

### 16.3 Environment variables

| Variable | Meaning |
|---|---|
| `ANTHROPIC_API_KEY` | credentials for Claude models |
| `GEMINI_API_KEY` | credentials for Gemini models (`gemini-*`) |
| `OPENAI_API_KEY` | credentials for OpenAI-compatible models (`openai/*`) |
| `OPENAI_BASE_URL` | the OpenAI-compatible server, default `https://api.openai.com/v1` |
| `ALANG_MODEL` | the default model for agents and `llm()`, one of the allowed models (§10). Otherwise the first provider with credentials set: `claude-opus-5` (`ANTHROPIC_API_KEY`), `gemini-4-hydrogen` (`GEMINI_API_KEY`, `GOOGLE_API_KEY`), the first model the OpenAI-compatible server lists (`OPENAI_BASE_URL`, `OPENAI_API_KEY`), else `claude-opus-5` |
