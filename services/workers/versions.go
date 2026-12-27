package workers

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	cfworkers "github.com/cloudflare/cloudflare-go/v7/workers"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Version is a state of a script's code and settings. Each upload and each change of a secret makes one.
type Version struct {
	ID string
	// Number counts a script's versions from 1.
	Number  int
	Created time.Time
	// Author is the email of who made it.
	Author string
	// Source is what made it, such as "wrangler", "dash" or "api", and TriggeredBy why, such as "upload" or "secret"; it may be empty.
	Source, TriggeredBy string
	// Message and Tag are the author's own.
	Message, Tag string
	// Preview says that it can have an address of its own, which WorkersDev.VersionHost gives.
	Preview bool
}

// VersionDetails is a version with what it runs with.
type VersionDetails struct {
	Version
	Settings
	Handlers []string
}

// Share is the part of a script's traffic that goes to a version, in percent.
type Share struct {
	VersionID  string  `json:"version_id"`
	Percentage float64 `json:"percentage"`
}

// Deployment is which versions took a script's traffic, from Created until the next one.
type Deployment struct {
	ID      string
	Created time.Time
	Author  string
	// Source is what made it, such as "wrangler", "dash" or "api".
	Source  string
	Message string
	Shares  []Share
}

// apiVersion is a version as the API gives it. The SDK's leaves out the annotations, and types the bindings, an array, as an empty struct.
type apiVersion struct {
	ID       string `json:"id"`
	Number   int    `json:"number"`
	Metadata struct {
		AuthorEmail string    `json:"author_email"`
		CreatedOn   time.Time `json:"created_on"`
		Source      string    `json:"source"`
		HasPreview  bool      `json:"hasPreview"`
	} `json:"metadata"`
	Annotations struct {
		Message string `json:"workers/message"`
		Tag     string `json:"workers/tag"`
		Trigger string `json:"workers/triggered_by"`
	} `json:"annotations"`
}

func (v apiVersion) version() Version {
	return Version{ID: v.ID, Number: v.Number, Created: v.Metadata.CreatedOn, Author: v.Metadata.AuthorEmail, Source: v.Metadata.Source, TriggeredBy: v.Annotations.Trigger, Message: v.Annotations.Message, Tag: v.Annotations.Tag, Preview: v.Metadata.HasPreview}
}

// Versions returns the page number page, from 1, of the script's versions, the newest first, and whether there are older ones on the next.
func (c *Client) Versions(ctx context.Context, accountID, script string, page int) (list []Version, more bool, err error) {
	var got struct {
		Items []apiVersion `json:"items"`
	}
	next, err := c.page(ctx, scriptPath(accountID, script, "versions"), page, &got)
	if err != nil {
		return nil, false, err
	}
	for _, v := range got.Items {
		list = append(list, v.version())
	}
	return list, next(len(list)), nil
}

// Version returns the version id with what it runs with.
func (c *Client) Version(ctx context.Context, accountID, script, id string) (VersionDetails, error) {
	var got struct {
		apiVersion
		Resources struct {
			Bindings bindings `json:"bindings"`
			Script   struct {
				Handlers []string `json:"handlers"`
			} `json:"script"`
			Runtime runtime `json:"script_runtime"`
		} `json:"resources"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, scriptPath(accountID, script, "versions", id), nil, nil, &got); err != nil {
		return VersionDetails{}, err
	}
	return VersionDetails{Version: got.version(), Settings: got.Resources.Runtime.settings(got.Resources.Bindings), Handlers: got.Resources.Script.Handlers}, nil
}

// keepExports adds to an upload's metadata what the script's newest version says of the classes and handlers it exports, such as which of them the cache stays out of. The script's settings leave it out, and an upload without it starts over.
func (c *Client) keepExports(ctx context.Context, accountID, script string, metadata map[string]any) error {
	list, _, err := c.Versions(ctx, accountID, script, 1)
	if err != nil || len(list) == 0 {
		return err
	}
	var got struct {
		Resources struct {
			Runtime struct {
				Exports json.RawMessage `json:"exports"`
			} `json:"script_runtime"`
		} `json:"resources"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, scriptPath(accountID, script, "versions", list[0].ID), nil, nil, &got); err != nil {
		return err
	}
	if e := got.Resources.Runtime.Exports; len(e) > 0 && string(e) != "null" {
		metadata["exports"] = e
	}
	return nil
}

// Deployments returns the page number page, from 1, of the script's deployments, the one that takes the traffic now first, and whether there are older ones on the next.
func (c *Client) Deployments(ctx context.Context, accountID, script string, page int) (list []Deployment, more bool, err error) {
	// The API answers {"deployments": […]}; the SDK's pager looks for "items" and finds none.
	var got struct {
		Deployments []struct {
			ID          string    `json:"id"`
			CreatedOn   time.Time `json:"created_on"`
			Source      string    `json:"source"`
			AuthorEmail string    `json:"author_email"`
			Annotations struct {
				Message string `json:"workers/message"`
			} `json:"annotations"`
			Versions []Share `json:"versions"`
		} `json:"deployments"`
	}
	next, err := c.page(ctx, scriptPath(accountID, script, "deployments"), page, &got)
	if err != nil {
		return nil, false, err
	}
	for _, d := range got.Deployments {
		slices.SortStableFunc(d.Versions, func(a, b Share) int { return cmp.Compare(b.Percentage, a.Percentage) })
		list = append(list, Deployment{ID: d.ID, Created: d.CreatedOn, Author: d.AuthorEmail, Source: d.Source, Message: d.Annotations.Message, Shares: d.Versions})
	}
	return list, next(len(list)), nil
}

// Deploy gives the script's traffic to versions, whose percentages add up to 100: one older version at 100 rolls back to it. What the script is bound to, such as a database, stays as it is. Cloudflare takes only the 100 newest versions, and refuses one older than a change of a secret, which SecretsChanged tells, unless force.
func (c *Client) Deploy(ctx context.Context, accountID, script string, versions []Share, message string, force bool) error {
	deployment := cfworkers.DeploymentParam{}
	deployment.Strategy.Value, deployment.Strategy.Present = cfworkers.DeploymentStrategyPercentage, true
	shares := make([]cfworkers.DeploymentVersionParam, len(versions))
	for i, v := range versions {
		shares[i] = cfworkers.DeploymentVersionParam{VersionID: sdk.String(v.VersionID), Percentage: sdk.Float(v.Percentage)}
	}
	deployment.Versions.Value, deployment.Versions.Present = shares, true
	if message != "" {
		deployment.Annotations.Value, deployment.Annotations.Present = cfworkers.DeploymentAnnotationsParam{WorkersMessage: sdk.String(message)}, true
	}
	params := cfworkers.ScriptDeploymentNewParams{AccountID: sdk.String(accountID), Deployment: deployment}
	if force {
		params.Force = sdk.Bool(true)
	}
	_, err := c.scripts.Deployments.New(ctx, script, params, session.Once())
	return err
}

// secretsChanged is Cloudflare's code for refusing to deploy a version from before a secret changed.
const secretsChanged = 10220

// SecretsChanged reports whether err is Deploy refused because secrets changed since the version was made. Deploying it all the same, with force, runs the old code with the new secrets.
func SecretsChanged(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == secretsChanged })
}
