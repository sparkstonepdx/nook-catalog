package main

// The pages, for people logged in to nook: every problem, open ones first, and each one's reports.

import (
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

//go:embed pages/*.html
var pageFiles embed.FS

var pageTemplates = template.Must(template.New("").Funcs(template.FuncMap{
	"ago":     func(at time.Time) string { return ago(time.Since(at)) },
	"times":   times,
	"path":    problemPath,
	"version": version,
}).ParseFS(pageFiles, "pages/*.html"))

func problemPath(problem Summary) string { return "/problems/" + problem.App + "/" + problem.ID }

func times(count int) string {
	if count == 1 {
		return "1 report"
	}
	return fmt.Sprintf("%d reports", count)
}

func version(build string) string {
	if build == "" {
		return "unknown version"
	}
	return build
}

const day = 24 * time.Hour

func ago(since time.Duration) string {
	switch {
	case since < time.Minute:
		return "just now"
	case since < time.Hour:
		return fmt.Sprintf("%d min ago", int(since.Minutes()))
	case since < day:
		return fmt.Sprintf("%d h ago", int(since.Hours()))
	default:
		return fmt.Sprintf("%d d ago", int(since/day))
	}
}

func (s *server) pages(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("X-Nook-User") == "" {
		http.Error(w, "Open this with your nook login.", http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodPost && !fromHere(r) {
		http.Error(w, "That came from another site.", http.StatusForbidden)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	isProblem := len(parts) >= 3 && parts[0] == "problems"
	switch {
	case r.URL.Path == "/" && r.Method == http.MethodGet:
		s.home(w, r)
	case isProblem && len(parts) == 3 && r.Method == http.MethodGet:
		problem, err := s.store.problem(parts[1], parts[2])
		if err != nil {
			failPage(w, err)
			return
		}
		render(w, "problem.html", problem)
	case r.URL.Path == "/tokens" && r.Method == http.MethodGet:
		s.tokensPage(w, r)
	case len(parts) == 3 && parts[0] == "tokens" && parts[2] == "revoke" && r.Method == http.MethodPost:
		s.revokeToken(w, r, parts[1])
	case len(parts) == 4 && parts[0] == "screenshots" && r.Method == http.MethodGet:
		s.serveScreenshot(w, parts[1], parts[2], parts[3])
	case isProblem && len(parts) == 4 && r.Method == http.MethodPost:
		s.change(w, r, parts[1], parts[2], parts[3])
	default:
		http.NotFound(w, r)
	}
}

func (s *server) home(w http.ResponseWriter, r *http.Request) {
	app := r.URL.Query().Get("app")
	var open, done []Summary
	for _, problem := range s.store.problems(app) {
		if problem.Done {
			done = append(done, problem)
		} else {
			open = append(open, problem)
		}
	}
	render(w, "home.html", map[string]any{"App": app, "Apps": s.store.appNames(), "Open": open, "Done": done, "Full": s.store.fullApps(), "Most": openKept})
}

func (s *server) change(w http.ResponseWriter, r *http.Request, app, id, action string) {
	next := problemPath(Summary{App: app, ID: id})
	var err error
	switch action {
	case "done":
		err = s.store.setDone(app, id, true)
	case "open":
		err = s.store.setDone(app, id, false)
	case "delete":
		err = s.store.remove(app, id)
		next = "/"
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		failPage(w, err)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *server) serveScreenshot(w http.ResponseWriter, app, id, name string) {
	picture, err := s.store.screenshot(app, id, name)
	if err != nil {
		failPage(w, err)
		return
	}
	w.Header().Set("Content-Type", pictureType(picture))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(picture)
}

// fromHere keeps another site from posting with a logged-in person's cookie.
func fromHere(r *http.Request) bool {
	origin, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && origin.Host != "" && origin.Host == r.Host
}

func failPage(w http.ResponseWriter, err error) {
	if errors.Is(err, errNoProblem) || errors.Is(err, errNoToken) {
		http.Error(w, "That isn't here. It may have been deleted.", http.StatusNotFound)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pageTemplates.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("%s: %v", name, err)
	}
}
