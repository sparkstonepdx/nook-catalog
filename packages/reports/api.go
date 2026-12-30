package main

// Reading problems from a script or an assistant, and marking them done: with a token made for this app on nook's
// dashboard, one this app made before nook did (tokens.go), or an app's own NOOK_TOKEN, which reads that app's.

import (
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
)

// What a token made on nook's dashboard is for and can do, as this app's catalog entry has it.
const (
	forEveryApp  = "all"
	forOneApp    = "app:"
	scopeRead    = "read"
	scopeResolve = "resolve"
)

// access is what whoever's asking may do. An empty app is every app.
type access struct {
	app        string
	canRead    bool
	canResolve bool
}

func (allowed access) covers(app string) bool { return allowed.app == "" || allowed.app == app }

func (s *server) accessOf(w http.ResponseWriter, r *http.Request) (allowed access, ok bool) {
	if app := r.Header.Get("X-Nook-App"); appPattern.MatchString(app) {
		return access{app: app, canRead: true}, true
	}
	if target := r.Header.Get("X-Nook-Token-For"); target != "" {
		app, isOneApp := strings.CutPrefix(target, forOneApp)
		if target != forEveryApp && !(isOneApp && appPattern.MatchString(app)) {
			fail(w, http.StatusForbidden, "that token isn't for an app or for every app")
			return access{}, false
		}
		if !isOneApp {
			app = ""
		}
		scopes := strings.Fields(r.Header.Get("X-Nook-Token-Scopes"))
		return access{app: app, canRead: slices.Contains(scopes, scopeRead), canResolve: slices.Contains(scopes, scopeResolve)}, true
	}
	sent, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !isBearer {
		fail(w, http.StatusUnauthorized, "send a token made on your nook dashboard, under Tokens: Authorization: Bearer $REPORTS_TOKEN")
		return access{}, false
	}
	token, err := s.tokens.find(strings.TrimSpace(sent), s.now())
	if errors.Is(err, errNoToken) {
		if !s.limits.allow("wrong tokens "+clientAddress(r), wrongTokensPerHour, s.now()) {
			fail(w, http.StatusTooManyRequests, "too many wrong tokens: try again in an hour")
			return access{}, false
		}
		fail(w, http.StatusUnauthorized, "that token isn't one of this server's: it may have been revoked")
		return access{}, false
	}
	if err != nil {
		failInside(w, err)
		return access{}, false
	}
	return access{app: token.App, canRead: true, canResolve: token.CanResolve}, true
}

func (s *server) api(w http.ResponseWriter, r *http.Request) {
	allowed, ok := s.accessOf(w, r)
	if !ok {
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")[1:]
	isRead, isProblem := r.Method == http.MethodGet, parts[0] == "problems"
	if len(parts) > 1 && !allowed.covers(parts[1]) {
		fail(w, http.StatusForbidden, "that token is for "+allowed.app)
		return
	}
	if isRead && !allowed.canRead {
		fail(w, http.StatusForbidden, "that token can't read problems")
		return
	}
	switch {
	case isProblem && len(parts) == 1 && isRead:
		s.listProblems(w, r, allowed)
	case isProblem && len(parts) == 3 && isRead:
		s.getProblem(w, parts[1], parts[2])
	case isProblem && len(parts) == 4 && r.Method == http.MethodPost && (parts[3] == "done" || parts[3] == "open"):
		if !allowed.canResolve {
			fail(w, http.StatusForbidden, "that token can't mark problems done")
			return
		}
		if err := s.store.setDone(parts[1], parts[2], parts[3] == "done"); err != nil {
			failInside(w, err)
			return
		}
		if !allowed.canRead {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.getProblem(w, parts[1], parts[2])
	case parts[0] == "screenshots" && len(parts) == 4 && isRead:
		s.serveScreenshot(w, parts[1], parts[2], parts[3])
	default:
		fail(w, http.StatusNotFound, "not found")
	}
}

// listProblems is the open ones, or the done ones with ?done=1.
func (s *server) listProblems(w http.ResponseWriter, r *http.Request, allowed access) {
	app := r.URL.Query().Get("app")
	if app == "" {
		app = allowed.app
	}
	if !allowed.covers(app) {
		fail(w, http.StatusForbidden, "that token is for "+allowed.app)
		return
	}
	wantsDone := r.URL.Query().Get("done") == "1"
	list := []Summary{}
	for _, problem := range s.store.problems(app) {
		if problem.Done == wantsDone {
			list = append(list, problem)
		}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) getProblem(w http.ResponseWriter, app, id string) {
	problem, err := s.store.problem(app, id)
	if err != nil {
		failInside(w, err)
		return
	}
	for i := range problem.Reports {
		if name := problem.Reports[i].Screenshot; name != "" {
			problem.Reports[i].Screenshot = "/v1/screenshots/" + app + "/" + id + "/" + name
		}
	}
	writeJSON(w, http.StatusOK, problem)
}

func failInside(w http.ResponseWriter, err error) {
	if errors.Is(err, errNoProblem) {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	log.Print(err)
	fail(w, http.StatusInternalServerError, "something went wrong here")
}
