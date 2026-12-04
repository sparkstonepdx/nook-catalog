package main

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// get asks with authz: "token-APP" (a deploy token), "user-NAME" (a nook login), "reg_..." (an install token), or a
// whole "Basic ..." header.
func get(t *testing.T, method, u, authz string, body []byte, hdr ...string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, u, strings.NewReader(string(body)))
	if body == nil {
		req.Body = nil
	}
	switch {
	case strings.HasPrefix(authz, "Basic "):
		req.Header.Set("Authorization", authz)
	case authz != "":
		req.Header.Set("Authorization", "Bearer "+authz)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

var newTokenRE = regexp.MustCompile(`<pre>(reg_[A-Za-z0-9_-]{43})</pre>`)

// makeToken makes an install token in the viewer, as ada.
func makeToken(t *testing.T, base, label string) string {
	t.Helper()
	code, page := get(t, "POST", base+"/-/web/tokens", "user-ada", []byte(url.Values{"label": {label}}.Encode()), "Content-Type", "application/x-www-form-urlencoded", "Origin", base)
	m := newTokenRE.FindStringSubmatch(page)
	if code != 200 || m == nil {
		t.Fatalf("making a token: %d %s", code, page)
	}
	return m[1]
}

// Install tokens and nook logins read everything and publish nothing; deploy tokens still publish.
func TestInstallTokens(t *testing.T) {
	srv, _ := newTestRegistry(t, config{Scopes: []string{"@sparkstone"}})
	tgz := tgzOf(t, map[string]string{"package.json": `{"name":"@sparkstone/kit","version":"1.0.0"}`})
	if code, b := call(t, "PUT", srv.URL+"/@sparkstone%2fkit", "wordbag", publishBodyFor("@sparkstone/kit", "1.0.0", tgz, map[string]string{"latest": "1.0.0"})); code >= 300 {
		t.Fatalf("publish: %d %s", code, b)
	}
	tok := makeToken(t, srv.URL, "laptop")
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("me:"+tok))
	for _, as := range []string{tok, basic, "user-ada"} {
		if code, b := get(t, "GET", srv.URL+"/@sparkstone%2fkit", as, nil); code != 200 || !strings.Contains(b, `"1.0.0"`) {
			t.Fatalf("%.12s reading: %d %s", as, code, b)
		}
		if code, _ := get(t, "GET", srv.URL+"/@sparkstone/kit/-/kit-1.0.0.tgz", as, nil); code != 200 {
			t.Errorf("%.12s tarball: %d", as, code)
		}
		body := publishBodyFor("@sparkstone/kit", "1.0.1", tgz, map[string]string{"latest": "1.0.1"})
		if code, _ := get(t, "PUT", srv.URL+"/@sparkstone%2fkit", as, body); code != 403 {
			t.Errorf("%.12s publishing: %d", as, code)
		}
		if code, _ := get(t, "PUT", srv.URL+"/-/package/@sparkstone%2fkit/dist-tags/next", as, []byte(`"1.0.0"`)); code != 403 {
			t.Errorf("%.12s moving a tag: %d", as, code)
		}
		if code, _ := get(t, "POST", srv.URL+"/v2/sparkstone/kit/blobs/uploads/", as, nil); code != 403 {
			t.Errorf("%.12s pushing an image: %d", as, code)
		}
		if code, _ := get(t, "GET", srv.URL+"/v2/", as, nil); code != 200 {
			t.Errorf("%.12s docker login: %d", as, code)
		}
	}
	if _, b := get(t, "GET", srv.URL+"/-/whoami", tok, nil); !strings.Contains(b, "reader:laptop") {
		t.Errorf("whoami: %s", b)
	}
	// only someone logged in makes them, only from the viewer itself
	form := []byte("label=x")
	if code, _ := get(t, "POST", srv.URL+"/-/web/tokens", tok, form, "Content-Type", "application/x-www-form-urlencoded", "Origin", srv.URL); code != 403 {
		t.Errorf("an install token making another: %d", code)
	}
	if code, _ := get(t, "POST", srv.URL+"/-/web/tokens", "user-ada", form, "Content-Type", "application/x-www-form-urlencoded", "Origin", "https://evil.example"); code != 403 {
		t.Errorf("a form from another site: %d", code)
	}
	// listed, then revoked
	_, page := get(t, "GET", srv.URL+"/", "user-ada", nil)
	id := regexp.MustCompile(`/-/web/tokens/([0-9a-f]{12})/revoke`).FindStringSubmatch(page)
	if id == nil || !strings.Contains(page, "laptop") || !strings.Contains(page, "made by ada") {
		t.Fatalf("token list: %s", page)
	}
	if code, page := get(t, "POST", srv.URL+"/-/web/tokens/"+id[1]+"/revoke", "user-ada", nil, "Origin", srv.URL); code != 200 || !strings.Contains(page, "Revoked "+id[1]) {
		t.Fatalf("revoke: %d %s", code, page)
	}
	if code, _ := get(t, "GET", srv.URL+"/@sparkstone%2fkit", tok, nil); code != 401 {
		t.Errorf("revoked token: %d", code)
	}
	// wrong tokens: 401s, then 429 for a while
	for i := 0; i < 9; i++ {
		get(t, "GET", srv.URL+"/@sparkstone%2fkit", "reg_wrong", nil)
	}
	if code, _ := get(t, "GET", srv.URL+"/@sparkstone%2fkit", "reg_wrong", nil); code != 429 {
		t.Errorf("the 11th wrong token: %d", code)
	}
}

// The viewer lists what's here for a nook login, escapes what packages say about themselves, and reads only.
func TestViewer(t *testing.T) {
	srv, _ := newTestRegistry(t, config{Scopes: []string{"@sparkstone"}, MaxImageBytes: 1 << 20})
	tgz := tgzOf(t, map[string]string{"package.json": `{}`})
	body := publishBodyFor("@sparkstone/kit", "1.2.0", tgz, map[string]string{"latest": "1.2.0"})
	body = []byte(strings.Replace(string(body), `"version":"1.2.0"`, `"version":"1.2.0","description":"<script>alert(1)</script> components","readme":"# kit\n\nUse <b>it</b>."`, 1))
	if code, b := call(t, "PUT", srv.URL+"/@sparkstone%2fkit", "wordbag", body); code >= 300 {
		t.Fatalf("publish: %d %s", code, b)
	}
	a := ociClient{t, srv.URL, "wordbag"}
	cfg := []byte(`{"architecture":"amd64","os":"linux"}`)
	a.want(a.do("POST", "/v2/sparkstone/app/blobs/uploads/?digest="+digestOf(cfg), cfg), 201, "config")
	layer := []byte("layer")
	a.want(a.do("POST", "/v2/sparkstone/app/blobs/uploads/?digest="+digestOf(layer), layer), 201, "layer")
	a.want(a.do("PUT", "/v2/sparkstone/app/manifests/1.0.0", imageManifest(digestOf(cfg), len(cfg), digestOf(layer)), "Content-Type", "application/vnd.oci.image.manifest.v1+json"), 201, "manifest")

	code, page := get(t, "GET", srv.URL+"/", "user-ada", nil)
	if code != 200 {
		t.Fatalf("index: %d %s", code, page)
	}
	for _, want := range []string{"@sparkstone/kit", "1.2.0", "wordbag", "sparkstone/app", "1.0.0", "@sparkstone:registry=", "ada", "Install tokens", "New install token"} {
		if !strings.Contains(page, want) {
			t.Errorf("index is missing %q", want)
		}
	}
	if strings.Contains(page, "<script>") || !strings.Contains(page, "&lt;script&gt;") {
		t.Error("a package's description isn't escaped")
	}
	tok := makeToken(t, srv.URL, "ci")
	code, page = get(t, "GET", srv.URL+"/-/web/pkg/@sparkstone/kit", tok, nil)
	if code != 200 || !strings.Contains(page, "pnpm add @sparkstone/kit@1.2.0") || !strings.Contains(page, "<h1>kit</h1>") || !strings.Contains(page, "<p>Use &lt;b&gt;it&lt;/b&gt;.</p>") || !strings.Contains(page, "latest") {
		t.Fatalf("package page: %d %s", code, page)
	}
	if _, page := get(t, "GET", srv.URL+"/", tok, nil); strings.Contains(page, "New install token") {
		t.Error("an install token sees the token form")
	}
	code, page = get(t, "GET", srv.URL+"/-/web/image/sparkstone/app", "user-ada", nil)
	if code != 200 || !strings.Contains(page, "docker pull") || !strings.Contains(page, "sparkstone/app:1.0.0") {
		t.Fatalf("image page: %d %s", code, page)
	}
	if code, _ := get(t, "GET", srv.URL+"/-/web/pkg/@sparkstone/nope", "user-ada", nil); code != 404 {
		t.Errorf("missing package: %d", code)
	}
	if code, _ := get(t, "GET", srv.URL+"/-/web/image/../../etc", "user-ada", nil); code != 404 {
		t.Errorf("a path out of the data: %d", code)
	}
}
