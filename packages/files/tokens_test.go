package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// doToken asks as nook passes an "ownTokens" request on: no X-Nook headers, the token in Authorization.
func doToken(s *server, method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

// makeToken makes a download token as ada, logged in.
func makeToken(t *testing.T, s *server, label string) (token, id string) {
	t.Helper()
	w := doUser(s, "POST", "/v1/tokens", "ada", `{"label": "`+label+`"}`)
	var made struct{ Token, ID string }
	json.Unmarshal(w.Body.Bytes(), &made)
	if w.Code != 201 || !downloadTokenRE.MatchString(made.Token) || len(made.ID) != tokenIDLength {
		t.Fatalf("making a token: %d %s", w.Code, w.Body)
	}
	return made.Token, made.ID
}

func TestDownloadTokens(t *testing.T) {
	s := newTest(t)
	do(s, "PUT", "/v1/files/android/kinlog.apk", "kinlog", "apk bytes")
	do(s, "PUT", "/v1/files/words.txt", "wordbag", "words")
	token, id := makeToken(t, s, "laptop")

	// it downloads and lists every app's files, as a login does
	for path, want := range map[string]string{"/f/kinlog/android/kinlog.apk": "apk bytes", "/f/wordbag/words.txt": "words"} {
		if w := doToken(s, "GET", path, token, ""); w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s with a download token: %d %s", path, w.Code, w.Body)
		}
	}
	if w := doToken(s, "GET", "/v1/files", token, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "kinlog.apk") || !strings.Contains(w.Body.String(), "words.txt") {
		t.Errorf("listing with a download token: %d %s", w.Code, w.Body)
	}

	// and changes nothing
	refused := []struct{ method, path, body string }{
		{"PUT", "/v1/files/android/new.apk", "x"},
		{"DELETE", "/v1/files/android/kinlog.apk?app=kinlog", ""},
		{"POST", "/v1/shares", `{"app": "kinlog", "path": "android/kinlog.apk"}`},
		{"GET", "/v1/shares", ""},
		{"POST", "/v1/public", `{"app": "kinlog", "path": "android/kinlog.apk", "public": true}`},
		{"POST", "/v1/tokens", `{"label": "another"}`},
		{"GET", "/v1/tokens", ""},
		{"DELETE", "/v1/tokens/" + id, ""},
		{"GET", "/", ""},
	}
	for _, request := range refused {
		if w := doToken(s, request.method, request.path, token, request.body); w.Code != 401 && w.Code != 403 {
			t.Errorf("%s %s with a download token: %d %s", request.method, request.path, w.Code, w.Body)
		}
	}
	if w := doUser(s, "GET", "/f/kinlog/android/kinlog.apk", "ada", ""); w.Code != 200 {
		t.Errorf("the file after a download token's refused requests: %d", w.Code)
	}

	// only its hash is kept, and the list never has that either
	stored, _ := os.ReadFile(s.tokens.path)
	if strings.Contains(string(stored), token) {
		t.Error("the token itself is on disk")
	}
	list := doUser(s, "GET", "/v1/tokens", "ada", "")
	if !strings.Contains(list.Body.String(), `"label":"laptop"`) || !strings.Contains(list.Body.String(), `"by":"ada"`) || strings.Contains(list.Body.String(), "hash") {
		t.Errorf("the token list: %s", list.Body)
	}

	// a deploy token doesn't make or see them
	if w := do(s, "GET", "/v1/tokens", "kinlog", ""); w.Code != 403 {
		t.Errorf("a deploy token listing download tokens: %d", w.Code)
	}

	// revoked, it's a wrong token
	if w := doUser(s, "DELETE", "/v1/tokens/"+id, "ada", ""); w.Code != 204 {
		t.Fatalf("revoking: %d %s", w.Code, w.Body)
	}
	if w := doToken(s, "GET", "/f/kinlog/android/kinlog.apk", token, ""); w.Code != 401 {
		t.Errorf("a revoked token downloading: %d", w.Code)
	}
	if w := doUser(s, "DELETE", "/v1/tokens/"+id, "ada", ""); w.Code != 404 {
		t.Errorf("revoking twice: %d", w.Code)
	}
}

func TestTokenLabels(t *testing.T) {
	s := newTest(t)
	for _, label := range []string{"", "<script>", strings.Repeat("a", 41)} {
		if w := doUser(s, "POST", "/v1/tokens", "ada", `{"label": "`+label+`"}`); w.Code != 400 {
			t.Errorf("label %q: %d", label, w.Code)
		}
	}
	// a form post from another site isn't JSON
	r := httptest.NewRequest("POST", "/v1/tokens", strings.NewReader("label=laptop"))
	r.Header.Set("X-Nook-User", "ada")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 415 {
		t.Errorf("a form post making a token: %d", w.Code)
	}
}

func TestWrongTokensAreLimitedPerClient(t *testing.T) {
	s := newTest(t)
	do(s, "PUT", "/v1/files/words.txt", "wordbag", "words")
	token, _ := makeToken(t, s, "ci")
	wrong := tokenPrefix + strings.Repeat("A", 43)
	for range wrongTokenLimit {
		if w := doToken(s, "GET", "/f/wordbag/words.txt", wrong, ""); w.Code != 401 {
			t.Fatalf("a wrong token: %d", w.Code)
		}
	}
	if w := doToken(s, "GET", "/f/wordbag/words.txt", token, ""); w.Code != 429 {
		t.Errorf("after %d wrong tokens from one address: %d", wrongTokenLimit, w.Code)
	}
	r := httptest.NewRequest("GET", "/f/wordbag/words.txt", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Forwarded-For", "198.51.100.9")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Errorf("another client with a good token: %d", w.Code)
	}
}

func TestDamagedTokenFileIsNotWrittenOver(t *testing.T) {
	const damaged = `[{"id": "abc`
	s := newTest(t)
	os.MkdirAll(filepath.Dir(s.tokens.path), 0o700)
	os.WriteFile(s.tokens.path, []byte(damaged), 0o600)
	if w := doUser(s, "POST", "/v1/tokens", "ada", `{"label": "laptop"}`); w.Code != 500 {
		t.Errorf("making a token over a damaged file: %d %s", w.Code, w.Body)
	}
	if stored, _ := os.ReadFile(s.tokens.path); string(stored) != damaged {
		t.Errorf("the damaged file was written over: %s", stored)
	}
}
