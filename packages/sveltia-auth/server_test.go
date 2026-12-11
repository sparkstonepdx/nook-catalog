package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// fakeGitHub answers the token endpoint: code "good" gets a token and a refresh token, a refresh gets a new one.
func fakeGitHub(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		if r.URL.Path != "/login/oauth/access_token" || in["client_id"] != "cid" || in["client_secret"] != "secret" {
			t.Errorf("token request: %s %v", r.URL.Path, in)
		}
		switch {
		case in["code"] == "good":
			io.WriteString(w, `{"access_token":"gho_abc","refresh_token":"ghr_xyz"}`)
		case in["code"] == "bad":
			io.WriteString(w, `{"error":"bad_verification_code"}`)
		case in["grant_type"] == "refresh_token" && in["refresh_token"] == "ghr_xyz":
			io.WriteString(w, `{"access_token":"gho_new","refresh_token":"ghr_new"}`)
		default:
			io.WriteString(w, `nonsense`)
		}
	}))
}

func testServer(t *testing.T, domains string) *server {
	gh := fakeGitHub(t)
	t.Cleanup(gh.Close)
	s := newServer(config{ClientID: "cid", ClientSecret: "secret", Host: "github.com", Domains: domainPatterns(domains)})
	s.github = gh.URL
	return s
}

func do(s *server, method, target string, h map[string]string, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range h {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

// message is what the popup would post to the CMS.
func message(t *testing.T, w *httptest.ResponseRecorder) string {
	m := regexp.MustCompile(`const message = (".*?");`).FindStringSubmatch(w.Body.String())
	if m == nil {
		t.Fatalf("no message in:\n%s", w.Body.String())
	}
	var s string
	json.Unmarshal([]byte(m[1]), &s)
	return s
}

func TestSignIn(t *testing.T) {
	s := testServer(t, "example.com, *.example.org")

	// the popup goes to GitHub with a state that matches its cookie
	w := do(s, "GET", "/auth?provider=github&site_id=www.example.org&scope=public_repo", nil, "")
	if w.Code != 302 {
		t.Fatalf("auth: %d %s", w.Code, w.Body)
	}
	loc, _ := url.Parse(w.Header().Get("Location"))
	state := loc.Query().Get("state")
	if loc.Path != "/login/oauth/authorize" || loc.Query().Get("client_id") != "cid" || loc.Query().Get("scope") != "public_repo" || len(state) != 32 {
		t.Fatalf("redirect: %s", loc)
	}
	cookie := strings.SplitN(w.Header().Get("Set-Cookie"), ";", 2)[0]
	if cookie != "csrf-token=github_"+state {
		t.Fatalf("cookie: %s", cookie)
	}

	// back from GitHub: the token goes to the CMS, the cookie is cleared
	w = do(s, "GET", "/callback?code=good&state="+state, map[string]string{"Cookie": cookie}, "")
	if got := message(t, w); got != `authorization:github:success:{"provider":"github","token":"gho_abc","refreshToken":"ghr_xyz"}` {
		t.Fatalf("message: %s", got)
	}
	if !strings.Contains(w.Header().Get("Set-Cookie"), "Max-Age=0") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("headers: %v", w.Header())
	}
	// the popup only gives it to an opener on an allowed site
	if !strings.Contains(w.Body.String(), `const trustedPatterns = ["^example\\.com$","^.+\\.example\\.org$"];`) {
		t.Fatalf("patterns:\n%s", w.Body)
	}

	// a state that isn't the cookie's is refused
	w = do(s, "GET", "/callback?code=good&state="+strings.Repeat("0", 32), map[string]string{"Cookie": cookie}, "")
	if got := message(t, w); !strings.HasPrefix(got, `authorization:github:error:`) || !strings.Contains(got, `"errorCode":"CSRF_DETECTED"`) {
		t.Fatalf("csrf: %s", got)
	}
	// GitHub's own error is passed on
	w = do(s, "GET", "/callback?code=bad&state="+state, map[string]string{"Cookie": cookie}, "")
	if got := message(t, w); got != `authorization:github:error:{"provider":"github","error":"bad_verification_code"}` {
		t.Fatalf("github error: %s", got)
	}
}

func TestSignInRefused(t *testing.T) {
	s := testServer(t, "example.com")
	for target, want := range map[string]string{
		"/auth?provider=github&site_id=evil.test":   `authorization:github:error:{"provider":"github","error":"Your domain is not allowed to use the authenticator.","errorCode":"UNSUPPORTED_DOMAIN"}`,
		"/auth?provider=gitlab&site_id=example.com": `authorization:gitlab:error:{"provider":"gitlab","error":"Your git backend is not supported by the authenticator.","errorCode":"UNSUPPORTED_BACKEND"}`,
		"/auth?provider=<x>":                        `authorization:unknown:error:{"provider":"unknown","error":"Your git backend is not supported by the authenticator.","errorCode":"UNSUPPORTED_BACKEND"}`,
	} {
		if got := message(t, do(s, "GET", target, nil, "")); !strings.EqualFold(got, want) {
			t.Errorf("%s:\n got %s\nwant %s", target, got, want)
		}
	}
	s.cfg.ClientSecret = ""
	if got := message(t, do(s, "GET", "/auth?provider=github&site_id=example.com", nil, "")); !strings.Contains(got, "MISCONFIGURED_CLIENT") {
		t.Errorf("unconfigured: %s", got)
	}
}

func TestScope(t *testing.T) {
	s := testServer(t, "")
	for in, want := range map[string]string{
		"":                  "repo,user",
		"public_repo, user": "public_repo,user",
		"admin:org":         "repo,user",
		"repo workflow":     "repo",
	} {
		if got := s.scope(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	s.cfg.AllowWorkflow = true
	if got := s.scope("repo workflow"); got != "repo,workflow" {
		t.Errorf("workflow allowed: %q", got)
	}
}

func TestRefresh(t *testing.T) {
	s := testServer(t, "example.com")
	ok := map[string]string{"Origin": "https://example.com", "Content-Type": "application/json"}
	w := do(s, "POST", "/auth", ok, `{"grant_type":"refresh_token","refresh_token":"ghr_xyz"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"access_token":"gho_new"`) || w.Header().Get("Access-Control-Allow-Origin") != "https://example.com" {
		t.Fatalf("refresh: %d %s %v", w.Code, w.Body, w.Header())
	}
	if w := do(s, "POST", "/oauth/access_token", map[string]string{"Origin": "https://evil.test"}, `{}`); w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("other site: %d %v", w.Code, w.Header())
	}
	if w := do(s, "POST", "/auth", ok, `{"grant_type":"refresh_token"}`); w.Code != 400 {
		t.Fatalf("no refresh token: %d", w.Code)
	}
	if w := do(s, "POST", "/auth", ok, `{"grant_type":"refresh_token","refresh_token":"other"}`); w.Code != 502 {
		t.Fatalf("malformed from github: %d %s", w.Code, w.Body)
	}
	if w := do(s, "OPTIONS", "/auth", ok, ""); w.Code != 204 || w.Header().Get("Access-Control-Allow-Methods") != "POST" {
		t.Fatalf("preflight: %d %v", w.Code, w.Header())
	}
}

func TestHome(t *testing.T) {
	s := testServer(t, "")
	w := do(s, "GET", "/", nil, "")
	b := w.Body.String()
	if w.Code != 200 || !strings.Contains(b, `"@type":"WebApplication"`) || !strings.Contains(b, "base_url: https://example.com") || !strings.Contains(b, "Any site can sign in") {
		t.Fatalf("home: %d\n%s", w.Code, b)
	}
	if w := do(s, "GET", "/health", nil, ""); w.Code != 200 {
		t.Fatalf("health: %d", w.Code)
	}
}
