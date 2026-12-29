package durableobjects

import (
	"archive/zip"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	segjson "github.com/segmentio/encoding/json"
)

// Statement is one SQL statement, with the values of its question marks, which are strings and numbers.
type Statement struct {
	SQL    string `json:"sql"`
	Params []any  `json:"params,omitempty"`
}

// Result is what a statement answered.
type Result struct {
	Columns []string
	// Rows hold a value for each of Columns: nil, a string, a json.Number with the digits as they came, or a []any of byte values for a blob.
	Rows [][]any
	// RowsRead and RowsWritten are what Cloudflare bills.
	RowsRead, RowsWritten int64
}

// QueryError is why the object refused a statement, in SQLite's words.
type QueryError struct{ Message string }

func (e *QueryError) Error() string { return e.Message }

// Query runs statements in the object's SQLite database, in order, and returns a result for each. It wakes the live object and is billed as its requests are. A statement the object refuses ends the run with a *QueryError, and with the results of those before it, whose changes Cloudflare takes back. Query is never sent twice by itself, so after another error the statements may have run.
func (c *Client) Query(ctx context.Context, accountID, namespaceID string, object Target, statements ...Statement) ([]Result, error) {
	if err := object.check(); err != nil {
		return nil, err
	}
	in := struct {
		ID           string      `json:"durable_object_id,omitempty"`
		Name         string      `json:"durable_object_name,omitempty"`
		Jurisdiction string      `json:"jurisdiction,omitempty"`
		Queries      []Statement `json:"queries"`
	}{ID: object.ID, Queries: statements}
	if in.ID == "" {
		in.Name, in.Jurisdiction = object.Name, cmp.Or(object.Jurisdiction, Jurisdictions[0])
	}
	var answer json.RawMessage
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, namespaceID, "query/v2"), nil, in, &answer); err != nil {
		return nil, err
	}
	var out struct {
		Results []struct {
			Columns []string `json:"columns"`
			Rows    [][]any  `json:"rows"`
			Meta    struct {
				RowsRead    float64 `json:"rows_read"`
				RowsWritten float64 `json:"rows_written"`
			} `json:"meta"`
		} `json:"results"`
		Error string `json:"error"`
	}
	// A float64 would lose the last digits of large integers.
	if _, err := segjson.Parse(answer, &out, segjson.UseNumber); err != nil {
		return nil, fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	results := make([]Result, len(out.Results))
	for i, r := range out.Results {
		results[i] = Result{Columns: r.Columns, Rows: r.Rows, RowsRead: int64(r.Meta.RowsRead), RowsWritten: int64(r.Meta.RowsWritten)}
		for j, row := range r.Rows {
			// Every row has a cell for each column, whatever came.
			row = row[:min(len(row), len(r.Columns))]
			for len(row) < len(r.Columns) {
				row = append(row, nil)
			}
			results[i].Rows[j] = row
		}
	}
	if out.Error != "" {
		return results, &QueryError{out.Error}
	}
	return results, nil
}

// Text is a cell of Result.Rows as one reads it, empty for NULL.
func Text(cell any) string {
	switch cell := cell.(type) {
	case nil:
		return ""
	case string:
		return cell
	case json.Number:
		return cell.String()
	}
	text, err := segjson.Marshal(cell)
	if err != nil {
		return fmt.Sprint(cell)
	}
	return string(text)
}

// WriteCSV writes the rows under their columns' names, as spreadsheets read them. NULL is an empty field, as an empty text is, and a blob is its bytes as a JSON array.
func (r Result) WriteCSV(w io.Writer) error {
	out := csv.NewWriter(w)
	if err := out.Write(r.Columns); err != nil {
		return err
	}
	record := make([]string, 0, len(r.Columns))
	for _, row := range r.Rows {
		if cap(record) < len(row) {
			record = make([]string, len(row))
		} else {
			record = record[:len(row)]
		}
		for i, cell := range row {
			record[i] = Text(cell)
		}
		if len(record) == 1 && record[0] == "" {
			// The writer would leave the line empty, which readers skip.
			out.Flush()
			if _, err := io.WriteString(w, "\"\"\n"); err != nil {
				return err
			}
			continue
		}
		if err := out.Write(record); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}

// ExportKept is how far back Export goes.
const ExportKept = 30 * 24 * time.Hour

// Export writes the object's SQLite database to w, as a zip of main.sqlite and the main.sqlite-wal that SQLite needs beside it: the newest state at or before at, or the latest with a zero one. It comes from durable storage without waking the object, so an active object's last writes may be missing. An account has two exports at once and ten a minute. Complete tells whether all of the state was read.
func (c *Client) Export(ctx context.Context, accountID, namespaceID string, object Target, at time.Time, w io.Writer) error {
	if err := object.check(); err != nil {
		return err
	}
	query := url.Values{}
	if object.ID != "" {
		query.Set("durable_object_id", object.ID)
	} else {
		query.Set("durable_object_name", object.Name)
		query.Set("jurisdiction", cmp.Or(object.Jurisdiction, Jurisdictions[0]))
	}
	if !at.IsZero() {
		query.Set("timestamp", at.UTC().Format(time.RFC3339))
	}
	resp, err := c.session.Do(ctx, http.MethodGet, path(accountID, namespaceID, "export"), query, "", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// Cloudflare breaks the connection off when it fails halfway, which is an error here.
	_, err = io.Copy(w, resp.Body)
	return err
}

// Complete reads an archive of Export's, size bytes long, and reports whether it holds the state asked for. If not, Cloudflare could not read all of the object's history, and it holds an earlier one.
func Complete(archive io.ReaderAt, size int64) (bool, error) {
	z, err := zip.NewReader(archive, size)
	if err != nil {
		return false, err
	}
	has := func(name string) bool {
		return slices.ContainsFunc(z.File, func(f *zip.File) bool { return strings.EqualFold(f.Name, name) })
	}
	if !has("main.sqlite") {
		return false, errors.New("the archive has no database")
	}
	return !has("INCOMPLETE.txt"), nil
}
