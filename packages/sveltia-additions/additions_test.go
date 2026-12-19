package main

import (
	"bufio"
	"bytes"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClientAddress(t *testing.T) {
	cases := []struct{ forwardedFor, remoteAddress, want string }{
		{"203.0.113.9", "127.0.0.1:5000", "203.0.113.9"},
		{"198.51.100.1, 203.0.113.9", "127.0.0.1:5000", "203.0.113.9"}, // only Caddy's own entry counts
		{"", "192.0.2.4:5000", "192.0.2.4"},
		{"", "[2001:db8::1]:5000", "2001:db8::1"},
	}
	for _, c := range cases {
		request := httptest.NewRequest("GET", "/", nil)
		request.RemoteAddr = c.remoteAddress
		if c.forwardedFor != "" {
			request.Header.Set("X-Forwarded-For", c.forwardedFor)
		}
		if got := clientAddress(request); got != c.want {
			t.Errorf("clientAddress(%q, %q) = %q, want %q", c.forwardedFor, c.remoteAddress, got, c.want)
		}
	}
}

// What reaches workerd: the site's hostname and Caddy's scheme as they came, and a CF-Connecting-IP that is this
// program's own, whatever the client sent.
func TestProxyHeaders(t *testing.T) {
	socketPath := filepath.Join(t.TempDir(), "backend.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan *http.Request, 1)
	backend := &http.Server{Handler: http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		seen <- request
		io.WriteString(response, "from the backend")
	})}
	go backend.Serve(listener)
	t.Cleanup(func() { backend.Close() })
	front := httptest.NewServer(newProxy(socketPath, &runtimeConnections{open: map[net.Conn]struct{}{}}))
	t.Cleanup(front.Close)

	request, _ := http.NewRequest("GET", front.URL+"/t/acme/version?x=1", nil)
	request.Host = "cms-additions.example.test"
	request.Header.Set("X-Forwarded-Proto", "https")
	request.Header.Set("X-Forwarded-For", "203.0.113.9")
	request.Header.Set("CF-Connecting-IP", "198.51.100.77")
	request.Header.Set("Authorization", "Bearer abc")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if string(body) != "from the backend" {
		t.Fatalf("body %q", body)
	}
	got := <-seen
	if got.Host != "cms-additions.example.test" || got.URL.RequestURI() != "/t/acme/version?x=1" {
		t.Errorf("host %q, uri %q", got.Host, got.URL.RequestURI())
	}
	if value := got.Header.Get("CF-Connecting-IP"); value != "203.0.113.9" {
		t.Errorf("CF-Connecting-IP %q, want Caddy's client", value)
	}
	if value := got.Header.Get("X-Forwarded-Proto"); value != "https" {
		t.Errorf("X-Forwarded-Proto %q", value)
	}
	if value := got.Header.Get("Authorization"); value != "Bearer abc" {
		t.Errorf("Authorization %q", value)
	}
}

func TestProxyWithoutBackend(t *testing.T) {
	front := httptest.NewServer(newProxy(filepath.Join(t.TempDir(), "nothing.sock"), &runtimeConnections{open: map[net.Conn]struct{}{}}))
	t.Cleanup(front.Close)
	response, err := http.Get(front.URL + "/version")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusBadGateway {
		t.Errorf("status %d, want 502 while workerd isn't up", response.StatusCode)
	}
}

// The rest runs the real worker on the real runtime, so it needs what fetch.sh puts in bin/ (test.sh runs it
// first, as CI does). Without those it's skipped.

const (
	testSecret = "test-secret-not-a-real-one-0123456789"
	testHost   = "cms-additions.example.test"
	testOrigin = "https://www.example.test"
)

// running is the program as main runs it: workerd behind the proxy, on the given home folder.
type running struct {
	t       *testing.T
	front   *httptest.Server
	service *service
}

func start(t *testing.T, home string) *running {
	t.Helper()
	started, err := startService(home, "ADMIN_SECRET="+testSecret)
	if err != nil {
		t.Fatal(err)
	}
	instance := &running{t: t, front: httptest.NewServer(started.proxy), service: started}
	t.Cleanup(instance.stop)
	// the test can't go on until workerd has parsed the worker and listens
	socketPath := filepath.Join(started.socketDirectory, "workerd.sock")
	deadline := time.Now().Add(30 * time.Second)
	for {
		connection, err := net.Dial("unix", socketPath)
		if err == nil {
			connection.Close()
			return instance
		}
		if time.Now().After(deadline) {
			t.Fatalf("workerd isn't listening on its socket: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// stop is main's own stop, with a CMS tab's WebSocket still open: workerd must end anyway, and promptly.
func (instance *running) stop() {
	if instance.service == nil {
		return
	}
	began := time.Now()
	instance.service.stop()
	if took := time.Since(began); took > 8*time.Second {
		instance.t.Errorf("stopping took %s: workerd was killed, it didn't end by itself", took)
	}
	instance.front.Close()
	instance.service = nil
}

// call asks as a browser on the CMS's site would through Caddy, from the given client address.
func (instance *running) call(method, path, client, bearer string, body any) (int, map[string]any) {
	instance.t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, _ := json.Marshal(body)
		reader = bytes.NewReader(encoded)
	}
	request, _ := http.NewRequest(method, instance.front.URL+path, reader)
	request.Host = testHost
	request.Header.Set("X-Forwarded-Proto", "https")
	request.Header.Set("X-Forwarded-For", client)
	request.Header.Set("CF-Connecting-IP", "198.51.100.77") // a client's own claim, which must not count
	request.Header.Set("Origin", testOrigin)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		instance.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	var decoded map[string]any
	json.Unmarshal(raw, &decoded)
	if decoded == nil {
		decoded = map[string]any{"raw": string(raw)}
	}
	return response.StatusCode, decoded
}

// prehash is what the CMS sends in place of a password (upstream's lib/client/kdf.js, version v1).
func prehash(t *testing.T, siteID, username, password string) string {
	salt := sha256.Sum256([]byte("sveltia-cms-additions:" + siteID + ":" + strings.ToLower(username)))
	key, err := pbkdf2.Key(sha256.New, password, salt[:], 600_000, 32)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(key)
}

// webSocket is the little of RFC 6455 the test needs: the upgrade, a masked text frame out, a text frame in.
type webSocket struct {
	connection net.Conn
	reader     *bufio.Reader
}

func (instance *running) openWebSocket(path string) (*webSocket, int) {
	instance.t.Helper()
	connection, err := net.Dial("tcp", strings.TrimPrefix(instance.front.URL, "http://"))
	if err != nil {
		instance.t.Fatal(err)
	}
	instance.t.Cleanup(func() { connection.Close() })
	io.WriteString(connection, "GET "+path+" HTTP/1.1\r\nHost: "+testHost+"\r\nX-Forwarded-Proto: https\r\nX-Forwarded-For: 203.0.113.9\r\n"+
		"Origin: "+testOrigin+"\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\n"+
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	reader := bufio.NewReader(connection)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		instance.t.Fatal(err)
	}
	return &webSocket{connection: connection, reader: reader}, response.StatusCode
}

func (socket *webSocket) send(t *testing.T, message any) {
	t.Helper()
	payload, _ := json.Marshal(message)
	if len(payload) > 125 {
		t.Fatal("the test's frames are short ones")
	}
	mask := make([]byte, 4)
	rand.Read(mask)
	frame := append([]byte{0x81, 0x80 | byte(len(payload))}, mask...)
	for index, value := range payload {
		frame = append(frame, value^mask[index%4])
	}
	if _, err := socket.connection.Write(frame); err != nil {
		t.Fatal(err)
	}
}

func (socket *webSocket) receive(t *testing.T) map[string]any {
	t.Helper()
	socket.connection.SetReadDeadline(time.Now().Add(20 * time.Second))
	header := make([]byte, 2)
	if _, err := io.ReadFull(socket.reader, header); err != nil {
		t.Fatalf("no frame from the service: %v", err)
	}
	if header[0] != 0x81 {
		t.Fatalf("frame starts %#x, want one whole text frame", header[0])
	}
	length := uint64(header[1] & 0x7f)
	switch length {
	case 126:
		extended := make([]byte, 2)
		io.ReadFull(socket.reader, extended)
		length = uint64(binary.BigEndian.Uint16(extended))
	case 127:
		extended := make([]byte, 8)
		io.ReadFull(socket.reader, extended)
		length = binary.BigEndian.Uint64(extended)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(socket.reader, payload); err != nil {
		t.Fatal(err)
	}
	var message map[string]any
	if err := json.Unmarshal(payload, &message); err != nil {
		t.Fatalf("frame %q: %v", payload, err)
	}
	return message
}

func TestEndToEnd(t *testing.T) {
	if _, err := fs.Stat(embedded, "bin/workerd.gz"); err != nil {
		t.Skip("no workerd in bin/: run ./test.sh, which fetches it first")
	}
	home := t.TempDir()
	instance := start(t, home)
	const client = "203.0.113.9"

	// the worker answers, with its secret from the environment and its database made
	status, version := instance.call("GET", "/version", client, "", nil)
	setup, _ := version["setup"].(map[string]any)
	if status != 200 || setup["admin_secret"] != "ok" || setup["data_key"] != "ok" || version["realtime"] != "websocket" {
		t.Fatalf("/version: %d %v", status, version)
	}
	siteID, _ := version["site_id"].(string)

	// the setup wizard's steps: status with the secret, then the first admin, whose site becomes an allowed domain
	if status, body := instance.call("GET", "/v1/setup/status", client, "wrong-"+testSecret, nil); status != 401 {
		t.Fatalf("a wrong admin secret: %d %v", status, body)
	}
	status, setupStatus := instance.call("GET", "/v1/setup/status", client, testSecret, nil)
	if status != 200 || setupStatus["admins"] != float64(0) {
		t.Fatalf("setup status: %d %v", status, setupStatus)
	}
	password := prehash(t, siteID, "ada", "a long test passphrase")
	status, created := instance.call("POST", "/v1/setup/admin", client, testSecret,
		map[string]any{"username": "ada", "name": "Ada Example", "prehash": password, "allow_origin": true})
	if status != 200 {
		t.Fatalf("creating the admin: %d %v", status, created)
	}
	if domains, _ := created["allowed_domains"].([]any); len(domains) != 1 || domains[0] != "www.example.test" {
		t.Errorf("allowed domains after setup: %v", created["allowed_domains"])
	}

	// signing in, then the live connection: a ticket, the upgrade through both proxies, the snapshot, a lock
	status, session := instance.call("POST", "/v1/auth/sign-in", client, "", map[string]any{"username": "ada", "prehash": password})
	token, _ := session["session_token"].(string)
	if status != 200 || token == "" {
		t.Fatalf("signing in: %d %v", status, session)
	}
	status, ticket := instance.call("POST", "/v1/socket/ticket", client, token, nil)
	if status != 200 {
		t.Fatalf("socket ticket: %d %v", status, ticket)
	}
	socket, upgradeStatus := instance.openWebSocket("/v1/socket?ticket=" + ticket["ticket"].(string))
	if upgradeStatus != http.StatusSwitchingProtocols {
		t.Fatalf("WebSocket upgrade answered %d", upgradeStatus)
	}
	if snapshot := socket.receive(t); snapshot["type"] != "snapshot" || snapshot["connection"] == nil {
		t.Fatalf("first message: %v", snapshot)
	}
	socket.send(t, map[string]any{"type": "acquire", "key": "posts/hello"})
	if changed := socket.receive(t); changed["type"] != "changed" || changed["key"] != "posts/hello" || changed["lock"] == nil {
		t.Fatalf("after acquiring a lock: %v", changed)
	}
	status, locks := instance.call("GET", "/v1/locks", client, token, nil)
	if held, _ := locks["locks"].([]any); status != 200 || len(held) != 1 {
		t.Fatalf("locks: %d %v", status, locks)
	}

	// a second site, which also shows the worker building URLs from Caddy's scheme and the site's hostname
	status, tenant := instance.call("POST", "/v1/tenants", client, testSecret, map[string]any{"id": "acme", "name": "Acme Example"})
	made, _ := tenant["tenant"].(map[string]any)
	if status != 201 || made["url"] != "https://"+testHost+"/t/acme" {
		t.Fatalf("creating a tenant: %d %v", status, tenant)
	}
	if status, other := instance.call("GET", "/t/acme/version", client, "", nil); status != 200 || other["site_id"] == siteID {
		t.Fatalf("the tenant's /version: %d %v", status, other)
	}

	// wrong admin secrets are limited per client (10 in 10 minutes), by Caddy's word for who that is
	const guesser = "203.0.113.50"
	for attempt := 1; attempt <= 10; attempt++ {
		if status, body := instance.call("GET", "/v1/setup/status", guesser, "wrong", nil); status != 401 {
			t.Fatalf("wrong secret, attempt %d: %d %v", attempt, status, body)
		}
	}
	if status, body := instance.call("GET", "/v1/setup/status", guesser, "wrong", nil); status != 429 {
		t.Errorf("an eleventh wrong secret from one client: %d %v, want 429", status, body)
	}
	if status, body := instance.call("GET", "/v1/setup/status", client, testSecret, nil); status != 200 {
		t.Errorf("another client, meanwhile: %d %v", status, body)
	}

	// everything is on disk: after a restart the same site, admin and tenant are there
	instance.stop()
	instance = start(t, home)
	status, version = instance.call("GET", "/version", client, "", nil)
	setup, _ = version["setup"].(map[string]any)
	if status != 200 || version["site_id"] != siteID || setup["admin"] != true {
		t.Fatalf("/version after a restart: %d %v", status, version)
	}
	if status, session := instance.call("POST", "/v1/auth/sign-in", client, "", map[string]any{"username": "ada", "prehash": password}); status != 200 {
		t.Fatalf("signing in after a restart: %d %v", status, session)
	}
	status, tenants := instance.call("GET", "/v1/tenants", client, testSecret, nil)
	if listed, _ := tenants["tenants"].([]any); status != 200 || len(listed) != 1 {
		t.Fatalf("tenants after a restart: %d %v", status, tenants)
	}
}
