// NetBird for nook: writes the server's settings from the app's own, then becomes NetBird's server (embedded at
// release, bin/netbird-server.gz), which serves the dashboard, API, signal, relay and logins on the site's one port and
// STUN on UDP 3478.
//
// Everything it keeps is in ~/data. secrets.json there holds the key the database is encrypted with.
package main

import (
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"syscall"
)

const (
	embeddedServer = "bin/netbird-server.gz"
	stunPort       = 3478
	keyBytes       = 32
	caddyAddress   = "127.0.0.1/32"
)

//go:embed bin
var bin embed.FS

func main() {
	home := os.Getenv("HOME")
	server, err := prepare(bin, home, os.Getenv("SITE_HOST"), os.Getenv("PORT"))
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(syscall.Exec(server, []string{server, "--config", configPath(home)}, os.Environ()))
}

func dataFolder(home string) string { return filepath.Join(home, "data") }
func configPath(home string) string { return filepath.Join(dataFolder(home), "config.yaml") }

// prepare puts the server and its config in place and returns the server's path.
func prepare(files fs.FS, home, host, port string) (string, error) {
	if home == "" || host == "" || port == "" {
		return "", errors.New("HOME, SITE_HOST and PORT have to be set; nook sets them")
	}
	if err := os.MkdirAll(dataFolder(home), 0o700); err != nil {
		return "", err
	}
	secrets, err := loadSecrets(filepath.Join(dataFolder(home), "secrets.json"))
	if err != nil {
		return "", err
	}
	config, err := json.MarshalIndent(serverConfig(dataFolder(home), host, port, secrets), "", "  ")
	if err != nil {
		return "", err
	}
	if err := writeFile(configPath(home), config, 0o600); err != nil {
		return "", err
	}
	return installServer(files, home)
}

type secrets struct {
	Relay         string `json:"relay"`
	Database      string `json:"database"`
	SessionCookie string `json:"sessionCookie"`
}

// loadSecrets reads the secrets, making them on the first start only: with a new database key, what's already
// encrypted can't be read again.
func loadSecrets(path string) (secrets, error) {
	var kept secrets
	text, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(text, &kept); err != nil {
			return kept, fmt.Errorf("%s: %w", path, err)
		}
		if kept.Relay == "" || kept.Database == "" || kept.SessionCookie == "" {
			return kept, fmt.Errorf("%s is missing a secret: restore it from a backup", path)
		}
		return kept, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return kept, err
	}
	kept = secrets{Relay: newKey(), Database: newKey(), SessionCookie: newKey()}
	text, err = json.MarshalIndent(kept, "", "  ")
	if err != nil {
		return kept, err
	}
	return kept, writeFile(path, text, 0o600)
}

func newKey() string {
	key := make([]byte, keyBytes)
	rand.Read(key)
	return base64.StdEncoding.EncodeToString(key)
}

type object = map[string]any

// serverConfig is the server's config.yaml (JSON is YAML too), as NetBird's getting-started.sh writes it. The admin's
// login isn't in it: the server reads that from the environment, once.
func serverConfig(data, host, port string, keys secrets) object {
	origin := "https://" + host
	return object{"server": object{
		"listenAddress":           "127.0.0.1:" + port,
		"exposedAddress":          origin + ":443",
		"stunPorts":               []int{stunPort},
		"logLevel":                "info",
		"logFile":                 "console",
		"authSecret":              keys.Relay,
		"dataDir":                 data,
		"disableAnonymousMetrics": true,
		"disableGeoliteUpdate":    true, // checking for a new one at each start stops the server when NetBird's site is down
		"auth": object{
			"issuer":                     origin + "/oauth2",
			"signKeyRefreshEnabled":      true,
			"sessionCookieEncryptionKey": keys.SessionCookie,
			"dashboardRedirectURIs":      []string{origin + "/nb-auth", origin + "/nb-silent-auth"},
			"cliRedirectURIs":            []string{"http://localhost:53000/"},
		},
		"reverseProxy": object{
			"trustedHTTPProxies": []string{caddyAddress},
			"trustedPeers":       []string{caddyAddress},
		},
		"store": object{"engine": "sqlite", "encryptionKey": keys.Database},
	}}
}

// installServer unpacks the embedded server to ~/bin, unless the one there came from the same archive.
func installServer(files fs.FS, home string) (string, error) {
	archive, err := fs.ReadFile(files, embeddedServer)
	if err != nil {
		return "", fmt.Errorf("this build has no server in it (%s); the release build adds it", embeddedServer)
	}
	sum := sha256.Sum256(archive)
	version := hex.EncodeToString(sum[:])
	server := filepath.Join(home, "bin", "netbird-server")
	versionFile := server + ".sha256"
	if installed, err := os.ReadFile(versionFile); err == nil && string(installed) == version {
		if _, err := os.Stat(server); err == nil {
			return server, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(server), 0o755); err != nil {
		return "", err
	}
	if err := unpack(files, server); err != nil {
		return "", err
	}
	return server, writeFile(versionFile, []byte(version), 0o644)
}

func unpack(files fs.FS, path string) error {
	archive, err := files.Open(embeddedServer)
	if err != nil {
		return err
	}
	defer archive.Close()
	unzipped, err := gzip.NewReader(archive)
	if err != nil {
		return err
	}
	unfinished, err := os.OpenFile(path+".new", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(unfinished, unzipped)
	if err := errors.Join(err, unfinished.Close()); err != nil {
		return err
	}
	return os.Rename(unfinished.Name(), path)
}

func writeFile(path string, content []byte, mode fs.FileMode) error {
	unfinished := path + ".new"
	if err := os.WriteFile(unfinished, content, mode); err != nil {
		return err
	}
	return os.Rename(unfinished, path)
}
