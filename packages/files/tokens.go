package main

// Files tokens: this app's own, for uploading and downloading from a laptop, a device or a project that has no
// nook app, so no deploy token. Someone logged in to nook makes one on the page for one folder (/f/FOLDER/...),
// and there it does what an app's deploy token does in its own folder: upload, download, list, share, delete.
// nook lets them through to here ("ownTokens" in the catalog entry): a token that isn't nook's arrives in
// Authorization, as Bearer.
//
//	POST   /v1/tokens  {"label": "laptop", "folder": "almanac"}   the token itself is in the answer, once
//	GET    /v1/tokens
//	DELETE /v1/tokens/ID
//
//	data/tokens.json   each token's id, sha256, label, folder, who made it, when, and when it was last used

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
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
	tokenPrefix       = "files_"
	tokenRandomBytes  = 32
	tokenIDLength     = 12 // the start of its hash: names it, can't be used
	wrongTokenLimit   = 10
	wrongTokenWindow  = 10 * time.Minute
	tokenRequestBytes = 4096
)

var (
	filesTokenRE = regexp.MustCompile(`^files_[A-Za-z0-9_-]{43}$`)
	labelRE      = regexp.MustCompile(`^[A-Za-z0-9 ._@/:-]{1,40}$`)

	errBadToken    = errors.New("that token isn't one of nook's or one of this server's")
	errTooMany     = errors.New("too many wrong tokens from here: wait a few minutes")
	errTokenLabel  = errors.New("a label: up to 40 of letters, digits, space . _ @ / : -")
	errTokenFolder = errors.New("a folder: up to 63 of a-z, 0-9 and -, like an app's name")
)

type filesToken struct {
	ID      string `json:"id"`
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

func (t *tokenStore) save(tokens []filesToken) error {
	b, _ := json.MarshalIndent(tokens, "", "  ")
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(t.path), ".tokens-*")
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
	return os.Rename(temporary.Name(), t.path)
}

func hashOf(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// create makes a token. The token itself is only ever returned here.
func (t *tokenStore) create(label, folder, by string) (string, filesToken, error) {
	label = strings.TrimSpace(label)
	if !labelRE.MatchString(label) {
		return "", filesToken{}, errTokenLabel
	}
	if !appRE.MatchString(folder) {
		return "", filesToken{}, errTokenFolder
	}
	random := make([]byte, tokenRandomBytes)
	if _, err := rand.Read(random); err != nil {
		return "", filesToken{}, err
	}
	token := tokenPrefix + base64.RawURLEncoding.EncodeToString(random)
	made := filesToken{Hash: hashOf(token), Label: label, Folder: folder, By: by, Created: time.Now().Unix()}
	made.ID = made.Hash[:tokenIDLength]
	t.mutex.Lock()
	defer t.mutex.Unlock()
	tokens, err := t.load()
	if err != nil {
		return "", filesToken{}, err
	}
	return token, made, t.save(append(tokens, made))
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

// withLogin runs f for someone logged in to nook: tokens are theirs to make and revoke.
func (s *server) withLogin(w http.ResponseWriter, r *http.Request, f func(user string)) {
	c, ok := s.callerOf(w, r)
	if !ok {
		return
	}
	if c.user == "" {
		fail(w, 403, "tokens are made by someone logged in to nook, on the Files page")
		return
	}
	f(c.user)
}

func (s *server) makeToken(w http.ResponseWriter, r *http.Request, user string) {
	// JSON only, as for shares: a form on another site can't send it
	if mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mediaType != "application/json" {
		fail(w, 415, `send JSON: {"label": "laptop", "folder": "almanac"}`)
		return
	}
	var in struct {
		Label  string `json:"label"`
		Folder string `json:"folder"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, tokenRequestBytes)).Decode(&in); err != nil {
		fail(w, 400, `send JSON: {"label": "laptop", "folder": "almanac"}`)
		return
	}
	token, made, err := s.tokens.create(in.Label, in.Folder, user)
	if errors.Is(err, errTokenLabel) || errors.Is(err, errTokenFolder) {
		fail(w, 400, err.Error())
		return
	}
	if err != nil {
		log.Printf("saving a token: %v", err)
		fail(w, 500, "couldn't save the token")
		return
	}
	log.Printf("%s made token %s (%s) for %s", user, made.ID, made.Label, made.Folder)
	writeJSON(w, 201, map[string]any{"token": token, "id": made.ID, "label": made.Label, "folder": made.Folder, "by": made.By, "created": made.Created})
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
