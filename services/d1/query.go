package d1

import (
	"bytes"
	"context"
	"encoding"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"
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
		return segjson.Unmarshal([]byte("[]"), out)
	}
	if ok, err := r.decodeDirect(out); ok {
		return err
	}
	rows := make([]map[string]any, len(r.Rows))
	for i, row := range r.Rows {
		m := make(map[string]any, len(row))
		for j, v := range row {
			switch v.Kind {
			case Null:
				m[r.Columns[j]] = nil
			case Integer, Real:
				m[r.Columns[j]] = json.Number(v.Text)
			case Blob:
				m[r.Columns[j]] = v.Bytes
			default:
				m[r.Columns[j]] = v.Text
			}
		}
		rows[i] = m
	}
	data, err := segjson.Append(make([]byte, 0, len(r.Rows)*(len(r.Columns)*16+4)), rows, 0)
	if err != nil {
		return err
	}
	return segjson.Unmarshal(data, out)
}

var (
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
	byteSliceType       = reflect.TypeFor[[]byte]()
	stringType          = reflect.TypeFor[string]()
)

type fieldPlan struct {
	colIdx  int
	fldIdx  int
	kind    reflect.Kind
	ptr     bool
	isBytes bool
	bitSize int
	strSlot int
}

func isDirectNumericKind(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

func isDirectScalarKind(k reflect.Kind) bool {
	return k == reflect.String || isDirectNumericKind(k)
}

func hasCustomUnmarshaler(t reflect.Type) bool {
	if t.Implements(jsonUnmarshalerType) || t.Implements(textUnmarshalerType) {
		return true
	}
	pt := reflect.PointerTo(t)
	return pt.Implements(jsonUnmarshalerType) || pt.Implements(textUnmarshalerType)
}

func (r Result) decodeDirect(out any) (bool, error) {
	rv := reflect.ValueOf(out)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return false, nil
	}
	sliceVal := rv.Elem()
	if sliceVal.Kind() != reflect.Slice {
		return false, nil
	}
	elemType := sliceVal.Type().Elem()
	if elemType.Kind() != reflect.Struct || hasCustomUnmarshaler(elemType) {
		return false, nil
	}
	type structField struct {
		name   string
		idx    int
		typ    reflect.Type
		tagged bool
	}
	numFields := elemType.NumField()
	fields := make([]structField, 0, numFields)
	for i := range numFields {
		f := elemType.Field(i)
		if !f.IsExported() {
			continue
		}
		if f.Anonymous {
			return false, nil
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if opts != "" {
			for opt := range strings.SplitSeq(opts, ",") {
				if opt == "string" {
					return false, nil
				}
			}
		}
		tagged := name != ""
		if !tagged {
			name = f.Name
		}
		fields = append(fields, structField{name: name, idx: i, typ: f.Type, tagged: tagged})
	}
	plans := make([]fieldPlan, 0, len(r.Columns))
	ptrStrCols := 0
	for colIdx, col := range r.Columns {
		matched := -1
		for i := range fields {
			if fields[i].name == col {
				matched = i
				break
			}
		}
		if matched < 0 {
			for i := range fields {
				if strings.EqualFold(fields[i].name, col) {
					matched = i
					break
				}
			}
		}
		if matched < 0 {
			continue
		}
		ft := fields[matched].typ
		if hasCustomUnmarshaler(ft) {
			return false, nil
		}
		plan := fieldPlan{colIdx: colIdx, fldIdx: fields[matched].idx, strSlot: -1}
		if ft == byteSliceType {
			plan.isBytes = true
		} else if ft.Kind() == reflect.Pointer {
			et := ft.Elem()
			if hasCustomUnmarshaler(et) || !isDirectScalarKind(et.Kind()) {
				return false, nil
			}
			plan.ptr = true
			plan.kind = et.Kind()
			if isDirectNumericKind(plan.kind) {
				plan.bitSize = et.Bits()
			}
			if plan.kind == reflect.String && et == stringType {
				plan.strSlot = ptrStrCols
				ptrStrCols++
			}
		} else if isDirectScalarKind(ft.Kind()) {
			plan.kind = ft.Kind()
			if isDirectNumericKind(plan.kind) {
				plan.bitSize = ft.Bits()
			}
		} else {
			return false, nil
		}
		plans = append(plans, plan)
	}
	dst := reflect.MakeSlice(sliceVal.Type(), len(r.Rows), len(r.Rows))
	var strSlab []string
	if ptrStrCols > 0 {
		strSlab = make([]string, ptrStrCols*len(r.Rows))
	}
	for rowIdx, row := range r.Rows {
		elem := dst.Index(rowIdx)
		for i := range plans {
			p := &plans[i]
			if p.colIdx >= len(row) {
				continue
			}
			v := row[p.colIdx]
			fv := elem.Field(p.fldIdx)
			if v.Kind == Null {
				if p.ptr || p.isBytes {
					fv.SetZero()
				}
				continue
			}
			if p.isBytes {
				if v.Kind != Blob {
					return false, nil
				}
				fv.SetBytes(bytes.Clone(v.Bytes))
				continue
			}
			switch p.kind {
			case reflect.String:
				if v.Kind != Text {
					return false, nil
				}
				if p.ptr {
					if p.strSlot >= 0 {
						slot := &strSlab[rowIdx*ptrStrCols+p.strSlot]
						*slot = v.Text
						fv.Set(reflect.ValueOf(slot))
					} else {
						nv := reflect.New(fv.Type().Elem())
						nv.Elem().SetString(v.Text)
						fv.Set(nv)
					}
				} else {
					fv.SetString(v.Text)
				}
			case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
				if v.Kind != Integer {
					return false, nil
				}
				n, err := strconv.ParseInt(v.Text, 10, p.bitSize)
				if err != nil {
					return false, nil
				}
				if p.ptr {
					nv := reflect.New(fv.Type().Elem())
					nv.Elem().SetInt(n)
					fv.Set(nv)
				} else {
					fv.SetInt(n)
				}
			case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
				if v.Kind != Integer {
					return false, nil
				}
				n, err := strconv.ParseUint(v.Text, 10, p.bitSize)
				if err != nil {
					return false, nil
				}
				if p.ptr {
					nv := reflect.New(fv.Type().Elem())
					nv.Elem().SetUint(n)
					fv.Set(nv)
				} else {
					fv.SetUint(n)
				}
			case reflect.Float32, reflect.Float64:
				if v.Kind != Integer && v.Kind != Real {
					return false, nil
				}
				f, err := strconv.ParseFloat(v.Text, p.bitSize)
				if err != nil {
					return false, nil
				}
				if p.ptr {
					nv := reflect.New(fv.Type().Elem())
					nv.Elem().SetFloat(f)
					fv.Set(nv)
				} else {
					fv.SetFloat(f)
				}
			case reflect.Bool:
				return false, nil
			}
		}
	}
	sliceVal.Set(dst)
	return true, nil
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

func decodeCell(r gjson.Result) (Value, error) {
	switch r.Type {
	case gjson.Null:
		return Value{}, nil
	case gjson.String:
		return Value{Kind: Text, Text: r.Str}, nil
	case gjson.True:
		return Value{Kind: Integer, Text: "1"}, nil
	case gjson.False:
		return Value{Kind: Integer, Text: "0"}, nil
	case gjson.Number:
		s := r.Raw
		if strings.ContainsAny(s, ".eE") {
			return Value{Kind: Real, Text: s}, nil
		}
		n, err := strconv.ParseInt(s, 10, 64)
		return Value{Kind: Integer, Text: s, Rounded: err != nil || n > maxSafe || n < -maxSafe}, nil
	default:
		if r.IsArray() {
			b := []byte{}
			fast := true
			r.ForEach(func(_, el gjson.Result) bool {
				if el.Type != gjson.Number {
					fast = false
					return false
				}
				n, err := strconv.ParseUint(el.Raw, 10, 8)
				if err != nil {
					fast = false
					return false
				}
				b = append(b, byte(n))
				return true
			})
			if fast {
				return Value{Kind: Blob, Bytes: b}, nil
			}
		}
		var b []byte
		if err := segjson.Unmarshal([]byte(r.Raw), &b); err != nil {
			return Value{}, err
		}
		return Value{Kind: Blob, Bytes: b}, nil
	}
}

type rawStatement struct {
	Success *bool `json:"success"`
	Results struct {
		Columns []string        `json:"columns"`
		Rows    json.RawMessage `json:"rows"`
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
		var rows [][]Value
		if len(s.Results.Rows) > 0 {
			parsed := gjson.ParseBytes(s.Results.Rows)
			if parsed.IsArray() {
				if ncols > 0 {
					slab := make([]Value, 0, max(ncols*8, len(s.Results.Rows)/12))
					nrows := 0
					var cellErr error
					parsed.ForEach(func(_, rowRes gjson.Result) bool {
						off := len(slab)
						if cap(slab) < off+ncols {
							slab = slices.Grow(slab, ncols)
						}
						slab = slab[:off+ncols]
						clear(slab[off:])
						k := 0
						rowRes.ForEach(func(_, cellRes gjson.Result) bool {
							if k < ncols {
								v, err := decodeCell(cellRes)
								if err != nil {
									cellErr = err
									return false
								}
								slab[off+k] = v
							}
							k++
							return true
						})
						if cellErr != nil {
							return false
						}
						nrows++
						return true
					})
					if cellErr != nil {
						return nil, cellErr
					}
					rows = make([][]Value, nrows)
					for j := range nrows {
						off := j * ncols
						rows[j] = slab[off : off+ncols : off+ncols]
					}
				} else {
					parsed.ForEach(func(_, _ gjson.Result) bool {
						rows = append(rows, []Value{})
						return true
					})
				}
			}
		}
		if rows == nil {
			rows = [][]Value{}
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
