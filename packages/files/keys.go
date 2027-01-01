package main

// S3 keys, for programs that speak S3 (s3.go). Someone logged in makes one for one folder:
//
//	GET    /v1/s3-keys
//	POST   /v1/s3-keys      {"folder": "wordbag", "label": "The website's CMS", "public": true}
//	DELETE /v1/s3-keys/ID
//
// Unlike nook's tokens, which are kept as hashes, a signature can only be checked with the secret itself. That's why
// these are made here and not on nook's dashboard.
//
//	data/s3-keys.json   each key's id, secret, label, folder, who made it, when, and when it was last used

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	keyIDBytes     = 10
	secretBytes    = 32
	keyLabelMax    = 80
	keyRequestMax  = 4096
	keyRequestHelp = `send JSON: {"folder": "...", "label": "...", "public": true}`
)

type s3Key struct {
	ID      string `json:"id"`
	Secret  string `json:"secret,omitempty"`
	Label   string `json:"label"`
	Folder  string `json:"folder"`
	Public  bool   `json:"public"` // whether anyone can see what it uploads
	By      string `json:"by"`
	Created int64  `json:"created"`
	Used    int64  `json:"used,omitempty"` // to the hour, so requests don't write every time
}

type keyStore struct {
	path  string
	mutex sync.Mutex
}

func newKeyStore(dataDir string) *keyStore {
	return &keyStore{path: filepath.Join(dataDir, "s3-keys.json")}
}

func (k *keyStore) load() ([]s3Key, error) {
	var keys []s3Key
	b, err := os.ReadFile(k.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &keys); err != nil {
		return nil, fmt.Errorf("s3-keys.json: %w", err)
	}
	return keys, nil
}

func (k *keyStore) save(keys []s3Key) error { return saveSecret(k.path, keys) }

func randomHex(size int) string {
	b := make([]byte, size)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (k *keyStore) add(key s3Key) (s3Key, error) {
	k.mutex.Lock()
	defer k.mutex.Unlock()
	keys, err := k.load()
	if err != nil {
		return key, err
	}
	key.ID, key.Secret, key.Created = strings.ToUpper(randomHex(keyIDBytes)), randomHex(secretBytes), time.Now().Unix()
	return key, k.save(append(keys, key))
}

func (k *keyStore) revoke(id string) error {
	k.mutex.Lock()
	defer k.mutex.Unlock()
	keys, err := k.load()
	if err != nil {
		return err
	}
	for i, key := range keys {
		if key.ID == id {
			return k.save(append(keys[:i], keys[i+1:]...))
		}
	}
	return fs.ErrNotExist
}

// list is every key, newest first, without the secrets.
func (k *keyStore) list() ([]s3Key, error) {
	k.mutex.Lock()
	defer k.mutex.Unlock()
	keys, err := k.load()
	if err != nil {
		return nil, err
	}
	sort.SliceStable(keys, func(i, j int) bool { return keys[i].Created > keys[j].Created })
	for i := range keys {
		keys[i].Secret = ""
	}
	return keys, nil
}

// verify finds the key r is signed with.
func (k *keyStore) verify(r *http.Request) (s3Key, error) {
	claimed, err := readSignature(r)
	if err != nil {
		return s3Key{}, err
	}
	k.mutex.Lock()
	defer k.mutex.Unlock()
	keys, err := k.load()
	if err != nil {
		return s3Key{}, err
	}
	for i, key := range keys {
		if key.ID != claimed.keyID {
			continue
		}
		now := time.Now()
		if err := claimed.check(r, key.Secret, now); err != nil {
			return s3Key{}, err
		}
		if thisHour := now.Truncate(time.Hour).Unix(); key.Used != thisHour {
			keys[i].Used = thisHour
			if err := k.save(keys); err != nil {
				log.Printf("noting a key's use: %v", err)
			}
		}
		return key, nil
	}
	return s3Key{}, &s3Error{403, "InvalidAccessKeyId", "no such key: it may have been revoked on the Files page"}
}

func (s *server) listKeys(w http.ResponseWriter) {
	keys, err := s.keys.list()
	if err != nil {
		log.Printf("reading S3 keys: %v", err)
		fail(w, 500, "couldn't read the keys")
		return
	}
	if keys == nil {
		keys = []s3Key{}
	}
	writeJSON(w, 200, map[string]any{"keys": keys})
}

// newKey makes a key and answers with its secret, the only time it's shown, and the settings that go with it.
func (s *server) newKey(w http.ResponseWriter, r *http.Request, user string) {
	// JSON only, so a form on another site can't make one
	if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
		fail(w, 415, keyRequestHelp)
		return
	}
	var asked struct {
		Folder string `json:"folder"`
		Label  string `json:"label"`
		Public bool   `json:"public"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, keyRequestMax)).Decode(&asked); err != nil {
		fail(w, 400, keyRequestHelp)
		return
	}
	label := strings.TrimSpace(asked.Label)
	if !appRE.MatchString(asked.Folder) {
		fail(w, 400, "a folder is an app's name, or one of your own: lowercase letters, digits and dashes")
		return
	}
	if label == "" || len(label) > keyLabelMax {
		fail(w, 400, fmt.Sprintf("say what it's for, in up to %d characters", keyLabelMax))
		return
	}
	key, err := s.keys.add(s3Key{Label: label, Folder: asked.Folder, Public: asked.Public, By: user})
	if err != nil {
		log.Printf("making an S3 key: %v", err)
		fail(w, 500, "couldn't make the key")
		return
	}
	log.Printf("%s made S3 key %s for %s", user, key.ID, key.Folder)
	writeJSON(w, 201, map[string]any{"key": key, "endpoint": s.public + strings.TrimSuffix(s3Prefix, "/"), "publicUrl": s.public + "/p/" + key.Folder})
}

func (s *server) revokeKey(w http.ResponseWriter, user, id string) {
	err := s.keys.revoke(id)
	if errors.Is(err, fs.ErrNotExist) {
		fail(w, 404, "no such key")
		return
	}
	if err != nil {
		log.Printf("revoking an S3 key: %v", err)
		fail(w, 500, "couldn't revoke the key")
		return
	}
	log.Printf("%s revoked S3 key %s", user, id)
	w.WriteHeader(204)
}
