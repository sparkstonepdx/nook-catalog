package nook

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func built() fstest.MapFS {
	return fstest.MapFS{
		"index.html":                 {Data: []byte("<p>home</p>")},
		"peers.html":                 {Data: []byte("<p>peers</p>")},
		"peers/page.txt":             {Data: []byte("peers data")},
		"404.html":                   {Data: []byte("<p>missing</p>")},
		"_next/static/settings.js":   {Data: []byte(`{"authAuthority":"$AUTH_AUTHORITY","scopes":"$AUTH_SUPPORTED_SCOPES","tracker":"$NETBIRD_HOTJAR_TRACK_ID","price":"$5"}`)},
		"_next/static/other.js":      {Data: []byte("$AUTH_AUTHORITY stays")},
		"OidcTrustedDomains.js.tmpl": {Data: []byte(`["$NETBIRD_MGMT_API_ENDPOINT"]`)},
	}
}

func TestDashboard(t *testing.T) {
	dashboard, err := Dashboard(built(), "https://netbird.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		path        string
		status      int
		contentType string
		body        string
	}{
		{"/", http.StatusOK, "text/html", "<p>home</p>"},
		{"/peers", http.StatusOK, "text/html", "<p>peers</p>"},
		{"/peers/", http.StatusOK, "text/html", "<p>peers</p>"},
		{"/peers/page.txt", http.StatusOK, "text/plain", "peers data"},
		{"/missing", http.StatusNotFound, "text/html", "<p>missing</p>"},
		{"/../../etc/passwd", http.StatusNotFound, "text/html", "<p>missing</p>"},
		{"/_next/static/settings.js", http.StatusOK, "text/javascript", `{"authAuthority":"https://netbird.example.com/oauth2","scopes":"openid profile email groups","tracker":"","price":"$5"}`},
		{"/_next/static/other.js", http.StatusOK, "text/javascript", "$AUTH_AUTHORITY stays"},
		{"/OidcTrustedDomains.js", http.StatusOK, "text/javascript", `["https://netbird.example.com"]`},
	} {
		response := httptest.NewRecorder()
		dashboard.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://x"+want.path, nil))
		if response.Code != want.status || response.Body.String() != want.body || !strings.HasPrefix(response.Header().Get("Content-Type"), want.contentType) {
			t.Errorf("%s: %d %s %q", want.path, response.Code, response.Header().Get("Content-Type"), response.Body)
		}
		if policy := response.Header().Get("Content-Security-Policy"); !strings.Contains(policy, "connect-src 'self' wss://netbird.example.com ") {
			t.Errorf("%s: policy %q", want.path, policy)
		}
	}
	response := httptest.NewRecorder()
	dashboard.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/", nil))
	if response.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", response.Code)
	}
}

func TestDashboardBuildChanged(t *testing.T) {
	files := built()
	delete(files, "_next/static/settings.js")
	if _, err := Dashboard(files, "https://netbird.example.com:443"); err == nil {
		t.Fatal("a dashboard with nowhere to put its settings can't log anyone in")
	}
}

func fakeAPI(setupRequired string, setupStatus int, setup *string) http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("GET /api/instance", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"setup_required":`+setupRequired+`}`)
	})
	api.HandleFunc("POST /api/setup", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*setup = string(body)
		w.WriteHeader(setupStatus)
		io.WriteString(w, "password must be at least 8 characters")
	})
	return api
}

func TestCreateAdmin(t *testing.T) {
	t.Setenv("NETBIRD_ADMIN_EMAIL", "you@example.com")
	t.Setenv("NETBIRD_ADMIN_PASSWORD", `quo"te`)
	var setup string
	if err := CreateAdmin(fakeAPI("true", http.StatusOK, &setup)); err != nil || setup != `{"email":"you@example.com","name":"you@example.com","password":"quo\"te"}` {
		t.Errorf("%v %s", err, setup)
	}
	if err := CreateAdmin(fakeAPI("true", http.StatusUnprocessableEntity, &setup)); err == nil || !strings.Contains(err.Error(), "at least 8") {
		t.Errorf("a refused password: %v", err)
	}
	setup = ""
	if err := CreateAdmin(fakeAPI("false", http.StatusOK, &setup)); err != nil || setup != "" {
		t.Errorf("already set up: %v %s", err, setup)
	}
	t.Setenv("NETBIRD_ADMIN_PASSWORD", "")
	if err := CreateAdmin(fakeAPI("true", http.StatusOK, &setup)); err == nil || setup != "" {
		t.Errorf("no password: %v %s", err, setup)
	}
}
