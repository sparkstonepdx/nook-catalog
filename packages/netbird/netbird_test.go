package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"
)

func release(t *testing.T, server string) fstest.MapFS {
	t.Helper()
	var archive bytes.Buffer
	zipped := gzip.NewWriter(&archive)
	io.WriteString(zipped, server)
	zipped.Close()
	return fstest.MapFS{embeddedServer: {Data: archive.Bytes()}}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestPrepare(t *testing.T) {
	home := t.TempDir()
	server, err := prepare(release(t, "one"), home, "netbird.example.com", "20001")
	if err != nil || readFile(t, server) != "one" {
		t.Fatal(server, err)
	}
	var config struct {
		Server struct {
			ListenAddress, ExposedAddress, AuthSecret string
			Auth                                      struct{ Issuer string }
			Store                                     struct{ EncryptionKey string }
		}
	}
	first := readFile(t, configPath(home))
	if err := json.Unmarshal([]byte(first), &config); err != nil {
		t.Fatal(err)
	}
	if config.Server.ListenAddress != "127.0.0.1:20001" || config.Server.ExposedAddress != "https://netbird.example.com:443" ||
		config.Server.Auth.Issuer != "https://netbird.example.com/oauth2" || config.Server.AuthSecret == "" ||
		config.Server.Store.EncryptionKey == "" || config.Server.AuthSecret == config.Server.Store.EncryptionKey {
		t.Fatalf("%s", first)
	}
	for _, name := range []string{"config.yaml", "secrets.json"} {
		if info, err := os.Stat(filepath.Join(dataFolder(home), name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", name, info.Mode(), err)
		}
	}

	if _, err := prepare(release(t, "two"), home, "netbird.example.com", "20001"); err != nil || readFile(t, server) != "two" {
		t.Fatalf("an update replaces the server: %v", err)
	}
	if readFile(t, configPath(home)) != first {
		t.Fatal("the secrets changed")
	}
}

func TestDamagedSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.json")
	for _, damaged := range []string{"", "{", `{"relay":"a","sessionCookie":"b"}`} {
		os.WriteFile(path, []byte(damaged), 0o600)
		if _, err := loadSecrets(path); err == nil {
			t.Errorf("%q: made do", damaged)
		}
		if readFile(t, path) != damaged {
			t.Errorf("%q: written over", damaged)
		}
	}
}

func TestMissingSettings(t *testing.T) {
	if _, err := prepare(release(t, "one"), t.TempDir(), "", "20001"); err == nil {
		t.Fatal("started without a hostname")
	}
}

// TestEndToEnd runs the real server, built by test.sh.
func TestEndToEnd(t *testing.T) {
	if _, err := bin.Open(embeddedServer); err != nil {
		t.Skip("no server built: run test.sh")
	}
	program := filepath.Join(t.TempDir(), "netbird")
	if out, err := exec.Command("go", "build", "-o", program, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	address := startServer(t, program, t.TempDir())
	for path, want := range map[string]int{
		"/": 200, "/peers": 200, "/nothing-here": 404, "/api/peers": 401, "/oauth2/.well-known/openid-configuration": 200, "/OidcTrustedDomains.js": 200,
	} {
		if status, body := get(t, address+path); status != want {
			t.Errorf("%s: %d, want %d\n%.300s", path, status, want, body)
		}
	}
	if _, body := get(t, address+"/api/instance"); !strings.Contains(body, `"setup_required":false`) {
		t.Errorf("anyone could make themselves the owner: %s", body)
	}
	response, err := http.Post(address+"/api/setup", "application/json", strings.NewReader(`{"email":"other@example.com","password":"correct-Horse-9","name":"Other"}`))
	if err != nil || response.StatusCode != http.StatusPreconditionFailed {
		t.Errorf("a second setup: %v %v", response, err)
	}
}

func startServer(t *testing.T, program, home string) string {
	t.Helper()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	var log bytes.Buffer
	server := exec.Command(program)
	server.Env = []string{
		"HOME=" + home, "SITE_HOST=netbird.example.com", "PORT=" + strconv.Itoa(port),
		"NETBIRD_ADMIN_EMAIL=you@example.com", "NETBIRD_ADMIN_PASSWORD=correct-Horse-9", "NB_DISABLE_GEOLOCATION=true",
	}
	server.Stdout, server.Stderr = &log, &log
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		server.Process.Signal(syscall.SIGTERM)
		server.Wait()
		if t.Failed() {
			t.Log(log.String())
		}
	})
	address := fmt.Sprintf("http://127.0.0.1:%d", port)
	const patience = 30 * time.Second
	for deadline := time.Now().Add(patience); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if response, err := http.Get(address + "/api/instance"); err == nil {
			response.Body.Close()
			listensOnlyOn(t, server.Process.Pid, port)
			return address
		}
	}
	t.Fatal("the server didn't answer")
	return ""
}

// listensOnlyOn checks the server patch: NetBird's own build also listens on ports 33073, 9000 and 9090, on every
// address.
func listensOnlyOn(t *testing.T, process, port int) {
	t.Helper()
	descriptors, _ := filepath.Glob(fmt.Sprintf("/proc/%d/fd/*", process))
	sockets := map[string]bool{}
	for _, descriptor := range descriptors {
		link, _ := os.Readlink(descriptor)
		sockets[strings.TrimSuffix(strings.TrimPrefix(link, "socket:["), "]")] = true
	}
	const (
		localAddress, state, inode = 1, 3, 9 // columns in /proc/net/tcp
		listening                  = "0A"
	)
	var found []string
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		content, _ := os.ReadFile(table) // no tcp6 without IPv6
		for _, line := range strings.Split(string(content), "\n") {
			if columns := strings.Fields(line); len(columns) > inode && columns[state] == listening && sockets[columns[inode]] {
				found = append(found, columns[localAddress])
			}
		}
	}
	if want := fmt.Sprintf("0100007F:%04X", port); len(found) != 1 || found[0] != want {
		t.Errorf("listens on %v, want only %s (127.0.0.1)", found, want)
	}
}

func get(t *testing.T, address string) (int, string) {
	t.Helper()
	response, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body)
}
