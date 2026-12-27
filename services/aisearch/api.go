// Package aisearch shows and changes an account's AI Search instances, which index a bucket's or a website's content and answer questions from it: Client for a program's own use, View for an app's screen.
package aisearch

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/ai_search"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// DefaultNamespace is the namespace every account has.
const DefaultNamespace = "default"

// Types of what an instance indexes besides the files uploaded to it. One without a type has those alone.
const (
	R2      = "r2"
	Website = "web-crawler"
	D1      = "d1"
)

// How an instance finds a website's pages: by its sitemap, or by following links as well.
const (
	Sitemap  = "sitemap"
	Discover = "discover"
)

// Namespace holds instances.
type Namespace struct{ Name, Description string }

// Ref names an instance of an account.
type Ref struct{ Namespace, ID string }

// Instance is an index of one source's content.
type Instance struct {
	Ref
	// Type is R2, Website, D1, or empty.
	Type string
	// Source is the bucket's name, the website's address or the database's ID.
	Source string
	// Jurisdiction is where the source's bucket is held to, empty for a bucket without one.
	Jurisdiction string
	// Discovery is Sitemap or Discover for a website.
	Discovery string
	// Status is Cloudflare's word for how the instance is.
	Status string
	// Off is an instance that is not enabled. Paused is one whose source is no longer synced, as after a month without a search; it still answers.
	Off, Paused bool
	// Embedding is the model that indexes, and Model the one that writes answers; empty is Cloudflare's choice.
	Embedding, Model string
	// Interval is how often the source is synced.
	Interval          time.Duration
	Created, Modified time.Time
}

// Stats counts an instance's items by where they are.
type Stats struct {
	Indexed, Queued, Running, Failed, Skipped, Outdated int
	// Unknown is an instance too large for Cloudflare to count.
	Unknown bool
}

// Status is where an item is on its way into the index.
type Status string

const (
	Queued    Status = "queued"
	Running   Status = "running"
	Completed Status = "completed"
	Failed    Status = "error"
	Skipped   Status = "skipped"
	Outdated  Status = "outdated"
)

// Statuses are all of them, those that need a look first.
var Statuses = []Status{Failed, Running, Queued, Completed, Outdated, Skipped}

// Item is a file or a page of an instance.
type Item struct {
	ID string
	// Key is the file's name or the page's address.
	Key    string
	Status Status
	// Problem is Cloudflare's code for why the item failed, such as "over_size".
	Problem string
	// Size is in bytes, and Chunks how many pieces are in the index; both are 0 while unknown.
	Size, Chunks int64
	// Seen is when a sync last found the item in the source.
	Created, Seen time.Time
}

// ItemQuery picks items: those with a status and a text in them, each unless empty.
type ItemQuery struct {
	Status Status
	Search string
}

// ItemPage is a page of items, of Total.
type ItemPage struct {
	Items []Item
	Total int
}

// Event is an entry of an item's log.
type Event struct {
	Action, Problem, Message string
	At                       time.Time
}

// Job is a sync of an instance's source.
type Job struct {
	ID string
	// Scheduled is a job that nobody asked for.
	Scheduled bool
	// Active is a job that has not ended.
	Active bool
	// Reason is Cloudflare's word for how the job ended.
	Reason         string
	Started, Ended time.Time
}

// Chunk is a piece of an item that matches a query.
type Chunk struct {
	ID, Text string
	// Key names the item, as Item.Key.
	Key string
	// Score is how well the piece fits, from 0 to 1.
	Score float64
}

var idForm = regexp.MustCompile(`^[a-z0-9_]+(-[a-z0-9_]+)*$`)

// ValidID reports whether an instance can be called id: up to 64 lowercase letters, digits and _, with single hyphens between them.
func ValidID(id string) bool { return len(id) <= 64 && idForm.MatchString(id) }

// Codes of AI Search's refusals. Their messages are identifiers such as "missing_sitemap".
const (
	codeNotFound    = 7002
	codeModel       = 7010
	codeToken       = 7012
	codeFull        = 7013
	codeCooldown    = 7020
	codeNoJob       = 7021
	codeTaken       = 7022
	codeNotOwned    = 7023
	codeDomain      = 7024
	codeNoSitemap   = 7028
	codeNoRobots    = 7029
	codeRobots      = 7034
	codeSitemap     = 7035
	codeLocation    = 7047
	codeNoNamespace = 7063
	codeDiscover    = 7101
	codeSitemapZone = 7103
	codeNoSource    = 7111
)

// codeOf is the code of Cloudflare's first reason for err, 0 without one.
func codeOf(err error) int {
	if e, ok := session.AsAPIError(err); ok && len(e.Problems) > 0 {
		return int(e.Problems[0].Code)
	}
	return 0
}

// TooSoon reports whether err is Cloudflare's refusal of a sync within 30 seconds of the last one.
func TooSoon(err error) bool { return codeOf(err) == codeCooldown }

// Client reads, makes and asks instances.
type Client struct {
	session    *session.Session
	namespaces *ai_search.NamespaceService
	tokens     *ai_search.TokenService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, namespaces: ai_search.NewNamespaceService(s.Options()...), tokens: ai_search.NewTokenService(s.Options()...)}
}

// perPage is the most of a list that Cloudflare answers with at once, and itemsPerPage of the lists inside an instance.
const (
	perPage      = 100
	itemsPerPage = 50
)

// Namespaces returns the account's namespaces by name, DefaultNamespace first.
func (c *Client) Namespaces(ctx context.Context, accountID string) ([]Namespace, error) {
	found, err := session.All(ctx, c.namespaces.ListAutoPaging(ctx, ai_search.NamespaceListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(perPage))}))
	if err != nil {
		return nil, err
	}
	list := make([]Namespace, len(found))
	for i, n := range found {
		list[i] = Namespace{Name: n.Name, Description: n.Description}
	}
	slices.SortStableFunc(list, func(a, b Namespace) int {
		if first := a.Name == DefaultNamespace; first != (b.Name == DefaultNamespace) {
			if first {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return list, nil
}

// instanceOf reads an instance as the API writes it. The SDK has a type of its own for each answer that holds one.
func instanceOf(namespace, raw string) Instance {
	w := struct {
		ID        string    `json:"id"`
		Namespace string    `json:"namespace"`
		Type      string    `json:"type"`
		Source    string    `json:"source"`
		Status    string    `json:"status"`
		Enable    *bool     `json:"enable"`
		Paused    bool      `json:"paused"`
		Embedding string    `json:"embedding_model"`
		Model     string    `json:"ai_search_model"`
		Interval  float64   `json:"sync_interval"`
		Created   time.Time `json:"created_at"`
		Modified  time.Time `json:"modified_at"`
		Params    struct {
			Jurisdiction string `json:"r2_jurisdiction"`
			Crawler      struct {
				Discovery string `json:"parse_type"`
			} `json:"web_crawler"`
		} `json:"source_params"`
	}{}
	_ = json.Unmarshal([]byte(raw), &w)
	i := Instance{Ref: Ref{cmp.Or(w.Namespace, namespace), w.ID}, Type: w.Type, Source: w.Source, Status: w.Status, Off: w.Enable != nil && !*w.Enable, Paused: w.Paused,
		Embedding: w.Embedding, Model: w.Model, Interval: time.Duration(w.Interval) * time.Second, Created: w.Created, Modified: w.Modified}
	switch i.Type {
	case R2:
		if j := w.Params.Jurisdiction; j != noJurisdiction {
			i.Jurisdiction = j
		}
	case Website:
		i.Discovery = cmp.Or(w.Params.Crawler.Discovery, Sitemap)
	}
	return i
}

// noJurisdiction is what the API calls that of a bucket without one.
const noJurisdiction = "default"

// Instances returns the namespace's instances by ID.
func (c *Client) Instances(ctx context.Context, accountID, namespace string) ([]Instance, error) {
	found, err := session.All(ctx, c.namespaces.Instances.ListAutoPaging(ctx, namespace, ai_search.NamespaceInstanceListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(perPage))}))
	if err != nil {
		return nil, err
	}
	list := make([]Instance, len(found))
	for i, f := range found {
		list[i] = instanceOf(namespace, f.JSON.RawJSON())
	}
	slices.SortStableFunc(list, func(a, b Instance) int { return strings.Compare(a.ID, b.ID) })
	return list, nil
}

// Get returns an instance.
func (c *Client) Get(ctx context.Context, accountID string, r Ref) (Instance, error) {
	i, err := c.namespaces.Instances.Read(ctx, r.Namespace, r.ID, ai_search.NamespaceInstanceReadParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Instance{}, err
	}
	return instanceOf(r.Namespace, i.JSON.RawJSON()), nil
}

// Create adds an instance by the Ref, Type, Source, Jurisdiction and Discovery of i, and leaves the rest to Cloudflare, which starts to index at once. A bucket is read with the service token registered last, see HasToken.
func (c *Client) Create(ctx context.Context, accountID string, i Instance) (Instance, error) {
	params := ai_search.NamespaceInstanceNewParams{AccountID: sdk.String(accountID), ID: sdk.String(i.ID)}
	if i.Type != "" {
		params.Type.Value, params.Type.Present = ai_search.NamespaceInstanceNewParamsType(i.Type), true
		params.Source = sdk.String(i.Source)
	}
	switch {
	case i.Type == R2 && i.Jurisdiction != "":
		params.SourceParams.Value, params.SourceParams.Present = ai_search.NamespaceInstanceNewParamsSourceParams{R2Jurisdiction: sdk.String(i.Jurisdiction)}, true
	case i.Type == Website && i.Discovery != "":
		req := ai_search.NamespaceInstanceNewParamsSourceParams{}
		crawler := ai_search.NamespaceInstanceNewParamsSourceParamsWebCrawler{}
		crawler.ParseType.Value, crawler.ParseType.Present = ai_search.NamespaceInstanceNewParamsSourceParamsWebCrawlerParseType(i.Discovery), true
		req.WebCrawler.Value, req.WebCrawler.Present = crawler, true
		params.SourceParams.Value, params.SourceParams.Present = req, true
	}
	made, err := c.namespaces.Instances.New(ctx, i.Namespace, params, session.Once())
	if err != nil {
		return Instance{}, err
	}
	if got := instanceOf(i.Namespace, made.JSON.RawJSON()); got.ID != "" {
		return got, nil
	}
	return i, nil
}

// Delete removes an instance with its index and the files uploaded to it. Its source stays.
func (c *Client) Delete(ctx context.Context, accountID string, r Ref) error {
	_, err := c.namespaces.Instances.Delete(ctx, r.Namespace, r.ID, ai_search.NamespaceInstanceDeleteParams{AccountID: sdk.String(accountID)})
	if codeOf(err) == codeNotFound {
		return nil
	}
	return session.Gone(err)
}

// HasToken reports whether the account has a service token for AI Search to read buckets with. The dashboard registers one with the first instance made there from a bucket.
func (c *Client) HasToken(ctx context.Context, accountID string) (bool, error) {
	list, err := session.All(ctx, c.tokens.ListAutoPaging(ctx, ai_search.TokenListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(perPage))}))
	return len(list) > 0, err
}

// Stats counts the instance's items.
func (c *Client) Stats(ctx context.Context, accountID string, r Ref) (Stats, error) {
	s, err := c.namespaces.Instances.Stats(ctx, r.Namespace, r.ID, ai_search.NamespaceInstanceStatsParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Stats{}, err
	}
	return Stats{Indexed: int(s.Completed), Queued: int(s.Queued), Running: int(s.Running), Failed: int(s.Error), Skipped: int(s.Skipped), Outdated: int(s.Outdated), Unknown: s.Degraded}, nil
}

// path is the instance's own.
func path(accountID string, r Ref) string {
	return "accounts/" + url.PathEscape(accountID) + "/ai-search/namespaces/" + url.PathEscape(r.Namespace) + "/instances/" + url.PathEscape(r.ID)
}

// Items returns a page of the instance's items, the first when page is 1.
func (c *Client) Items(ctx context.Context, accountID string, r Ref, q ItemQuery, page int) (ItemPage, error) {
	query := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(itemsPerPage)}}
	if q.Status != "" {
		query.Set("status", string(q.Status))
	}
	if q.Search != "" {
		query.Set("search", q.Search)
	}
	// The SDK's page leaves out how many there are in all.
	resp, err := c.session.Do(ctx, http.MethodGet, path(accountID, r)+"/items", query, "", nil)
	if err != nil {
		return ItemPage{}, err
	}
	var answer struct {
		Result []struct {
			ID      string    `json:"id"`
			Key     string    `json:"key"`
			Status  Status    `json:"status"`
			Error   string    `json:"error"`
			Size    float64   `json:"file_size"`
			Chunks  int64     `json:"chunks_count"`
			Created time.Time `json:"created_at"`
			Seen    time.Time `json:"last_seen_at"`
		} `json:"result"`
		Info struct {
			Total int `json:"total_count"`
		} `json:"result_info"`
	}
	if err := session.Read(resp, &answer); err != nil {
		return ItemPage{}, cmp.Or(ctx.Err(), err)
	}
	items := make([]Item, len(answer.Result))
	for i, w := range answer.Result {
		items[i] = Item{ID: w.ID, Key: w.Key, Status: w.Status, Problem: w.Error, Size: int64(w.Size), Chunks: w.Chunks, Created: w.Created, Seen: w.Seen}
	}
	return ItemPage{Items: items, Total: answer.Info.Total}, nil
}

// Reindex has Cloudflare read the item again and put it in the index anew.
func (c *Client) Reindex(ctx context.Context, accountID string, r Ref, itemID string) error {
	params := ai_search.NamespaceInstanceItemSyncParams{AccountID: sdk.String(accountID)}
	params.NextAction.Value, params.NextAction.Present = ai_search.NamespaceInstanceItemSyncParamsNextActionIndex, true
	_, err := c.namespaces.Instances.Items.Sync(ctx, r.Namespace, r.ID, itemID, params)
	return err
}

// Log returns what happened to the item, the latest first.
func (c *Client) Log(ctx context.Context, accountID string, r Ref, itemID string) ([]Event, error) {
	var all []Event
	query := url.Values{"limit": {strconv.Itoa(perPage)}}
	for {
		resp, err := c.session.Do(ctx, http.MethodGet, path(accountID, r)+"/items/"+url.PathEscape(itemID)+"/logs", query, "", nil)
		if err != nil {
			return nil, err
		}
		var answer struct {
			Result []struct {
				Action  string    `json:"action"`
				Problem string    `json:"errorType"`
				Message string    `json:"message"`
				At      time.Time `json:"timestamp"`
			} `json:"result"`
			Info struct {
				Cursor string `json:"cursor"`
				More   bool   `json:"truncated"`
			} `json:"result_info"`
		}
		if err := session.Read(resp, &answer); err != nil {
			return nil, cmp.Or(ctx.Err(), err)
		}
		for _, e := range answer.Result {
			all = append(all, Event{Action: e.Action, Problem: e.Problem, Message: e.Message, At: e.At})
		}
		if next := answer.Info.Cursor; !answer.Info.More || next == "" || next == query.Get("cursor") {
			break
		} else {
			query.Set("cursor", next)
		}
	}
	slices.SortStableFunc(all, func(a, b Event) int { return b.At.Compare(a.At) })
	return all, nil
}

// jobWire is a job as the API writes it.
type jobWire struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	Reason  string `json:"end_reason"`
	Started string `json:"started_at"`
	Ended   string `json:"ended_at"`
}

func (w jobWire) job() Job {
	return Job{ID: w.ID, Scheduled: w.Source == "schedule", Active: w.Ended == "", Reason: w.Reason, Started: moment(w.Started), Ended: moment(w.Ended)}
}

// moment reads a job's time, whose form the API leaves open: RFC 3339, or a database's own in UTC. It is zero for any other.
func moment(text string) time.Time {
	for _, form := range []string{time.RFC3339, time.DateTime} {
		if t, err := time.Parse(form, text); err == nil {
			return t
		}
	}
	return time.Time{}
}

// Jobs returns the instance's recent syncs, up to 50, the latest first. An instance without a source has none.
func (c *Client) Jobs(ctx context.Context, accountID string, r Ref) ([]Job, error) {
	var found []jobWire
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, r)+"/jobs", url.Values{"page": {"1"}, "per_page": {strconv.Itoa(itemsPerPage)}}, nil, &found); err != nil {
		return nil, err
	}
	list := make([]Job, len(found))
	for i, w := range found {
		list[i] = w.job()
	}
	slices.SortStableFunc(list, func(a, b Job) int {
		// The API may leave out when a job started, which one that waits has not yet.
		if waits := a.Active && a.Started.IsZero(); waits != (b.Active && b.Started.IsZero()) {
			if waits {
				return -1
			}
			return 1
		}
		return b.Started.Compare(a.Started)
	})
	return list, nil
}

// Job returns a sync of the instance.
func (c *Client) Job(ctx context.Context, accountID string, r Ref, jobID string) (Job, error) {
	var w jobWire
	err := c.session.JSON(ctx, http.MethodGet, path(accountID, r)+"/jobs/"+url.PathEscape(jobID), nil, nil, &w)
	return w.job(), err
}

// Sync starts to look through the instance's source for what changed. Cloudflare refuses a second one within 30 seconds, see TooSoon.
func (c *Client) Sync(ctx context.Context, accountID string, r Ref) (Job, error) {
	made, err := c.namespaces.Instances.Jobs.New(ctx, r.Namespace, r.ID, ai_search.NamespaceInstanceJobNewParams{AccountID: sdk.String(accountID)}, session.Once())
	if err != nil {
		return Job{}, err
	}
	return jobWire{ID: made.ID, Source: string(made.Source), Reason: made.EndReason, Started: made.StartedAt, Ended: made.EndedAt}.job(), nil
}

// chunkWire is a chunk as the API writes it.
type chunkWire struct {
	ID    string  `json:"id"`
	Text  string  `json:"text"`
	Score float64 `json:"score"`
	Item  struct {
		Key string `json:"key"`
	} `json:"item"`
}

func chunksOf(found []chunkWire) []Chunk {
	list := make([]Chunk, len(found))
	for i, w := range found {
		list[i] = Chunk{ID: w.ID, Text: w.Text, Key: w.Item.Key, Score: w.Score}
	}
	return list
}

// Search returns the pieces of the instance's items that fit query best, the best first.
func (c *Client) Search(ctx context.Context, accountID string, r Ref, query string) ([]Chunk, error) {
	var found struct {
		Chunks []chunkWire `json:"chunks"`
	}
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, r)+"/search", nil, map[string]string{"query": query}, &found); err != nil {
		return nil, err
	}
	return chunksOf(found.Chunks), nil
}
