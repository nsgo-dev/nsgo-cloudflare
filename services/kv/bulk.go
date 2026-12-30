package kv

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	// maxPairs is the most keys PutAll sends at once, as wrangler does. Cloudflare takes 10,000, but only between two requests does progress show and a stop take hold.
	maxPairs = 1000
	// maxBody is where PutAll ends a request of large values. Cloudflare takes 100 MB.
	maxBody = 32 << 20
	// maxRead is the most values one request reads.
	maxRead = 100
	// soonest is how far off an expiry must be for PutAll to send the key. Cloudflare refuses less than MinTTL, and with it every other key of the request, which has a way to go.
	soonest = MinTTL + 30*time.Second
)

// pair is a key with its value as Cloudflare's bulk write takes it and wrangler's files have it.
type pair struct {
	Key   *string `json:"key"`
	Value *string `json:"value"`
	// Expiration is in seconds since 1970, and TTL in seconds from the write, which comes before it.
	Expiration float64         `json:"expiration,omitempty"`
	TTL        float64         `json:"expiration_ttl,omitempty"`
	Metadata   json.RawMessage `json:"metadata,omitempty"`
	Base64     bool            `json:"base64,omitempty"`
}

// pairOf writes a value that is no text as base64.
func pairOf(e Entry) pair {
	value := string(e.Value)
	p := pair{Key: &e.Name, Value: &value, Metadata: metadataOf(e.Metadata)}
	if !isText(e.Value) {
		value, p.Base64 = base64.StdEncoding.EncodeToString(e.Value), true
	}
	switch {
	case e.TTL > 0:
		p.TTL = float64(int64(e.TTL / time.Second))
	case !e.Expires.IsZero():
		p.Expiration = float64(e.Expires.Unix())
	}
	return p
}

// write adds p to a list of which some is written already, unless first, reusing buf across writes.
func (p pair) write(w io.Writer, first bool, buf []byte) ([]byte, error) {
	sep := ",\n"
	if first {
		sep = "[\n"
	}
	if _, err := io.WriteString(w, sep); err != nil {
		return buf, err
	}
	var err error
	buf, err = segjson.Append(buf[:0], p, segjson.SortMapKeys)
	if err != nil {
		return buf, err
	}
	_, err = w.Write(buf)
	return buf, err
}

// Problem is what is wrong with a key of a file.
type Problem int

const (
	// NotList is a file that is no JSON array, or has something after it.
	NotList Problem = iota
	// NotPair is no object with a key and a value, both strings.
	NotPair
	// BadKey is a key that KV cannot hold, see CheckKey.
	BadKey
	// BadBase64 is a value said to be base64 that is not.
	BadBase64
	LongValue
	LongMetadata
	// ShortTTL makes a key expire within MinTTL of the write.
	ShortTTL
)

// PairError is the first key of a file that cannot be written.
type PairError struct {
	// N is its place in the list, from 1.
	N       int
	Key     string
	Problem Problem
}

func (e *PairError) Error() string {
	what := map[Problem]string{NotList: "the file is not a JSON array of keys", NotPair: "not an object with a key and a value as strings", BadKey: ErrKeyName.Error(), BadBase64: "the value is not base64",
		LongValue: "the value is longer than 25 MiB", LongMetadata: "the metadata is longer than 1024 bytes", ShortTTL: "expires within a minute"}[e.Problem]
	if e.Problem == NotList {
		return "kv: " + what
	}
	return fmt.Sprintf("kv: key %d: %s", e.N, what)
}

// ReadJSON reads the keys of a file as "wrangler kv bulk put" takes it: a JSON array of objects with a key and a value, and maybe expiration, expiration_ttl, metadata and base64. It holds one key at a time, and ends at the first that cannot be written, with a *PairError.
func ReadJSON(r io.Reader) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		in := bufio.NewReader(r)
		if mark, _ := in.Peek(3); string(mark) == "\ufeff" {
			// As some of Windows' editors start a file.
			_, _ = in.Discard(3)
		}
		d := json.NewDecoder(in)
		if start, err := d.Token(); err != nil || start != json.Delim('[') {
			yield(Entry{}, badJSON(err, &PairError{Problem: NotList}))
			return
		}
		n := 0
		for d.More() {
			n++
			e, err := readPair(d, n)
			if !yield(e, err) || err != nil {
				return
			}
		}
		if _, err := d.Token(); err != nil {
			yield(Entry{}, badJSON(err, &PairError{N: n + 1, Problem: NotPair}))
		} else if _, err := d.Token(); err != io.EOF {
			yield(Entry{}, badJSON(err, &PairError{Problem: NotList}))
		}
	}
}

// badJSON is bad when err is of what the file says, and err when it could not be read.
func badJSON(err error, bad *PairError) error {
	_, syntax := errors.AsType[*json.SyntaxError](err)
	_, kind := errors.AsType[*json.UnmarshalTypeError](err)
	if err == nil || syntax || kind || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return bad
	}
	return err
}

func readPair(d *json.Decoder, n int) (Entry, error) {
	var p pair
	bad := &PairError{N: n, Problem: NotPair}
	if err := d.Decode(&p); err != nil {
		return Entry{}, badJSON(err, bad)
	}
	if p.Key == nil || p.Value == nil {
		return Entry{}, bad
	}
	bad.Key = *p.Key
	e := Entry{Key: Key{Name: *p.Key, Metadata: metadataOf(compact(p.Metadata))}, Value: []byte(*p.Value)}
	if p.Base64 {
		var err error
		if e.Value, err = base64.StdEncoding.DecodeString(*p.Value); err != nil {
			if e.Value, err = base64.RawStdEncoding.DecodeString(*p.Value); err != nil {
				bad.Problem = BadBase64
				return Entry{}, bad
			}
		}
	}
	switch {
	case p.TTL > 0:
		e.TTL = time.Duration(p.TTL) * time.Second
	case p.Expiration > 0:
		e.Expires = time.Unix(int64(p.Expiration), 0)
	}
	switch {
	case CheckKey(e.Name) != nil:
		bad.Problem = BadKey
	case len(e.Value) > MaxValue:
		bad.Problem = LongValue
	case len(e.Metadata) > MaxMetadata:
		bad.Problem = LongMetadata
	case p.TTL != 0 && e.TTL < MinTTL:
		bad.Problem = ShortTTL
	default:
		return e, nil
	}
	return Entry{}, bad
}

// Written is what became of keys given to PutAll.
type Written struct {
	Keys []Key
	// Failed are the names of those Cloudflare could not write, to try again.
	Failed []string
	// Expired are the names of those left out since they would expire within about a minute, which KV does not take.
	Expired []string
}

// PutAll writes the entries, however many, as Put does each, and tells done, unless nil, of some at a time. It ends at the first error, of the entries or of a request. What done was told of is written then; what was sent after it may be.
func (c *Client) PutAll(ctx context.Context, accountID, namespaceID string, entries iter.Seq2[Entry, error], done func(Written)) (all Written, err error) {
	at := bulkPath(accountID, namespaceID, "")
	var body bytes.Buffer
	var scratch []byte
	var now Written
	send := func() error {
		if len(now.Keys) > 0 {
			body.WriteString("]")
			resp, err := c.session.Do(ctx, http.MethodPut, at, nil, "application/json", bytes.NewReader(body.Bytes()))
			if err != nil {
				return err
			}
			var answer struct {
				sdk.Status
				Result struct {
					Failed []string `json:"unsuccessful_keys"`
				} `json:"result"`
			}
			if err := session.Read(resp, &answer); err != nil {
				return err
			}
			if now.Failed = answer.Result.Failed; len(now.Failed) > 0 {
				now.Keys = slices.DeleteFunc(now.Keys, func(k Key) bool { return slices.Contains(now.Failed, k.Name) })
			}
		}
		if done != nil {
			done(now)
		}
		all.Keys, all.Failed, all.Expired = append(all.Keys, now.Keys...), append(all.Failed, now.Failed...), append(all.Expired, now.Expired...)
		now = Written{}
		body.Reset()
		return nil
	}
	for e, err := range entries {
		if err == nil {
			err = CheckKey(e.Name)
		}
		if err != nil {
			return all, err
		}
		if e.TTL == 0 && !e.Expires.IsZero() && time.Until(e.Expires) < soonest {
			now.Expired = append(now.Expired, e.Name)
			continue
		}
		if scratch, err = pairOf(e).write(&body, len(now.Keys) == 0, scratch); err != nil {
			return all, err
		}
		if e.TTL > 0 {
			e.Expires = time.Now().Add(e.TTL)
		}
		if now.Keys = append(now.Keys, e.Key); len(now.Keys) == maxPairs || body.Len() >= maxBody {
			if err := send(); err != nil {
				return all, err
			}
		}
	}
	if len(now.Keys)+len(now.Expired) == 0 {
		return all, nil
	}
	return all, send()
}

// bulkPath is where requests for many keys go.
func bulkPath(accountID, namespaceID, what string) string {
	return "accounts/" + url.PathEscape(accountID) + "/storage/kv/namespaces/" + url.PathEscape(namespaceID) + "/bulk" + what
}

// All returns the namespace's keys whose names start with prefix, every page of them. It ends at the first error.
func (c *Client) All(ctx context.Context, accountID, namespaceID, prefix string) iter.Seq2[Key, error] {
	return func(yield func(Key, error) bool) {
		for q := (Query{Prefix: prefix}); ; {
			page, err := c.List(ctx, accountID, namespaceID, q)
			if err != nil {
				yield(Key{}, err)
				return
			}
			for _, k := range page.Keys {
				if !yield(k, nil) {
					return
				}
			}
			if q.Cursor = page.Cursor; q.Cursor == "" {
				return
			}
		}
	}
}

// Existing returns those of names the namespace has, in order. It lists the keys around them as long as that takes fewer requests than asking for each.
func (c *Client) Existing(ctx context.Context, accountID, namespaceID string, names []string) ([]string, error) {
	left := slices.Compact(slices.Sorted(slices.Values(names)))
	if len(left) == 0 {
		return nil, nil
	}
	var found []string
	q := Query{Prefix: commonPrefix(left[0], left[len(left)-1])}
	for asked := 0; asked < len(left); asked++ {
		page, err := c.List(ctx, accountID, namespaceID, q)
		if err != nil {
			return nil, err
		}
		// Both are in the order of their bytes.
		for _, k := range page.Keys {
			for len(left) > 0 && left[0] < k.Name {
				left = left[1:]
			}
			if len(left) > 0 && left[0] == k.Name {
				found, left = append(found, k.Name), left[1:]
			}
		}
		if q.Cursor = page.Cursor; q.Cursor == "" {
			return found, nil
		}
	}
	for _, name := range left {
		at, err := path(accountID, namespaceID, "metadata", name)
		if err != nil {
			return nil, err
		}
		switch err := c.session.JSON(ctx, http.MethodGet, at, nil, nil, nil); {
		case err == nil:
			found = append(found, name)
		case session.KindOf(err) != session.KindNotFound:
			return nil, err
		}
	}
	return found, nil
}

// commonPrefix is what both start with, in whole characters.
func commonPrefix(a, b string) string {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	for n > 0 && n < len(a) && !utf8.RuneStart(a[n]) {
		n--
	}
	return a[:n]
}

// Export writes the keys with their values to w as a JSON file that ReadJSON and "wrangler kv bulk put" read, a line for each, and returns how many there are. One deleted since it was listed is left out. A value that is no text is written as base64, and takes a request of its own, where the others come a hundred at a time. progress, unless nil, is told how many are written so far.
func (c *Client) Export(ctx context.Context, accountID, namespaceID string, keys iter.Seq2[Key, error], w io.Writer, progress func(n int)) (n int, err error) {
	some := make([]Key, 0, maxRead)
	var scratch []byte
	flush := func() error {
		entries, err := c.values(ctx, accountID, namespaceID, some)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if scratch, err = pairOf(e).write(w, n == 0, scratch); err != nil {
				return err
			}
			n++
		}
		some = some[:0]
		if progress != nil {
			progress(n)
		}
		return nil
	}
	for k, err := range keys {
		if err != nil {
			return n, err
		}
		if some = append(some, k); len(some) == maxRead {
			if err := flush(); err != nil {
				return n, err
			}
		}
	}
	if len(some) > 0 {
		if err := flush(); err != nil {
			return n, err
		}
	}
	end := "\n]\n"
	if n == 0 {
		end = "[]\n"
	}
	_, err = io.WriteString(w, end)
	return n, err
}

// values reads up to maxRead keys, without those that are gone.
func (c *Client) values(ctx context.Context, accountID, namespaceID string, keys []Key) ([]Entry, error) {
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = k.Name
	}
	var answer struct {
		Values map[string]struct {
			Value      any             `json:"value"`
			Metadata   json.RawMessage `json:"metadata"`
			Expiration float64         `json:"expiration"`
		} `json:"values"`
	}
	in := map[string]any{"keys": names, "type": "text", "withMetadata": true}
	// A refusal may be of a single value, as one that is no text, or of all together being too much. Each is asked for by itself then.
	if err := c.session.JSON(ctx, http.MethodPost, bulkPath(accountID, namespaceID, "/get"), nil, in, &answer); err != nil && session.KindOf(err) != session.KindOther {
		return nil, err
	}
	entries := make([]Entry, 0, len(keys))
	for _, k := range keys {
		got := answer.Values[k.Name]
		text, ok := got.Value.(string)
		// The replacement character stands where bytes were no text.
		if ok && !strings.ContainsRune(text, utf8.RuneError) {
			// The expiry can be missing from the answer, and the copy would last for ever.
			e := Entry{Key: Key{Name: k.Name, Expires: k.Expires, Metadata: metadataOf(got.Metadata)}, Value: []byte(text)}
			if got.Expiration > 0 {
				e.Expires = time.Unix(int64(got.Expiration), 0)
			}
			entries = append(entries, e)
			continue
		}
		e, err := c.value(ctx, accountID, namespaceID, k.Name, true)
		if session.KindOf(err) == session.KindNotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		e.Metadata = k.Metadata
		entries = append(entries, e)
	}
	return entries, nil
}
