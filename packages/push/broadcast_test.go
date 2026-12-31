package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestBroadcast(t *testing.T) {
	s, fp := setup(t)
	call(s, "GET", "/v1/config", "neighbors", "")
	call(s, "GET", "/v1/config", "wordbag", "")
	browser := newBrowser(t)
	for device := 0; device < 3; device++ {
		call(s, "POST", "/v1/subscribe/neighbors", "", subJSON(browser, fmt.Sprintf("https://fcm.googleapis.com/fcm/send/%d", device)))
	}
	call(s, "POST", "/v1/subscribe/wordbag", "", subJSON(browser, "https://fcm.googleapis.com/fcm/send/other-app"))

	announcement := `{"id":"notices/water-main","payload":{"title":"Water is off on Glisan"}}`
	if w := call(s, "POST", "/v1/broadcast", "", announcement); w.Code != 401 {
		t.Fatalf("broadcast without a token: %d", w.Code)
	}
	if w := call(s, "POST", "/v1/broadcast", "neighbors", `{"payload":1}`); w.Code != 400 {
		t.Fatalf("broadcast without an id: %d", w.Code)
	}
	if w := call(s, "POST", "/v1/broadcast", "neighbors", announcement); w.Code != 202 || !strings.Contains(w.Body.String(), `"queued":3`) {
		t.Fatalf("broadcast: %d %s", w.Code, w.Body)
	}
	s.runDue()
	if len(fp.got) != 3 {
		t.Fatalf("%d pushes went out, want one for each of the app's 3 devices", len(fp.got))
	}
	for _, request := range fp.got {
		if strings.HasSuffix(request.URL.Path, "other-app") {
			t.Fatal("another app's device got it")
		}
	}

	// the next deploy offers the same announcement again, after a restart
	reopened, err := openStore(strings.TrimSuffix(s.st.path, "/store.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.st = reopened
	if w := call(s, "POST", "/v1/broadcast", "neighbors", announcement); w.Code != 200 || !strings.Contains(w.Body.String(), "alreadySent") {
		t.Fatalf("the same id again: %d %s", w.Code, w.Body)
	}
	s.runDue()
	if len(fp.got) != 3 {
		t.Fatalf("the same announcement went out twice: %d pushes", len(fp.got))
	}

	// old ids are forgotten, so the file doesn't grow for ever
	s.now = func() time.Time { return time.Now().Add(broadcastMemory + time.Hour) }
	call(s, "POST", "/v1/broadcast", "neighbors", `{"id":"news/new-year","payload":1}`)
	if _, kept := s.st.Broadcasts["neighbors"]["notices/water-main"]; kept {
		t.Fatal("an id older than broadcastMemory was kept")
	}
}
