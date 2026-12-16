package store

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// FileBackend stores the vault in a local JSON file.
type FileBackend struct {
	Path string
}

func (b *FileBackend) Describe() string { return "file:" + b.Path }

// RemoveStale deletes a leftover temp file from an older version or an
// interrupted write, which may hold plaintext. Call it once at startup, never
// while a Save can run, because Save uses the same temp name.
func (b *FileBackend) RemoveStale() {
	_ = os.Remove(b.Path + ".tmp")
}

func (b *FileBackend) Load(ctx context.Context) ([]byte, error) {
	data, err := os.ReadFile(b.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	return data, err
}

func (b *FileBackend) Save(ctx context.Context, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(b.Path), 0o700); err != nil {
		return err
	}
	tmp := b.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, b.Path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// fileLock serialises the check and the write of FileBackend.SaveVersion
// inside one process.
var fileLock sync.Mutex

// fileVersion is "<size>-<mtime nanos>", or "" when the file does not exist.
func fileVersion(path string) (string, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d-%d", fi.Size(), fi.ModTime().UnixNano()), nil
}

// LoadVersion returns the file when its version differs from have.
func (b *FileBackend) LoadVersion(ctx context.Context, have string) ([]byte, string, bool, error) {
	ver, err := fileVersion(b.Path)
	if err != nil {
		return nil, "", false, err
	}
	if ver == "" {
		return nil, "", false, ErrNotFound
	}
	if ver == have {
		return nil, ver, false, nil
	}
	data, err := os.ReadFile(b.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", false, ErrNotFound
	}
	if err != nil {
		return nil, "", false, err
	}
	// Report the version of the bytes just read, not of a file that changed
	// in between (a changed file is simply picked up on the next refresh).
	if again, err := fileVersion(b.Path); err == nil && again != ver {
		ver = ""
	}
	return data, ver, true, nil
}

// SaveVersion writes data when the file is still at version expect ("" means
// the file must not exist). Otherwise it returns ErrConflict.
func (b *FileBackend) SaveVersion(ctx context.Context, data []byte, expect string) (string, error) {
	fileLock.Lock()
	defer fileLock.Unlock()
	cur, err := fileVersion(b.Path)
	if err != nil {
		return "", err
	}
	if cur != expect && !(expect == "*" && cur != "") {
		return "", ErrConflict
	}
	if err := b.Save(ctx, data); err != nil {
		return "", err
	}
	return fileVersion(b.Path)
}

// S3Caps is shared by every backend of one provider and remembers whether the
// S3 service understands conditional requests.
type S3Caps struct {
	noCond atomic.Bool
	warn   sync.Once
}

// S3Backend stores the vault as one object in Amazon S3 or any S3-compatible
// service (MinIO, Cloudflare R2, Wasabi, ...). Requests are signed with SigV4.
type S3Backend struct {
	Bucket       string
	Key          string
	Region       string
	Endpoint     string // optional, e.g. https://minio.local:9000
	PathStyle    bool
	AccessKey    string
	SecretKey    string
	SessionToken string
	Client       *http.Client
	// ContentType of uploaded objects; empty means application/json.
	ContentType string
	// Caps is shared (pointer) between copies of this struct. May be nil.
	Caps *S3Caps
}

func (b *S3Backend) condDisabled() bool { return b.Caps != nil && b.Caps.noCond.Load() }

func (b *S3Backend) disableCond() {
	if b.Caps == nil {
		return
	}
	b.Caps.noCond.Store(true)
	b.Caps.warn.Do(func() {
		log.Printf("s3: the service rejects conditional requests (If-Match); concurrent edits from several instances fall back to last write wins")
	})
}

// notImplemented reports a service that refuses conditional headers.
func notImplemented(status int, body []byte) bool {
	return status == http.StatusNotImplemented || bytes.Contains(body, []byte("NotImplemented"))
}

func (b *S3Backend) Describe() string { return fmt.Sprintf("s3://%s/%s", b.Bucket, b.Key) }

func (b *S3Backend) objectURL() (*url.URL, error) {
	return b.urlFor(b.Key, "")
}

// urlFor builds the request URL for an object key (or the bucket root when
// key is empty). rawQuery must already be SigV4-canonical (sorted, escaped).
func (b *S3Backend) urlFor(key, rawQuery string) (*url.URL, error) {
	key = strings.TrimLeft(key, "/")
	var u *url.URL
	if b.Endpoint != "" {
		p, err := url.Parse(strings.TrimRight(b.Endpoint, "/"))
		if err != nil {
			return nil, err
		}
		u = p
	} else {
		u = &url.URL{Scheme: "https", Host: "s3." + b.Region + ".amazonaws.com"}
	}
	if b.PathStyle {
		u.Path = u.Path + "/" + b.Bucket + "/" + key
	} else {
		u.Host = b.Bucket + "." + u.Host
		u.Path = u.Path + "/" + key
	}
	u.RawPath = s3Escape(u.Path)
	u.RawQuery = rawQuery
	return u, nil
}

func (b *S3Backend) do(ctx context.Context, method string, body []byte) (*http.Response, error) {
	return b.doHdr(ctx, method, body, nil)
}

func (b *S3Backend) doHdr(ctx context.Context, method string, body []byte, hdr map[string]string) (*http.Response, error) {
	u, err := b.objectURL()
	if err != nil {
		return nil, err
	}
	return b.doURL(ctx, method, u, body, hdr)
}

func (b *S3Backend) doURL(ctx context.Context, method string, u *url.URL, body []byte, hdr map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if method == http.MethodPut {
		ct := b.ContentType
		if ct == "" {
			ct = "application/json"
		}
		req.Header.Set("Content-Type", ct)
		req.ContentLength = int64(len(body))
	} else {
		req.Body = nil
		req.ContentLength = 0
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	b.sign(req, body)
	c := b.Client
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	return c.Do(req)
}

func (b *S3Backend) Load(ctx context.Context) ([]byte, error) {
	resp, err := b.do(ctx, http.MethodGet, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("s3 GET %s: %s", resp.Status, snippet(data))
	}
	return data, nil
}

// LoadVersion fetches the object unless its ETag still equals have. The
// returned version is the ETag. A missing object returns ErrNotFound.
func (b *S3Backend) LoadVersion(ctx context.Context, have string) ([]byte, string, bool, error) {
	for attempt := 0; ; attempt++ {
		var hdr map[string]string
		cond := have != "" && have != "*" && !b.condDisabled()
		if cond {
			hdr = map[string]string{"If-None-Match": have}
		}
		resp, err := b.doHdr(ctx, http.MethodGet, nil, hdr)
		if err != nil {
			return nil, "", false, err
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
		resp.Body.Close()
		if err != nil {
			return nil, "", false, err
		}
		switch {
		case resp.StatusCode == http.StatusNotModified && cond:
			return nil, have, false, nil
		case resp.StatusCode == http.StatusNotFound:
			return nil, "", false, ErrNotFound
		case cond && attempt == 0 && notImplemented(resp.StatusCode, data):
			b.disableCond()
			continue
		case resp.StatusCode/100 != 2:
			return nil, "", false, fmt.Errorf("s3 GET %s: %s", resp.Status, snippet(data))
		}
		ver := resp.Header.Get("ETag")
		if ver == "" {
			ver = "*"
		}
		return data, ver, true, nil
	}
}

// SaveVersion writes the object only if its ETag still equals expect ("" means
// the object must not exist, "*" any existing object). A failed precondition
// returns ErrConflict. When the service does not support conditional requests
// the write is unconditional.
func (b *S3Backend) SaveVersion(ctx context.Context, data []byte, expect string) (string, error) {
	for attempt := 0; ; attempt++ {
		var hdr map[string]string
		cond := !b.condDisabled()
		if cond {
			if expect == "" {
				hdr = map[string]string{"If-None-Match": "*"}
			} else {
				hdr = map[string]string{"If-Match": expect}
			}
		}
		resp, err := b.doHdr(ctx, http.MethodPut, data, hdr)
		if err != nil {
			return "", err
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		switch {
		case cond && (resp.StatusCode == http.StatusPreconditionFailed || resp.StatusCode == http.StatusConflict):
			return "", ErrConflict
		case cond && expect != "" && resp.StatusCode == http.StatusNotFound:
			// If-Match on an object that was removed meanwhile (for example
			// the account was deleted on another instance).
			return "", ErrConflict
		case cond && attempt == 0 && notImplemented(resp.StatusCode, msg):
			b.disableCond()
			continue
		case resp.StatusCode/100 != 2:
			return "", fmt.Errorf("s3 PUT %s: %s", resp.Status, snippet(msg))
		}
		ver := resp.Header.Get("ETag")
		if ver == "" {
			ver = "*"
		}
		return ver, nil
	}
}

func (b *S3Backend) Save(ctx context.Context, data []byte) error {
	resp, err := b.do(ctx, http.MethodPut, data)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("s3 PUT %s: %s", resp.Status, snippet(msg))
	}
	return nil
}

// Delete removes the object. A missing object is not an error.
func (b *S3Backend) Delete(ctx context.Context) error {
	resp, err := b.do(ctx, http.MethodDelete, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusNotFound {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("s3 DELETE %s: %s", resp.Status, snippet(msg))
	}
	return nil
}

type s3ListResult struct {
	Contents []struct {
		Key string `xml:"Key"`
	} `xml:"Contents"`
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
}

// List returns every object key in the bucket that starts with prefix.
func (b *S3Backend) List(ctx context.Context, prefix string) ([]string, error) {
	var keys []string
	token := ""
	for {
		q := ""
		if token != "" {
			q = "continuation-token=" + s3QueryEscape(token) + "&"
		}
		q += "list-type=2&prefix=" + s3QueryEscape(prefix)
		u, err := b.urlFor("", q)
		if err != nil {
			return nil, err
		}
		resp, err := b.doURL(ctx, http.MethodGet, u, nil, nil)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("s3 LIST %s: %s", resp.Status, snippet(data))
		}
		var res s3ListResult
		if err := xml.Unmarshal(data, &res); err != nil {
			return nil, fmt.Errorf("s3 LIST parse: %w", err)
		}
		for _, c := range res.Contents {
			keys = append(keys, c.Key)
		}
		if !res.IsTruncated || res.NextContinuationToken == "" {
			return keys, nil
		}
		token = res.NextContinuationToken
	}
}

// s3QueryEscape encodes a query value per SigV4 rules (everything but
// unreserved characters, including '/').
func s3QueryEscape(v string) string {
	var sb strings.Builder
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			sb.WriteByte(c)
		} else {
			fmt.Fprintf(&sb, "%%%02X", c)
		}
	}
	return sb.String()
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

// sign adds AWS Signature Version 4 headers to req.
func (b *S3Backend) sign(req *http.Request, body []byte) {
	signV4(req, body, sigCreds{b.AccessKey, b.SecretKey, b.SessionToken}, b.Region, "s3")
}

// sigCreds are the credentials a request is signed with.
type sigCreds struct{ access, secret, token string }

// signV4 adds AWS Signature Version 4 headers to req for the service in region.
func signV4(req *http.Request, body []byte, cr sigCreds, region, service string) {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	sum := sha256.Sum256(body)
	payloadHash := hex.EncodeToString(sum[:])

	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	if cr.token != "" {
		req.Header.Set("x-amz-security-token", cr.token)
	}
	headers := map[string]string{
		"host":                 req.URL.Host,
		"x-amz-date":           amzDate,
		"x-amz-content-sha256": payloadHash,
	}
	if cr.token != "" {
		headers["x-amz-security-token"] = cr.token
	}
	if ct := req.Header.Get("Content-Type"); ct != "" {
		headers["content-type"] = ct
	}
	for _, h := range []string{"If-Match", "If-None-Match"} {
		if v := req.Header.Get(h); v != "" {
			headers[strings.ToLower(h)] = v
		}
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, n := range names {
		canonHeaders.WriteString(n + ":" + strings.TrimSpace(headers[n]) + "\n")
	}
	signed := strings.Join(names, ";")
	path := req.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	canonReq := strings.Join([]string{
		req.Method, path, req.URL.RawQuery,
		canonHeaders.String(), signed, payloadHash,
	}, "\n")
	scope := date + "/" + region + "/" + service + "/aws4_request"
	crh := sha256.Sum256([]byte(canonReq))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(crh[:])

	k := hmacSHA256([]byte("AWS4"+cr.secret), date)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		cr.access, scope, signed, sig))
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// s3Escape URI-encodes a path per SigV4 rules, keeping '/'.
func s3Escape(p string) string {
	var sb strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' || c == '/' {
			sb.WriteByte(c)
		} else {
			fmt.Fprintf(&sb, "%%%02X", c)
		}
	}
	return sb.String()
}
