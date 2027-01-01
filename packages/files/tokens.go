package main

// Files tokens from before nook made them (the "tokens" in this app's catalog entry). They still work, on their one
// folder, and someone logged in can list and revoke them; new ones are made on nook's dashboard. nook lets them
// through to here ("ownTokens" in the catalog entry): a token that isn't nook's arrives in Authorization, as Bearer.
//
//	GET    /v1/tokens
//	DELETE /v1/tokens/ID
//
//	data/tokens.json   each token's id, sha256, label, folder, who made it, when, and when it was last used

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	wrongTokenLimit  = 10
	wrongTokenWindow = 10 * time.Minute
)

var (
	filesTokenRE = regexp.MustCompile(`^files_[A-Za-z0-9_-]{43}$`)

	errBadToken = errors.New("that token isn't one of nook's or one of this server's")
	errTooMany  = errors.New("too many wrong tokens from here: wait a few minutes")
)

type filesToken struct {
	ID      string `json:"id"` // the start of its hash: names it, can't be used
	Hash    string `json:"hash,omitempty"`
	Label   string `json:"label"`
	Folder  string `json:"folder"` // whose files it works on, as an app's deploy token works on that app's
	By      string `json:"by"`     // the nook login that made it
	Created int64  `json:"created"`
	Used    int64  `json:"used,omitempty"` // to the hour, so requests don't write every time
}

type tokenStore struct {
	path        string
	mutex       sync.Mutex
	wrongTokens map[string][]time.Time // by client address
}

func newTokenStore(dataDir string) *tokenStore {
	return &tokenStore{path: filepath.Join(dataDir, "tokens.json"), wrongTokens: map[string][]time.Time{}}
}

func (t *tokenStore) load() ([]filesToken, error) {
	var tokens []filesToken
	b, err := os.ReadFile(t.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &tokens); err != nil {
		return nil, fmt.Errorf("tokens.json: %w", err)
	}
	return tokens, nil
}

func (t *tokenStore) save(tokens []filesToken) error { return saveSecret(t.path, tokens) }

// saveSecret writes v as JSON that only this app can read, whole or not at all.
func saveSecret(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".secret-*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if _, err := temporary.Write(b); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}

func hashOf(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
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
	return fs.ErrNotExist
}

// list is every token, newest first, without the hashes.
func (t *tokenStore) list() ([]filesToken, error) {
	t.mutex.Lock()
	defer t.mutex.Unlock()
	tokens, err := t.load()
	if err != nil {
		return nil, err
	}
	sort.Slice(tokens, func(i, j int) bool { return tokens[i].Created > tokens[j].Created })
	for i := range tokens {
		tokens[i].Hash = ""
	}
	return tokens, nil
}

// check finds the token r carries: its folder, or sent false when r has no Authorization. A wrong one counts
// against the client's address.
func (t *tokenStore) check(r *http.Request) (folder string, sent bool, err error) {
	token, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	token = strings.TrimSpace(token)
	if !isBearer || token == "" {
		return "", false, nil
	}
	address := clientAddress(r)
	t.mutex.Lock()
	defer t.mutex.Unlock()
	if t.limited(address) {
		return "", true, errTooMany
	}
	if filesTokenRE.MatchString(token) {
		hash := hashOf(token)
		tokens, err := t.load()
		if err != nil {
			return "", true, err
		}
		for i, known := range tokens {
			if subtle.ConstantTimeCompare([]byte(known.Hash), []byte(hash)) == 1 {
				if thisHour := time.Now().Truncate(time.Hour).Unix(); known.Used != thisHour {
					tokens[i].Used = thisHour
					if err := t.save(tokens); err != nil {
						log.Printf("noting a token's use: %v", err)
					}
				}
				return known.Folder, true, nil
			}
		}
	}
	t.wrongTokens[address] = append(t.wrongTokens[address], time.Now())
	return "", true, errBadToken
}

func (t *tokenStore) limited(address string) bool {
	cutoff := time.Now().Add(-wrongTokenWindow)
	recent := t.wrongTokens[address][:0]
	for _, at := range t.wrongTokens[address] {
		if at.After(cutoff) {
			recent = append(recent, at)
		}
	}
	if len(recent) == 0 {
		delete(t.wrongTokens, address)
	} else {
		t.wrongTokens[address] = recent
	}
	return len(recent) >= wrongTokenLimit
}

// clientAddress is who's asking, as Caddy says (it sets X-Forwarded-For; nothing else reaches this port).
func clientAddress(r *http.Request) string {
	if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
		return strings.TrimSpace(strings.Split(forwarded, ",")[0])
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

// withLogin runs f for someone logged in to nook: S3 keys and older tokens are theirs to make and revoke.
func (s *server) withLogin(w http.ResponseWriter, r *http.Request, f func(user string)) {
	c, ok := s.callerOf(w, r)
	if !ok {
		return
	}
	if c.user == "" {
		fail(w, 403, "only someone logged in to nook can see, make and revoke these")
		return
	}
	f(c.user)
}

func (s *server) listTokens(w http.ResponseWriter) {
	tokens, err := s.tokens.list()
	if err != nil {
		log.Printf("reading tokens: %v", err)
		fail(w, 500, "couldn't read the tokens")
		return
	}
	if tokens == nil {
		tokens = []filesToken{}
	}
	writeJSON(w, 200, map[string]any{"tokens": tokens})
}

func (s *server) revokeToken(w http.ResponseWriter, user, id string) {
	err := s.tokens.revoke(id)
	if errors.Is(err, fs.ErrNotExist) {
		fail(w, 404, "no such token")
		return
	}
	if err != nil {
		log.Printf("revoking a token: %v", err)
		fail(w, 500, "couldn't revoke the token")
		return
	}
	log.Printf("%s revoked token %s", user, id)
	w.WriteHeader(204)
}
