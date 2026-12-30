package main

// This app's own tokens, for a script or an assistant to read problems with: made on the Tokens page by someone logged
// in to nook, for one app or all of them, to read or to mark done as well. data/reports/tokens.json holds only their
// hashes.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	tokenPrefix      = "reports_"
	tokenRandomBytes = 32
	tokenNameLimit   = 40
)

var errNoToken = errors.New("no such token")

type Token struct {
	ID         string    `json:"id"` // the start of its hash
	Hash       string    `json:"hash"`
	Name       string    `json:"name"`
	App        string    `json:"app"` // empty: every app
	CanResolve bool      `json:"canResolve"`
	By         string    `json:"by"`
	Created    time.Time `json:"created"`
	Used       time.Time `json:"used"` // to the hour, so reading doesn't write every time
}

type tokenStore struct {
	mutex sync.Mutex
	path  string
}

func newTokenStore(directory string) *tokenStore {
	return &tokenStore{path: filepath.Join(directory, "tokens.json")}
}

func (t *tokenStore) load() ([]Token, error) {
	content, err := os.ReadFile(t.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var tokens []Token
	return tokens, json.Unmarshal(content, &tokens)
}

func (t *tokenStore) save(tokens []Token) error {
	content, err := json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(t.path+".tmp", content, 0o600); err != nil {
		return err
	}
	return os.Rename(t.path+".tmp", t.path)
}

func hashOf(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// create returns the token itself, which can't be read again.
func (t *tokenStore) create(token Token) (secret string, err error) {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	tokens, err := t.load()
	if err != nil {
		return "", err
	}
	secret = tokenPrefix + randomHex(tokenRandomBytes)
	token.Hash = hashOf(secret)
	token.ID = token.Hash[:idLength]
	return secret, t.save(append([]Token{token}, tokens...))
}

func (t *tokenStore) list() ([]Token, error) {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	return t.load()
}

func (t *tokenStore) find(secret string, now time.Time) (Token, error) {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	tokens, err := t.load()
	if err != nil {
		return Token{}, err
	}
	hash := hashOf(secret)
	for i, token := range tokens {
		if token.Hash != hash {
			continue
		}
		if hour := now.UTC().Truncate(time.Hour); !token.Used.Equal(hour) {
			tokens[i].Used = hour
			return token, t.save(tokens)
		}
		return token, nil
	}
	return Token{}, errNoToken
}

func (t *tokenStore) revoke(id string) error {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	tokens, err := t.load()
	if err != nil {
		return err
	}
	for i, token := range tokens {
		if token.ID == id {
			return t.save(append(tokens[:i], tokens[i+1:]...))
		}
	}
	return errNoToken
}

const everyApp = "*"

// tokensPage lists the tokens, and makes one when posted to: that answer is the only time it's shown.
func (s *server) tokensPage(w http.ResponseWriter, r *http.Request) {
	page := map[string]any{"Apps": s.store.appNames(), "EveryApp": everyApp, "Host": r.Host, "Secret": ""}
	if r.Method == http.MethodPost {
		token := Token{Name: start(oneLine(r.PostFormValue("name")), tokenNameLimit), App: r.PostFormValue("app"),
			CanResolve: r.PostFormValue("resolve") != "", By: r.Header.Get("X-Nook-User"), Created: s.now().UTC()}
		if token.Name == "" || (token.App != everyApp && !s.store.hasApp(token.App)) {
			http.Error(w, "A token needs a name, and an app that's here.", http.StatusBadRequest)
			return
		}
		token.App = strings.TrimPrefix(token.App, everyApp)
		secret, err := s.tokens.create(token)
		if err != nil {
			failPage(w, err)
			return
		}
		page["Secret"], page["Made"] = secret, token
	}
	tokens, err := s.tokens.list()
	if err != nil {
		failPage(w, err)
		return
	}
	page["Tokens"] = tokens
	render(w, "tokens.html", page)
}

func (s *server) revokeToken(w http.ResponseWriter, r *http.Request, id string) {
	if err := s.tokens.revoke(id); err != nil {
		failPage(w, err)
		return
	}
	http.Redirect(w, r, "/tokens", http.StatusSeeOther)
}
