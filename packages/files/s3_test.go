package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func makeKey(t *testing.T, s *server, folder string, public bool) s3Key {
	t.Helper()
	key, err := s.keys.add(s3Key{Label: "CMS", Folder: folder, Public: public, By: "ada"})
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// signedAt is a request signed the way Sveltia CMS signs one. change edits it after it's signed.
func signedAt(key s3Key, at time.Time, method, target, body string, headers map[string]string, change func(*http.Request)) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	hash := sha256.Sum256([]byte(body))
	r.Header.Set("X-Amz-Date", at.UTC().Format(signatureDate))
	r.Header.Set(contentHashHeader, hex.EncodeToString(hash[:]))
	names := []string{"host", "x-amz-content-sha256", "x-amz-date"}
	for name, value := range headers {
		r.Header.Set(name, value)
		if lower := strings.ToLower(name); lower != "x-amz-content-sha256" {
			names = append(names, lower)
		}
	}
	claimed := signature{keyID: key.ID, day: at.UTC().Format("20060102"), region: "auto", signedHeaders: names}
	r.Header.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s/auto/s3/aws4_request, SignedHeaders=%s, Signature=%s",
		signatureAlgorithm, key.ID, claimed.day, strings.Join(names, ";"), hex.EncodeToString(claimed.sign(r, key.Secret))))
	if change != nil {
		change(r)
	}
	return r
}

func serve(s *server, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func doS3(s *server, key s3Key, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	return serve(s, signedAt(key, time.Now(), method, target, body, headers, nil))
}

func listS3(t *testing.T, s *server, key s3Key, query string) listedPage {
	t.Helper()
	w := doS3(s, key, "GET", "/s3/"+key.Folder+"?list-type=2"+query, "", nil)
	var page listedPage
	if err := xml.Unmarshal(w.Body.Bytes(), &page); w.Code != 200 || err != nil {
		t.Fatalf("list %s: %d %v %s", query, w.Code, err, w.Body)
	}
	return page
}

func names(page listedPage) string {
	all := []string{}
	for _, object := range page.Contents {
		all = append(all, object.Key)
	}
	for _, prefix := range page.CommonPrefixes {
		all = append(all, prefix.Prefix)
	}
	return strings.Join(all, ",")
}

// Amazon's own worked example, so this isn't only checked against itself:
// https://docs.aws.amazon.com/AmazonS3/latest/API/sig-v4-header-based-auth.html (GET Object)
func TestSignatureAgainstAmazonsExample(t *testing.T) {
	r := httptest.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	r.Header.Set("Range", "bytes=0-9")
	r.Header.Set("X-Amz-Date", "20130524T000000Z")
	r.Header.Set(contentHashHeader, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders=host;range;x-amz-content-sha256;x-amz-date,Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41")
	claimed, err := readSignature(r)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2013, 5, 24, 0, 5, 0, 0, time.UTC)
	if err := claimed.check(r, "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", at); err != nil {
		t.Fatalf("Amazon's example: %v", err)
	}
	if err := claimed.check(r, "wrong", at); err == nil {
		t.Fatal("a wrong secret passed")
	}
}

func TestS3UploadListDelete(t *testing.T) {
	s := newTest(t)
	key := makeKey(t, s, "website", true)
	for _, name := range []string{"Block party (1).jpg", "café & crows.jpg", "events/2026/flyer #2+3.pdf"} {
		target := "/s3/website/" + strings.ReplaceAll(awsEscape(name), "%2F", "/")
		if w := doS3(s, key, "PUT", target, name, map[string]string{"Content-Type": "image/jpeg"}); w.Code != 200 {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
		if w := serve(s, httptest.NewRequest("GET", "/p/website/"+strings.TrimPrefix(target, "/s3/website/"), nil)); w.Code != 200 || w.Body.String() != name {
			t.Errorf("%s isn't public: %d", name, w.Code)
		}
		if w := doS3(s, key, "GET", target, "", nil); w.Code != 200 || w.Body.String() != name || w.Header().Get("ETag") == "" {
			t.Errorf("reading %s: %d", name, w.Code)
		}
	}
	if got := names(listS3(t, s, key, "")); got != "Block party (1).jpg,café & crows.jpg,events/2026/flyer #2+3.pdf" {
		t.Errorf("list: %s", got)
	}
	if got := names(listS3(t, s, key, "&delimiter=%2F")); got != "Block party (1).jpg,café & crows.jpg,events/" {
		t.Errorf("one level: %s", got)
	}
	if got := names(listS3(t, s, key, "&prefix=events%2F2026%2F&delimiter=%2F")); got != "events/2026/flyer #2+3.pdf" {
		t.Errorf("a folder: %s", got)
	}
	// the links it gives out work for names with spaces and accents
	var listed struct{ Files []info }
	json.Unmarshal(doUser(s, "GET", "/v1/files?app=website", "ada", "").Body.Bytes(), &listed)
	for _, file := range listed.Files {
		link, err := url.Parse(file.PublicURL)
		if err != nil || serve(s, httptest.NewRequest("GET", link.RequestURI(), nil)).Code != 200 {
			t.Errorf("public link %s: %v", file.PublicURL, err)
		}
	}
	for range 2 { // S3 says the same for a file that's already gone
		if w := doS3(s, key, "DELETE", "/s3/website/Block%20party%20%281%29.jpg", "", nil); w.Code != 204 {
			t.Errorf("delete: %d", w.Code)
		}
	}
	if w := doS3(s, key, "GET", "/s3/website/Block%20party%20%281%29.jpg", "", nil); w.Code != 404 {
		t.Errorf("after delete: %d", w.Code)
	}
}

func TestS3Pages(t *testing.T) {
	s := newTest(t)
	key := makeKey(t, s, "website", false)
	for _, name := range []string{"a.txt", "b/1.txt", "b/2.txt", "c.txt", "d/1.txt"} {
		doS3(s, key, "PUT", "/s3/website/"+name, "x", nil)
	}
	for query, want := range map[string]string{"": "a.txt b/1.txt b/2.txt c.txt d/1.txt", "&delimiter=%2F": "a.txt b/ c.txt d/"} {
		got, token := []string{}, ""
		for range 10 {
			page := listS3(t, s, key, query+"&max-keys=1"+token)
			got = append(got, names(page))
			if !page.IsTruncated {
				break
			}
			token = "&continuation-token=" + url.QueryEscape(page.NextContinuationToken)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("a page at a time%s: %v", query, got)
		}
	}
	if page := listS3(t, s, key, "&max-keys=0"); page.KeyCount != 0 || page.IsTruncated {
		t.Errorf("no keys asked for: %+v", page)
	}
}

func TestS3Folders(t *testing.T) {
	s := newTest(t)
	key := makeKey(t, s, "website", true)
	if w := doS3(s, key, "PUT", "/s3/website/photos/", "", map[string]string{"Content-Type": "application/x-directory"}); w.Code != 200 {
		t.Fatalf("make a folder: %d %s", w.Code, w.Body)
	}
	doS3(s, key, "PUT", "/s3/website/photos/crow.jpg", "x", nil)
	doS3(s, key, "DELETE", "/s3/website/photos/crow.jpg", "", nil)
	if got := names(listS3(t, s, key, "")); got != "photos/" {
		t.Errorf("a folder made on purpose stays when it's empty: %s", got)
	}
	if w := do(s, "GET", "/v1/files", "website", ""); strings.Contains(w.Body.String(), folderMarker) {
		t.Errorf("the marker shows as a file: %s", w.Body)
	}
	if w := doS3(s, key, "DELETE", "/s3/website/photos/", "", nil); w.Code != 204 {
		t.Errorf("delete the folder: %d", w.Code)
	}
	if got := names(listS3(t, s, key, "")); got != "" {
		t.Errorf("after deleting it: %s", got)
	}
}

// A rename is a copy and a delete.
func TestS3Rename(t *testing.T) {
	s := newTest(t)
	key := makeKey(t, s, "website", true)
	doS3(s, key, "PUT", "/s3/website/old%20name.jpg", "crow", nil)
	do(s, "PUT", "/v1/files/draft.jpg", "website", "secret") // private
	for from, to := range map[string]string{"old%20name.jpg": "new.jpg", "draft.jpg": "hidden.jpg"} {
		if w := doS3(s, key, "PUT", "/s3/website/"+to, "", map[string]string{"X-Amz-Copy-Source": "/website/" + from, "X-Amz-Metadata-Directive": "COPY"}); w.Code != 200 || !strings.Contains(w.Body.String(), "CopyObjectResult") {
			t.Fatalf("copy %s: %d %s", from, w.Code, w.Body)
		}
		doS3(s, key, "DELETE", "/s3/website/"+from, "", nil)
	}
	if w := do(s, "GET", "/p/website/new.jpg", "", ""); w.Code != 200 || w.Body.String() != "crow" {
		t.Errorf("a renamed public file: %d", w.Code)
	}
	if w := do(s, "GET", "/p/website/hidden.jpg", "", ""); w.Code != 404 {
		t.Errorf("renaming made a private file public: %d", w.Code)
	}
	if w := doS3(s, key, "PUT", "/s3/website/new.jpg", "", map[string]string{"X-Amz-Copy-Source": "/website/new.jpg"}); w.Code != 200 || do(s, "GET", "/p/website/new.jpg", "", "").Body.String() != "crow" {
		t.Errorf("a copy onto itself: %d", w.Code)
	}
}

func TestS3Visibility(t *testing.T) {
	s := newTest(t)
	private, public := makeKey(t, s, "website", false), makeKey(t, s, "website", true)
	for _, upload := range []struct {
		name string
		key  s3Key
		acl  string
		want int
	}{{"a", private, "", 404}, {"b", public, "", 200}, {"c", private, "public-read", 200}, {"d", public, "private", 404}} {
		headers := map[string]string{}
		if upload.acl != "" {
			headers["X-Amz-Acl"] = upload.acl
		}
		doS3(s, upload.key, "PUT", "/s3/website/"+upload.name, "x", headers)
		if w := do(s, "GET", "/p/website/"+upload.name, "", ""); w.Code != upload.want {
			t.Errorf("%s: %d, want %d", upload.name, w.Code, upload.want)
		}
	}
	doS3(s, private, "PUT", "/s3/website/b", "new", nil)
	if w := do(s, "GET", "/p/website/b", "", ""); w.Body.String() != "new" {
		t.Errorf("replacing a public file should keep its link: %d", w.Code)
	}
}

func TestS3Refuses(t *testing.T) {
	s := newTest(t)
	key := makeKey(t, s, "website", true)
	makeKey(t, s, "other", true)
	do(s, "PUT", "/v1/files/theirs.txt", "other", "theirs")
	now := time.Now()
	put := func(headers map[string]string, at time.Time, change func(*http.Request)) *http.Request {
		return signedAt(key, at, "PUT", "/s3/website/a.txt", "body", headers, change)
	}
	wrongSecret := key
	wrongSecret.Secret = strings.Repeat("0", 64)
	for what, request := range map[string]struct {
		r    *http.Request
		code string
	}{
		"no signature":      {httptest.NewRequest("PUT", "/s3/website/a.txt", strings.NewReader("body")), "AccessDenied"},
		"a nook login":      {put(nil, now, func(r *http.Request) { r.Header.Del("Authorization"); r.Header.Set("X-Nook-User", "ada") }), "AccessDenied"},
		"a wrong secret":    {signedAt(wrongSecret, now, "PUT", "/s3/website/a.txt", "body", nil, nil), "SignatureDoesNotMatch"},
		"an unknown key":    {signedAt(s3Key{ID: "NOPE"}, now, "PUT", "/s3/website/a.txt", "body", nil, nil), "InvalidAccessKeyId"},
		"another path":      {put(nil, now, func(r *http.Request) { r.URL.Path = "/s3/website/b.txt" }), "SignatureDoesNotMatch"},
		"another method":    {put(nil, now, func(r *http.Request) { r.Method = "DELETE" }), "SignatureDoesNotMatch"},
		"an old request":    {put(nil, now.Add(-time.Hour), nil), "RequestTimeTooSkewed"},
		"an added header":   {put(nil, now, func(r *http.Request) { r.Header.Set("X-Amz-Copy-Source", "/website/x") }), "SignatureDoesNotMatch"},
		"another body":      {put(map[string]string{contentHashHeader: strings.Repeat("0", 64)}, now, nil), "BadDigest"},
		"signed chunks":     {put(map[string]string{contentHashHeader: "STREAMING-AWS4-HMAC-SHA256-PAYLOAD"}, now, nil), "NotImplemented"},
		"another bucket":    {signedAt(key, now, "GET", "/s3/other/theirs.txt", "", nil, nil), "NoSuchBucket"},
		"copying another's": {put(map[string]string{"X-Amz-Copy-Source": "/other/theirs.txt"}, now, nil), "NoSuchBucket"},
		"climbing out":      {signedAt(key, now, "PUT", "/s3/website/../other/a.txt", "x", nil, nil), "InvalidArgument"},
		"copy climbing out": {put(map[string]string{"X-Amz-Copy-Source": "/website/../other/theirs.txt"}, now, nil), "NoSuchKey"},
		"too big":           {signedAt(key, now, "PUT", "/s3/website/a.txt", strings.Repeat("x", 2<<20), nil, nil), "EntityTooLarge"},
		"another kind of ACL": {put(map[string]string{"X-Amz-Acl": "authenticated-read"}, now, nil),
			"NotImplemented"},
	} {
		if w := serve(s, request.r); w.Code < 400 || !strings.Contains(w.Body.String(), "<Code>"+request.code+"</Code>") {
			t.Errorf("%s: %d %s", what, w.Code, w.Body)
		}
	}
	if got := names(listS3(t, s, key, "")); got != "" {
		t.Errorf("something was saved anyway: %s", got)
	}
	if w := serve(s, put(map[string]string{contentHashHeader: unsignedPayload}, now, nil)); w.Code != 200 {
		t.Errorf("an unsigned body: %d %s", w.Code, w.Body)
	}
}

func TestS3Preflight(t *testing.T) {
	s := newTest(t)
	w := serve(s, httptest.NewRequest("OPTIONS", "/s3/website/a.jpg", nil))
	if w.Code != 204 || w.Header().Get("Access-Control-Allow-Origin") != "*" || !strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("preflight: %d %v", w.Code, w.Header())
	}
	// a page has to be able to read why it was refused
	if w := serve(s, httptest.NewRequest("PUT", "/s3/website/a.jpg", nil)); w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Error("an error without CORS headers")
	}
}

func TestS3Keys(t *testing.T) {
	s := newTest(t)
	if w := do(s, "POST", "/v1/s3-keys", "website", `{"folder":"website","label":"CMS"}`); w.Code != 403 {
		t.Errorf("a token making a key: %d", w.Code)
	}
	form := httptest.NewRequest("POST", "/v1/s3-keys", strings.NewReader(`{"folder":"website","label":"CMS"}`))
	form.Header.Set("X-Nook-User", "ada")
	form.Header.Set("Content-Type", "text/plain")
	if w := serve(s, form); w.Code != 415 {
		t.Errorf("a form post: %d", w.Code)
	}
	for _, bad := range []string{`{"folder":"../x","label":"CMS"}`, `{"folder":"website","label":" "}`, `{`} {
		if w := doUser(s, "POST", "/v1/s3-keys", "ada", bad); w.Code != 400 {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	w := doUser(s, "POST", "/v1/s3-keys", "ada", `{"folder":"website","label":"CMS","public":true}`)
	var made struct {
		Key       s3Key
		Endpoint  string
		PublicURL string
	}
	json.Unmarshal(w.Body.Bytes(), &made)
	if w.Code != 201 || len(made.Key.Secret) != 64 || made.Endpoint != "https://files.example.com/s3" || made.PublicURL != "https://files.example.com/p/website" {
		t.Fatalf("make: %d %s", w.Code, w.Body)
	}
	if stat, err := os.Stat(s.keys.path); err != nil || stat.Mode().Perm() != 0o600 {
		t.Errorf("the keys' file: %v %v", stat, err)
	}
	if w := doS3(s, made.Key, "PUT", "/s3/website/a.txt", "x", nil); w.Code != 200 {
		t.Fatalf("using it: %d %s", w.Code, w.Body)
	}
	w = doUser(s, "GET", "/v1/s3-keys", "ada", "")
	if strings.Contains(w.Body.String(), made.Key.Secret) || !strings.Contains(w.Body.String(), `"used"`) {
		t.Errorf("list: %s", w.Body)
	}
	if w := doUser(s, "DELETE", "/v1/s3-keys/"+made.Key.ID, "ada", ""); w.Code != 204 {
		t.Errorf("revoke: %d", w.Code)
	}
	if w := doS3(s, made.Key, "PUT", "/s3/website/b.txt", "x", nil); w.Code != 403 {
		t.Errorf("after revoking: %d", w.Code)
	}
}
