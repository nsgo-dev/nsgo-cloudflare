package r2

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// PublicHost returns where anyone can read the bucket's objects: the first of its domains that answers, else its r2.dev address, and nothing when the bucket is not public.
func (c *Client) PublicHost(ctx context.Context, accountID string, bucket Ref) (string, error) {
	domains, err := c.Domains(ctx, accountID, bucket)
	if err != nil {
		return "", err
	}
	for _, d := range domains {
		if d.Enabled && d.Ownership == "active" && d.SSL == "active" {
			return d.Name, nil
		}
	}
	dev, err := c.DevDomain(ctx, accountID, bucket)
	if err != nil || !dev.Enabled {
		return "", err
	}
	return dev.Domain, nil
}

// ErrNoLink is a key no link can lead to: an empty one, and one with "." or ".." between its slashes, which browsers take for steps in the path and follow to another object.
var ErrNoLink = errors.New("no link can lead to this key: \".\" and \"..\" between slashes are steps in a path")

// PublicURL is the address of the object at key on host, which PublicHost returns.
func PublicURL(host, key string) (string, error) {
	path, err := linkPath(key)
	if err != nil {
		return "", err
	}
	return "https://" + host + path, nil
}

// linkPath is key as the path of a link. It escapes all but letters, digits, "-", ".", "_", "~" and the slashes, as a signature of the S3 API asks for.
func linkPath(key string) (string, error) {
	if key == "" {
		return "", ErrNoLink
	}
	parts := strings.Split(key, Delimiter)
	for i, p := range parts {
		if p == "." || p == ".." {
			return "", ErrNoLink
		}
		parts[i] = strings.ReplaceAll(url.QueryEscape(p), "+", "%20")
	}
	return Delimiter + strings.Join(parts, Delimiter), nil
}

// S3Key is what R2's S3 API takes for credentials. Cloudflare makes one with each API token for R2: the token's ID, and the SHA-256 of its value in hexadecimal. Printing or logging one gives its ID alone.
type S3Key struct {
	// ID is the Access Key ID, and Secret the Secret Access Key.
	ID, Secret string
}

// String names k without its secret.
func (k S3Key) String() string { return "S3 key " + k.ID }

// Format implements fmt.Formatter: %+v and %#v would print the fields of a type that has only String.
func (k S3Key) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, k.String()) }

// LogValue implements slog.LogValuer: a JSON log would hold the fields otherwise.
func (k S3Key) LogValue() slog.Value { return slog.StringValue(k.String()) }

// Endpoint is the address of R2's S3 API for the account's buckets of a jurisdiction, or for those without one when it is empty.
func Endpoint(accountID, jurisdiction string) string {
	if jurisdiction != "" {
		accountID += "." + jurisdiction
	}
	return "https://" + accountID + ".r2.cloudflarestorage.com"
}

// MaxLinkLife is the longest a signed link works.
const MaxLinkLife = 7 * 24 * time.Hour

// ErrLinkLife is a Life that R2 does not take.
var ErrLinkLife = errors.New("a signed link works for one second to seven days")

// Link is one request to an object that a signed link lets anyone make who has it.
type Link struct {
	Bucket Ref
	Key    string
	// Method is http.MethodGet when empty. R2 takes HEAD, PUT and DELETE too.
	Method string
	// Life is how long the link works from now on, in whole seconds up to MaxLinkLife.
	Life time.Duration
}

// SignLink returns the address l is to be asked for at, signed with k. It asks Cloudflare nothing, so a key that is wrong, or may not do what the link is for, shows only when the link is used.
func SignLink(k S3Key, accountID string, l Link) (string, error) {
	path, err := linkPath(l.Key)
	if err != nil {
		return "", err
	}
	if l.Life < time.Second || l.Life > MaxLinkLife {
		return "", ErrLinkLife
	}
	if l.Method == "" {
		l.Method = http.MethodGet
	}
	return signURL(k, l.Method, Endpoint(accountID, l.Bucket.Jurisdiction), "/"+l.Bucket.Name+path, "auto", time.Now(), l.Life), nil
}

// signURL is the address of path at endpoint with version 4 of AWS's signature in its query. path is escaped as linkPath does it.
func signURL(k S3Key, method, endpoint, path, region string, at time.Time, life time.Duration) string {
	const algorithm, end = "AWS4-HMAC-SHA256", "aws4_request"
	stamp := at.UTC().Format("20060102T150405Z")
	day := stamp[:8]
	scope := strings.Join([]string{day, region, "s3", end}, "/")
	// Encode puts them in the order of their names, which is the one that is signed.
	query := url.Values{"X-Amz-Algorithm": {algorithm}, "X-Amz-Credential": {k.ID + "/" + scope}, "X-Amz-Date": {stamp}, "X-Amz-Expires": {strconv.FormatInt(int64(life/time.Second), 10)}, "X-Amz-SignedHeaders": {"host"}}.Encode()
	request := sha256.Sum256([]byte(strings.Join([]string{method, path, query, "host:" + strings.TrimPrefix(endpoint, "https://"), "", "host", "UNSIGNED-PAYLOAD"}, "\n")))
	key := []byte("AWS4" + k.Secret)
	for _, part := range []string{day, region, "s3", end, strings.Join([]string{algorithm, stamp, scope, hex.EncodeToString(request[:])}, "\n")} {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(part))
		key = h.Sum(nil)
	}
	return endpoint + path + "?" + query + "&X-Amz-Signature=" + hex.EncodeToString(key)
}
