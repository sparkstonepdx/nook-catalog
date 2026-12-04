package main

// Install tokens: the registry's own, for installing and pulling on a laptop or in another project's CI without
// an app's deploy token. Someone logged in to nook makes them in the viewer; they read everything here and
// publish nothing. nook lets them through to here ("ownTokens" in the catalog entry): a token that isn't nook's
// arrives in Authorization, as Bearer (npm) or as the password of Basic auth (docker login).
//
//	data/npm/tokens.json   each token's id, sha256, label, who made it, when, and when it was last used

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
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

const tokenPrefix = "reg_"

var (
	installTokenRE = regexp.MustCompile(`^reg_[A-Za-z0-9_-]{43}$`)
	labelRE        = regexp.MustCompile(`^[A-Za-z0-9 ._@/:-]{1,40}$`)
)

type installToken struct {
	ID      string `json:"id"` // the first 12 hex characters of its hash: names it, can't be used
	Hash    string `json:"hash"`
	Label   string `json:"label"`
	By      string `json:"by"` // the nook login that made it
	Created int64  `json:"created"`
	Used    int64  `json:"used,omitempty"` // to the hour, so reads don't write every time
}

type tokenStore struct {
	path string
	mu   sync.Mutex
	// wrong tokens, by client address: a few a minute, then 429 for a while
	misses map[string][]time.Time
}

func (t *tokenStore) load() []installToken {
	var out []installToken
	if b, err := os.ReadFile(t.path); err == nil {
		json.Unmarshal(b, &out)
	}
	return out
}

func (t *tokenStore) save(ts []installToken) error {
	b, _ := json.MarshalIndent(ts, "", "  ")
	return writeAtomic(t.path, b, false)
}

func hashOf(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

// create makes a token. The token itself is only ever returned here.
func (t *tokenStore) create(label, by string) (string, installToken, error) {
	label = strings.TrimSpace(label)
	if !labelRE.MatchString(label) {
		return "", installToken{}, errors.New("a label: up to 40 of letters, digits, space . _ @ / : -")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", installToken{}, err
	}
	tok := tokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	it := installToken{Hash: hashOf(tok), Label: label, By: by, Created: time.Now().Unix()}
	it.ID = it.Hash[:12]
	t.mu.Lock()
	defer t.mu.Unlock()
	return tok, it, t.save(append(t.load(), it))
}

func (t *tokenStore) revoke(id string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	ts := t.load()
	for i, it := range ts {
		if it.ID == id {
			return t.save(append(ts[:i], ts[i+1:]...))
		}
	}
	return fs.ErrNotExist
}

func (t *tokenStore) list() []installToken {
	t.mu.Lock()
	defer t.mu.Unlock()
	ts := t.load()
	sort.Slice(ts, func(i, j int) bool { return ts[i].Created > ts[j].Created })
	return ts
}

// check finds the install token r carries, if any: its label, or "" with found false. A wrong one counts against
// the client's address.
func (t *tokenStore) check(r *http.Request) (label string, sent bool, err error) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		_, tok, ok = r.BasicAuth()
	}
	tok = strings.TrimSpace(tok)
	if !ok || tok == "" {
		return "", false, nil
	}
	ip := clientAddr(r)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.limited(ip) {
		return "", true, errTooMany
	}
	if installTokenRE.MatchString(tok) {
		h := hashOf(tok)
		ts := t.load()
		for i, it := range ts {
			if subtle.ConstantTimeCompare([]byte(it.Hash), []byte(h)) == 1 {
				if now := time.Now().Truncate(time.Hour).Unix(); it.Used != now {
					ts[i].Used = now
					t.save(ts)
				}
				return it.Label, true, nil
			}
		}
	}
	t.misses[ip] = append(t.misses[ip], time.Now())
	return "", true, errBadToken
}

var (
	errBadToken = errors.New("that token isn't one of this registry's")
	errTooMany  = errors.New("too many wrong tokens from here: wait a few minutes")
)

// limited: 10 wrong tokens in 10 minutes.
func (t *tokenStore) limited(ip string) bool {
	cut := time.Now().Add(-10 * time.Minute)
	keep := t.misses[ip][:0]
	for _, at := range t.misses[ip] {
		if at.After(cut) {
			keep = append(keep, at)
		}
	}
	if len(keep) == 0 {
		delete(t.misses, ip)
	} else {
		t.misses[ip] = keep
	}
	return len(keep) >= 10
}

// clientAddr is who's asking, as Caddy says (it sets X-Forwarded-For; nothing else reaches this port).
func clientAddr(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		return strings.TrimSpace(strings.Split(f, ",")[0])
	}
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return h
}

func newTokenStore(dir string) *tokenStore {
	return &tokenStore{path: filepath.Join(dir, "tokens.json"), misses: map[string][]time.Time{}}
}
