package main

// Amazon's Signature Version 4, checked: the client signs each request with its secret key, which never travels.
// https://docs.aws.amazon.com/AmazonS3/latest/API/sig-v4-header-based-auth.html

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	signatureAlgorithm = "AWS4-HMAC-SHA256"
	signatureDate      = "20060102T150405Z"
	signatureMaxSkew   = 15 * time.Minute // what S3 allows
	contentHashHeader  = "X-Amz-Content-Sha256"
	unsignedPayload    = "UNSIGNED-PAYLOAD"
)

var (
	signatureRE   = regexp.MustCompile(`^` + signatureAlgorithm + ` +Credential=([^/,\s]+)/(\d{8})/([^/,\s]+)/s3/aws4_request, *SignedHeaders=([a-z0-9;-]+), *Signature=([0-9a-f]{64})$`)
	contentHashRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

	errUnsigned  = &s3Error{403, "AccessDenied", "sign the request with a key made on the Files page (AWS Signature Version 4, in Authorization)"}
	errSignature = &s3Error{403, "SignatureDoesNotMatch", "the signature doesn't match: check the secret key"}
	errClock     = &s3Error{403, "RequestTimeTooSkewed", "the request's date is more than 15 minutes off: check the clock"}
	errChunked   = &s3Error{501, "NotImplemented", "uploads in signed chunks aren't supported: send the file's SHA-256, or UNSIGNED-PAYLOAD"}
)

type signature struct {
	keyID, day, region string
	signedHeaders      []string
	value              []byte
}

func readSignature(r *http.Request) (signature, error) {
	parts := signatureRE.FindStringSubmatch(r.Header.Get("Authorization"))
	if parts == nil {
		return signature{}, errUnsigned
	}
	value, err := hex.DecodeString(parts[5])
	if err != nil {
		return signature{}, errUnsigned
	}
	return signature{keyID: parts[1], day: parts[2], region: parts[3], signedHeaders: strings.Split(parts[4], ";"), value: value}, nil
}

func keyedHash(key []byte, text string) []byte {
	hash := hmac.New(sha256.New, key)
	hash.Write([]byte(text))
	return hash.Sum(nil)
}

// awsEscape percent-encodes everything but letters, digits and -._~, as signatures do.
func awsEscape(text string) string {
	return strings.ReplaceAll(url.QueryEscape(text), "+", "%20")
}

func canonicalQuery(query url.Values) string {
	pairs := []string{}
	for name, values := range query {
		for _, value := range values {
			pairs = append(pairs, awsEscape(name)+"="+awsEscape(value))
		}
	}
	sort.Strings(pairs)
	return strings.Join(pairs, "&")
}

func headerValue(r *http.Request, name string) string {
	if name == "host" {
		return r.Host
	}
	values := slices.Clone(r.Header.Values(name))
	for i, value := range values {
		values[i] = strings.Join(strings.Fields(value), " ")
	}
	return strings.Join(values, ",")
}

// sign works out the signature r should carry when it's signed with secret.
func (claimed signature) sign(r *http.Request, secret string) []byte {
	canonicalHeaders := ""
	for _, name := range claimed.signedHeaders {
		canonicalHeaders += name + ":" + headerValue(r, name) + "\n"
	}
	request := strings.Join([]string{r.Method, r.URL.EscapedPath(), canonicalQuery(r.URL.Query()), canonicalHeaders, strings.Join(claimed.signedHeaders, ";"), r.Header.Get(contentHashHeader)}, "\n")
	requestHash := sha256.Sum256([]byte(request))
	scope := claimed.day + "/" + claimed.region + "/s3/aws4_request"
	key := keyedHash([]byte("AWS4"+secret), claimed.day)
	for _, part := range []string{claimed.region, "s3", "aws4_request"} {
		key = keyedHash(key, part)
	}
	return keyedHash(key, strings.Join([]string{signatureAlgorithm, r.Header.Get("X-Amz-Date"), scope, hex.EncodeToString(requestHash[:])}, "\n"))
}

// check says whether r was signed with secret, just now, over everything that decides what it does.
func (claimed signature) check(r *http.Request, secret string, now time.Time) error {
	for name := range r.Header {
		name = strings.ToLower(name)
		if strings.HasPrefix(name, "x-amz-") && !slices.Contains(claimed.signedHeaders, name) {
			return errSignature
		}
	}
	if !slices.Contains(claimed.signedHeaders, "host") || !slices.Contains(claimed.signedHeaders, "x-amz-date") {
		return errSignature
	}
	date := r.Header.Get("X-Amz-Date")
	at, err := time.Parse(signatureDate, date)
	if err != nil || !strings.HasPrefix(date, claimed.day) {
		return errSignature
	}
	if now.Sub(at).Abs() > signatureMaxSkew {
		return errClock
	}
	if !hmac.Equal(claimed.sign(r, secret), claimed.value) {
		return errSignature
	}
	if hash := r.Header.Get(contentHashHeader); hash != unsignedPayload && !contentHashRE.MatchString(hash) {
		return errChunked
	}
	return nil
}
