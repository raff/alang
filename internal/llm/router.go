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
	"fmt"
	"slices"
	"strings"
)

// Router dispatches each request to a provider chosen by model name
// prefix, so agents in one program can mix model families.
type Router struct {
	Default Provider
	routes  []route
	allowed []string
}

type route struct {
	prefix   string
	provider Provider
}

// NewRouter returns a router that sends unmatched models to def.
func NewRouter(def Provider) *Router { return &Router{Default: def} }

// Route sends models starting with prefix to p. The longest matching
// prefix wins.
func (r *Router) Route(prefix string, p Provider) *Router {
	r.routes = append(r.routes, route{prefix, p})
	return r
}

// Only restricts the router to the given models. Requests for any other
// model fail without reaching a provider. An entry ending in "/" allows
// every model with that prefix. An empty model is always allowed; it leaves
// the choice to the default provider.
func (r *Router) Only(models ...string) *Router {
	r.allowed = models
	return r
}

func (r *Router) Run(ctx context.Context, req Request) (*Result, error) {
	if r.allowed != nil && req.Model != "" && !slices.ContainsFunc(r.allowed, func(m string) bool {
		return m == req.Model || strings.HasSuffix(m, "/") && strings.HasPrefix(req.Model, m)
	}) {
		return nil, fmt.Errorf("model %q is not allowed; use one of %s", req.Model, strings.Join(r.allowed, ", "))
	}
	p, best := r.Default, -1
	for _, rt := range r.routes {
		if strings.HasPrefix(req.Model, rt.prefix) && len(rt.prefix) > best {
			p, best = rt.provider, len(rt.prefix)
		}
	}
	return p.Run(ctx, req)
}
