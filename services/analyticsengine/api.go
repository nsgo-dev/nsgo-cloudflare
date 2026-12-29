// Package analyticsengine asks Workers Analytics Engine about the data points an account's Workers wrote: Client for a program's own use, View for an app's screen.
package analyticsengine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"

	cfengine "github.com/cloudflare/cloudflare-go/v7/analytics_engine"
	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Column is a column of a Result. Type is the engine's, such as String, DateTime, UInt32 or Float64.
type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// Numeric reports whether the column holds numbers.
func (c Column) Numeric() bool {
	kind := strings.TrimPrefix(c.Type, "Nullable(")
	return slices.ContainsFunc([]string{"UInt", "Int", "Float", "Decimal"}, func(prefix string) bool { return strings.HasPrefix(kind, prefix) })
}

// Result is what a query answered.
type Result struct {
	Columns []Column
	// Rows hold a value for each of Columns: nil, a string, a bool, or a json.Number with the digits as they came. Whole numbers of 64 bits may come as strings.
	Rows [][]any
}

// Client asks about the data points of accounts, whose tokens need the permission to read Account Analytics.
type Client struct {
	sql *cfengine.SqlService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{sql: cfengine.NewSqlService(s.Options()...)}
}

// Datasets returns the names of the account's datasets. Each is there from the first data point a Worker writes to it.
func (c *Client) Datasets(ctx context.Context, accountID string) ([]string, error) {
	r, err := c.Query(ctx, accountID, "SHOW TABLES")
	if err != nil {
		return nil, err
	}
	at := max(0, slices.IndexFunc(r.Columns, func(c Column) bool { return c.Name == "dataset" || c.Name == "name" }))
	names := []string{}
	for _, row := range r.Rows {
		if at < len(row) && Text(row[at]) != "" {
			names = append(names, Text(row[at]))
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(input.CompareFold(a, b), strings.Compare(a, b))
	})
	return names, nil
}

// format is the end of a query that says how to write the answer.
var format = regexp.MustCompile(`(?i)\sFORMAT\s+\w+$`)

// Query runs sql, which is one SELECT or SHOW: the engine changes nothing. It counts against the account's daily or monthly queries. The answer is asked for as JSON, in place of the FORMAT that sql may end with.
func (c *Client) Query(ctx context.Context, accountID, sql string) (Result, error) {
	sql = strings.TrimRight(sql, "; \t\r\n")
	// The new line ends a comment that the last one may be.
	sql = format.ReplaceAllString(sql, "") + "\nFORMAT JSON"
	var body []byte
	// The SDK would write the text as a JSON string, which the engine takes for a literal.
	_, err := c.sql.Query(ctx, cfengine.SqlQueryParams{AccountID: sdk.String(accountID)},
		option.WithRequestBody("text/plain", []byte(sql)), option.WithResponseBodyInto(&body), option.WithMiddleware(enveloped))
	if err != nil {
		return Result{}, err
	}
	var answer struct {
		Meta []Column
		Data []map[string]any
	}
	in := json.NewDecoder(bytes.NewReader(body))
	in.UseNumber()
	if err := in.Decode(&answer); err != nil {
		return Result{}, fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	r := Result{Columns: answer.Meta, Rows: make([][]any, len(answer.Data))}
	for i, values := range answer.Data {
		r.Rows[i] = make([]any, len(r.Columns))
		for j, column := range r.Columns {
			r.Rows[i][j] = values[column.Name]
		}
	}
	return r, nil
}

// enveloped puts a refusal in the envelope of Cloudflare's other answers: the engine says in plain text what is wrong with a query.
func enveloped(r *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	resp, err := next(r)
	if err != nil || resp.StatusCode < http.StatusBadRequest {
		return resp, err
	}
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind == "application/json" || kind == "text/html" {
		return resp, nil
	}
	said, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	if err != nil {
		return resp, err
	}
	body, err := json.Marshal(map[string]any{"success": false, "errors": []session.Problem{{Message: strings.TrimSpace(string(said))}}})
	if err != nil {
		return resp, err
	}
	resp.Header.Set("Content-Type", "application/json")
	resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	return resp, nil
}

// Text writes a value of a Result's row, nothing for nil.
func Text(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case string:
		return value
	case json.Number:
		return value.String()
	}
	text, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(text)
}

// WriteCSV writes the rows under their columns' names, as spreadsheets read them. A value that is missing is an empty field, as an empty text is.
func (r Result) WriteCSV(w io.Writer) error {
	out := csv.NewWriter(w)
	names := make([]string, len(r.Columns))
	for i, c := range r.Columns {
		names[i] = c.Name
	}
	err := out.Write(names)
	for _, row := range r.Rows {
		record := make([]string, len(row))
		for i, value := range row {
			record[i] = Text(value)
		}
		err = errors.Join(err, out.Write(record))
	}
	out.Flush()
	return errors.Join(err, out.Error())
}
