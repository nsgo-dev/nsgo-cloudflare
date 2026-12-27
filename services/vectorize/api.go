// Package vectorize shows and changes Vectorize's indexes and the vectors in them: Client for a program's own use, View for an app's screen.
package vectorize

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	cfvectorize "github.com/cloudflare/cloudflare-go/v7/vectorize"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Cloudflare's limits, for checking before it refuses.
const (
	// MinDimensions and MaxDimensions are the fewest and the most numbers in a vector. The API's reference says from 1, and its refusals from 32.
	MinDimensions, MaxDimensions = 32, 1536
	// MaxName is the longest name of an index, of a namespace and of a vector, whose ID is one, in bytes.
	MaxName = 64
	// MaxMetadata is the most metadata of a vector in bytes, as JSON.
	MaxMetadata = 10 << 10
	// MaxFilter is what the JSON of a query's filter stays below, in bytes.
	MaxFilter = 2048
	// MaxPage is the most IDs List returns at once.
	MaxPage = 1000
	// MaxMetadataIndexes is the most metadata indexes of an index.
	MaxMetadataIndexes = 10
	// MaxTopK is the most matches of a query, and MaxTopKFull of one that returns values or all metadata.
	MaxTopK, MaxTopKFull = 100, 50
	// DefaultTopK is how many matches a query returns unless it says.
	DefaultTopK = 5
)

// How far apart two vectors are: Cosine from -1 to 1 for the same direction, Euclidean from 0 for the same vector up, DotProduct the negative product, lower for the more similar.
const (
	Cosine     = "cosine"
	Euclidean  = "euclidean"
	DotProduct = "dot-product"
)

// Metrics are the distances an index can use.
var Metrics = []string{Cosine, Euclidean, DotProduct}

// Preset is an embedding model that Cloudflare knows the size and metric of.
type Preset struct {
	Model      string
	Dimensions int
	Metric     string
}

// Presets are the models an index can be created for.
var Presets = []Preset{
	{"@cf/baai/bge-small-en-v1.5", 384, Cosine},
	{"@cf/baai/bge-base-en-v1.5", 768, Cosine},
	{"@cf/baai/bge-large-en-v1.5", 1024, Cosine},
	{"openai/text-embedding-ada-002", 1536, Cosine},
	{"cohere/embed-multilingual-v2.0", 768, Cosine},
}

// ErrName is a name an index cannot have.
var ErrName = errors.New("vectorize: an index's name has 2 to 64 lower-case letters, digits, - and _, starts with a letter and ends with a letter or digit")

// CheckName returns ErrName when an index cannot have this name.
func CheckName(name string) error {
	other := func(c rune) bool { return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyz0123456789-_", c) }
	if len(name) < 2 || len(name) > MaxName || name[0] < 'a' || name[0] > 'z' || strings.ContainsAny(name[len(name)-1:], "-_") || strings.ContainsFunc(name, other) {
		return ErrName
	}
	return nil
}

// Index is a set of vectors of one size.
type Index struct {
	Name        string
	Description string
	Dimensions  int
	Metric      string
	// Preset is the model it was created for, empty for a size of its own.
	Preset            string
	Created, Modified time.Time
}

// Info is what an index holds now.
type Info struct {
	Vectors    int
	Dimensions int
	// Mutation is the last write the index has taken in, at Processed. Both are zero before the first.
	Mutation  string
	Processed time.Time
}

// The types of property a metadata index takes.
const (
	String  = "string"
	Number  = "number"
	Boolean = "boolean"
)

// PropertyTypes are the types of property a metadata index takes.
var PropertyTypes = []string{String, Number, Boolean}

// MetadataIndex lets queries filter by a property of the vectors' metadata.
type MetadataIndex struct {
	// Property is its name, with dots between nested ones.
	Property string
	Type     string
}

// Vector is an entry of an index. Its JSON is a line of what Insert and Upsert read.
type Vector struct {
	ID        string `json:"id"`
	Namespace string `json:"namespace,omitempty"`
	// Values are in the 32 bits Cloudflare keeps them in.
	Values []float32 `json:"values"`
	// Metadata is a JSON object, nil for none.
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// Match is a vector a query found. Its Values and Metadata are nil unless the query asks for them.
type Match struct {
	Vector
	// Score is its distance, by the index's metric.
	Score float64
}

// How much metadata a query returns: none, the indexed properties, whose long texts are cut, or all of it.
const (
	MetadataNone    = "none"
	MetadataIndexed = "indexed"
	MetadataAll     = "all"
)

// Query asks for the vectors nearest to Vector, or to the stored one with ID.
type Query struct {
	Vector []float32
	ID     string
	// TopK is the most matches, DefaultTopK when 0.
	TopK int
	// Namespace, when set, is where to look.
	Namespace string
	// Filter, when set, is a JSON object of conditions on properties that have a metadata index, such as {"price": {"$lt": 20}}.
	Filter json.RawMessage
	// Values returns the matches' vectors, which also makes the scores exact.
	Values bool
	// Metadata is MetadataNone when empty.
	Metadata string
}

// Most is the highest TopK the query can have, which depends on what it returns.
func (q Query) Most() int {
	if q.Values || q.Metadata == MetadataAll {
		return MaxTopKFull
	}
	return MaxTopK
}

// Page is some of an index's vectors, as they were when the first page was asked for.
type Page struct {
	IDs []string
	// Cursor asks List for the vectors after these until Expires, and is empty when there are none.
	Cursor  string
	Expires time.Time
	// Total counts all vectors of the index.
	Total int
}

// Client reads and changes the Vectorize indexes of accounts.
//
// Vectorize takes a write at once and does it a little later, usually within seconds: every method that writes returns the write's mutation, and what it did shows once Info has that one, or a later one, as the last taken in.
type Client struct {
	session *session.Session
	indexes *cfvectorize.IndexService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, indexes: cfvectorize.NewIndexService(s.Options()...)}
}

func indexOf(i *cfvectorize.CreateIndex) Index {
	return Index{Name: i.Name, Description: i.Description, Dimensions: int(i.Config.Dimensions), Metric: string(i.Config.Metric), Preset: string(i.Config.Preset), Created: i.CreatedOn, Modified: i.ModifiedOn}
}

// Indexes returns the account's indexes, by name.
func (c *Client) Indexes(ctx context.Context, accountID string) ([]Index, error) {
	found, err := session.All(ctx, c.indexes.ListAutoPaging(ctx, cfvectorize.IndexListParams{AccountID: sdk.String(accountID)}))
	if err != nil {
		return nil, err
	}
	list := make([]Index, len(found))
	for i := range found {
		list[i] = indexOf(&found[i])
	}
	slices.SortFunc(list, func(a, b Index) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// Create adds an empty index of i's size and metric, or of its Preset's, which then go unread. Neither can be changed later.
func (c *Client) Create(ctx context.Context, accountID string, i Index) (Index, error) {
	if err := CheckName(i.Name); err != nil {
		return Index{}, err
	}
	params := cfvectorize.IndexNewParams{AccountID: sdk.String(accountID), Name: sdk.String(i.Name)}
	if i.Preset != "" {
		configuration := cfvectorize.IndexNewParamsConfigVectorizeIndexPresetConfiguration{}
		configuration.Preset.Value, configuration.Preset.Present = cfvectorize.IndexNewParamsConfigVectorizeIndexPresetConfigurationPreset(i.Preset), true
		params.Config.Value, params.Config.Present = configuration, true
	} else {
		param := cfvectorize.IndexDimensionConfigurationParam{
			Dimensions: sdk.Int(int64(i.Dimensions))}
		param.Metric.Value, param.Metric.Present = cfvectorize.IndexDimensionConfigurationMetric(cmp.Or(i.Metric, Cosine)), true
		params.Config.Value, params.Config.Present = param, true
	}
	if i.Description != "" {
		params.Description = sdk.String(i.Description)
	}
	made, err := c.indexes.New(ctx, params, session.Once())
	if err != nil {
		return Index{}, err
	}
	return indexOf(made), nil
}

// Get returns an index.
func (c *Client) Get(ctx context.Context, accountID, index string) (Index, error) {
	i, err := c.indexes.Get(ctx, url.PathEscape(index), cfvectorize.IndexGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Index{}, err
	}
	return indexOf(i), nil
}

// Info counts an index's vectors, and says which write it has taken in last.
func (c *Client) Info(ctx context.Context, accountID, index string) (Info, error) {
	i, err := c.indexes.Info(ctx, url.PathEscape(index), cfvectorize.IndexInfoParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Info{}, err
	}
	return Info{Vectors: int(i.VectorCount), Dimensions: int(i.Dimensions), Mutation: i.ProcessedUpToMutation, Processed: i.ProcessedUpToDatetime}, nil
}

// Delete removes an index with all its vectors.
func (c *Client) Delete(ctx context.Context, accountID, index string) error {
	_, err := c.indexes.Delete(ctx, url.PathEscape(index), cfvectorize.IndexDeleteParams{AccountID: sdk.String(accountID)})
	if missing(err) {
		return nil
	}
	return err
}

// missing reports whether err says that there is no such index. One deleted before is answered with 410 rather than 404.
func missing(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && (e.Status == http.StatusNotFound || e.Status == http.StatusGone)
}

// MetadataIndexes returns the properties an index's queries can filter by, by name.
func (c *Client) MetadataIndexes(ctx context.Context, accountID, index string) ([]MetadataIndex, error) {
	r, err := c.indexes.MetadataIndex.List(ctx, url.PathEscape(index), cfvectorize.IndexMetadataIndexListParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return nil, err
	}
	list := make([]MetadataIndex, len(r.MetadataIndexes))
	for i, m := range r.MetadataIndexes {
		// The API takes "string" and answers "String".
		list[i] = MetadataIndex{Property: m.PropertyName, Type: strings.ToLower(string(m.IndexType))}
	}
	slices.SortFunc(list, func(a, b MetadataIndex) int { return strings.Compare(a.Property, b.Property) })
	return list, nil
}

// AddMetadataIndex lets queries filter by a property. Vectors already in the index are not found by it until they are written again.
func (c *Client) AddMetadataIndex(ctx context.Context, accountID, index string, m MetadataIndex) (mutation string, err error) {
	params := cfvectorize.IndexMetadataIndexNewParams{AccountID: sdk.String(accountID),
		PropertyName: sdk.String(m.Property)}
	params.IndexType.Value, params.IndexType.Present = cfvectorize.IndexMetadataIndexNewParamsIndexType(m.Type), true
	r, err := c.indexes.MetadataIndex.New(ctx, url.PathEscape(index), params, session.Once())
	if err != nil {
		return "", err
	}
	return r.MutationID, nil
}

// DeleteMetadataIndex ends filtering by a property, which the vectors keep. The mutation is empty when there was no such index.
func (c *Client) DeleteMetadataIndex(ctx context.Context, accountID, index, property string) (mutation string, err error) {
	r, err := c.indexes.MetadataIndex.Delete(ctx, url.PathEscape(index), cfvectorize.IndexMetadataIndexDeleteParams{AccountID: sdk.String(accountID), PropertyName: sdk.String(property)})
	if err != nil {
		return "", session.Gone(err)
	}
	return r.MutationID, nil
}

// List returns a page of the index's vectors, in no order to rely on, and the ones after cursor when it is a Page's. The pages after the first show the index as it was at the first.
func (c *Client) List(ctx context.Context, accountID, index, cursor string) (Page, error) {
	params := cfvectorize.IndexListVectorsParams{AccountID: sdk.String(accountID), Count: sdk.Int(int64(MaxPage))}
	if cursor != "" {
		params.Cursor = sdk.String(cursor)
	}
	r, err := c.indexes.ListVectors(ctx, url.PathEscape(index), params)
	if err != nil {
		return Page{}, err
	}
	page := Page{IDs: make([]string, len(r.Vectors)), Total: int(r.TotalCount)}
	for i, v := range r.Vectors {
		page.IDs[i] = v.ID
	}
	// A cursor that leads to where it was asked from would do so for ever.
	if r.IsTruncated && r.NextCursor != cursor {
		page.Cursor, page.Expires = r.NextCursor, r.CursorExpirationTimestamp
	}
	return page, nil
}

// Cloudflare takes only so many IDs in one request, which its documentation does not say but its refusals do.
const maxGet, maxDelete = 20, 100

// Vectors returns the vectors with these IDs, however many, without those that are not there.
func (c *Client) Vectors(ctx context.Context, accountID, index string, ids ...string) ([]Vector, error) {
	list := make([]Vector, 0, len(ids))
	for some := range slices.Chunk(ids, maxGet) {
		params := cfvectorize.IndexGetByIDsParams{AccountID: sdk.String(accountID)}
		params.IDs.Value, params.IDs.Present = some, true
		r, err := c.indexes.GetByIDs(ctx, url.PathEscape(index), params)
		if err != nil {
			return nil, err
		}
		for _, v := range r.Result {
			values := make([]float32, len(v.Values))
			for i, n := range v.Values {
				values[i] = float32(n)
			}
			list = append(list, Vector{ID: v.ID, Namespace: v.Namespace, Values: values, Metadata: metadataOf(json.RawMessage(v.JSON.Metadata.Raw()))})
		}
	}
	return list, nil
}

// metadataOf is raw, or nil where there is none.
func metadataOf(raw json.RawMessage) json.RawMessage {
	if text := strings.TrimSpace(string(raw)); text == "" || text == "null" || text == "{}" {
		return nil
	}
	return raw
}

// DeleteVectors removes the vectors with these IDs, however many. After an error, mutation is that of the ones on their way out all the same, if any.
func (c *Client) DeleteVectors(ctx context.Context, accountID, index string, ids ...string) (mutation string, err error) {
	for some := range slices.Chunk(ids, maxDelete) {
		params := cfvectorize.IndexDeleteByIDsParams{AccountID: sdk.String(accountID)}
		params.IDs.Value, params.IDs.Present = some, true
		r, err := c.indexes.DeleteByIDs(ctx, url.PathEscape(index), params)
		if err != nil {
			return mutation, err
		}
		mutation = r.MutationID
	}
	return mutation, nil
}

func at(accountID, index, what string) string {
	return "accounts/" + url.PathEscape(accountID) + "/vectorize/v2/indexes/" + url.PathEscape(index) + "/" + what
}

// Query returns the vectors nearest to q's, the most similar first.
func (c *Client) Query(ctx context.Context, accountID, index string, q Query) ([]Match, error) {
	// The SDK can neither ask by a stored vector nor within a namespace.
	in := struct {
		Vector         []float32       `json:"vector,omitempty"`
		VectorID       string          `json:"vectorId,omitempty"`
		TopK           int             `json:"topK"`
		Namespace      string          `json:"namespace,omitempty"`
		Filter         json.RawMessage `json:"filter,omitempty"`
		ReturnValues   bool            `json:"returnValues"`
		ReturnMetadata string          `json:"returnMetadata"`
	}{q.Vector, q.ID, cmp.Or(q.TopK, DefaultTopK), q.Namespace, q.Filter, q.Values, cmp.Or(q.Metadata, MetadataNone)}
	if (len(q.Vector) == 0) == (q.ID == "") {
		return nil, errors.New("vectorize: a query has either a vector or the ID of one")
	}
	var out struct {
		Matches []struct {
			Vector
			Score float64 `json:"score"`
		} `json:"matches"`
	}
	if err := c.session.JSON(ctx, http.MethodPost, at(accountID, index, "query"), nil, in, &out); err != nil {
		return nil, err
	}
	matches := make([]Match, len(out.Matches))
	for i, m := range out.Matches {
		m.Metadata = metadataOf(m.Metadata)
		matches[i] = Match{m.Vector, m.Score}
	}
	return matches, nil
}
