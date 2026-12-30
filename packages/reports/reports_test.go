package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	*testing.T
	server  *server
	folder  string
	notices []string
	clock   time.Time
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{T: t, folder: t.TempDir(), clock: time.Date(2026, 12, 29, 21, 0, 0, 0, time.UTC)}
	f.restart()
	return f
}

func (f *fixture) restart() {
	f.Helper()
	store, err := openStore(f.folder)
	if err != nil {
		f.Fatal(err)
	}
	f.server = newServer(store, newTokenStore(f.folder), config{})
	f.server.now = func() time.Time { return f.clock }
	f.server.notify = func(problem Summary, _ Report) { f.notices = append(f.notices, noticeTitle(problem)) }
}

func (f *fixture) do(method, path, body string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://reports.example.com"+path, strings.NewReader(body))
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	f.server.ServeHTTP(w, r)
	return w
}

func (f *fixture) expect(w *httptest.ResponseRecorder, status int) string {
	f.Helper()
	if w.Code != status {
		f.Fatalf("got %d, want %d: %s", w.Code, status, w.Body)
	}
	return w.Body.String()
}

func (f *fixture) register(app string) {
	f.Helper()
	f.expect(f.do("GET", "/v1/config", "", "X-Nook-App", app), 200)
}

func (f *fixture) send(app string, report map[string]any) string {
	f.Helper()
	body, _ := json.Marshal(report)
	var answer struct{ ID string }
	json.Unmarshal([]byte(f.expect(f.do("POST", "/v1/send/"+app, string(body), "X-Forwarded-For", f.clock.String()), 200)), &answer)
	return answer.ID
}

func (f *fixture) problems(app string) []Problem {
	f.Helper()
	var list []Summary
	if err := json.Unmarshal([]byte(f.expect(f.do("GET", "/v1/problems", "", "X-Nook-App", app), 200)), &list); err != nil {
		f.Fatal(err)
	}
	problems := []Problem{}
	for _, summary := range list {
		var problem Problem
		if err := json.Unmarshal([]byte(f.expect(f.do("GET", "/v1/problems/"+app+"/"+summary.ID, "", "X-Nook-App", app), 200)), &problem); err != nil {
			f.Fatal(err)
		}
		problems = append(problems, problem)
	}
	return problems
}

func (f *fixture) press(app, id, action string) *httptest.ResponseRecorder {
	return f.do("POST", "/problems/"+app+"/"+id+"/"+action, "", "X-Nook-User", "adam", "Origin", "https://reports.example.com")
}

func TestABuildAsksForItsConfigThenReportsArrive(t *testing.T) {
	f := newFixture(t)
	f.expect(f.do("POST", "/v1/send/kinlog", `{"message":"early"}`), 404)
	f.expect(f.do("GET", "/v1/config", ""), 401)
	config := f.expect(f.do("GET", "/v1/config", "", "X-Nook-App", "kinlog"), 200)
	if !strings.Contains(config, `"send":"https://reports.example.com/v1/send/kinlog"`) {
		t.Fatal(config)
	}
	f.send("kinlog", map[string]any{"message": "It broke", "stack": "at Likely", "build": "abc", "text": "Tapped combine", "log": "+1.0s Loaded", "details": map[string]string{"online": "true"}})
	f.restart()
	problems := f.problems("kinlog")
	if len(problems) != 1 || len(problems[0].Reports) != 1 {
		t.Fatalf("%+v", problems)
	}
	report := problems[0].Reports[0]
	if report.Text != "Tapped combine" || report.Stack != "at Likely" || report.Log != "+1.0s Loaded" || report.Details[0] != (Detail{"online", "true"}) {
		t.Fatalf("%+v", report)
	}
	f.register("wordbag")
	if others := f.problems("wordbag"); len(others) != 0 {
		t.Fatalf("an app sees another's: %+v", others)
	}
}

func TestAnyOriginCanSend(t *testing.T) {
	f := newFixture(t)
	f.register("kinlog")
	preflight := f.do("OPTIONS", "/v1/send/kinlog", "")
	f.expect(preflight, 204)
	if preflight.Header().Get("Access-Control-Allow-Origin") != "*" || preflight.Header().Get("Access-Control-Allow-Headers") != "Content-Type" {
		t.Fatal(preflight.Header())
	}
	if refused := f.do("POST", "/v1/send/nobody", "{}"); refused.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatal("an app can't read why it was refused")
	}
	if page := f.do("GET", "/", "", "X-Nook-User", "adam"); page.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("other sites can read the pages")
	}
}

func TestRepeatsAreOneProblemAndOnlyNewsIsToldOnce(t *testing.T) {
	f := newFixture(t)
	f.register("kinlog")
	first := f.send("kinlog", map[string]any{"message": "Took 812 ms", "build": "one"})
	second := f.send("kinlog", map[string]any{"message": "Took 90 ms", "build": "two"})
	other := f.send("kinlog", map[string]any{"message": "Something else", "build": "two"})
	if first != second || first == other {
		t.Fatal(first, second, other)
	}
	if len(f.notices) != 2 {
		t.Fatal(f.notices)
	}
	for _, problem := range f.problems("kinlog") {
		if problem.ID == first && (problem.Count != 2 || strings.Join(problem.Builds, " ") != "one two") {
			t.Fatalf("%+v", problem.Summary)
		}
	}
}

func TestDoneStaysDoneUntilItsBackInANewVersion(t *testing.T) {
	f := newFixture(t)
	f.register("kinlog")
	id := f.send("kinlog", map[string]any{"message": "It broke", "build": "old"})
	f.expect(f.press("kinlog", id, "done"), 303)
	f.send("kinlog", map[string]any{"message": "It broke", "build": "old"})
	if len(f.problems("kinlog")) != 0 || len(f.notices) != 1 {
		t.Fatal("a phone still on the old version brought it back", f.notices)
	}
	f.restart()
	f.send("kinlog", map[string]any{"message": "It broke", "build": "new"})
	if len(f.problems("kinlog")) != 1 || f.notices[len(f.notices)-1] != "Back in kinlog" {
		t.Fatal(f.notices)
	}
}

func TestWhatAnyoneCanSendHasLimits(t *testing.T) {
	f := newFixture(t)
	f.register("kinlog")
	id := f.send("kinlog", map[string]any{"message": strings.Repeat("é", messageLimit), "log": strings.Repeat("old ", logLimit/4) + "the end"})
	report := f.problems("kinlog")[0].Reports[0]
	if len(report.Message) != messageLimit || len(report.Log) > logLimit || !strings.HasSuffix(report.Log, "the end") {
		t.Fatal(len(report.Message), len(report.Log))
	}
	f.expect(f.do("POST", "/v1/send/kinlog", `{"message":"`+strings.Repeat("x", bodyLimit)+`"}`), 413)
	f.expect(f.do("POST", "/v1/send/kinlog", `{"message":"  "}`), 400)
	f.expect(f.do("POST", "/v1/send/kinlog", `nonsense`), 400)

	for sent := 0; sent < reportsKept+5; sent++ {
		f.clock = f.clock.Add(time.Hour)
		f.send("kinlog", map[string]any{"message": strings.Repeat("é", messageLimit)})
	}
	problem, _ := f.server.store.problem("kinlog", id)
	if len(problem.Reports) != reportsKept || problem.Count != reportsKept+6 {
		t.Fatal(len(problem.Reports), problem.Count)
	}
}

func TestAnOpenProblemIsKeptUntilItsDone(t *testing.T) {
	f := newFixture(t)
	f.register("kinlog")
	named := func(number int) map[string]any {
		return map[string]any{"message": "problem " + string(rune('一'+number))}
	}
	first := f.send("kinlog", named(0))
	for number := 1; number < openKept; number++ {
		f.clock = f.clock.Add(time.Hour)
		f.send("kinlog", named(number))
	}
	f.expect(f.do("POST", "/v1/send/kinlog", `{"message":"one too many"}`), 507)
	f.send("kinlog", named(3))
	if !strings.Contains(f.expect(f.do("GET", "/", "", "X-Nook-User", "adam"), 200), "kinlog is full") {
		t.Fatal("nobody's told")
	}
	f.expect(f.press("kinlog", first, "done"), 303)
	f.send("kinlog", map[string]any{"message": "one too many"})
	if _, err := f.server.store.problem("kinlog", first); err != nil {
		t.Fatal("a done one was dropped with room to spare", err)
	}
	for _, problem := range f.server.store.problems("kinlog") {
		if !problem.Done {
			f.expect(f.press("kinlog", problem.ID, "done"), 303)
		}
	}
	if kept := f.server.store.problems("kinlog"); len(kept) != doneKept {
		t.Fatal(len(kept))
	}
}

const jpeg = "\xff\xd8\xff\xe0 a picture"

func dataURL(content string) string {
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString([]byte(content))
}

func TestScreenshots(t *testing.T) {
	f := newFixture(t)
	f.register("kinlog")
	id := f.send("kinlog", map[string]any{"message": "It broke", "screenshot": dataURL(jpeg)})
	link := f.problems("kinlog")[0].Reports[0].Screenshot
	shown := f.do("GET", link, "", "X-Nook-App", "kinlog")
	if f.expect(shown, 200) != jpeg || shown.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatal(shown.Header())
	}
	page := strings.TrimPrefix(link, "/v1")
	f.expect(f.do("GET", page, "", "X-Nook-User", "adam"), 200)
	f.expect(f.do("GET", page, ""), 401)
	f.expect(f.do("GET", link, "", "X-Nook-App", "wordbag"), 403)

	for _, notAPicture := range []string{dataURL("<script>alert(1)</script>"), "data:image/jpeg;base64,???", "nonsense", dataURL(jpeg + strings.Repeat("x", screenshotLimit))} {
		f.send("kinlog", map[string]any{"message": "It broke", "screenshot": notAPicture})
	}
	for _, report := range f.problems("kinlog")[0].Reports[:4] {
		if report.Screenshot != "" {
			t.Fatal("kept something that isn't a picture")
		}
	}

	files := func() int {
		entries, _ := os.ReadDir(f.server.store.screenshotFolder("kinlog", id))
		return len(entries)
	}
	for sent := 0; sent < screenshotsKept+2; sent++ {
		f.clock = f.clock.Add(time.Hour)
		f.send("kinlog", map[string]any{"message": "It broke", "screenshot": dataURL(jpeg)})
	}
	if files() != screenshotsKept {
		t.Fatal(files())
	}
	for sent := 0; sent < reportsKept; sent++ {
		f.send("kinlog", map[string]any{"message": "It broke"})
	}
	if files() != 0 {
		t.Fatal("a report that's gone left its screenshot", files())
	}
	f.send("kinlog", map[string]any{"message": "It broke", "screenshot": dataURL(jpeg)})
	f.expect(f.press("kinlog", id, "delete"), 303)
	if files() != 0 {
		t.Fatal("deleting left its screenshot")
	}
}

// makeToken puts a token in the store, as this app made them before nook did.
func (f *fixture) makeToken(name, app string, canResolve bool) string {
	f.Helper()
	secret := "reports_" + hashOf(name+app)
	hash := hashOf(secret)
	tokens, err := f.server.tokens.load()
	if err == nil {
		err = f.server.tokens.save(append(tokens, Token{ID: hash[:12], Hash: hash, Name: name, App: app, CanResolve: canResolve, By: "adam", Created: f.clock}))
	}
	if err != nil {
		f.Fatal(err)
	}
	return "Bearer " + secret
}

func TestATokenFromTheDashboardDoesWhatItsScopesSay(t *testing.T) {
	f := newFixture(t)
	f.register("kinlog")
	f.register("wordbag")
	kinlog := f.send("kinlog", map[string]any{"message": "It broke", "screenshot": dataURL(jpeg)})
	f.send("wordbag", map[string]any{"message": "It broke"})
	ask := func(target, scopes, method, path string) *httptest.ResponseRecorder {
		return f.do(method, path, "", "X-Nook-Token-For", target, "X-Nook-Token-Scopes", scopes)
	}
	problem := "/v1/problems/kinlog/" + kinlog

	if list := f.expect(ask("app:kinlog", "read", "GET", "/v1/problems"), 200); !strings.Contains(list, `"app":"kinlog"`) || strings.Contains(list, "wordbag") {
		t.Fatal(list)
	}
	f.expect(ask("app:wordbag", "read resolve", "GET", problem), 403)
	f.expect(ask("app:wordbag", "read resolve", "POST", problem+"/done"), 403)
	f.expect(ask("app:kinlog", "read", "POST", problem+"/done"), 403)
	f.expect(ask("app:kinlog", "read resolve", "GET", "/"), 401)
	f.expect(ask("app:kinlog", "read resolve", "GET", "/v1/config"), 401)
	for _, path := range []string{"/v1/problems", problem, "/v1/screenshots/kinlog/" + kinlog + "/0000000000000000"} {
		f.expect(ask("app:kinlog", "resolve", "GET", path), 403)
		f.expect(ask("all", "", "GET", path), 403)
	}
	for _, target := range []string{"name:kinlog", "app:", "app:../kinlog", "kinlog", "everything"} {
		f.expect(ask(target, "read resolve", "GET", "/v1/problems"), 403)
	}

	if list := f.expect(ask("all", "read", "GET", "/v1/problems"), 200); !strings.Contains(list, "wordbag") || !strings.Contains(list, "kinlog") {
		t.Fatal(list)
	}
	if said := f.expect(ask("app:kinlog", "resolve", "POST", problem+"/done"), 204); said != "" {
		t.Fatal("a token that can't read was sent the problem", said)
	}
	f.expect(ask("all", "read resolve", "POST", problem+"/open"), 200)
}

func TestTheTokensPageOnlyHasOlderTokens(t *testing.T) {
	f := newFixture(t)
	tokensPage := func() string { return f.expect(f.do("GET", "/tokens", "", "X-Nook-User", "adam"), 200) }
	if page := tokensPage(); !strings.Contains(page, "on your nook dashboard") || strings.Contains(page, "Made here before") {
		t.Fatal(page)
	}
	f.makeToken("Claude", "kinlog", false)
	if page := tokensPage(); !strings.Contains(page, "Made here before") || !strings.Contains(page, "Claude") {
		t.Fatal(page)
	}
	f.expect(f.do("POST", "/tokens", "name=Claude&app=*", "X-Nook-User", "adam", "Origin", "https://reports.example.com", "Content-Type", "application/x-www-form-urlencoded"), 404)
}

// Tokens from before nook made them keep working.
func TestATokenDoesWhatItWasMadeForAndNoMore(t *testing.T) {
	f := newFixture(t)
	f.register("kinlog")
	f.register("wordbag")
	kinlog := f.send("kinlog", map[string]any{"message": "It broke", "screenshot": dataURL(jpeg)})
	wordbag := f.send("wordbag", map[string]any{"message": "It broke"})
	reads := f.makeToken("Claude", "kinlog", false)
	resolves := f.makeToken("Claude", "", true)
	ask := func(token, method, path string) *httptest.ResponseRecorder {
		return f.do(method, path, "", "Authorization", token)
	}

	if list := f.expect(ask(reads, "GET", "/v1/problems"), 200); !strings.Contains(list, `"app":"kinlog"`) || strings.Contains(list, "wordbag") {
		t.Fatal(list)
	}
	f.expect(ask(reads, "GET", "/v1/problems?app=wordbag"), 403)
	f.expect(ask(reads, "GET", "/v1/problems/wordbag/"+wordbag), 403)
	f.expect(ask(reads, "GET", "/v1/screenshots/wordbag/"+wordbag+"/0000000000000000"), 403)
	f.expect(ask(reads, "POST", "/v1/problems/kinlog/"+kinlog+"/done"), 403)
	f.expect(ask(reads, "GET", "/v1/config"), 401)
	f.expect(ask(reads, "GET", "/"), 401)
	f.expect(ask(reads, "POST", "/tokens"), 401)

	if list := f.expect(ask(resolves, "GET", "/v1/problems"), 200); !strings.Contains(list, "wordbag") {
		t.Fatal(list)
	}
	f.expect(ask(resolves, "POST", "/v1/problems/kinlog/"+kinlog+"/done"), 200)
	f.expect(ask(resolves, "POST", "/v1/problems/kinlog/"+kinlog+"/delete"), 404)
	if list := f.expect(ask(reads, "GET", "/v1/problems?done=1"), 200); !strings.Contains(list, kinlog) {
		t.Fatal(list)
	}
	f.expect(f.do("POST", "/v1/problems/wordbag/"+wordbag+"/done", "", "X-Nook-App", "wordbag"), 403)

	stored, _ := os.ReadFile(f.server.tokens.path)
	if strings.Contains(string(stored), strings.TrimPrefix(reads, "Bearer ")) {
		t.Fatal("the token itself is on disk")
	}
	f.expect(f.do("POST", "/tokens/"+hashOf(strings.TrimPrefix(reads, "Bearer "))[:12]+"/revoke", "", "X-Nook-User", "adam", "Origin", "https://reports.example.com"), 303)
	f.expect(ask(reads, "GET", "/v1/problems"), 401)
	f.expect(ask(resolves, "GET", "/v1/problems"), 200)
	for wrong := 0; wrong < wrongTokensPerHour; wrong++ {
		ask("Bearer reports_nonsense", "GET", "/v1/problems")
	}
	f.expect(ask("Bearer reports_nonsense", "GET", "/v1/problems"), 429)
	f.expect(ask(resolves, "GET", "/v1/problems"), 200)
}

func TestOnePersonCantFloodIt(t *testing.T) {
	f := newFixture(t)
	f.register("kinlog")
	send := func(address string) int {
		return f.do("POST", "/v1/send/kinlog", `{"message":"x"}`, "X-Forwarded-For", "9.9.9.9, "+address).Code
	}
	for sent := 0; sent < reportsPerPersonPerHour; sent++ {
		if code := send("1.1.1.1"); code != 200 {
			t.Fatal(sent, code)
		}
	}
	if send("1.1.1.1") != 429 || send("2.2.2.2") != 200 {
		t.Fatal("the limit is per person")
	}
	f.clock = f.clock.Add(time.Hour)
	if send("1.1.1.1") != 200 {
		t.Fatal("an hour later they can send again")
	}
}

func TestPagesNeedALoginAndComeFromHere(t *testing.T) {
	f := newFixture(t)
	f.register("kinlog")
	id := f.send("kinlog", map[string]any{"message": "<script>alert(1)</script>", "text": "<b>bold</b>"})
	page := "/problems/kinlog/" + id
	f.expect(f.do("GET", "/", ""), 401)
	f.expect(f.do("GET", page, "", "X-Nook-App", "kinlog"), 401)
	for _, path := range []string{"/", "/?app=kinlog", page} {
		if shown := f.expect(f.do("GET", path, "", "X-Nook-User", "adam"), 200); strings.Contains(shown, "<script>") || strings.Contains(shown, "<b>") || !strings.Contains(shown, "&lt;script&gt;") {
			t.Fatal(path, shown)
		}
	}
	for _, origin := range []string{"", "null", "https://evil.example.com", "https://xreports.example.com"} {
		f.expect(f.do("POST", page+"/delete", "", "X-Nook-User", "adam", "Origin", origin), 403)
	}
	for _, path := range []string{"/problems/kinlog/0000000000000000", "/problems/..%2f..%2fetc/passwd", "/problems/nobody/" + id} {
		f.expect(f.do("GET", path, "", "X-Nook-User", "adam"), 404)
	}
	f.expect(f.press("kinlog", id, "delete"), 303)
	f.expect(f.do("GET", page, "", "X-Nook-User", "adam"), 404)
}

func TestThePushSaysWhatAndLinksToIt(t *testing.T) {
	var got http.Header
	var body string
	ntfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, _ := io.ReadAll(r.Body)
		got, body = r.Header, string(content)
	}))
	defer ntfy.Close()
	settings := config{URL: "https://reports.example.com", PushURL: ntfy.URL, PushToken: "secret"}
	if err := settings.push(Summary{App: "kinlog", ID: "abc", Count: 1}, Report{Message: "It broke", Text: "Tapped combine"}); err != nil {
		t.Fatal(err)
	}
	if got.Get("Title") != "New error in kinlog" || got.Get("Click") != "https://reports.example.com/problems/kinlog/abc" || got.Get("Authorization") != "Bearer secret" || body != "It broke\n\"Tapped combine\"" {
		t.Fatal(fmt.Sprint(got), body)
	}
}
