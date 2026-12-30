package main

// Tokens this app made before nook did (the "tokens" in its catalog entry). They still work, and someone logged in to
// nook can revoke them on the Tokens page; new ones are made on nook's dashboard. data/reports/tokens.json holds only
// their hashes.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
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

// tokensPage says where tokens are made now, and lists the ones made here before.
func (s *server) tokensPage(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.tokens.list()
	if err != nil {
		failPage(w, err)
		return
	}
	render(w, "tokens.html", map[string]any{"Host": r.Host, "Tokens": tokens})
}

func (s *server) revokeToken(w http.ResponseWriter, r *http.Request, id string) {
	if err := s.tokens.revoke(id); err != nil {
		failPage(w, err)
		return
	}
	http.Redirect(w, r, "/tokens", http.StatusSeeOther)
}
