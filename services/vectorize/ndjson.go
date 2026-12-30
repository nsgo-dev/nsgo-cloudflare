package vectorize

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"
	"github.com/tidwall/pretty"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	// MaxBatch is the most vectors in a request to insert or upsert them. Insert and Upsert send as many requests as they need.
	MaxBatch = 5000
	// batchBytes starts another request before a batch's, well below the 100 MB Cloudflare takes, so that a batch fits a phone's memory and is not lost whole to a bad line.
	batchBytes = 32 << 20
	// maxLine is more than any vector Vectorize takes needs.
	maxLine = 1 << 20
)

// Encode writes vectors as newline-delimited JSON, for Insert and Upsert.
func Encode(vectors ...Vector) ([]byte, error) {
	if len(vectors) == 0 {
		return nil, nil
	}
	b := make([]byte, 0, len(vectors)*(64+len(vectors[0].Values)*10))
	for _, v := range vectors {
		var err error
		if b, err = segjson.Append(b, v, segjson.SortMapKeys); err != nil {
			return nil, err
		}
		b = append(b, '\n')
	}
	return b, nil
}

// Problem is why a line of NDJSON is no vector an index takes.
type Problem uint8

const (
	// NotVector is text that is not the JSON of a vector.
	NotVector Problem = iota + 1
	// NoID has none.
	NoID
	// LongID and LongNamespace are over MaxName.
	LongID
	LongNamespace
	// WrongSize has another number of values than the index.
	WrongSize
	// LongMetadata is over MaxMetadata.
	LongMetadata
)

// LineError is the first line that is no vector the index takes.
type LineError struct {
	// Line counts from 1.
	Line    int
	Problem Problem
	// Values is how many the vector has.
	Values int
}

func (e *LineError) Error() string {
	what := map[Problem]string{NotVector: "not a vector in JSON", NoID: "no id", LongID: "an id over 64 bytes", LongNamespace: "a namespace over 64 bytes", LongMetadata: "metadata over 10 KiB"}[e.Problem]
	if e.Problem == WrongSize {
		what = fmt.Sprintf("another size than the index's: %d values", e.Values)
	}
	return fmt.Sprintf("vectorize: line %d has %s", e.Line, what)
}

// lines gives each line of r that is not blank to f, with its number.
func lines(ctx context.Context, r io.Reader, f func(n int, line []byte) error) error {
	s := bufio.NewScanner(r)
	s.Buffer(nil, maxLine)
	n := 0
	for s.Scan() {
		n++
		if err := ctx.Err(); err != nil {
			return err
		}
		line := bytes.TrimSpace(s.Bytes())
		if n == 1 {
			line = bytes.TrimPrefix(line, []byte("\uFEFF"))
		}
		if len(line) == 0 {
			continue
		}
		if err := f(n, line); err != nil {
			return err
		}
	}
	if errors.Is(s.Err(), bufio.ErrTooLong) {
		return &LineError{Line: n + 1, Problem: NotVector}
	}
	return s.Err()
}

// Check reads newline-delimited JSON to its end and counts its vectors. The first line that an index of this many dimensions would refuse is a *LineError.
func Check(ctx context.Context, r io.Reader, dimensions int) (vectors int, err error) {
	var v Vector
	err = lines(ctx, r, func(n int, line []byte) error {
		v = Vector{Values: v.Values[:0]}
		bad := &LineError{Line: n}
		if rest, err := segjson.Parse(line, &v, segjson.DontCopyRawMessage); err != nil || len(rest) != 0 {
			bad.Problem = NotVector
			return bad
		}
		metadata := metadataOf(v.Metadata)
		bad.Values = len(v.Values)
		switch {
		case v.ID == "":
			bad.Problem = NoID
		case len(v.ID) > MaxName:
			bad.Problem = LongID
		case len(v.Namespace) > MaxName:
			bad.Problem = LongNamespace
		case len(v.Values) != dimensions:
			bad.Problem = WrongSize
		case metadata != nil && !gjson.ParseBytes(metadata).IsObject():
			bad.Problem = NotVector
		case len(metadata) > MaxMetadata && size(metadata) > MaxMetadata:
			bad.Problem = LongMetadata
		default:
			vectors++
			return nil
		}
		return bad
	})
	return vectors, err
}

// size is how long raw is without spaces.
func size(raw json.RawMessage) int {
	if !gjson.ValidBytes(raw) {
		return len(raw)
	}
	return len(pretty.Ugly(raw))
}

// Written is what is on its way into an index.
type Written struct {
	Vectors int
	// Mutation is that of the last request.
	Mutation string
}

// Insert adds the vectors of newline-delimited JSON and leaves those whose ID is taken as they are. sent, unless nil, hears of each request that went. After an error, Written is what is on its way all the same.
func (c *Client) Insert(ctx context.Context, accountID, index string, ndjson io.Reader, sent func(Written)) (Written, error) {
	return c.write(ctx, at(accountID, index, "insert"), ndjson, sent)
}

// Upsert is Insert, but replaces the vectors whose ID is taken, whole.
func (c *Client) Upsert(ctx context.Context, accountID, index string, ndjson io.Reader, sent func(Written)) (Written, error) {
	return c.write(ctx, at(accountID, index, "upsert"), ndjson, sent)
}

func (c *Client) write(ctx context.Context, path string, ndjson io.Reader, sent func(Written)) (Written, error) {
	var (
		all   Written
		batch bytes.Buffer
		held  int
	)
	send := func() error {
		if held == 0 {
			return nil
		}
		// The SDK sends a form whose file has no name, where the API takes the lines themselves.
		resp, err := c.session.Do(ctx, http.MethodPost, path, url.Values{"unparsable-behavior": {"error"}}, "application/x-ndjson", bytes.NewReader(batch.Bytes()))
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		var answer struct {
			Success bool              `json:"success"`
			Errors  []session.Problem `json:"errors"`
			Result  struct {
				MutationID string `json:"mutationId"`
			} `json:"result"`
		}
		if err := segjson.NewDecoder(resp.Body).Decode(&answer); err != nil {
			return fmt.Errorf("reading Cloudflare's answer: %w", err)
		}
		if !answer.Success {
			return &session.APIError{Status: resp.StatusCode, Problems: answer.Errors}
		}
		all.Vectors += held
		held = 0
		batch.Reset()
		all.Mutation = answer.Result.MutationID
		if sent != nil {
			sent(all)
		}
		return nil
	}
	err := lines(ctx, ndjson, func(_ int, line []byte) error {
		if held == MaxBatch || held > 0 && batch.Len()+len(line) >= batchBytes {
			if err := send(); err != nil {
				return err
			}
		}
		batch.Write(line)
		batch.WriteByte('\n')
		held++
		return nil
	})
	if err == nil {
		err = send()
	}
	return all, err
}
