// Package nook is what the server patch (server.patch) adds to NetBird's combined server: the dashboard, on the same
// port as everything else, and the first admin. fetch.sh copies it to combined/nook in NetBird's source.
package nook

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

const (
	settingsMarker  = "$AUTH_SUPPORTED_SCOPES" // in the built script that holds the dashboard's settings
	settingsSuffix  = ".js"
	trustedDomains  = "OidcTrustedDomains.js"
	trustedTemplate = trustedDomains + ".tmpl"
	notFoundPage    = "404.html"
)

var placeholder = regexp.MustCompile(`\$(USE_AUTH0|AUTH_[A-Z0-9_]+|NETBIRD_[A-Z0-9_]+)`)

// Dashboard serves NetBird's built dashboard for a server at address, as the nginx in NetBird's own image does: a
// file, or the page of that name, and never cached. The build has $NAMES where its settings go.
func Dashboard(files fs.FS, address string) (http.Handler, error) {
	origin, err := originOf(address)
	if err != nil {
		return nil, err
	}
	filled, err := fillSettings(files, dashboardSettings(origin))
	if err != nil {
		return nil, err
	}
	policy := contentSecurityPolicy(origin)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		header := w.Header()
		header.Set("Cache-Control", "no-store")
		header.Set("Content-Security-Policy", policy)
		header.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("X-Frame-Options", "SAMEORIGIN")

		name, content := find(files, filled, r.URL.Path)
		if name == "" {
			page, _ := read(files, filled, notFoundPage)
			header.Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			w.Write(page)
			return
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(content))
	}), nil
}

func originOf(address string) (string, error) {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme == "" || parsed.Hostname() == "" {
		return "", fmt.Errorf("%q isn't an address like https://netbird.example.com:443", address)
	}
	return parsed.Scheme + "://" + strings.TrimSuffix(parsed.Host, ":443"), nil
}

// dashboardSettings is what NetBird's getting-started.sh sets for its built-in logins. Any other name is left empty.
func dashboardSettings(origin string) map[string]string {
	return map[string]string{
		"USE_AUTH0":                      "false",
		"AUTH_AUDIENCE":                  "netbird-dashboard",
		"AUTH_CLIENT_ID":                 "netbird-dashboard",
		"AUTH_AUTHORITY":                 origin + "/oauth2",
		"AUTH_SUPPORTED_SCOPES":          "openid profile email groups",
		"AUTH_REDIRECT_URI":              "/nb-auth",
		"AUTH_SILENT_REDIRECT_URI":       "/nb-silent-auth",
		"NETBIRD_MGMT_API_ENDPOINT":      origin,
		"NETBIRD_MGMT_GRPC_API_ENDPOINT": origin,
		"NETBIRD_TOKEN_SOURCE":           "accessToken",
	}
}

// fillSettings is the dashboard files that have settings in them, filled in.
func fillSettings(files fs.FS, settings map[string]string) (map[string][]byte, error) {
	fill := func(text []byte) []byte {
		return placeholder.ReplaceAllFunc(text, func(name []byte) []byte { return []byte(settings[string(name[1:])]) })
	}
	filled := map[string][]byte{}
	hasSettings := false
	err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(name, settingsSuffix) {
			return err
		}
		text, err := fs.ReadFile(files, name)
		if err == nil && bytes.Contains(text, []byte(settingsMarker)) {
			filled[name] = fill(text)
			hasSettings = true
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if !hasSettings {
		return nil, fmt.Errorf("no file has %s: the dashboard's build changed", settingsMarker)
	}
	template, err := fs.ReadFile(files, trustedTemplate)
	if err != nil {
		return nil, err
	}
	filled[trustedDomains] = fill(template)
	return filled, nil
}

func find(files fs.FS, filled map[string][]byte, requested string) (name string, content []byte) {
	name = strings.TrimPrefix(path.Clean("/"+requested), "/")
	if name == "" {
		name = "index"
	}
	for _, candidate := range []string{name, name + ".html"} {
		if content, ok := read(files, filled, candidate); ok {
			return candidate, content
		}
	}
	return "", nil
}

func read(files fs.FS, filled map[string][]byte, name string) ([]byte, bool) {
	if content, ok := filled[name]; ok {
		return content, true
	}
	content, err := fs.ReadFile(files, name)
	return content, err == nil
}

// contentSecurityPolicy is NetBird's own, less the trackers only its hosted service uses.
func contentSecurityPolicy(origin string) string {
	websocket := "ws" + strings.TrimPrefix(origin, "http")
	return strings.Join([]string{
		"default-src 'none'",
		"connect-src 'self' " + websocket + " https://pkgs.netbird.io wss://*.netbird.io https://api.github.com/repos/netbirdio/netbird/releases/latest https://api.hetzner.cloud https://api.digitalocean.com",
		"frame-src 'self'",
		"script-src 'self' 'wasm-unsafe-eval' https://pkgs.netbird.io",
		"font-src 'self'",
		"img-src * data:",
		"manifest-src 'self'",
		"style-src 'self' 'unsafe-inline'",
		"frame-ancestors 'self'",
		"base-uri 'self'",
		"form-action 'self'",
	}, "; ")
}
