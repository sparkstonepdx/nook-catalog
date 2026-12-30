// reports takes error reports from every app on a nook server. An app's build asks for its config with NOOK_TOKEN;
// the app then posts what went wrong from wherever it runs, and reports groups repeats of the same error, tells you
// about new ones, and lists them behind nook's login.
//
// Behind nook's login ({"auth": "nook-login", "ownTokens": true}): a build arrives with X-Nook-App, a person with
// X-Nook-User, a token made for this app on nook's dashboard with X-Nook-Token-For and X-Nook-Token-Scopes, and one
// this app made before nook did (tokens.go) in Authorization. Only /v1/send/ is open, for people using
// the apps, so it's rate-limited and everything it keeps has a limit.
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type config struct {
	URL         string // its own address, for links in notices
	SMTPURL     string // from the bound email service
	NotifyEmail string
	NotifyFrom  string
	PushURL     string // from the bound notify service (ntfy)
	PushToken   string
}

func env(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func main() {
	directory := env("REPORTS_DATA", filepath.Join(env("HOME", "."), "data", "reports"))
	store, err := openStore(directory)
	if err != nil {
		log.Fatalf("opening %s: %v", directory, err)
	}
	settings := config{SMTPURL: env("SMTP_URL", ""), NotifyEmail: env("NOTIFY_EMAIL", ""), NotifyFrom: env("NOTIFY_FROM", ""),
		PushURL: env("NOTIFY_URL", ""), PushToken: env("NOTIFY_TOKEN", "")}
	if host := env("SITE_HOST", ""); host != "" {
		settings.URL = "https://" + host
	}
	if settings.NotifyEmail != "" && (settings.SMTPURL == "" || settings.NotifyFrom == "") {
		log.Print("NOTIFY_EMAIL is set but email can't go out: bind an email service (Mail relay) and set NOTIFY_FROM")
	}
	httpServer := &http.Server{Addr: "127.0.0.1:" + env("PORT", "8080"), Handler: newServer(store, newTokenStore(directory), settings),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute}
	log.Printf("reports: serving on %s, data in %s", httpServer.Addr, directory)
	log.Fatal(httpServer.ListenAndServe())
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
