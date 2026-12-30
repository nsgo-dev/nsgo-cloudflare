// Package containers shows an account's containers: its applications with how they do, the instances, versions and rollouts of each, and the images in Cloudflare's registry. Client is for a program's own use, View for an app's screen. Wrangler deploys them.
package containers

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/containers"
	"github.com/cloudflare/cloudflare-go/v7/option"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Policy is who starts an application's instances.
type Policy string

const (
	// Scheduled instances are started by Cloudflare, up to the application's limit.
	Scheduled Policy = "default"
	// ByObject instances are started by a Durable Object each, and have no limit to set.
	ByObject Policy = "durable_object"
)

// Condition is how an application does.
type Condition string

const (
	Healthy   Condition = "healthy"
	Degraded  Condition = "degraded"
	Unhealthy Condition = "unhealthy"
	Pending   Condition = "pending"
)

// Problem is what keeps an instance from running.
type Problem struct {
	Instance, Name, Message string
	At                      time.Time
}

// Application is a container image that runs in instances.
type Application struct {
	ID, Name string
	Policy   Policy
	// Image is the address of what runs, and Type its size by name, such as "standard-1"; an application with a size of its own has none.
	Image, Type string
	// CPU counts virtual processors, Memory and Disk are in bytes. They are zero where only Type says it.
	CPU          float64
	Memory, Disk int64
	// Running is how many instances do, and Limit how many may; an application without one has 0.
	Running, Limit int
	Version        int
	// Rollout is the ID of the one that goes on.
	Rollout string
	// Logs is whether Workers Logs keeps what the containers write.
	Logs bool
	// Namespace is the ID of the Durable Objects that start the instances.
	Namespace        string
	Condition        Condition
	Problems         []Problem
	Created, Updated time.Time
}

// Instance is a container of an application.
type Instance struct {
	// ID is that of the Durable Object where one starts the instance. Name may be empty.
	ID, Name, Image string
	// State is a word such as "running" or "failed", and Exit what a stopped one ended with.
	State string
	Exit  *int
	// Location is a data center, such as "nrt07", and Region the part of the world it is in.
	Location, Region string
	CPU              float64
	Memory, Disk     int64
	Started, Changed time.Time
}

// Version is what an application was deployed as.
type Version struct {
	Number      int
	Image, Type string
	// Share is the percentage of the instances that are to run it.
	Share float64
}

// Rollout replaces an application's instances by those of another version.
type Rollout struct {
	ID, Description string
	From, To        int
	// State is a word such as "progressing" or "completed".
	State string
	// Step is how far it is of its Steps, and Updated how many instances of Instances are replaced.
	Step, Steps, Updated, Instances int
	Created, Changed                time.Time
}

// Client reads the containers of accounts, and changes how many run.
type Client struct {
	session *session.Session
	apps    *containers.ApplicationService
	login   *containers.RegistryCredentialService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, apps: containers.NewApplicationService(s.Options()...), login: containers.NewRegistryCredentialService(s.Options()...)}
}

// size is what something runs on, as the API writes it.
type size struct {
	CPU    float64 `json:"vcpu"`
	Memory int64   `json:"memory_mib"`
	Disk   struct {
		Size int64 `json:"size_mb"`
	} `json:"disk"`
}

func (s size) memory() int64 { return s.Memory << 20 }
func (s size) disk() int64   { return s.Disk.Size * 1e6 }

type wireApplication struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Policy    Policy    `json:"scheduling_policy"`
	Created   time.Time `json:"created_at"`
	Updated   time.Time `json:"updated_at"`
	Rollout   string    `json:"active_rollout_id"`
	Instances int       `json:"instances"`
	Limit     int       `json:"max_instances"`
	Version   int       `json:"version"`
	Runs      struct {
		size
		Image string `json:"image"`
		Type  string `json:"instance_type"`
		watched
	} `json:"configuration"`
	watched
	Objects struct {
		Namespace string `json:"namespace_id"`
	} `json:"durable_objects"`
	Health struct {
		Summary Condition `json:"summary"`
		Errors  []struct {
			Instance string `json:"instance_id"`
			Event    struct {
				Name    string    `json:"name"`
				Message string    `json:"message"`
				Time    time.Time `json:"time"`
			} `json:"event"`
		} `json:"errors"`
		// An answer has active and assigned for scheduled instances, active and starting for those of Durable Objects.
		Instances struct {
			Active   int `json:"active"`
			Assigned int `json:"assigned"`
		} `json:"instances"`
	} `json:"health"`
}

func (in *wireApplication) application() Application {
	a := Application{ID: in.ID, Name: in.Name, Policy: in.Policy, Image: in.Runs.Image, Type: in.Runs.Type, CPU: in.Runs.CPU, Memory: in.Runs.memory(), Disk: in.Runs.disk(), Running: in.Health.Instances.Active + in.Health.Instances.Assigned,
		Limit: in.Limit, Version: in.Version, Rollout: in.Rollout, Logs: in.Observability.Logs.Enabled || in.Runs.Observability.Logs.Enabled, Namespace: in.Objects.Namespace, Condition: in.Health.Summary, Created: in.Created, Updated: in.Updated}
	if len(in.Health.Errors) > 0 {
		a.Problems = make([]Problem, len(in.Health.Errors))
		for i, e := range in.Health.Errors {
			a.Problems[i] = Problem{Instance: e.Instance, Name: e.Event.Name, Message: e.Event.Message, At: e.Event.Time}
		}
	}
	return a
}

// applicationOf reads an application as the API writes it. The SDK has a type of its own for each policy in each answer.
func applicationOf(raw string) Application {
	var in wireApplication
	_ = segjson.Unmarshal([]byte(raw), &in)
	return in.application()
}

type watched struct {
	Observability struct {
		Logs struct {
			Enabled bool `json:"enabled"`
		} `json:"logs"`
	} `json:"observability"`
}

// Applications returns the account's applications by name.
func (c *Client) Applications(ctx context.Context, accountID string) ([]Application, error) {
	var list []Application
	var seen map[string]struct{}
	token := ""
	for {
		var page struct {
			sdk.Status
			Result []wireApplication `json:"result"`
			Info   struct {
				NextPageToken string `json:"next_page_token"`
			} `json:"result_info"`
		}
		var resp *http.Response
		opts := []option.RequestOption{option.WithResponseBodyInto(&resp), sdk.DeferRefusal}
		if token != "" {
			opts = append(opts, option.WithQuery("page_token", token))
		}
		if _, err := c.apps.List(ctx, containers.ApplicationListParams{AccountID: sdk.String(accountID)}, opts...); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if token != "" && seen == nil {
			seen = make(map[string]struct{}, len(list)+len(page.Result))
			for i := range list {
				seen[list[i].ID] = struct{}{}
			}
		}
		added := 0
		for i := range page.Result {
			a := page.Result[i].application()
			if seen != nil {
				if _, dup := seen[a.ID]; dup {
					continue
				}
				seen[a.ID] = struct{}{}
			}
			list = append(list, a)
			added++
		}
		if added == 0 || page.Info.NextPageToken == "" || page.Info.NextPageToken == token {
			break
		}
		token = page.Info.NextPageToken
	}
	if list == nil {
		list = []Application{}
	}
	slices.SortStableFunc(list, func(a, b Application) int { return input.CompareFold(a.Name, b.Name) })
	return list, nil
}

// Application returns the application id.
func (c *Client) Application(ctx context.Context, accountID, id string) (Application, error) {
	a, err := c.apps.Get(ctx, id, containers.ApplicationGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Application{}, err
	}
	return applicationOf(a.JSON.RawJSON()), nil
}

// SetLimit changes how many instances of a Scheduled application may run. The next deployment sets what its configuration file says.
func (c *Client) SetLimit(ctx context.Context, accountID, id string, limit int) (Application, error) {
	a, err := c.apps.Edit(ctx, id, containers.ApplicationEditParams{AccountID: sdk.String(accountID), MaxInstances: sdk.Int(int64(limit))})
	if err != nil {
		return Application{}, err
	}
	return applicationOf(a.JSON.RawJSON()), nil
}

// Instances returns the application's instances, those started last first.
func (c *Client) Instances(ctx context.Context, accountID, id string) ([]Instance, error) {
	var list []Instance
	var seen map[string]struct{}
	token := ""
	for {
		var page struct {
			sdk.Status
			Result []struct {
				ID     string `json:"id"`
				Name   string `json:"name"`
				Image  string `json:"image"`
				Status struct {
					State   string    `json:"state"`
					Exit    *int      `json:"exit_code"`
					Updated time.Time `json:"updated_at"`
				} `json:"status"`
				Runs struct {
					CPU    float64 `json:"vcpu"`
					Memory int64   `json:"memory"`
					Disk   int64   `json:"disk"`
				} `json:"configuration"`
				Location struct {
					Name   string `json:"name"`
					Region string `json:"region"`
				} `json:"location"`
				Started time.Time `json:"started_at"`
			} `json:"result"`
			Info struct {
				NextPageToken string `json:"next_page_token"`
			} `json:"result_info"`
		}
		var resp *http.Response
		opts := []option.RequestOption{option.WithResponseBodyInto(&resp), sdk.DeferRefusal}
		if token != "" {
			opts = append(opts, option.WithQuery("page_token", token))
		}
		if _, err := c.apps.Instances.List(ctx, id, containers.ApplicationInstanceListParams{AccountID: sdk.String(accountID)}, opts...); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if token != "" && seen == nil {
			seen = make(map[string]struct{}, len(list)+len(page.Result))
			for i := range list {
				seen[list[i].ID] = struct{}{}
			}
		}
		added := 0
		for i := range page.Result {
			in := &page.Result[i]
			if seen != nil {
				if _, dup := seen[in.ID]; dup {
					continue
				}
				seen[in.ID] = struct{}{}
			}
			list = append(list, Instance{ID: in.ID, Name: in.Name, Image: in.Image, State: in.Status.State, Exit: in.Status.Exit, Location: in.Location.Name, Region: in.Location.Region, CPU: in.Runs.CPU, Memory: in.Runs.Memory << 20, Disk: in.Runs.Disk * 1e6, Started: in.Started, Changed: in.Status.Updated})
			added++
		}
		if added == 0 || page.Info.NextPageToken == "" || page.Info.NextPageToken == token {
			break
		}
		token = page.Info.NextPageToken
	}
	if list == nil {
		list = []Instance{}
	}
	slices.SortStableFunc(list, func(a, b Instance) int { return b.Started.Compare(a.Started) })
	return list, nil
}

// Versions returns the application's versions, the newest first.
func (c *Client) Versions(ctx context.Context, accountID, id string) ([]Version, error) {
	var page struct {
		sdk.Status
		Result []struct {
			Version    int     `json:"version"`
			Percentage float64 `json:"percentage"`
			Runs       struct {
				Image string `json:"image"`
				Type  string `json:"instance_type"`
			} `json:"configuration"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.apps.Versions.List(ctx, id, containers.ApplicationVersionListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]Version, len(page.Result))
	for i := range page.Result {
		in := &page.Result[i]
		list[i] = Version{Number: in.Version, Image: in.Runs.Image, Type: in.Runs.Type, Share: in.Percentage}
	}
	slices.SortStableFunc(list, func(a, b Version) int { return b.Number - a.Number })
	return list, nil
}

// Rollouts returns the application's rollouts, the newest first. Cloudflare's API reference only has how one begins; Wrangler reads them as this does, and gets all of them unless it names a limit.
func (c *Client) Rollouts(ctx context.Context, accountID, id string) ([]Rollout, error) {
	var found []struct {
		ID          string    `json:"id"`
		Description string    `json:"description"`
		Created     time.Time `json:"created_at"`
		Updated     time.Time `json:"last_updated_at"`
		From        int       `json:"current_version"`
		To          int       `json:"target_version"`
		Status      string    `json:"status"`
		Progress    struct {
			Steps     int `json:"total_steps"`
			Step      int `json:"current_step"`
			Updated   int `json:"updated_instances"`
			Instances int `json:"total_instances"`
		} `json:"progress"`
	}
	path := "accounts/" + url.PathEscape(accountID) + "/containers/applications/" + url.PathEscape(id) + "/rollouts"
	if err := c.session.JSON(ctx, http.MethodGet, path, nil, nil, &found); err != nil {
		return nil, err
	}
	list := make([]Rollout, len(found))
	for i, r := range found {
		list[i] = Rollout{ID: r.ID, Description: r.Description, From: r.From, To: r.To, State: r.Status, Step: r.Progress.Step, Steps: r.Progress.Steps, Updated: r.Progress.Updated, Instances: r.Progress.Instances, Created: r.Created, Changed: r.Updated}
	}
	slices.SortStableFunc(list, func(a, b Rollout) int { return b.Created.Compare(a.Created) })
	return list, nil
}
