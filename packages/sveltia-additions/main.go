// Sveltia CMS Additions for nook: runs the Additions worker (@sveltia/cms-additions, unchanged) on workerd,
// Cloudflare's open-source Workers runtime, and stands in front of it on the app's site. Both are embedded at release
// (bin/workerd.gz and bin/worker.js, see fetch.sh) and written to ~/bin/sveltia-additions on start.
//
// workerd listens on a Unix socket only this program can reach. Every request goes through to it as it came, with
// two things set the way Cloudflare's edge sets them, which the worker relies on: CF-Connecting-IP (its rate limits
// count per client) and, from Caddy, X-Forwarded-Proto (the worker builds its own URLs from the request's).
//
// Data: each site's SQLite database, in ~/data/sveltia-additions. Back it up with ADMIN_SECRET, which protects the
// key its secrets are encrypted with.
package main

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed bin
var embedded embed.FS

//go:embed config.capnp
var workerdConfig []byte

// adminSecretMinLength is the worker's own rule (lib/core/admin-secret.js): it answers 503 to the setup wizard below it.
const adminSecretMinLength = 32

func environment(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// install writes the embedded runtime, worker and config to directory, and returns workerd's path. The runtime is
// 150 MB unpacked, so it's only written again when the embedded one differs from the one there (by the sha256 of
// its .gz, kept beside it). The .gz is read as a stream both times, so it never sits in this program's memory.
func install(directory string) (string, error) {
	compressed, err := embedded.Open("bin/workerd.gz")
	if err != nil {
		return "", errors.New("this build has no workerd in it (bin/workerd.gz); the release build adds it")
	}
	defer compressed.Close()
	worker, err := fs.ReadFile(embedded, "bin/worker.js")
	if err != nil {
		return "", errors.New("this build has no worker in it (bin/worker.js); the release build adds it")
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(directory, "worker.js"), worker, 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(directory, "config.capnp"), workerdConfig, 0o644); err != nil {
		return "", err
	}
	runtimePath := filepath.Join(directory, "workerd")
	sumPath := runtimePath + ".sha256"
	hash := sha256.New()
	if _, err := io.Copy(hash, compressed); err != nil {
		return "", err
	}
	wanted := hex.EncodeToString(hash.Sum(nil))
	if installed, err := os.ReadFile(sumPath); err == nil && string(installed) == wanted {
		if _, err := os.Stat(runtimePath); err == nil {
			return runtimePath, nil
		}
	}
	again, err := embedded.Open("bin/workerd.gz")
	if err != nil {
		return "", err
	}
	defer again.Close()
	reader, err := gzip.NewReader(again)
	if err != nil {
		return "", err
	}
	temporaryPath := runtimePath + ".new"
	file, err := os.OpenFile(temporaryPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(file, reader); err != nil {
		file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(temporaryPath, runtimePath); err != nil {
		return "", err
	}
	return runtimePath, os.WriteFile(sumPath, []byte(wanted), 0o644)
}

// clientAddress is who Caddy says is asking. Caddy replaces any X-Forwarded-For a client sends, so its last entry
// is Caddy's own word; a request that didn't come through Caddy counts as its sender.
func clientAddress(request *http.Request) string {
	if forwarded := request.Header.Get("X-Forwarded-For"); forwarded != "" {
		entries := strings.Split(forwarded, ",")
		return strings.TrimSpace(entries[len(entries)-1])
	}
	host, _, err := net.SplitHostPort(request.RemoteAddr)
	if err != nil {
		return request.RemoteAddr
	}
	return host
}

// runtimeConnections are this program's open connections to workerd. workerd, told to stop, waits for its open
// connections to end, and a CMS tab's WebSocket never ends on its own: closing them all is what lets it finish.
type runtimeConnections struct {
	mutex sync.Mutex
	open  map[net.Conn]struct{}
}

type runtimeConnection struct {
	net.Conn
	owner *runtimeConnections
}

func (connection *runtimeConnection) Close() error {
	connection.owner.mutex.Lock()
	delete(connection.owner.open, connection.Conn)
	connection.owner.mutex.Unlock()
	return connection.Conn.Close()
}

func (connections *runtimeConnections) dial(ctx context.Context, socketPath string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	connection, err := dialer.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, err
	}
	connections.mutex.Lock()
	connections.open[connection] = struct{}{}
	connections.mutex.Unlock()
	return &runtimeConnection{Conn: connection, owner: connections}, nil
}

func (connections *runtimeConnections) closeAll() {
	connections.mutex.Lock()
	defer connections.mutex.Unlock()
	for connection := range connections.open {
		connection.Close()
	}
	connections.open = map[net.Conn]struct{}{}
}

// newProxy passes every request to workerd on its Unix socket, WebSocket upgrades included, keeping the site's
// hostname and Caddy's X-Forwarded-Proto. CF-Connecting-IP is always this program's: one a client sent is dropped.
func newProxy(socketPath string, connections *runtimeConnections) *httputil.ReverseProxy {
	target := &url.URL{Scheme: "http", Host: "workerd"}
	return &httputil.ReverseProxy{
		Rewrite: func(proxied *httputil.ProxyRequest) {
			proxied.SetURL(target)
			proxied.Out.Host = proxied.In.Host
			// Rewrite drops the X-Forwarded headers that came in; the scheme is the one the worker needs
			if scheme := proxied.In.Header.Get("X-Forwarded-Proto"); scheme != "" {
				proxied.Out.Header.Set("X-Forwarded-Proto", scheme)
			}
			proxied.Out.Header.Set("CF-Connecting-IP", clientAddress(proxied.In))
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return connections.dial(ctx, socketPath)
			},
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     90 * time.Second,
		},
		FlushInterval: -1,
		ErrorHandler: func(response http.ResponseWriter, request *http.Request, err error) {
			log.Printf("%s %s: workerd didn't answer: %v", request.Method, request.URL.Path, err)
			http.Error(response, "the service isn't answering yet", http.StatusBadGateway)
		},
	}
}

// service is workerd running the worker for one home folder, and the proxy in front of it.
type service struct {
	runtime         *exec.Cmd
	ended           chan error // workerd's exit, once
	socketDirectory string
	connections     *runtimeConnections
	proxy           *httputil.ReverseProxy
}

// startService installs what's embedded under home, and starts workerd on a Unix socket with its data in
// home/data/sveltia-additions. extraEnvironment is added to this program's own, which is where ADMIN_SECRET is.
func startService(home string, extraEnvironment ...string) (*service, error) {
	dataDirectory := filepath.Join(home, "data", "sveltia-additions")
	if err := os.MkdirAll(dataDirectory, 0o700); err != nil {
		return nil, err
	}
	installDirectory := filepath.Join(home, "bin", "sveltia-additions")
	runtimePath, err := install(installDirectory)
	if err != nil {
		return nil, err
	}
	// nook gives each app a /tmp of its own; a Unix socket needs no port, so the app keeps to its one $PORT
	socketDirectory, err := os.MkdirTemp("", "sveltia-additions-")
	if err != nil {
		return nil, err
	}
	socketPath := filepath.Join(socketDirectory, "workerd.sock")
	runtime := exec.Command(runtimePath, "serve", filepath.Join(installDirectory, "config.capnp"),
		"--socket-addr", "http=unix:"+socketPath, "--directory-path", "data="+dataDirectory)
	runtime.Env = append(os.Environ(), extraEnvironment...)
	runtime.Stdout, runtime.Stderr = os.Stdout, os.Stderr
	if err := runtime.Start(); err != nil {
		os.RemoveAll(socketDirectory)
		return nil, err
	}
	connections := &runtimeConnections{open: map[net.Conn]struct{}{}}
	started := &service{runtime: runtime, ended: make(chan error, 1), socketDirectory: socketDirectory,
		connections: connections, proxy: newProxy(socketPath, connections)}
	go func() { started.ended <- runtime.Wait() }()
	return started, nil
}

// stop ends workerd the way it asks to be ended: SIGTERM, then every connection to it closed, so it has nothing
// left to wait for. One that still hasn't ended after 10 seconds is killed; its databases are SQLite, which a
// kill doesn't harm.
func (running *service) stop() {
	running.runtime.Process.Signal(syscall.SIGTERM)
	running.connections.closeAll()
	select {
	case <-running.ended:
	case <-time.After(10 * time.Second):
		running.runtime.Process.Kill()
		<-running.ended
	}
	os.RemoveAll(running.socketDirectory)
}

func main() {
	home := environment("HOME", ".")
	switch secret := os.Getenv("ADMIN_SECRET"); {
	case secret == "":
		log.Print("ADMIN_SECRET isn't set: the setup wizard won't open until it is (openssl rand -base64 32)")
	case len(secret) < adminSecretMinLength:
		log.Printf("ADMIN_SECRET is under %d characters: the setup wizard won't open until it's longer (openssl rand -base64 32)", adminSecretMinLength)
	}
	running, err := startService(home)
	if err != nil {
		log.Fatal(err)
	}
	address := "127.0.0.1:" + environment("PORT", "8080")
	server := &http.Server{Addr: address, Handler: running.proxy, ReadHeaderTimeout: 10 * time.Second}

	// workerd's end is this program's end (nook restarts it). A stop lets requests under way finish (5 seconds at
	// most), then stops workerd.
	stopping := make(chan os.Signal, 1)
	signal.Notify(stopping, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		select {
		case <-stopping:
			finishing, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			server.Shutdown(finishing)
			cancel()
			running.stop()
			os.Exit(0)
		case err := <-running.ended:
			log.Printf("workerd stopped: %v", err)
			os.RemoveAll(running.socketDirectory)
			os.Exit(1)
		}
	}()

	log.Printf("sveltia-additions on %s for https://%s, data in %s", address, environment("SITE_HOST", "localhost"), filepath.Join(home, "data", "sveltia-additions"))
	if err := server.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
	select {} // stopping: the goroutine above ends the program once workerd has
}
