package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	bodyLimit    = 1 << 20
	messageLimit = 500
	stackLimit   = 4000
	buildLimit   = 64
	textLimit    = 2000
	logLimit     = 48 << 10
	detailsLimit = 20
	nameLimit    = 40
	valueLimit   = 300

	screenshotLimit = 700 << 10

	reportsPerPersonPerHour = 30
	reportsPerAppPerHour    = 600
	noticesPerAppPerHour    = 10
	wrongTokensPerHour      = 20
)

type server struct {
	store    *store
	tokens   *tokenStore
	settings config
	limits   *hourlyLimits
	now      func() time.Time
	notify   func(Summary, Report)
}

func newServer(store *store, tokens *tokenStore, settings config) *server {
	s := &server{store: store, tokens: tokens, settings: settings, limits: &hourlyLimits{}, now: time.Now}
	s.notify = func(problem Summary, report Report) { go settings.notify(problem, report) }
	return s
}

// hourlyLimits counts by the clock hour, and forgets everyone at the next one.
type hourlyLimits struct {
	mutex  sync.Mutex
	hour   time.Time
	counts map[string]int
}

func (l *hourlyLimits) allow(key string, most int, now time.Time) bool {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if hour := now.Truncate(time.Hour); !hour.Equal(l.hour) {
		l.hour, l.counts = hour, map[string]int{}
	}
	if l.counts[key] >= most {
		return false
	}
	l.counts[key]++
	return true
}

// clientAddress is the last entry of X-Forwarded-For: the one Caddy saw, which the client can't choose.
func clientAddress(r *http.Request) string {
	if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
		addresses := strings.Split(forwarded, ",")
		return strings.TrimSpace(addresses[len(addresses)-1])
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/v1/health":
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case strings.HasPrefix(path, "/v1/send/"):
		s.send(w, r, strings.TrimPrefix(path, "/v1/send/"))
	case path == "/v1/config" && r.Method == http.MethodGet:
		s.forApp(w, r, s.getConfig)
	case strings.HasPrefix(path, "/v1/"):
		s.api(w, r)
	default:
		s.pages(w, r)
	}
}

// forApp answers requests that came with an app's deploy token, which nook swaps for X-Nook-App.
func (s *server) forApp(w http.ResponseWriter, r *http.Request, answer func(http.ResponseWriter, *http.Request, string)) {
	app := r.Header.Get("X-Nook-App")
	if !appPattern.MatchString(app) {
		fail(w, http.StatusUnauthorized, "send your app's NOOK_TOKEN: Authorization: Bearer $NOOK_TOKEN")
		return
	}
	answer(w, r, app)
}

func (s *server) getConfig(w http.ResponseWriter, r *http.Request, app string) {
	if err := s.store.addApp(app); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"app": app, "send": "https://" + r.Host + "/v1/send/" + app})
}

type sentReport struct {
	Message string            `json:"message"`
	Stack   string            `json:"stack"`
	Build   string            `json:"build"`
	Text    string            `json:"text"`
	Details map[string]string `json:"details"`
	Log     string            `json:"log"`
	// Screenshot is a JPEG, PNG or WebP as a data URL.
	Screenshot string `json:"screenshot"`
}

func (sent sentReport) report(at time.Time) Report {
	report := Report{At: at.UTC(), Message: start(oneLine(sent.Message), messageLimit), Stack: start(sent.Stack, stackLimit),
		Build: start(oneLine(sent.Build), buildLimit), Text: start(strings.TrimSpace(sent.Text), textLimit), Log: end(sent.Log, logLimit)}
	for name, value := range sent.Details {
		report.Details = append(report.Details, Detail{start(oneLine(name), nameLimit), start(oneLine(value), valueLimit)})
	}
	sort.Slice(report.Details, func(i, j int) bool { return report.Details[i].Name < report.Details[j].Name })
	report.Details = report.Details[:min(len(report.Details), detailsLimit)]
	return report
}

// send takes a report from anyone using the app, on any origin. What's too long is cut rather than refused.
func (s *server) send(w http.ResponseWriter, r *http.Request, app string) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Access-Control-Max-Age", "86400")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "POST a report here")
		return
	}
	if !s.store.hasApp(app) {
		fail(w, http.StatusNotFound, "no such app here: its build asks for GET /v1/config first")
		return
	}
	now := s.now()
	if !s.limits.allow("person "+clientAddress(r), reportsPerPersonPerHour, now) || !s.limits.allow("app "+app, reportsPerAppPerHour, now) {
		fail(w, http.StatusTooManyRequests, "too many reports: try again in an hour")
		return
	}
	var sent sentReport
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyLimit)).Decode(&sent); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(w, http.StatusRequestEntityTooLarge, "that report is over 1 MB")
			return
		}
		fail(w, http.StatusBadRequest, `send JSON: {"message": "what went wrong"}`)
		return
	}
	report := sent.report(now)
	if report.Message == "" {
		fail(w, http.StatusBadRequest, "a report needs a message")
		return
	}
	problem, isNews, err := s.store.add(app, report, sent.picture())
	if errors.Is(err, errFull) {
		log.Printf("%s: %v", app, err)
		fail(w, http.StatusInsufficientStorage, err.Error())
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "couldn't keep that report")
		return
	}
	if isNews && s.limits.allow("notices "+app, noticesPerAppPerHour, now) {
		s.notify(problem, report)
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": problem.ID})
}

// picture is the screenshot's bytes, or nil when there's none, or it's too big or not a picture: the report still counts.
func (sent sentReport) picture() []byte {
	_, encoded, isDataURL := strings.Cut(sent.Screenshot, ";base64,")
	if !isDataURL {
		return nil
	}
	picture, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(picture) > screenshotLimit || pictureType(picture) == "" {
		return nil
	}
	return picture
}

// pictureType goes by the bytes, never by what the sender said.
func pictureType(picture []byte) string {
	switch found := http.DetectContentType(picture); found {
	case "image/jpeg", "image/png", "image/webp":
		return found
	default:
		return ""
	}
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

func start(text string, most int) string {
	if len(text) <= most {
		return text
	}
	for most > 0 && !utf8.RuneStart(text[most]) {
		most--
	}
	return text[:most]
}

// end keeps the end of a log, where the error is.
func end(text string, most int) string {
	if len(text) <= most {
		return text
	}
	from := len(text) - most
	for from < len(text) && !utf8.RuneStart(text[from]) {
		from++
	}
	return text[from:]
}
