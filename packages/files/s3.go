package main

// The part of Amazon's S3 API that a CMS's media library uses, so Sveltia CMS and other S3 clients can keep their files
// here. A bucket is a folder: wordbag's files are the bucket wordbag.
//
//	GET    /s3/BUCKET?list-type=2   the files, a page at a time
//	GET    /s3/BUCKET/PATH          one file (HEAD too)
//	PUT    /s3/BUCKET/PATH          upload, or copy with x-amz-copy-source; a PATH ending in / is an empty folder
//	DELETE /s3/BUCKET/PATH
//
// Requests are signed (signature.go) with a key made on this app's page (keys.go). nook passes them on because the
// Authorization isn't one of its own ("ownTokens"). Any page may call this from a browser: the signature is what lets
// it in, and a browser never adds one by itself.

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	s3Prefix       = "/s3/"
	s3Namespace    = "http://s3.amazonaws.com/doc/2006-03-01/"
	s3TimeFormat   = "2006-01-02T15:04:05.000Z"
	s3PageSize     = 1000
	folderMarker   = ".folder" // in a folder made empty on purpose, so it stays when its last file goes
	preflightHours = "86400"
)

type s3Error struct {
	status  int
	Code    string
	Message string
}

func (e *s3Error) Error() string { return e.Message }

var (
	errNoBucket = &s3Error{404, "NoSuchBucket", "that key has no such bucket: it works on its own folder only"}
	errNoFile   = &s3Error{404, "NoSuchKey", "no such file"}
	errBadPath  = &s3Error{400, "InvalidArgument", pathRule}
	errInternal = &s3Error{500, "InternalError", "something went wrong here"}
)

func writeXML(w http.ResponseWriter, status int, document any) {
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write([]byte(xml.Header))
	xml.NewEncoder(w).Encode(document)
}

func failS3(w http.ResponseWriter, err error) {
	var known *s3Error
	if !errors.As(err, &known) {
		log.Printf("s3: %v", err)
		known = errInternal
	}
	writeXML(w, known.status, struct {
		XMLName xml.Name `xml:"Error"`
		Code    string
		Message string
	}{Code: known.Code, Message: known.Message})
}

func (s *server) serveS3(w http.ResponseWriter, r *http.Request) {
	headers := w.Header()
	headers.Set("Access-Control-Allow-Origin", "*")
	headers.Set("Access-Control-Expose-Headers", "ETag")
	if r.Method == "OPTIONS" {
		headers.Set("Access-Control-Allow-Methods", "GET, HEAD, PUT, DELETE")
		headers.Set("Access-Control-Allow-Headers", "Authorization, *") // * alone leaves Authorization out
		headers.Set("Access-Control-Max-Age", preflightHours)
		w.WriteHeader(204)
		return
	}
	key, err := s.keys.verify(r)
	if err != nil {
		failS3(w, err)
		return
	}
	bucket, objectKey, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, s3Prefix), "/")
	if bucket != key.Folder {
		failS3(w, errNoBucket)
		return
	}
	switch {
	case objectKey == "" && r.Method == "GET":
		s.listObjects(w, r, bucket)
	case objectKey == "":
		failS3(w, &s3Error{501, "NotImplemented", "buckets can only be listed"})
	case r.Method == "GET" || r.Method == "HEAD":
		s.getObject(w, r, bucket, objectKey)
	case r.Method == "PUT" && r.Header.Get("X-Amz-Copy-Source") != "":
		s.copyObject(w, r, key, objectKey)
	case r.Method == "PUT":
		s.putObject(w, r, key, objectKey)
	case r.Method == "DELETE":
		s.deleteObject(w, key, objectKey)
	default:
		failS3(w, &s3Error{501, "NotImplemented", "this server takes GET, HEAD, PUT and DELETE"})
	}
}

type listedObject struct {
	Key          string
	LastModified string
	ETag         string
	Size         int64
	StorageClass string
}

type commonPrefix struct{ Prefix string }

type listedPage struct {
	XMLName               xml.Name `xml:"ListBucketResult"`
	Namespace             string   `xml:"xmlns,attr"`
	Name                  string
	Prefix                string
	Delimiter             string `xml:",omitempty"`
	MaxKeys               int
	KeyCount              int
	IsTruncated           bool
	ContinuationToken     string `xml:",omitempty"`
	NextContinuationToken string `xml:",omitempty"`
	Contents              []listedObject
	CommonPrefixes        []commonPrefix
}

func etagOf(file info) string { return strconv.Quote(file.SHA256) }

// objects is everything in a bucket in the order S3 lists it: the files, and the folders made empty on purpose.
func (s *server) objects(bucket string) []listedObject {
	objects := []listedObject{}
	for _, file := range s.files(bucket) {
		objects = append(objects, listedObject{file.Path, file.Modified.UTC().Format(s3TimeFormat), etagOf(file), file.Size, "STANDARD"})
	}
	for _, folder := range s.emptyFolders(bucket) {
		objects = append(objects, listedObject{Key: folder.path + "/", LastModified: folder.made.UTC().Format(s3TimeFormat), ETag: `""`, StorageClass: "STANDARD"})
	}
	sort.Slice(objects, func(i, j int) bool { return objects[i].Key < objects[j].Key })
	return objects
}

func (s *server) listObjects(w http.ResponseWriter, r *http.Request, bucket string) {
	query := r.URL.Query()
	if query.Get("list-type") != "2" {
		failS3(w, &s3Error{501, "NotImplemented", "list with list-type=2"})
		return
	}
	limit := s3PageSize
	if asked := query.Get("max-keys"); asked != "" {
		number, err := strconv.Atoi(asked)
		if err != nil || number < 0 {
			failS3(w, &s3Error{400, "InvalidArgument", "max-keys is a number"})
			return
		}
		limit = min(number, s3PageSize)
	}
	after := query.Get("start-after")
	page := listedPage{Namespace: s3Namespace, Name: bucket, Prefix: query.Get("prefix"), Delimiter: query.Get("delimiter"), MaxKeys: limit, ContinuationToken: query.Get("continuation-token")}
	if page.ContinuationToken != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(page.ContinuationToken)
		if err != nil {
			failS3(w, &s3Error{400, "InvalidArgument", "that continuation-token isn't one of this server's"})
			return
		}
		after = string(decoded)
	}
	last := ""
	for _, object := range s.objects(bucket) {
		rest, inPrefix := strings.CutPrefix(object.Key, page.Prefix)
		if !inPrefix {
			continue
		}
		name, grouped := object.Key, false
		if page.Delimiter != "" {
			if folder, _, found := strings.Cut(rest, page.Delimiter); found {
				name, grouped = page.Prefix+folder+page.Delimiter, true
			}
		}
		if name <= after || (grouped && name == last) {
			continue
		}
		if page.KeyCount == limit {
			if limit > 0 {
				page.IsTruncated, page.NextContinuationToken = true, base64.RawURLEncoding.EncodeToString([]byte(last))
			}
			break
		}
		if grouped {
			page.CommonPrefixes = append(page.CommonPrefixes, commonPrefix{name})
		} else {
			page.Contents = append(page.Contents, object)
		}
		last = name
		page.KeyCount++
	}
	writeXML(w, 200, page)
}

func (s *server) getObject(w http.ResponseWriter, r *http.Request, bucket, objectKey string) {
	rel, ok := clean(objectKey)
	file, exists := s.describe(bucket, rel)
	if !ok || !exists || strings.HasSuffix(objectKey, "/") {
		failS3(w, errNoFile)
		return
	}
	w.Header().Set("ETag", etagOf(file))
	s.serveFile(w, r, bucket, rel, "private, no-cache")
}

// whoCanSee works out whether an upload is public: what the request's ACL says, or what the key does.
func whoCanSee(r *http.Request, unasked func() bool) (bool, error) {
	switch acl := r.Header.Get("X-Amz-Acl"); acl {
	case "":
		return unasked(), nil
	case "public-read":
		return true, nil
	case "private":
		return false, nil
	}
	return false, &s3Error{501, "NotImplemented", "x-amz-acl is public-read or private"}
}

func (s *server) putObject(w http.ResponseWriter, r *http.Request, key s3Key, objectKey string) {
	rel, ok := clean(objectKey)
	if !ok {
		failS3(w, errBadPath)
		return
	}
	if strings.HasSuffix(objectKey, "/") {
		if err := s.makeFolder(key.Folder, rel); err != nil {
			failS3(w, err)
			return
		}
		log.Printf("key %s made the folder %s/%s", key.ID, key.Folder, rel)
		w.WriteHeader(200)
		return
	}
	public, err := whoCanSee(r, func() bool { return key.Public || s.isPublic(key.Folder, rel) })
	if err != nil {
		failS3(w, err)
		return
	}
	expected := r.Header.Get(contentHashHeader)
	if expected == unsignedPayload {
		expected = ""
	}
	file, err := s.store(w, r, key.Folder, rel, public, expected)
	if err != nil {
		failS3(w, asS3Error(err))
		return
	}
	log.Printf("key %s uploaded %s/%s (%d bytes)", key.ID, key.Folder, rel, file.Size)
	w.Header().Set("ETag", etagOf(file))
	w.WriteHeader(200)
}

// asS3Error puts a failed upload in S3's words.
func asS3Error(err error) error {
	var refused *uploadError
	if !errors.As(err, &refused) {
		return err
	}
	code := map[int]string{400: "BadDigest", 409: "InvalidRequest", 413: "EntityTooLarge"}[refused.status]
	if code == "" {
		return err
	}
	return &s3Error{refused.status, code, refused.message}
}

// copyObject is how a file is renamed: a copy, then a delete. The copy is as public as the file it's of.
func (s *server) copyObject(w http.ResponseWriter, r *http.Request, key s3Key, objectKey string) {
	to, ok := clean(objectKey)
	if !ok || strings.HasSuffix(objectKey, "/") {
		failS3(w, errBadPath)
		return
	}
	source, err := url.PathUnescape(r.Header.Get("X-Amz-Copy-Source"))
	if err != nil {
		failS3(w, errBadPath)
		return
	}
	bucket, sourceKey, _ := strings.Cut(strings.TrimPrefix(source, "/"), "/")
	if bucket != key.Folder {
		failS3(w, errNoBucket)
		return
	}
	from, ok := clean(sourceKey)
	file, exists := s.describe(bucket, from)
	if !ok || !exists {
		failS3(w, errNoFile)
		return
	}
	public, err := whoCanSee(r, func() bool { return file.Public })
	if err != nil {
		failS3(w, err)
		return
	}
	if from == to {
		file.Public = public
		s.saveMeta(bucket, to, file)
	} else if file, err = s.link(bucket, from, to, file, public); err != nil {
		failS3(w, asS3Error(err))
		return
	}
	log.Printf("key %s copied %s/%s to %s", key.ID, bucket, from, to)
	writeXML(w, 200, struct {
		XMLName      xml.Name `xml:"CopyObjectResult"`
		LastModified string
		ETag         string
	}{LastModified: file.Modified.Format(s3TimeFormat), ETag: etagOf(file)})
}

// deleteObject answers the same whether or not the file was there, as S3 does.
func (s *server) deleteObject(w http.ResponseWriter, key s3Key, objectKey string) {
	rel, ok := clean(objectKey)
	if !ok {
		failS3(w, errBadPath)
		return
	}
	if strings.HasSuffix(objectKey, "/") {
		folder := filepath.Join(s.root, key.Folder, filepath.FromSlash(rel))
		os.Remove(filepath.Join(folder, folderMarker))
		s.dropEmptyFolders(key.Folder, folder)
	} else if s.removeFile(key.Folder, rel) {
		log.Printf("key %s deleted %s/%s", key.ID, key.Folder, rel)
	}
	w.WriteHeader(204)
}

type emptyFolder struct {
	path string
	made time.Time
}

func (s *server) makeFolder(app, rel string) error {
	folder := filepath.Join(s.root, app, filepath.FromSlash(rel))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return &s3Error{409, "InvalidRequest", "a file is in the way of that folder"}
	}
	return os.WriteFile(filepath.Join(folder, folderMarker), nil, 0o644)
}

// emptyFolders is every folder made on purpose, whether or not it has files in it by now.
func (s *server) emptyFolders(app string) []emptyFolder {
	base := filepath.Join(s.root, app)
	folders := []emptyFolder{}
	for _, marker := range filesNamed(base, folderMarker) {
		rel, _ := filepath.Rel(base, filepath.Dir(marker))
		if stat, err := os.Stat(marker); err == nil {
			folders = append(folders, emptyFolder{filepath.ToSlash(rel), stat.ModTime()})
		}
	}
	return folders
}
