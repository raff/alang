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
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCPServer is a connection to a Model Context Protocol server. Its tools
// are exposed as alang tools: server.tool_name(arg=...) calls one directly,
// and passing the server in an agent's tools gives the agent all of them.
type MCPServer struct {
	*Toolset
	session *mcp.ClientSession
	named   atomic.Bool
	meta    mcp.Meta // sent as _meta on every tool call
}

func (s *MCPServer) autoName(name string) {
	if s.named.CompareAndSwap(false, true) {
		s.Name = name
	}
}

func (s *MCPServer) String() string {
	return fmt.Sprintf("<mcp %s: %d tools>", s.Name, len(s.tools))
}

func (s *MCPServer) Close() error { return s.session.Close() }

// connectMCP starts (command=...) or connects to (url=...) an MCP server.
func (in *Interp) connectMCP(ctx context.Context, kw *Dict) (*MCPServer, error) {
	if kw == nil {
		return nil, fmt.Errorf("mcp: expected command=... or url=...")
	}
	name, named := "mcp", false
	var command, url string
	var args []string
	var env []string
	headers := map[string]string{}
	var oauth *mcpOAuth
	var meta mcp.Meta
	for _, k := range kw.keys {
		v := kw.m[k]
		var err error
		switch k {
		case "name":
			name, err = asString(v, k)
			named = true
		case "command":
			command, err = asString(v, k)
		case "url":
			url, err = asString(v, k)
		case "args":
			l, ok := v.(*List)
			if !ok {
				return nil, fmt.Errorf("mcp: args must be a list")
			}
			for _, a := range l.Elems {
				args = append(args, Str(a))
			}
		case "env":
			d, ok := v.(*Dict)
			if !ok {
				return nil, fmt.Errorf("mcp: env must be a dict")
			}
			for _, ek := range d.keys {
				env = append(env, ek+"="+Str(d.m[ek]))
			}
		case "headers":
			d, ok := v.(*Dict)
			if !ok {
				return nil, fmt.Errorf("mcp: headers must be a dict")
			}
			for _, hk := range d.keys {
				headers[hk] = Str(d.m[hk])
			}
		case "oauth":
			oauth, err = parseOAuth(v)
		case "meta":
			d, ok := v.(*Dict)
			if !ok {
				return nil, fmt.Errorf("mcp: meta must be a dict")
			}
			meta, _ = ToJSON(d).(map[string]any)
		case "description":
		default:
			return nil, fmt.Errorf("mcp: unknown field %q", k)
		}
		if err != nil {
			return nil, fmt.Errorf("mcp: %v", err)
		}
	}

	var transport mcp.Transport
	switch {
	case command != "" && url != "":
		return nil, fmt.Errorf("mcp %s: use either command or url, not both", name)
	case command != "" && oauth != nil:
		return nil, fmt.Errorf("mcp %s: oauth needs url, not command", name)
	case command != "":
		cmd := exec.Command(command, args...)
		cmd.Env = append(os.Environ(), env...)
		cmd.Stderr = nil // keep server logs out of the REPL
		transport = &mcp.CommandTransport{Command: cmd}
	case url != "":
		t := &mcp.StreamableClientTransport{Endpoint: url}
		if len(headers) > 0 {
			t.HTTPClient = headerClient(headers)
		}
		if oauth != nil {
			h, err := newOAuthHandler(url, oauth, in.Err)
			if err != nil {
				return nil, fmt.Errorf("mcp %s: %w", name, err)
			}
			t.OAuthHandler = h
		}
		transport = t
	default:
		return nil, fmt.Errorf("mcp %s: expected command=... or url=...", name)
	}

	s, err := in.connectTransport(ctx, name, transport)
	if err != nil {
		return nil, err
	}
	s.named.Store(named)
	s.meta = meta
	return s, nil
}

func (in *Interp) connectTransport(ctx context.Context, name string, transport mcp.Transport) (*MCPServer, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "alang", Version: Version}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("mcp %s: connect: %w", name, err)
	}
	s := &MCPServer{Toolset: newToolset(name), session: session}
	for t, err := range session.Tools(ctx, nil) {
		if err != nil {
			session.Close()
			return nil, fmt.Errorf("mcp %s: listing tools: %w", name, err)
		}
		s.addTool(t)
	}
	in.addCloser(s)
	return s, nil
}

func (s *MCPServer) addTool(t *mcp.Tool) {
	schema, _ := roundTrip(t.InputSchema).(map[string]any)
	if schema == nil {
		schema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	toolName := t.Name
	tool := &Tool{
		Name:        sanitizeToolName(t.Name),
		Description: t.Description,
		Schema:      schema,
		Effect:      EffectEdit,
	}
	if t.Annotations != nil && t.Annotations.ReadOnlyHint {
		tool.Effect = EffectRead
	}
	tool.Fn = &Builtin{Name: s.Name + "." + t.Name, Fn: func(ctx context.Context, args []Value, kw *Dict) (Value, error) {
		input := map[string]any{}
		switch {
		case len(args) == 1 && kw == nil:
			d, ok := args[0].(*Dict)
			if !ok {
				return nil, fmt.Errorf("%s: pass arguments as keywords or a single dict", toolName)
			}
			input = ToJSON(d).(map[string]any)
		case len(args) > 0:
			return nil, fmt.Errorf("%s: pass arguments as keywords or a single dict", toolName)
		case kw != nil:
			input = ToJSON(kw).(map[string]any)
		}
		res, err := s.session.CallTool(ctx, &mcp.CallToolParams{Meta: s.meta, Name: toolName, Arguments: input})
		if err != nil {
			return nil, err
		}
		if res.IsError {
			return nil, fmt.Errorf("%s", contentText(res))
		}
		// Structured content is the tool's result as data; the text is then
		// usually a summary or a copy of it.
		if res.StructuredContent != nil {
			return FromJSON(roundTrip(res.StructuredContent)), nil
		}
		return contentText(res), nil
	}}
	s.add(tool, t.Name)
}

func contentText(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			parts = append(parts, c.Text)
		case *mcp.ImageContent:
			parts = append(parts, fmt.Sprintf("[image %s, %d bytes]", c.MIMEType, len(c.Data)))
		case *mcp.EmbeddedResource:
			if c.Resource != nil {
				parts = append(parts, c.Resource.Text)
			}
		default:
			b, _ := json.Marshal(c)
			parts = append(parts, string(b))
		}
	}
	if len(parts) == 0 && res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent)
		return string(b)
	}
	return strings.Join(parts, "\n")
}

func (s *MCPServer) Attr(name string) (Value, bool) {
	if name == "close" {
		return &Builtin{Name: s.Name + ".close", Fn: func(context.Context, []Value, *Dict) (Value, error) {
			return nil, s.Close()
		}}, true
	}
	return s.Toolset.Attr(name)
}
