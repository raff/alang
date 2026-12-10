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
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

// mcpOAuth configures the OAuth login (authorization code + PKCE, with
// dynamic client registration) for an MCP server.
type mcpOAuth struct {
	// redirectURI is where the authorization server sends the browser back.
	// A loopback URI (http://localhost:PORT/path) is received by a local
	// listener; any other URI (one whitelisted by the server, say) has to be
	// pasted back.
	redirectURI string
	// clientName is sent at registration (default "alang"). Some servers
	// only register client names they know.
	clientName string
	// clientID and clientSecret identify an app registered with the
	// authorization server beforehand, for servers that do not support
	// dynamic registration. The secret is never saved to disk.
	clientID, clientSecret string
}

const defaultRedirectURI = "http://localhost:3142/callback"

// parseOAuth reads mcp(oauth=...): True, or a dict with redirect_uri,
// client_name, client_id and client_secret. False and None turn it off.
func parseOAuth(v Value) (*mcpOAuth, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case bool:
		if !v {
			return nil, nil
		}
		return &mcpOAuth{}, nil
	case *Dict:
		o := &mcpOAuth{}
		for _, k := range v.keys {
			s, err := asString(v.m[k], "oauth."+k)
			if err != nil {
				return nil, err
			}
			switch k {
			case "redirect_uri":
				o.redirectURI = s
			case "client_name":
				o.clientName = s
			case "client_id":
				o.clientID = s
			case "client_secret":
				o.clientSecret = s
			default:
				return nil, fmt.Errorf("oauth: unknown field %q", k)
			}
		}
		if o.clientSecret != "" && o.clientID == "" {
			return nil, fmt.Errorf("oauth: client_secret needs client_id")
		}
		return o, nil
	}
	return nil, fmt.Errorf("oauth must be True or a dict")
}

// newOAuthHandler returns the handler the transport runs when the server
// answers 401: it discovers the authorization server, registers alang
// (unless cfg names a registered client), opens the login page and exchanges the code for a token. The token is
// saved per server URL (see tokenStore), so later runs reuse it and refresh
// it without logging in again. Messages go to out.
func newOAuthHandler(endpoint string, cfg *mcpOAuth, out io.Writer) (auth.OAuthHandler, error) {
	redirect := cfg.redirectURI
	if redirect == "" {
		redirect = defaultRedirectURI
	}
	clientName := cfg.clientName
	if clientName == "" {
		clientName = "alang"
	}

	client := &http.Client{}
	store := tokenStore{path: tokenPath(endpoint), clientID: cfg.clientID, clientSecret: cfg.clientSecret}

	var preregistered *oauthex.ClientCredentials
	if cfg.clientID != "" {
		preregistered = &oauthex.ClientCredentials{ClientID: cfg.clientID}
		if cfg.clientSecret != "" {
			preregistered.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: cfg.clientSecret}
		}
	}

	return auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		PreregisteredClient: preregistered,
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				ClientName:              clientName,
				RedirectURIs:            []string{redirect},
				GrantTypes:              []string{"authorization_code", "refresh_token"},
				ResponseTypes:           []string{"code"},
				TokenEndpointAuthMethod: "none", // public client, PKCE
			},
		},
		RedirectURL:              redirect,
		AuthorizationCodeFetcher: authorizationCodeFetcher(redirect, out),
		Client:                   client,
		InitialTokenSource:       store.load(client),
		NewTokenSource: func(ctx context.Context, c *oauth2.Config, t *oauth2.Token) (oauth2.TokenSource, error) {
			return store.source(ctx, c, t), nil
		},
	})
}

// authorizationCodeFetcher opens the login page and returns the code the
// authorization server sends back to redirect.
func authorizationCodeFetcher(redirect string, out io.Writer) auth.AuthorizationCodeFetcher {
	return func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		u, err := url.Parse(redirect)
		if err != nil {
			return nil, fmt.Errorf("redirect_uri: %w", err)
		}

		if isLoopback(u) {
			ln, err := net.Listen("tcp", u.Host)
			if err != nil {
				return nil, fmt.Errorf("redirect_uri: %w", err)
			}
			fmt.Fprintf(out, "mcp: log in at %s\n", args.URL)
			openBrowser(args.URL)
			return receiveCode(ctx, ln, u.Path)
		}

		fmt.Fprintf(out, "mcp: log in at %s\n", args.URL)
		openBrowser(args.URL)
		fmt.Fprint(out, "mcp: after logging in, paste the URL your browser was redirected to: ")
		line, err := ReadLine()
		if err != nil {
			return nil, fmt.Errorf("reading redirect URL: %w", err)
		}
		pasted, err := url.Parse(strings.TrimSpace(line))
		if err != nil {
			return nil, fmt.Errorf("redirect URL: %w", err)
		}
		return resultFrom(pasted.Query())
	}
}

func isLoopback(u *url.URL) bool {
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// receiveCode serves the redirect on ln until the browser arrives at path.
func receiveCode(ctx context.Context, ln net.Listener, path string) (*auth.AuthorizationResult, error) {
	if path == "" {
		path = "/"
	}

	results := make(chan url.Values, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		select {
		case results <- r.URL.Query():
		default: // already have one
		}
		fmt.Fprintln(w, "alang: login complete, you can close this window.")
	})}
	go srv.Serve(ln)
	defer srv.Close()

	select {
	case q := <-results:
		return resultFrom(q)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// resultFrom reads the authorization response from the redirect's query.
func resultFrom(q url.Values) (*auth.AuthorizationResult, error) {
	if e := q.Get("error"); e != "" {
		return nil, fmt.Errorf("authorization failed: %s %s", e, q.Get("error_description"))
	}
	if q.Get("code") == "" {
		return nil, errors.New("authorization failed: no code in the redirect")
	}
	return &auth.AuthorizationResult{Code: q.Get("code"), State: q.Get("state"), Iss: q.Get("iss")}, nil
}

// openBrowser tries to open url; the URL is also printed, so failure is fine.
func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	default:
		return
	}
	cmd.Start()
}

var unsafeFileChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// tokenPath is where the OAuth token for the MCP server at endpoint is
// saved, or "" when there is no config directory. It is keyed by host and
// path, since a server's name is often given only after it connects.
func tokenPath(endpoint string) string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	key := endpoint
	if u, err := url.Parse(endpoint); err == nil && u.Host != "" {
		key = u.Host + u.Path
	}
	key = strings.Trim(unsafeFileChars.ReplaceAllString(key, "_"), "_.")
	return filepath.Join(dir, "alang", "mcp-tokens", key+".json")
}

// savedToken is the token plus what is needed to refresh it without
// rediscovering and re-registering.
type savedToken struct {
	ClientID  string           `json:"client_id"`
	TokenURL  string           `json:"token_url"`
	AuthStyle oauth2.AuthStyle `json:"auth_style"`
	Token     *oauth2.Token    `json:"token"`
}

// tokenStore saves an MCP server's OAuth token to a file (mode 0600) every
// time it changes, and loads it on the next run.
type tokenStore struct {
	path string
	// clientID and clientSecret are the configured registered client, if
	// any: the secret is added back to a saved token for that client, so
	// it can be refreshed.
	clientID, clientSecret string
}

// load returns a token source for the saved token, or nil (log in) if
// there is none.
func (s tokenStore) load(client *http.Client) oauth2.TokenSource {
	if s.path == "" {
		return nil
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return nil
	}
	var saved savedToken
	if json.Unmarshal(data, &saved) != nil || saved.Token == nil {
		return nil
	}
	cfg := &oauth2.Config{ClientID: saved.ClientID, Endpoint: oauth2.Endpoint{TokenURL: saved.TokenURL, AuthStyle: saved.AuthStyle}}
	if s.clientID != "" && s.clientID == saved.ClientID {
		cfg.ClientSecret = s.clientSecret
	}
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, client)
	return s.source(ctx, cfg, saved.Token)
}

// source returns a token source for t that refreshes it (when it has a
// refresh token) and saves every new token.
func (s tokenStore) source(ctx context.Context, cfg *oauth2.Config, t *oauth2.Token) oauth2.TokenSource {
	var ts oauth2.TokenSource = oauth2.StaticTokenSource(t)
	if t.RefreshToken != "" {
		ts = cfg.TokenSource(ctx, t)
	}
	st := &savingSource{ts: ts, store: s, clientID: cfg.ClientID, tokenURL: cfg.Endpoint.TokenURL, authStyle: cfg.Endpoint.AuthStyle}
	st.save(t)
	return st
}

type savingSource struct {
	ts                 oauth2.TokenSource
	store              tokenStore
	clientID, tokenURL string
	authStyle          oauth2.AuthStyle

	mu   sync.Mutex
	last string // access token last saved
}

func (s *savingSource) Token() (*oauth2.Token, error) {
	t, err := s.ts.Token()
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) {
			// The refresh was refused (expired or revoked refresh token):
			// forget the token and report invalid_grant, so the transport
			// sends the request without one and the server's 401 starts a
			// new login.
			os.Remove(s.store.path)
			re.ErrorCode = "invalid_grant"
		}
		return nil, err
	}
	s.save(t)
	return t, nil
}

func (s *savingSource) save(t *oauth2.Token) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store.path == "" || t.AccessToken == s.last {
		return
	}
	data, err := json.Marshal(savedToken{ClientID: s.clientID, TokenURL: s.tokenURL, AuthStyle: s.authStyle, Token: t})
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(s.store.path), 0o700) != nil {
		return
	}
	if os.WriteFile(s.store.path, data, 0o600) == nil {
		s.last = t.AccessToken
	}
}
