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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
)

func TestTokenStore(t *testing.T) {
	refused := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if refused || r.Form.Get("refresh_token") != "r1" || r.Form.Get("client_id") != "cid" {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":"invalid_request"}`)
			return
		}
		fmt.Fprint(w, `{"access_token":"a2","token_type":"bearer","refresh_token":"r1","expires_in":3600}`)
	}))
	defer srv.Close()

	store := tokenStore{path: filepath.Join(t.TempDir(), "tok", "x.json")}
	cfg := &oauth2.Config{ClientID: "cid", Endpoint: oauth2.Endpoint{TokenURL: srv.URL, AuthStyle: oauth2.AuthStyleInParams}}
	expired := &oauth2.Token{AccessToken: "a1", RefreshToken: "r1", Expiry: time.Now().Add(-time.Hour)}
	store.source(t.Context(), cfg, expired) // saves a1

	if fi, err := os.Stat(store.path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("saved file: %v %v", fi, err)
	}

	// A new run loads the expired token, refreshes it and saves the new one.
	tok, err := store.load(http.DefaultClient).Token()
	if err != nil || tok.AccessToken != "a2" {
		t.Fatalf("refresh: %v %v", tok, err)
	}
	if tok, _ := store.load(http.DefaultClient).Token(); tok.AccessToken != "a2" {
		t.Fatalf("not saved: %v", tok)
	}

	// A refused refresh forgets the token and reports invalid_grant.
	os.WriteFile(store.path, []byte(`{"client_id":"cid","token_url":"`+srv.URL+`","auth_style":1,"token":{"access_token":"a1","refresh_token":"r1","expiry":"2000-01-01T00:00:00Z"}}`), 0o600)
	refused = true
	_, err = store.load(http.DefaultClient).Token()
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) || re.ErrorCode != "invalid_grant" {
		t.Fatalf("want invalid_grant, got %v", err)
	}
	if _, err := os.Stat(store.path); !os.IsNotExist(err) {
		t.Fatalf("token not removed: %v", err)
	}
	if store.load(http.DefaultClient) != nil {
		t.Fatal("load after removal should be nil")
	}
}

// TestTokenStoreSecret refreshes a saved token for a registered client,
// adding back the configured secret, which is never written to the file.
func TestTokenStoreSecret(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if r.Form.Get("client_id") != "cid" || r.Form.Get("client_secret") != "shh" {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":"invalid_client"}`)
			return
		}
		fmt.Fprint(w, `{"access_token":"a2","token_type":"bearer","refresh_token":"r2","expires_in":3600}`)
	}))
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "x.json")
	cfg := &oauth2.Config{ClientID: "cid", ClientSecret: "shh", Endpoint: oauth2.Endpoint{TokenURL: srv.URL, AuthStyle: oauth2.AuthStyleInParams}}
	expired := &oauth2.Token{AccessToken: "a1", RefreshToken: "r1", Expiry: time.Now().Add(-time.Hour)}
	tokenStore{path: path}.source(t.Context(), cfg, expired)
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "shh") {
		t.Fatalf("secret saved: %s", data)
	}

	store := tokenStore{path: path, clientID: "cid", clientSecret: "shh"}
	if tok, err := store.load(http.DefaultClient).Token(); err != nil || tok.AccessToken != "a2" {
		t.Fatalf("refresh: %v %v", tok, err)
	}
}

func TestTokenPath(t *testing.T) {
	p := tokenPath("https://example.com:8443/v1/mcp?x=1")
	if p != "" && filepath.Base(p) != "example.com_8443_v1_mcp.json" {
		t.Errorf("tokenPath = %q", p)
	}
}

func TestParseOAuth(t *testing.T) {
	in := New(nil)
	defer in.Close()
	for _, src := range []string{`mcp(command="x", oauth=True)`, `mcp(url="http://x", oauth={"bogus": "1"})`, `mcp(url="http://x", oauth=1)`, `mcp(url="http://x", oauth={"client_secret": "s"})`} {
		if _, err := in.Eval(context.Background(), src); err == nil {
			t.Errorf("%s: want error", src)
		}
	}
}

// TestMCPOAuthSavedToken connects to a server that requires a bearer token,
// using a token saved by an earlier login.
func TestMCPOAuthSavedToken(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "ping"},
		func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
		})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	path := tokenPath(srv.URL + "/mcp")
	if path == "" {
		t.Skip("no config dir")
	}
	store := tokenStore{path: path}
	store.source(t.Context(), &oauth2.Config{}, &oauth2.Token{AccessToken: "secret", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)})

	in := New(nil)
	defer in.Close()
	var errs strings.Builder
	in.Err = &errs
	v, err := in.Eval(context.Background(), `mcp(url="`+srv.URL+`/mcp", oauth=True).ping()`)
	if err != nil || v != "pong" {
		t.Fatalf("got %v, %v (stderr %q)", v, err, errs.String())
	}
}
