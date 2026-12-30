package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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

// makeToken puts a token for folder in the store, as this app made them before nook did.
func makeToken(t *testing.T, s *server, label, folder string) (token, id string) {
	t.Helper()
	token = "files_" + strings.Repeat("a", 43)
	hash := hashOf(token)
	id = hash[:12]
	if err := s.tokens.save([]filesToken{{ID: id, Hash: hash, Label: label, Folder: folder, By: "ada", Created: 1}}); err != nil {
		t.Fatal(err)
	}
	return token, id
}

// doNookToken asks as nook passes on a token made on its dashboard.
func doNookToken(s *server, method, path, target, scopes, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-Nook-Token-For", target)
	r.Header.Set("X-Nook-Token-Scopes", scopes)
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

// A token from nook's dashboard works on one folder, and does only what its scopes say.
func TestNookTokens(t *testing.T) {
	type request struct{ method, path, body string }
	reads := []request{
		{"GET", "/v1/files", ""},
		{"GET", "/v1/files/words.txt", ""},
		{"GET", "/f/wordbag/words.txt", ""},
		{"GET", "/v1/shares", ""},
	}
	writes := []request{
		{"PUT", "/v1/files/new.txt", "new"},
		{"POST", "/v1/public", `{"path": "words.txt", "public": true}`},
		{"POST", "/v1/shares", `{"path": "words.txt", "hours": 1}`},
		{"DELETE", "/v1/shares/0123456789abcdef0123456789abcdef", ""},
		{"DELETE", "/v1/files/words.txt", ""},
	}
	for _, target := range []string{"app:wordbag", "name:wordbag"} {
		for _, scopes := range []string{"", "read", "write", "read write", "readwrite"} {
			s := newTest(t)
			do(s, "PUT", "/v1/files/words.txt", "wordbag", "words")
			try := func(asked []request, scope string) {
				allowed := slices.Contains(strings.Fields(scopes), scope)
				for _, request := range asked {
					w := doNookToken(s, request.method, request.path, target, scopes, request.body)
					if (w.Code != 403) != allowed || w.Code == 401 {
						t.Errorf("%s with scopes %q: %s %s: %d %s", target, scopes, request.method, request.path, w.Code, w.Body)
					}
				}
			}
			try(reads, "read")
			try(writes, "write")
		}
	}
}

func TestNookTokensStayInTheirFolder(t *testing.T) {
	s := newTest(t)
	do(s, "PUT", "/v1/files/words.txt", "wordbag", "words")
	if w := doNookToken(s, "PUT", "/v1/files/mine.txt", "name:almanac", "read write", "mine"); w.Code != 201 || !strings.Contains(w.Body.String(), "/f/almanac/mine.txt") {
		t.Fatalf("uploading: %d %s", w.Code, w.Body)
	}
	if w := doNookToken(s, "GET", "/v1/files", "name:almanac", "read write", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "mine.txt") || strings.Contains(w.Body.String(), "words.txt") {
		t.Errorf("listing: %d %s", w.Code, w.Body)
	}
	for _, target := range []string{"name:almanac", "all", "app:", "app:../wordbag", "wordbag"} {
		refused := []struct{ method, path, body string }{
			{"GET", "/f/wordbag/words.txt", ""},
			{"DELETE", "/v1/files/words.txt?app=wordbag", ""},
			{"POST", "/v1/shares", `{"app": "wordbag", "path": "words.txt"}`},
			{"POST", "/v1/public", `{"app": "wordbag", "path": "words.txt", "public": true}`},
			{"GET", "/v1/tokens", ""},
			{"GET", "/", ""},
		}
		for _, request := range refused {
			if w := doNookToken(s, request.method, request.path, target, "read write", request.body); w.Code != 401 && w.Code != 403 && w.Code != 404 {
				t.Errorf("%s %s with a token for %s: %d %s", request.method, request.path, target, w.Code, w.Body)
			}
		}
	}
	if w := doUser(s, "GET", "/f/wordbag/words.txt", "ada", ""); w.Code != 200 {
		t.Errorf("wordbag's file afterwards: %d", w.Code)
	}
}

func TestTokensArentMadeHereAnyMore(t *testing.T) {
	s := newTest(t)
	if w := doUser(s, "POST", "/v1/tokens", "ada", `{"label": "laptop", "folder": "almanac"}`); w.Code != 410 || !strings.Contains(w.Body.String(), "dashboard") {
		t.Errorf("making a token: %d %s", w.Code, w.Body)
	}
}

// Tokens from before nook made them keep doing everything in their folder.
func TestFilesTokens(t *testing.T) {
	s := newTest(t)
	do(s, "PUT", "/v1/files/words.txt", "wordbag", "words")
	token, id := makeToken(t, s, "laptop", "almanac")

	// in its folder it does what an app's deploy token does in its own
	if w := doToken(s, "PUT", "/v1/files/android/almanac-1.2.0.apk?alias=almanac.apk", token, "apk bytes"); w.Code != 201 || !strings.Contains(w.Body.String(), "https://files.example.com/f/almanac/android/almanac-1.2.0.apk") {
		t.Fatalf("uploading with a token: %d %s", w.Code, w.Body)
	}
	if w := doToken(s, "GET", "/f/almanac/android/almanac.apk", token, ""); w.Code != 200 || w.Body.String() != "apk bytes" {
		t.Errorf("downloading with a token: %d %s", w.Code, w.Body)
	}
	if w := doToken(s, "GET", "/v1/files", token, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "almanac.apk") || strings.Contains(w.Body.String(), "words.txt") {
		t.Errorf("listing with a token: %d %s", w.Code, w.Body)
	}
	if w := doToken(s, "POST", "/v1/shares", token, `{"path": "android/almanac.apk", "hours": 1}`); w.Code != 201 {
		t.Errorf("sharing with a token: %d %s", w.Code, w.Body)
	}
	if w := doToken(s, "POST", "/v1/public", token, `{"path": "android/almanac.apk", "public": true}`); w.Code != 200 {
		t.Errorf("making a file public with a token: %d %s", w.Code, w.Body)
	}
	if w := doToken(s, "DELETE", "/v1/files/android/almanac-1.2.0.apk", token, ""); w.Code != 204 {
		t.Errorf("deleting with a token: %d %s", w.Code, w.Body)
	}

	// and nothing in anyone else's, or with the tokens themselves
	refused := []struct{ method, path, body string }{
		{"GET", "/f/wordbag/words.txt", ""},
		{"DELETE", "/v1/files/words.txt?app=wordbag", ""},
		{"POST", "/v1/shares", `{"app": "wordbag", "path": "words.txt"}`},
		{"POST", "/v1/public", `{"app": "wordbag", "path": "words.txt", "public": true}`},
		{"GET", "/v1/tokens", ""},
		{"DELETE", "/v1/tokens/" + id, ""},
		{"GET", "/", ""},
	}
	for _, request := range refused {
		if w := doToken(s, request.method, request.path, token, request.body); w.Code != 401 && w.Code != 403 && w.Code != 404 {
			t.Errorf("%s %s with almanac's token: %d %s", request.method, request.path, w.Code, w.Body)
		}
	}
	if w := doUser(s, "GET", "/f/wordbag/words.txt", "ada", ""); w.Code != 200 || w.Body.String() != "words" {
		t.Errorf("wordbag's file after almanac's token's refused requests: %d", w.Code)
	}
	if w := doUser(s, "GET", "/p/wordbag/words.txt", "", ""); w.Code != 404 {
		t.Errorf("wordbag's file was made public: %d", w.Code)
	}

	// only its hash is kept, and the list never has that either
	stored, _ := os.ReadFile(s.tokens.path)
	if strings.Contains(string(stored), token) {
		t.Error("the token itself is on disk")
	}
	list := doUser(s, "GET", "/v1/tokens", "ada", "")
	if !strings.Contains(list.Body.String(), `"label":"laptop"`) || !strings.Contains(list.Body.String(), `"folder":"almanac"`) || !strings.Contains(list.Body.String(), `"by":"ada"`) || strings.Contains(list.Body.String(), "hash") {
		t.Errorf("the token list: %s", list.Body)
	}

	// a deploy token doesn't make or see them
	if w := do(s, "GET", "/v1/tokens", "kinlog", ""); w.Code != 403 {
		t.Errorf("a deploy token listing tokens: %d", w.Code)
	}

	// revoked, it's a wrong token
	if w := doUser(s, "DELETE", "/v1/tokens/"+id, "ada", ""); w.Code != 204 {
		t.Fatalf("revoking: %d %s", w.Code, w.Body)
	}
	if w := doToken(s, "PUT", "/v1/files/android/new.apk", token, "x"); w.Code != 401 {
		t.Errorf("a revoked token uploading: %d", w.Code)
	}
	if w := doUser(s, "DELETE", "/v1/tokens/"+id, "ada", ""); w.Code != 404 {
		t.Errorf("revoking twice: %d", w.Code)
	}
}

func TestWrongTokensAreLimitedPerClient(t *testing.T) {
	s := newTest(t)
	do(s, "PUT", "/v1/files/words.txt", "wordbag", "words")
	token, _ := makeToken(t, s, "ci", "wordbag")
	wrong := "files_" + strings.Repeat("A", 43)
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
	if w := doUser(s, "DELETE", "/v1/tokens/abc", "ada", ""); w.Code != 500 {
		t.Errorf("revoking from a damaged file: %d %s", w.Code, w.Body)
	}
	if stored, _ := os.ReadFile(s.tokens.path); string(stored) != damaged {
		t.Errorf("the damaged file was written over: %s", stored)
	}
}
