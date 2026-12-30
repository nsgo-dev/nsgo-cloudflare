// Package pipelines shows, makes and deletes an account's Basin Pipelines, which take events in by a stream, change them with SQL and write them to R2 by a sink: Client for a program's own use, View for an app's screen.
package pipelines

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfpipelines "github.com/cloudflare/cloudflare-go/v7/pipelines"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// States of a Pipeline that Cloudflare documents. Another is on the way from one to the other.
const (
	Running = "running"
	Failed  = "failed"
)

// Pipeline takes events from streams to sinks as its SQL says, which cannot be changed.
type Pipeline struct {
	ID, Name, SQL string
	// Status is Running, Failed or another word of Cloudflare's, and Failure says why a pipeline failed.
	Status, Failure string
	// Outdated says that a stream or a sink has changed since, which the pipeline follows once UpdateTables tells it to.
	Outdated bool
	// Tables are the streams and sinks the SQL names.
	Tables            []Table
	Created, Modified time.Time
}

// Table is a stream or a sink as the SQL of a pipeline sees it.
type Table struct {
	ID, Name string
	// Sink is a sink, which the SQL writes to, and not a stream, which it reads.
	Sink bool
}

// Stream takes events in, over HTTP or from Workers, and keeps them until the pipelines that read it have.
type Stream struct {
	ID, Name string
	// Endpoint is where events are sent to over HTTP.
	Endpoint string
	// HTTP takes events at Endpoint: from who has a token alone when Authenticated, and from the pages of Origins, "*" being any.
	HTTP, Authenticated bool
	Origins             []string
	// Worker lets a Worker's binding send events.
	Worker bool
	// Fields are what an event has. Without any, one can be any JSON, which SQL reads as the column "value".
	Fields            []Field
	Created, Modified time.Time
}

// Field is a field of a stream's events.
type Field struct {
	Name string `json:"name,omitempty"`
	// Type is List, Struct or a word of Cloudflare's, such as "string", "int64", "float64", "bool", "timestamp" or "json".
	Type string `json:"type"`
	// Required has an event without the field dropped.
	Required bool `json:"required"`
	// Unit is what a number in a timestamp counts: "second", "millisecond", "microsecond" or "nanosecond".
	Unit string `json:"unit,omitempty"`
	// Column is what SQL calls the field, its Name when empty, and MetadataKey the entry of an event's metadata that it is read from.
	Column      string `json:"sql_name,omitempty"`
	MetadataKey string `json:"metadata_key,omitempty"`
	// Items are what a list holds, and Fields what a struct does.
	Items  *Field  `json:"items,omitempty"`
	Fields []Field `json:"fields,omitempty"`
}

// The types of a Field with something in them.
const (
	List   = "list"
	Struct = "struct"
)

// Kinds of a Sink.
const (
	// Files writes files of JSON or Parquet to a bucket.
	Files = "r2"
	// Catalog writes to a table of Basin Catalog.
	Catalog = "basin_catalog"
	// oldCatalog is what Cloudflare calls a Catalog made before its name changed.
	oldCatalog = "r2_data_catalog"
)

// Formats of a sink's files.
const (
	JSON    = "json"
	Parquet = "parquet"
)

// Sink writes what pipelines send it to a bucket.
type Sink struct {
	ID, Name string
	// Kind is Files or Catalog.
	Kind string
	// Bucket is the bucket's name, and Jurisdiction where that is held to, empty for one without.
	Bucket, Jurisdiction string
	// Path is where in the bucket Files go, and Partition the folders in it by time, such as "year=%Y/month=%m/day=%d".
	Path, Partition string
	// Namespace and Table are where a Catalog writes. Cloudflare makes both.
	Namespace, Table string
	// Format is JSON or Parquet, which a Catalog always writes. Compression is Cloudflare's word for it.
	Format, Compression string
	// Interval is how long a file takes events before the next one starts, and Size how many bytes; zero is Cloudflare's choice.
	Interval          time.Duration
	Size              int64
	Created, Modified time.Time
}

// Access is what a sink writes with: a key of R2's S3 API for Files, an API token that may change R2 and Basin Catalog for a Catalog.
type Access struct{ KeyID, Secret, Token string }

var nameForm = regexp.MustCompile(`^[A-Za-z0-9_]{1,128}$`)

// ValidName reports whether a pipeline, a stream or a sink can be called name: SQL has it as a table's.
func ValidName(name string) bool { return nameForm.MatchString(name) }

// Client works with the pipelines, streams and sinks of accounts.
type Client struct {
	session   *session.Session
	pipelines *cfpipelines.PipelineService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, pipelines: cfpipelines.NewPipelineService(s.Options()...)}
}

func path(accountID, kind string, id ...string) string {
	p := "accounts/" + url.PathEscape(accountID) + "/pipelines/v1/" + kind
	for _, part := range id {
		p += "/" + url.PathEscape(part)
	}
	return p
}

// perPage is how many of a list Cloudflare gives at a time.
const perPage = 100.0

// The answers as the API writes them. The SDK has types of its own for a list, a creation and the thing itself.
type (
	pipelineJSON struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		SQL      string `json:"sql"`
		Status   string `json:"status"`
		Failure  string `json:"failure_reason"`
		Outdated bool   `json:"outdated"`
		Tables   []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"tables"`
		Created  string `json:"created_at"`
		Modified string `json:"modified_at"`
	}
	streamJSON struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Endpoint string `json:"endpoint"`
		HTTP     struct {
			Enabled        bool `json:"enabled"`
			Authentication bool `json:"authentication"`
			CORS           struct {
				Origins []string `json:"origins"`
			} `json:"cors"`
		} `json:"http"`
		Worker struct {
			Enabled bool `json:"enabled"`
		} `json:"worker_binding"`
		Schema struct {
			Fields []Field `json:"fields"`
		} `json:"schema"`
		Created  string `json:"created_at"`
		Modified string `json:"modified_at"`
	}
	sinkJSON struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Type   string `json:"type"`
		Config struct {
			Bucket       string `json:"bucket"`
			Jurisdiction string `json:"jurisdiction"`
			Path         string `json:"path"`
			Partitioning struct {
				Time string `json:"time_pattern"`
			} `json:"partitioning"`
			Namespace string `json:"namespace"`
			Table     string `json:"table_name"`
			Rolling   struct {
				Interval int64 `json:"interval_seconds"`
				Size     int64 `json:"file_size_bytes"`
			} `json:"rolling_policy"`
		} `json:"config"`
		Format struct {
			Type        string `json:"type"`
			Compression string `json:"compression"`
		} `json:"format"`
		Created  string `json:"created_at"`
		Modified string `json:"modified_at"`
	}
)

// moment reads a time of the API's, zero when it is none.
func moment(s string) time.Time { t, _ := time.Parse(time.RFC3339, s); return t }

func (w pipelineJSON) pipeline() Pipeline {
	p := Pipeline{ID: w.ID, Name: w.Name, SQL: w.SQL, Status: w.Status, Failure: w.Failure, Outdated: w.Outdated, Created: moment(w.Created), Modified: moment(w.Modified)}
	for _, t := range w.Tables {
		p.Tables = append(p.Tables, Table{ID: t.ID, Name: t.Name, Sink: t.Type == "sink"})
	}
	return p
}

func (w streamJSON) stream() Stream {
	return Stream{ID: w.ID, Name: w.Name, Endpoint: w.Endpoint, HTTP: w.HTTP.Enabled, Authenticated: w.HTTP.Authentication, Origins: w.HTTP.CORS.Origins, Worker: w.Worker.Enabled, Fields: w.Schema.Fields,
		Created: moment(w.Created), Modified: moment(w.Modified)}
}

func (w sinkJSON) sink() Sink {
	c := w.Config
	s := Sink{ID: w.ID, Name: w.Name, Kind: w.Type, Bucket: c.Bucket, Jurisdiction: c.Jurisdiction, Path: c.Path, Partition: c.Partitioning.Time, Namespace: c.Namespace, Table: c.Table, Format: w.Format.Type, Compression: w.Format.Compression,
		Interval: time.Duration(c.Rolling.Interval) * time.Second, Size: c.Rolling.Size, Created: moment(w.Created), Modified: moment(w.Modified)}
	if s.Kind == oldCatalog {
		s.Kind = Catalog
	}
	if s.Jurisdiction == noJurisdiction {
		s.Jurisdiction = ""
	}
	return s
}

// noJurisdiction is what the API calls that of a bucket without one.
const noJurisdiction = "default"

// listed reads every page directly into W, bypassing SDK reflection and RawJSON re-parsing.
func listed[W, T any](ctx context.Context, fetch func(page int) (*http.Response, error), id func(*W) string, of func(W) T, name func(T) string) ([]T, error) {
	var list []T
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resp, err := fetch(pageNum)
		if err != nil {
			return nil, err
		}
		var page struct {
			sdk.Status
			Result []W `json:"result"`
			Info   struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]T, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for i := range page.Result {
			w := page.Result[i]
			if seen != nil {
				k := id(&w)
				if _, dup := seen[k]; dup {
					continue
				}
				seen[k] = struct{}{}
			}
			list = append(list, of(w))
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []T{}
	}
	slices.SortStableFunc(list, func(a, b T) int { return cmp.Compare(name(a), name(b)) })
	return list, nil
}

// Pipelines returns the account's pipelines by name, without their Tables, what of them is Outdated and why one failed, which only Pipeline has.
func (c *Client) Pipelines(ctx context.Context, accountID string) ([]Pipeline, error) {
	return listed(ctx, func(page int) (*http.Response, error) {
		params := cfpipelines.PipelineListV1Params{AccountID: sdk.String(accountID), PerPage: sdk.Float(perPage)}
		if page > 1 {
			params.Page = sdk.Float(float64(page))
		}
		var resp *http.Response
		_, err := c.pipelines.ListV1(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal)
		return resp, err
	}, func(w *pipelineJSON) string { return w.ID }, pipelineJSON.pipeline, func(p Pipeline) string { return p.Name })
}

// Pipeline returns one of the account's pipelines.
func (c *Client) Pipeline(ctx context.Context, accountID, id string) (Pipeline, error) {
	var w pipelineJSON
	err := c.session.JSON(ctx, http.MethodGet, path(accountID, "pipelines", id), nil, nil, &w)
	return w.pipeline(), err
}

// CreatePipeline makes a pipeline of that name, which starts at once. sql has one INSERT for each sink it writes to, with semicolons between them.
func (c *Client) CreatePipeline(ctx context.Context, accountID, name, sql string) (Pipeline, error) {
	var w pipelineJSON
	err := c.session.JSON(ctx, http.MethodPost, path(accountID, "pipelines"), nil, map[string]any{"name": name, "sql": sql}, &w)
	return w.pipeline(), err
}

// UpdateTables has a pipeline use its streams and sinks as they are now, and one that failed try again.
func (c *Client) UpdateTables(ctx context.Context, accountID, id string) error {
	return c.session.JSON(ctx, http.MethodPost, path(accountID, "pipelines", id, "update_tables"), nil, nil, nil)
}

// DeletePipeline deletes a pipeline. Its streams and sinks stay.
func (c *Client) DeletePipeline(ctx context.Context, accountID, id string) error {
	return c.delete(ctx, accountID, "pipelines", id)
}

func (c *Client) delete(ctx context.Context, accountID, kind, id string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, path(accountID, kind, id), nil, nil, nil))
}

// Streams returns the account's streams by name.
func (c *Client) Streams(ctx context.Context, accountID string) ([]Stream, error) {
	return listed(ctx, func(page int) (*http.Response, error) {
		params := cfpipelines.StreamListParams{AccountID: sdk.String(accountID), PerPage: sdk.Float(perPage)}
		if page > 1 {
			params.Page = sdk.Float(float64(page))
		}
		var resp *http.Response
		_, err := c.pipelines.Streams.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal)
		return resp, err
	}, func(w *streamJSON) string { return w.ID }, streamJSON.stream, func(s Stream) string { return s.Name })
}

// Stream returns one of the account's streams.
func (c *Client) Stream(ctx context.Context, accountID, id string) (Stream, error) {
	var w streamJSON
	err := c.session.JSON(ctx, http.MethodGet, path(accountID, "streams", id), nil, nil, &w)
	return w.stream(), err
}

// CreateStream makes s, without what is Cloudflare's to give.
func (c *Client) CreateStream(ctx context.Context, accountID string, s Stream) (Stream, error) {
	over := map[string]any{"enabled": s.HTTP, "authentication": s.Authenticated}
	if len(s.Origins) > 0 {
		over["cors"] = map[string]any{"origins": s.Origins}
	}
	format := map[string]any{"type": "json"}
	body := map[string]any{"name": s.Name, "format": format, "http": over, "worker_binding": map[string]any{"enabled": s.Worker}}
	if len(s.Fields) > 0 {
		body["schema"] = map[string]any{"fields": s.Fields}
	} else {
		format["unstructured"] = true
	}
	var w streamJSON
	err := c.session.JSON(ctx, http.MethodPost, path(accountID, "streams"), nil, body, &w)
	return w.stream(), err
}

// DeleteStream deletes a stream with the events in it, and with the pipelines that read it.
func (c *Client) DeleteStream(ctx context.Context, accountID, id string) error {
	return c.delete(ctx, accountID, "streams", id)
}

// Sinks returns the account's sinks by name.
func (c *Client) Sinks(ctx context.Context, accountID string) ([]Sink, error) {
	return listed(ctx, func(page int) (*http.Response, error) {
		params := cfpipelines.SinkListParams{AccountID: sdk.String(accountID), PerPage: sdk.Float(perPage)}
		if page > 1 {
			params.Page = sdk.Float(float64(page))
		}
		var resp *http.Response
		_, err := c.pipelines.Sinks.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal)
		return resp, err
	}, func(w *sinkJSON) string { return w.ID }, sinkJSON.sink, func(s Sink) string { return s.Name })
}

// Sink returns one of the account's sinks.
func (c *Client) Sink(ctx context.Context, accountID, id string) (Sink, error) {
	var w sinkJSON
	err := c.session.JSON(ctx, http.MethodGet, path(accountID, "sinks", id), nil, nil, &w)
	return w.sink(), err
}

// CreateSink makes s, which writes with access, without what is Cloudflare's to give. What s leaves out of the compression, the partition, the interval and the size is Cloudflare's choice.
func (c *Client) CreateSink(ctx context.Context, accountID string, s Sink, access Access) (Sink, error) {
	config := map[string]any{"account_id": accountID, "bucket": s.Bucket}
	format := map[string]any{"type": cmp.Or(s.Format, Parquet)}
	if s.Compression != "" {
		format["compression"] = s.Compression
	}
	rolling := map[string]any{}
	if s.Interval > 0 {
		rolling["interval_seconds"] = int64(s.Interval / time.Second)
	}
	if s.Size > 0 {
		rolling["file_size_bytes"] = s.Size
	}
	if len(rolling) > 0 {
		config["rolling_policy"] = rolling
	}
	if s.Kind == Catalog {
		config["namespace"], config["table_name"], config["token"] = s.Namespace, s.Table, access.Token
	} else {
		config["credentials"] = map[string]any{"access_key_id": access.KeyID, "secret_access_key": access.Secret}
		if s.Jurisdiction != "" {
			config["jurisdiction"] = s.Jurisdiction
		}
		if s.Path != "" {
			config["path"] = s.Path
		}
		if s.Partition != "" {
			config["partitioning"] = map[string]any{"time_pattern": s.Partition}
		}
	}
	var w sinkJSON
	err := c.session.JSON(ctx, http.MethodPost, path(accountID, "sinks"), nil, map[string]any{"name": s.Name, "type": s.Kind, "format": format, "config": config}, &w)
	return w.sink(), err
}

// DeleteSink deletes a sink. What it wrote stays in the bucket.
func (c *Client) DeleteSink(ctx context.Context, accountID, id string) error {
	return c.delete(ctx, accountID, "sinks", id)
}

// ErrFields is text that is no list of fields.
var ErrFields = errors.New("the fields are a JSON array, or an object with one named fields, of fields with a name and a type")

// ParseFields reads the fields of a stream as Cloudflare's schema files have them: an object with a list named fields, or the list alone.
func ParseFields(text string) ([]Field, error) {
	var schema struct {
		Fields []Field `json:"fields"`
	}
	var into any = &schema
	if strings.HasPrefix(strings.TrimSpace(text), "[") {
		into = &schema.Fields
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return nil, ErrFields
	}
	if len(schema.Fields) == 0 || d.More() || slices.ContainsFunc(schema.Fields, func(f Field) bool { return !f.valid(true) }) {
		return nil, ErrFields
	}
	return schema.Fields, nil
}

// valid reports whether f is a whole field, which has a name unless it is what a list holds.
func (f Field) valid(named bool) bool {
	switch {
	case named && f.Name == "", f.Type == "", (f.Type == List) != (f.Items != nil), (f.Type == Struct) != (len(f.Fields) > 0):
		return false
	case f.Items != nil:
		return f.Items.valid(false)
	}
	return !slices.ContainsFunc(f.Fields, func(f Field) bool { return !f.valid(true) })
}

// TypeText is the field's type with what is in it, such as "list<string>".
func (f Field) TypeText() string {
	switch {
	case f.Items != nil:
		return f.Type + "<" + f.Items.TypeText() + ">"
	case len(f.Fields) > 0:
		inner := make([]string, len(f.Fields))
		for i, in := range f.Fields {
			inner[i] = in.Name + " " + in.TypeText()
		}
		return f.Type + "<" + strings.Join(inner, ", ") + ">"
	}
	return f.Type
}
