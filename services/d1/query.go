package d1

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Kind is what SQLite stores a value as.
type Kind uint8

const (
	Null Kind = iota
	Integer
	Real
	Text
	Blob
)

// Value is one cell. The zero value is NULL.
type Value struct {
	Kind Kind
	// Text is a text, or a number's digits as they came, so that none is lost to a float64; a blob and NULL have none.
	Text string
	// Bytes are a blob's.
	Bytes []byte
	// Whole is how long the text or blob is, in characters or bytes, when Rows left out its end, and 0 otherwise.
	Whole int
	// Rounded reports an integer of Query's or Script's past 2^53, whose last digits D1 may have lost before sending it. Rows and Row read every digit.
	Rounded bool
}

// IsNull reports whether v is NULL.
func (v Value) IsNull() bool { return v.Kind == Null }

// String is v's text or digits, a blob in hexadecimal, and nothing for NULL.
func (v Value) String() string {
	if v.Kind == Blob {
		return hex.EncodeToString(v.Bytes)
	}
	return v.Text
}

// Int64 is an integer's value, exactly.
func (v Value) Int64() (int64, error) { return strconv.ParseInt(v.Text, 10, 64) }

// Float64 is a number's value.
func (v Value) Float64() (float64, error) { return strconv.ParseFloat(v.Text, 64) }

// Meta is what a statement did.
type Meta struct {
	// RowsRead and RowsWritten are what Cloudflare bills, counting indexes too.
	RowsRead, RowsWritten int64
	// Changes is roughly how many rows the statement changed.
	Changes int64
	// ChangedDB reports whether the database is another than before, by its rows or its schema.
	ChangedDB bool
	// Duration is the time inside the database, without the network's.
	Duration time.Duration
}

// Result is what one statement answers.
type Result struct {
	Columns []string
	// Rows hold a value for each of Columns.
	Rows [][]Value
	Meta Meta
}

// Decode reads the rows into out, a pointer to a slice of structs, whose fields take the columns their json tags name.
func (r Result) Decode(out any) error {
	if len(r.Rows) == 0 {
		return json.Unmarshal([]byte("[]"), out)
	}
	colKeys := make([][]byte, len(r.Columns))
	for j, name := range r.Columns {
		k, err := json.Marshal(name)
		if err != nil {
			return err
		}
		colKeys[j] = append(k, ':')
	}
	var buf bytes.Buffer
	buf.Grow(len(r.Rows) * (len(r.Columns)*16 + 4))
	buf.WriteByte('[')
	var b64Scratch [256]byte
	for i, row := range r.Rows {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteByte('{')
		for j, v := range row {
			if j > 0 {
				buf.WriteByte(',')
			}
			buf.Write(colKeys[j])
			switch v.Kind {
			case Null:
				buf.WriteString("null")
			case Integer, Real:
				buf.WriteString(v.Text)
			case Blob:
				if v.Bytes == nil {
					buf.WriteString("null")
				} else {
					buf.WriteByte('"')
					if encLen := base64.StdEncoding.EncodedLen(len(v.Bytes)); encLen <= len(b64Scratch) {
						base64.StdEncoding.Encode(b64Scratch[:encLen], v.Bytes)
						buf.Write(b64Scratch[:encLen])
					} else {
						buf.WriteString(base64.StdEncoding.EncodeToString(v.Bytes))
					}
					buf.WriteByte('"')
				}
			default:
				if err := writeJSONString(&buf, v.Text); err != nil {
					return err
				}
			}
		}
		buf.WriteByte('}')
	}
	buf.WriteByte(']')
	return json.Unmarshal(buf.Bytes(), out)
}

func writeJSONString(buf *bytes.Buffer, s string) error {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c >= 0x80 || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			data, err := json.Marshal(s)
			if err != nil {
				return err
			}
			buf.Write(data)
			return nil
		}
	}
	buf.WriteByte('"')
	buf.WriteString(s)
	buf.WriteByte('"')
	return nil
}

// Query runs one statement with params for its question marks: nil, a string, a bool or a number. Of several statements it answers the last one's result; Script answers all.
//
// D1 reads a number as JavaScript does, so an integer past 2^53 is refused here rather than rounded there: pass it as a string to CAST(? AS INTEGER). A result may hold integers that large as D1 rounded them before sending, with Value.Rounded set: select CAST(column AS TEXT) to be sure of every digit. A blob goes into the statement as X'…'.
func (c *Client) Query(ctx context.Context, accountID, databaseID, sql string, params ...any) (Result, error) {
	results, err := c.raw(ctx, accountID, databaseID, sql, params)
	if err != nil || len(results) == 0 {
		return Result{}, err
	}
	return results[len(results)-1], nil
}

// Script runs every statement of sql, in one transaction, and returns a result for each. When one fails none has any effect.
func (c *Client) Script(ctx context.Context, accountID, databaseID, sql string) ([]Result, error) {
	return c.raw(ctx, accountID, databaseID, sql, nil)
}

// maxSafe is the largest integer JavaScript holds exactly.
const maxSafe = 1<<53 - 1

func checkParam(p any) error {
	switch p := p.(type) {
	case nil, string, bool, float32, float64, int8, int16, int32, uint8, uint16, uint32:
		return nil
	case json.Number:
		if strings.ContainsAny(p.String(), ".eE") {
			return nil
		}
		n, err := p.Int64()
		if err != nil {
			return fmt.Errorf("d1: %.40q is no number SQLite takes as an integer", p.String())
		}
		return checkParam(n)
	case int:
		return checkParam(int64(p))
	case int64:
		if p > maxSafe || p < -maxSafe {
			return fmt.Errorf("d1: %d is past what D1 takes as a number; pass it as a string to CAST(? AS INTEGER)", p)
		}
		return nil
	case uint:
		return checkParam(uint64(p))
	case uint64:
		if p > math.MaxInt64 {
			return fmt.Errorf("d1: %d is past SQLite's integers", p)
		}
		return checkParam(int64(p))
	}
	return fmt.Errorf("d1: a statement takes no %T", p)
}

// rawValue decodes a single D1 JSON cell directly into Value without intermediate any boxing.
type rawValue Value

func (rv *rawValue) UnmarshalJSON(data []byte) error {
	if len(data) == 0 {
		*rv = rawValue{}
		return nil
	}
	switch data[0] {
	case 'n':
		*rv = rawValue{}
		return nil
	case '"':
		if len(data) >= 2 && data[len(data)-1] == '"' {
			inner := data[1 : len(data)-1]
			simple := true
			for i := 0; i < len(inner); i++ {
				if c := inner[i]; c == '\\' || c == '"' || c < 0x20 {
					simple = false
					break
				}
			}
			if simple {
				*rv = rawValue{Kind: Text, Text: string(inner)}
				return nil
			}
		}
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*rv = rawValue{Kind: Text, Text: s}
		return nil
	case 't':
		*rv = rawValue{Kind: Integer, Text: "1"}
		return nil
	case 'f':
		*rv = rawValue{Kind: Integer, Text: "0"}
		return nil
	case '[':
		b, ok := parseByteArray(data)
		if !ok {
			var nums []json.Number
			if err := json.Unmarshal(data, &nums); err != nil {
				return err
			}
			b = make([]byte, len(nums))
			for i, n := range nums {
				v, _ := n.Int64()
				b[i] = byte(v)
			}
		}
		*rv = rawValue{Kind: Blob, Bytes: b}
		return nil
	default:
		s := string(data)
		if strings.ContainsAny(s, ".eE") {
			*rv = rawValue{Kind: Real, Text: s}
			return nil
		}
		n, err := strconv.ParseInt(s, 10, 64)
		*rv = rawValue{Kind: Integer, Text: s, Rounded: err != nil || n > maxSafe || n < -maxSafe}
		return nil
	}
}

func parseByteArray(data []byte) ([]byte, bool) {
	if len(data) < 2 || data[0] != '[' || data[len(data)-1] != ']' {
		return nil, false
	}
	inner := data[1 : len(data)-1]
	// Fast check for empty array.
	i := 0
	for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\n' || inner[i] == '\r') {
		i++
	}
	if i == len(inner) {
		return []byte{}, true
	}
	count := bytes.Count(inner, []byte{','}) + 1
	b := make([]byte, 0, count)
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\n' || inner[i] == '\r') {
			i++
		}
		if i >= len(inner) || inner[i] < '0' || inner[i] > '9' {
			return nil, false
		}
		v := 0
		for i < len(inner) && inner[i] >= '0' && inner[i] <= '9' {
			v = v*10 + int(inner[i]-'0')
			i++
		}
		b = append(b, byte(v))
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\n' || inner[i] == '\r') {
			i++
		}
		if i < len(inner) {
			if inner[i] != ',' {
				return nil, false
			}
			i++
		}
	}
	return b, true
}

type rawStatement struct {
	Success *bool `json:"success"`
	Results struct {
		Columns []string     `json:"columns"`
		Rows    [][]rawValue `json:"rows"`
	} `json:"results"`
	Meta struct {
		ChangedDB   bool    `json:"changed_db"`
		Changes     float64 `json:"changes"`
		Duration    float64 `json:"duration"`
		RowsRead    float64 `json:"rows_read"`
		RowsWritten float64 `json:"rows_written"`
	} `json:"meta"`
}

// raw asks for rows as lists: unlike the SDK's Query it keeps the columns in their order and those of one name apart, and unlike its Raw it does not read numbers as float64.
func (c *Client) raw(ctx context.Context, accountID, databaseID, sql string, params []any) ([]Result, error) {
	for _, p := range params {
		if err := checkParam(p); err != nil {
			return nil, err
		}
	}
	if accountID == "" || databaseID == "" {
		return nil, errors.New("d1: no account or database")
	}
	in := struct {
		SQL    string `json:"sql"`
		Params []any  `json:"params,omitempty"`
	}{sql, params}
	var statements []rawStatement
	path := "accounts/" + url.PathEscape(accountID) + "/d1/database/" + url.PathEscape(databaseID) + "/raw"
	if err := c.session.JSON(ctx, http.MethodPost, path, nil, in, &statements); err != nil {
		return nil, err
	}
	out := make([]Result, len(statements))
	for i := range statements {
		s := &statements[i]
		if s.Success != nil && !*s.Success {
			return nil, fmt.Errorf("statement %d failed", i+1)
		}
		ncols := len(s.Results.Columns)
		nrows := len(s.Results.Rows)
		rows := make([][]Value, nrows)
		if ncols > 0 && nrows > 0 {
			slab := make([]Value, nrows*ncols)
			for j, row := range s.Results.Rows {
				off := j * ncols
				dst := slab[off : off+ncols : off+ncols]
				n := min(len(row), ncols)
				for k := range n {
					dst[k] = Value(row[k])
				}
				rows[j] = dst
			}
		} else {
			for j := range rows {
				rows[j] = []Value{}
			}
		}
		out[i] = Result{
			Columns: s.Results.Columns,
			Rows:    rows,
			Meta: Meta{
				RowsRead:    int64(s.Meta.RowsRead),
				RowsWritten: int64(s.Meta.RowsWritten),
				Changes:     int64(s.Meta.Changes),
				ChangedDB:   s.Meta.ChangedDB,
				Duration:    time.Duration(s.Meta.Duration * float64(time.Millisecond)),
			},
		}
	}
	return out, nil
}

// WriteCSV writes the rows under their columns' names, as spreadsheets read them. NULL is an empty field, as an empty text is, and a blob is in hexadecimal. Where there is one column, an empty field is written as "", since readers skip a line with nothing on it.
func (r Result) WriteCSV(w io.Writer) error {
	out := csv.NewWriter(w)
	write := func(record []string) error {
		if len(record) != 1 || record[0] != "" {
			return out.Write(record)
		}
		out.Flush()
		if err := out.Error(); err != nil {
			return err
		}
		_, err := io.WriteString(w, "\"\"\n")
		return err
	}
	if err := write(r.Columns); err != nil {
		return err
	}
	record := make([]string, len(r.Columns))
	for _, row := range r.Rows {
		for i, v := range row {
			record[i] = v.String()
		}
		if err := write(record); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}
