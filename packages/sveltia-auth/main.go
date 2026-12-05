// sveltia-auth signs people in to Sveltia CMS (and Decap CMS) with GitHub, for sites whose CMS edits a GitHub
// repository. It's a Go port of sveltia-cms-auth (github.com/sveltia/sveltia-cms-auth, MIT), the Cloudflare Worker
// Sveltia recommends, so the same CMS config works: point the backend's base_url here.
//
// The CMS opens /auth in a popup; that redirects to GitHub, GitHub redirects back to /callback with a code, and the
// page there trades it for a token and hands it to the window that opened the popup, if that window's site is one
// of ALLOWED_DOMAINS. A GitHub App's tokens expire; the CMS refreshes them by POSTing to /auth.
package main

import (
	"log"
	"net/http"
	"os"
	"strings"
)

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func main() {
	cfg := config{
		ClientID:      env("GITHUB_CLIENT_ID", ""),
		ClientSecret:  env("GITHUB_CLIENT_SECRET", ""),
		Host:          env("GITHUB_HOSTNAME", "github.com"),
		AllowWorkflow: env("GITHUB_ALLOW_WORKFLOW_SCOPE", "") == "true",
		Domains:       domainPatterns(env("ALLOWED_DOMAINS", "")),
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		log.Print("GITHUB_CLIENT_ID or GITHUB_CLIENT_SECRET isn't set: sign-ins will fail until both are")
	}
	if len(cfg.Domains) == 0 {
		log.Print("ALLOWED_DOMAINS isn't set: any site can get a token through this, so set it to your sites' hostnames")
	}
	s := newServer(cfg)
	addr := "127.0.0.1:" + env("PORT", "8080")
	log.Printf("sveltia-auth listening on %s, for %s", addr, cfg.Host)
	log.Fatal(http.ListenAndServe(addr, s))
}
