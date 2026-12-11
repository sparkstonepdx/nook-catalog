package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// provider is the only Git service: the CMS sends it as ?provider= and expects it in the popup's messages.
const provider = "github"

var csrfCookieRE = regexp.MustCompile(`\bcsrf-token=` + provider + `_([0-9a-f]{32})\b`)

type config struct {
	ClientID, ClientSecret string
	Host                   string   // GITHUB_HOSTNAME: github.com, or a GitHub Enterprise Server
	AllowWorkflow          bool     // GITHUB_ALLOW_WORKFLOW_SCOPE: a site may ask for the workflow scope
	Domains                []string // ALLOWED_DOMAINS as anchored patterns; the same ones run in the popup
}

type server struct {
	cfg    config
	github string // https://HOST, or a test server
	client *http.Client
}

func newServer(cfg config) *server {
	return &server{cfg: cfg, github: "https://" + cfg.Host, client: &http.Client{Timeout: 15 * time.Second}}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case r.Method == "GET" && (p == "/auth" || p == "/oauth/authorize"):
		s.auth(w, r)
	case r.Method == "GET" && (p == "/callback" || p == "/oauth/redirect"):
		s.callback(w, r)
	case (p == "/auth" || p == "/oauth/access_token") && r.Method == "OPTIONS":
		if h := s.cors(r); h != nil {
			setHeaders(w, h)
		}
		w.WriteHeader(204)
	case (p == "/auth" || p == "/oauth/access_token") && r.Method == "POST":
		s.refresh(w, r)
	case r.Method == "GET" && p == "/health":
		w.Header().Set("Cache-Control", "no-store")
		io.WriteString(w, "ok\n")
	case r.Method == "GET" && p == "/":
		s.home(w, r)
	default:
		http.NotFound(w, r)
	}
}

// Scopes, for an OAuth app (a GitHub App ignores them): what's asked for when a site asks for none, and what a
// site may narrow it to. Anyone can reach /auth, and a token keeps the scope it was first given, so a request is
// only taken from this list; anything else gets the default.
var (
	defaultScope  = "repo,user"
	allowedScopes = []string{"repo", "public_repo", "user", "read:user", "user:email"}
)

func (s *server) scope(requested string) string {
	scopes := strings.FieldsFunc(requested, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' })
	if !s.cfg.AllowWorkflow && slices.Contains(scopes, "workflow") {
		log.Print(`ignoring the "workflow" scope: set GITHUB_ALLOW_WORKFLOW_SCOPE=true to allow it (a GitHub App grants the Workflows permission instead)`)
		scopes = slices.DeleteFunc(scopes, func(sc string) bool { return sc == "workflow" })
	}
	if len(scopes) == 0 {
		return defaultScope
	}
	for _, sc := range scopes {
		if !slices.Contains(allowedScopes, sc) && !(s.cfg.AllowWorkflow && sc == "workflow") {
			log.Printf("ignoring the unsupported %q scope; asking for %q", requested, defaultScope)
			return defaultScope
		}
	}
	return strings.Join(scopes, ",")
}

// domainPatterns turns ALLOWED_DOMAINS (hostnames, comma-separated, * for any part) into anchored patterns that
// read the same in Go and in the popup's JavaScript.
func domainPatterns(allowed string) []string {
	var out []string
	for _, d := range strings.Split(allowed, ",") {
		if d = strings.TrimSpace(d); d != "" {
			out = append(out, "^"+strings.ReplaceAll(regexp.QuoteMeta(d), `\*`, ".+")+"$")
		}
	}
	return out
}

func allowedHost(host string, patterns []string) bool {
	for _, p := range patterns {
		if regexp.MustCompile(p).MatchString(host) {
			return true
		}
	}
	return false
}

var errorMessages = map[string]string{
	"UNSUPPORTED_BACKEND":      "Your Git backend is not supported by the authenticator.",
	"UNSUPPORTED_DOMAIN":       "Your domain is not allowed to use the authenticator.",
	"MISCONFIGURED_CLIENT":     "GitHub App client ID or secret is not configured.",
	"AUTH_CODE_REQUEST_FAILED": "Failed to receive an authorization code. Please try again later.",
	"CSRF_DETECTED":            "Potential CSRF attack detected. Authentication flow aborted.",
	"TOKEN_REQUEST_FAILED":     "Failed to request an access token. Please try again later.",
	"MALFORMED_RESPONSE":       "Server responded with malformed data. Please try again later.",
}

func (s *server) configured() bool { return s.cfg.ClientID != "" && s.cfg.ClientSecret != "" }

// auth starts a sign-in: it checks the site and sends the popup to GitHub with a CSRF token in a cookie.
func (s *server) auth(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if p := q.Get("provider"); p != provider {
		// echo a plausible backend name so the CMS shows the error instead of waiting
		if !regexp.MustCompile(`^[a-z-]+$`).MatchString(p) {
			p = "unknown"
		}
		s.popup(w, popupResult{Provider: p, ErrorCode: "UNSUPPORTED_BACKEND"})
		return
	}
	if len(s.cfg.Domains) > 0 && !allowedHost(q.Get("site_id"), s.cfg.Domains) {
		s.popup(w, popupResult{ErrorCode: "UNSUPPORTED_DOMAIN"})
		return
	}
	if !s.configured() {
		s.popup(w, popupResult{ErrorCode: "MISCONFIGURED_CLIENT"})
		return
	}
	b := make([]byte, 16)
	rand.Read(b)
	csrf := hex.EncodeToString(b)
	v := url.Values{"client_id": {s.cfg.ClientID}, "scope": {s.scope(q.Get("scope"))}, "state": {csrf}}
	// Lax, so the cookie comes back on GitHub's redirect; 10 minutes to sign in
	w.Header().Set("Set-Cookie", "csrf-token="+provider+"_"+csrf+"; HttpOnly; Path=/; Max-Age=600; SameSite=Lax; Secure")
	w.Header().Set("Location", s.github+"/login/oauth/authorize?"+v.Encode())
	w.WriteHeader(302)
}

// callback is GitHub's redirect back: it checks the CSRF token and trades the code for a token.
func (s *server) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	code, state := q.Get("code"), q.Get("state")
	m := csrfCookieRE.FindStringSubmatch(r.Header.Get("Cookie"))
	switch {
	case code == "" || state == "":
		s.popup(w, popupResult{ErrorCode: "AUTH_CODE_REQUEST_FAILED"})
		return
	case m == nil || m[1] != state:
		s.popup(w, popupResult{ErrorCode: "CSRF_DETECTED"})
		return
	case !s.configured():
		s.popup(w, popupResult{ErrorCode: "MISCONFIGURED_CLIENT"})
		return
	}
	res, err := s.requestToken(map[string]string{"code": code})
	if err != nil {
		s.popup(w, popupResult{ErrorCode: "TOKEN_REQUEST_FAILED"})
		return
	}
	var out struct {
		Token   string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Error   string `json:"error"`
	}
	json.Unmarshal(res.body, &out)
	if out.Token == "" && out.Error == "" {
		s.popup(w, popupResult{ErrorCode: "MALFORMED_RESPONSE"})
		return
	}
	s.popup(w, popupResult{Token: out.Token, RefreshToken: out.Refresh, Error: out.Error})
}

type tokenResponse struct {
	status int
	body   []byte
}

func (s *server) requestToken(params map[string]string) (tokenResponse, error) {
	params["client_id"], params["client_secret"] = s.cfg.ClientID, s.cfg.ClientSecret
	b, _ := json.Marshal(params)
	req, _ := http.NewRequest("POST", s.github+"/login/oauth/access_token", strings.NewReader(string(b)))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return tokenResponse{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return tokenResponse{resp.StatusCode, body}, err
}

// cors allows the CMS's token refresh from a site in ALLOWED_DOMAINS (any site, if it's empty). Unlike a message
// event's origin, Origin can be forged outside a browser, so this only keeps other sites' pages out; the refresh
// token itself is what authorizes a refresh.
func (s *server) cors(r *http.Request) map[string]string {
	origin := r.Header.Get("Origin")
	u, err := url.Parse(origin)
	if origin == "" || err != nil || u.Hostname() == "" {
		return nil
	}
	if len(s.cfg.Domains) > 0 && !allowedHost(u.Hostname(), s.cfg.Domains) {
		return nil
	}
	return map[string]string{
		"Access-Control-Allow-Origin":      origin,
		"Access-Control-Allow-Credentials": "true",
		"Access-Control-Allow-Methods":     "POST",
		"Access-Control-Allow-Headers":     "Accept, Content-Type",
		"Access-Control-Max-Age":           "86400",
		"Vary":                             "Origin",
	}
}

func setHeaders(w http.ResponseWriter, h map[string]string) {
	for k, v := range h {
		w.Header().Set(k, v)
	}
}

func writeJSON(w http.ResponseWriter, status int, h map[string]string, body []byte) {
	setHeaders(w, h)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(body)
}

func jsonError(code string) []byte { b, _ := json.Marshal(map[string]string{"error": code}); return b }

// refresh renews a GitHub App's expired user token (8 hours by default), which needs the client secret. The CMS
// POSTs to its sign-in URL with authorize swapped for access_token: /auth itself, or /oauth/access_token.
func (s *server) refresh(w http.ResponseWriter, r *http.Request) {
	h := s.cors(r)
	if h == nil {
		writeJSON(w, 403, nil, jsonError("unsupported_domain"))
		return
	}
	var in struct {
		GrantType    string `json:"grant_type"`
		RefreshToken any    `json:"refresh_token"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in)
	tok, _ := in.RefreshToken.(string)
	if in.GrantType != "refresh_token" || tok == "" {
		writeJSON(w, 400, h, jsonError("invalid_request"))
		return
	}
	if !s.configured() {
		writeJSON(w, 500, h, jsonError("misconfigured_client"))
		return
	}
	// the client_id the CMS sends is ignored: it's empty unless the site sets app_id
	res, err := s.requestToken(map[string]string{"grant_type": "refresh_token", "refresh_token": tok})
	if err != nil || !json.Valid(res.body) {
		writeJSON(w, 502, h, jsonError("token_request_failed"))
		return
	}
	// GitHub reports a bad or expired refresh token as 200 with an "error", which the CMS handles: pass it on
	writeJSON(w, res.status, h, res.body)
}

type popupResult struct {
	Provider            string
	Token, RefreshToken string
	Error, ErrorCode    string // ErrorCode alone: Error is its message
}

// popup is the page that hands the result to the CMS window that opened it. It says it's ready
// ("authorizing:github") to any opener; the CMS answers with the same, and only then does a token go to it, and
// only if the opener's site is allowed. The origin of that answer is set by the browser and can't be forged,
// unlike ?site_id. An error carries no secret, so it goes to any opener.
func (s *server) popup(w http.ResponseWriter, r popupResult) {
	if r.Provider == "" {
		r.Provider = provider
	}
	if r.ErrorCode != "" && r.Error == "" {
		r.Error = errorMessages[r.ErrorCode]
	}
	state, content := "success", any(struct {
		Provider     string `json:"provider"`
		Token        string `json:"token"`
		RefreshToken string `json:"refreshToken,omitempty"`
	}{r.Provider, r.Token, r.RefreshToken})
	if r.Error != "" {
		state, content = "error", struct {
			Provider  string `json:"provider"`
			Error     string `json:"error"`
			ErrorCode string `json:"errorCode,omitempty"`
		}{r.Provider, r.Error, r.ErrorCode}
	}
	c, _ := json.Marshal(content)
	js := func(v any) template.JS { b, _ := json.Marshal(v); return template.JS(b) } // Marshal escapes < > &
	patterns := s.cfg.Domains
	if patterns == nil {
		patterns = []string{}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store") // it may hold a token and a long-lived refresh token
	w.Header().Set("Set-Cookie", "csrf-token=deleted; HttpOnly; Max-Age=0; Path=/; SameSite=Lax; Secure")
	popupTpl.Execute(w, map[string]any{
		"Patterns":  js(patterns),
		"HasToken":  js(r.Token != ""),
		"Handshake": js("authorizing:" + r.Provider),
		"Message":   js(fmt.Sprintf("authorization:%s:%s:%s", r.Provider, state, c)),
	})
}

var popupTpl = template.Must(template.New("popup").Parse(`<!doctype html><html><body><script>
(() => {
  const trustedPatterns = {{.Patterns}};
  const hasToken = {{.HasToken}};
  const handshake = {{.Handshake}};
  const message = {{.Message}};
  const isTrusted = (origin) => {
    try {
      const { hostname } = new URL(origin);
      return trustedPatterns.some((pattern) => new RegExp(pattern).test(hostname));
    } catch {
      return false;
    }
  };
  window.addEventListener('message', ({ data, origin }) => {
    if (data !== handshake) return;
    if (hasToken && trustedPatterns.length && !isTrusted(origin)) return;
    window.opener?.postMessage(message, origin);
  });
  window.opener?.postMessage(handshake, '*');
})();
</script></body></html>
`))

// home says what this is and how to point a CMS at it.
func (s *server) home(w http.ResponseWriter, r *http.Request) {
	base := "https://" + r.Host
	ld, _ := json.Marshal(map[string]any{
		"@context":            "https://schema.org",
		"@type":               "WebApplication",
		"name":                "Sveltia CMS sign-in",
		"description":         "Signs people in to Sveltia CMS and Decap CMS with GitHub.",
		"url":                 base + "/",
		"applicationCategory": "DeveloperApplication",
		"operatingSystem":     "Any",
	})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	homeTpl.Execute(w, map[string]any{"Base": base, "Host": s.cfg.Host, "LD": template.JS(ld), "Open": len(s.cfg.Domains) == 0})
}

var homeTpl = template.Must(template.New("home").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Sveltia CMS sign-in</title>
<meta name="description" content="Signs people in to Sveltia CMS and Decap CMS with GitHub.">
<script type="application/ld+json">{{.LD}}</script>
<style>:root{color-scheme:light dark}body{font:16px/1.5 system-ui,sans-serif;max-width:40rem;margin:3rem auto;padding:0 1rem}code,pre{font-size:.9em;overflow-wrap:anywhere}pre{padding:.75rem;white-space:pre-wrap;border:1px solid #8884;border-radius:.5rem}</style>
</head><body>
<h1>Sveltia CMS sign-in</h1>
<p>Signs people in to Sveltia CMS and Decap CMS with {{.Host}}. In the site's <code>admin/config.yml</code>:</p>
<pre>backend:
  name: github
  repo: owner/repo
  base_url: {{.Base}}</pre>
<p>The GitHub OAuth app or GitHub App's callback URL is <code>{{.Base}}/callback</code>.</p>
{{if .Open}}<p><strong>Any site can sign in through this until ALLOWED_DOMAINS is set.</strong></p>{{end}}
</body></html>
`))
