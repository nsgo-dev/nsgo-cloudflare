package queues

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfqueues "github.com/cloudflare/cloudflare-go/v7/queues"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// The types of an EventSource that Subscribe takes. A subscription made elsewhere may have another.
const (
	// SourceArtifacts is for every repository of Artifacts, SourceRepository for what is done in one.
	SourceArtifacts  = "artifacts"
	SourceRepository = "artifacts.repo"
	SourceBrowserRun = "browserRun"
	SourceBuilds     = "workersBuilds.worker"
	SourceEmail      = "email.sending"
	SourceKV         = "kv"
	SourceModel      = "workersAi.model"
	SourceR2         = "r2"
	SourceSlurper    = "superSlurper"
	SourceVectorize  = "vectorize"
	SourceWorkflow   = "workflows.workflow"
)

// EventSource is whose events a queue gets: a product's in the whole account, or those of one thing in it.
type EventSource struct {
	// Type is one of the Source constants, or one newer than this package.
	Type string
	// Name is which it is, for the types that are Named: a model, a Worker, a workflow, the domain that sends the email, or a repository after its namespace, "namespace/name".
	Name string
	// ZoneID is the website of a SourceEmail's domain. Subscribe finds it by the domain when it is empty.
	ZoneID string
}

// Named reports whether a source of this type needs a Name.
func (s EventSource) Named() bool {
	switch s.Type {
	case SourceRepository, SourceBuilds, SourceEmail, SourceModel, SourceWorkflow:
		return true
	}
	return false
}

// Valid reports whether the source says which it is, where its type needs that.
func (s EventSource) Valid() bool {
	if s.Type == SourceRepository {
		namespace, name, _ := strings.Cut(s.Name, "/")
		return namespace != "" && name != "" && !strings.Contains(name, "/")
	}
	return s.Name != "" || !s.Named()
}

// wire is the source as Cloudflare takes it.
func (s EventSource) wire() map[string]string {
	out := map[string]string{"type": s.Type}
	switch s.Type {
	case SourceBuilds:
		out["worker_name"] = s.Name
	case SourceEmail:
		out["domain"], out["zone_id"] = s.Name, s.ZoneID
	case SourceModel:
		out["model_name"] = s.Name
	case SourceRepository:
		out["namespace"], out["repo_name"], _ = strings.Cut(s.Name, "/")
	case SourceWorkflow:
		out["workflow_name"] = s.Name
	}
	return out
}

// EventsOf returns the events that Cloudflare documents of a type of source, none of one newer than this package. No request lists them.
func EventsOf(source string) []string {
	switch source {
	case SourceArtifacts:
		return []string{"repo.created", "repo.deleted", "repo.forked", "repo.imported"}
	case SourceRepository:
		return []string{"pushed", "cloned", "fetched", "token.created", "token.revoked"}
	case SourceBrowserRun:
		return []string{"crawl.started", "crawl.updated", "crawl.finished"}
	case SourceBuilds:
		return []string{"build.started", "build.succeeded", "build.failed", "build.canceled"}
	case SourceEmail:
		return []string{"message.delivered", "message.deferred", "message.bounced", "message.failed", "message.rejected", "message.complained"}
	case SourceKV:
		return []string{"namespace.created", "namespace.deleted"}
	case SourceModel:
		return []string{"batch.queued", "batch.succeeded", "batch.failed"}
	case SourceR2:
		return []string{"bucket.created", "bucket.deleted"}
	case SourceSlurper:
		return []string{"job.started", "job.paused", "job.resumed", "job.completed", "job.aborted"}
	case SourceVectorize:
		return []string{"index.created", "index.deleted"}
	case SourceWorkflow:
		return []string{"instance.queued", "instance.started", "instance.paused", "instance.errored", "instance.terminated", "instance.completed"}
	}
	return nil
}

// Subscription has Cloudflare send a queue a message for each event of a source.
type Subscription struct {
	ID   string
	Name string
	// Source stays what it was made with.
	Source EventSource
	// Events are the types it is for, one at least. A message names them in full, with "cf." and the source before.
	Events []string
	// Enabled is whether it sends anything.
	Enabled           bool
	Created, Modified time.Time
}

// wireSubscription is a Subscription as Cloudflare has it. The SDK knows fewer sources than Wrangler, and drops what names the others.
type wireSubscription struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Enabled  bool     `json:"enabled"`
	Events   []string `json:"events"`
	Created  string   `json:"created_at"`
	Modified string   `json:"modified_at"`
	Source   struct {
		Type      string `json:"type"`
		Model     string `json:"model_name"`
		Worker    string `json:"worker_name"`
		Workflow  string `json:"workflow_name"`
		Script    string `json:"script_tag"`
		Namespace string `json:"namespace"`
		Repo      string `json:"repo_name"`
		Domain    string `json:"domain"`
		Zone      string `json:"zone_id"`
	} `json:"source"`
}

func (w wireSubscription) subscription() Subscription {
	of := w.Source
	out := Subscription{ID: w.ID, Name: w.Name, Enabled: w.Enabled, Events: w.Events,
		Source: EventSource{Type: of.Type, Name: cmp.Or(of.Model, of.Worker, of.Workflow, of.Script, strings.Trim(of.Namespace+"/"+of.Repo, "/"), of.Domain), ZoneID: of.Zone}}
	out.Created, _ = time.Parse(time.RFC3339, w.Created)
	out.Modified, _ = time.Parse(time.RFC3339, w.Modified)
	return out
}

func subscriptionPath(accountID string, id ...string) string {
	p := "accounts/" + url.PathEscape(accountID) + "/event_subscriptions/subscriptions"
	for _, one := range id {
		p += "/" + url.PathEscape(one)
	}
	return p
}

// Subscriptions returns the subscriptions that send to a queue, by name.
func (c *Client) Subscriptions(ctx context.Context, accountID, queueID string) ([]Subscription, error) {
	var list []Subscription
	var seen map[string]struct{}
	for pageNum := int64(1); ; pageNum++ {
		params := cfqueues.SubscriptionListParams{AccountID: sdk.String(accountID), QueueID: sdk.String(queueID), PerPage: sdk.Int(int64(100))}
		if pageNum > 1 {
			params.Page = sdk.Int(pageNum)
		}
		var page struct {
			sdk.Status
			Result []wireSubscription `json:"result"`
			Info   struct {
				TotalCount int   `json:"total_count"`
				TotalPages int64 `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.queues.Subscriptions.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]Subscription, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for i := range page.Result {
			w := &page.Result[i]
			if seen != nil {
				if _, dup := seen[w.ID]; dup {
					continue
				}
				seen[w.ID] = struct{}{}
			}
			list = append(list, w.subscription())
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []Subscription{}
	}
	slices.SortFunc(list, func(a, b Subscription) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return list, nil
}

// ErrNoWebsite says that none of the account's websites has the domain of a SourceEmail.
var ErrNoWebsite = errors.New("queues: no website of the account has this domain")

// website returns the ID of the zone that domain is of, or is under.
func (c *Client) website(ctx context.Context, accountID, domain string) (string, error) {
	for name := domain; strings.Contains(name, "."); _, name, _ = strings.Cut(name, ".") {
		var found []struct {
			ID string `json:"id"`
		}
		if err := c.session.JSON(ctx, http.MethodGet, "zones", url.Values{"account.id": {accountID}, "name": {name}}, nil, &found); err != nil {
			return "", err
		}
		if len(found) > 0 {
			return found[0].ID, nil
		}
	}
	return "", ErrNoWebsite
}

// Subscribe has the events of s sent to a queue. It reads the Name, Source, Events and Enabled of s.
func (c *Client) Subscribe(ctx context.Context, accountID, queueID string, s Subscription) (Subscription, error) {
	if s.Source.Type == SourceEmail && s.Source.ZoneID == "" {
		var err error
		if s.Source.ZoneID, err = c.website(ctx, accountID, s.Source.Name); err != nil {
			return Subscription{}, err
		}
	}
	return c.subscription(ctx, http.MethodPost, subscriptionPath(accountID), map[string]any{"name": s.Name, "enabled": s.Enabled, "source": s.Source.wire(), "events": s.Events,
		"destination": map[string]string{"type": "queues.queue", "queue_id": queueID}})
}

// subscription sends a request that Cloudflare answers with a subscription.
func (c *Client) subscription(ctx context.Context, method, at string, body any) (Subscription, error) {
	var got wireSubscription
	err := c.session.JSON(ctx, method, at, nil, body, &got)
	return got.subscription(), err
}

// ErrChanged says that somebody changed what was to be changed since it was read.
var ErrChanged = errors.New("queues: changed elsewhere meanwhile")

// ChangeSubscription makes the subscription was into now, of which it reads the Name, Events and Enabled. It leaves alone what is the same in both. When Cloudflare has something else than was in what is not, it changes nothing and returns ErrChanged with what Cloudflare has.
func (c *Client) ChangeSubscription(ctx context.Context, accountID string, was, now Subscription) (Subscription, error) {
	at := subscriptionPath(accountID, was.ID)
	found, err := c.subscription(ctx, http.MethodGet, at, nil)
	if err != nil {
		return Subscription{}, err
	}
	body := map[string]any{}
	changed := false
	if now.Name != was.Name {
		body["name"] = now.Name
		changed = changed || found.Name != was.Name
	}
	if now.Enabled != was.Enabled {
		body["enabled"] = now.Enabled
		changed = changed || found.Enabled != was.Enabled
	}
	if !sameEvents(now.Events, was.Events) {
		body["events"] = now.Events
		changed = changed || !sameEvents(found.Events, was.Events)
	}
	if changed {
		return found, ErrChanged
	}
	if len(body) == 0 {
		return found, nil
	}
	return c.subscription(ctx, http.MethodPatch, at, body)
}

// sameEvents compares events as sets: their order means nothing.
func sameEvents(a, b []string) bool {
	return slices.Equal(slices.Compact(slices.Sorted(slices.Values(a))), slices.Compact(slices.Sorted(slices.Values(b))))
}

// Unsubscribe removes a subscription. One that is not there counts as removed.
func (c *Client) Unsubscribe(ctx context.Context, accountID, id string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, subscriptionPath(accountID, id), nil, nil, nil))
}
