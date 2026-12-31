package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// How long a broadcast's id is remembered. A build that offers the same announcement again within this time sends
// nothing, so a deploy can offer everything recent without keeping track of what has gone out.
const broadcastMemory = 180 * 24 * time.Hour

var broadcastIDRE = regexp.MustCompile(`^[A-Za-z0-9/_.:-]{1,200}$`)

// broadcastScope is what a token made on the nook dashboard needs to send one (apps/push.json, "tokens").
const broadcastScope = "announce"

// broadcaster is the app a request may announce for: the one whose NOOK_TOKEN it carries, or the one a dashboard
// token with the announce scope was made for. A dashboard token for every app has to name one, with ?app=.
func broadcaster(r *http.Request) string {
	if app := r.Header.Get("X-Nook-App"); app != "" {
		return app
	}
	if !slices.Contains(strings.Fields(r.Header.Get("X-Nook-Token-Scopes")), broadcastScope) {
		return ""
	}
	if r.Header.Get("X-Nook-Token-For") == "all" {
		return r.URL.Query().Get("app")
	}
	app, _ := strings.CutPrefix(r.Header.Get("X-Nook-Token-For"), "app:")
	return app
}

// POST /v1/broadcast (token): {"id": "notices/water-main", "payload": ..., "ttl"?, "urgency"?, "topic"?}
// One push to every device subscribed to the app, once per id. It queues a push per device and answers straight away;
// the scheduler sends them, with its usual retries.
func (s *server) broadcast(w http.ResponseWriter, r *http.Request) {
	app := broadcaster(r)
	if !appRE.MatchString(app) {
		fail(w, 403, "that token can't send announcements: use the app's NOOK_TOKEN, or make one for the app on the nook dashboard with the announce scope")
		return
	}
	var in struct {
		message
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxPayload+2048)).Decode(&in); err != nil {
		fail(w, 400, "send JSON: {\"id\": \"...\", \"payload\": ...}")
		return
	}
	if !broadcastIDRE.MatchString(in.ID) {
		fail(w, 400, "id is required: what this announcement is, up to 200 letters, digits and / _ . : -. The same id is only sent once")
		return
	}
	if problem := in.message.check(); problem != "" {
		fail(w, 400, problem)
		return
	}
	if len(in.Payload) > maxEncryptedNative {
		fail(w, 400, fmt.Sprintf("payload is %d bytes; a broadcast's limit is %d, so it fits every kind of device", len(in.Payload), maxEncryptedNative))
		return
	}

	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	now := s.now().UTC()
	sent := s.st.Broadcasts[app]
	if sent == nil {
		sent = map[string]time.Time{}
		s.st.Broadcasts[app] = sent
	}
	for id, at := range sent {
		if now.Sub(at) > broadcastMemory {
			delete(sent, id)
		}
	}
	if at, already := sent[in.ID]; already {
		writeJSON(w, 200, map[string]any{"alreadySent": at.Format(time.RFC3339)})
		return
	}

	queued := 0
	for handle, sub := range s.st.Subs {
		if sub.App == app {
			s.st.Jobs = append(s.st.Jobs, &job{ID: randomID(12), Handle: handle, At: now, Msg: in.message})
			queued++
		}
	}
	sent[in.ID] = now
	if err := s.st.save(); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 202, map[string]int{"queued": queued})
}
