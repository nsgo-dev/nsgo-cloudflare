package workers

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

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// BuildState is where a build of Workers Builds is, or how it ended.
type BuildState string

const (
	BuildQueued       BuildState = "queued"
	BuildInitializing BuildState = "initializing"
	BuildRunning      BuildState = "running"
	BuildSucceeded    BuildState = "success"
	BuildFailed       BuildState = "fail"
	BuildSkipped      BuildState = "skipped"
	BuildCancelled    BuildState = "cancelled"
	// BuildTerminated was stopped by Cloudflare, as one past the time a build may take.
	BuildTerminated BuildState = "terminated"
	// BuildStopped ended without Cloudflare saying how.
	BuildStopped BuildState = "stopped"
)

// Finished reports whether the build is over.
func (s BuildState) Finished() bool {
	return s != BuildQueued && s != BuildInitializing && s != BuildRunning
}

// Build is a run of the commands that build a script from its repository and deploy it. Cloudflare keeps it for 90 days.
type Build struct {
	ID    string
	State BuildState
	// Started and Ended are zero until the build does.
	Created, Started, Ended time.Time
	// Source is what started it: "push", "pull_request", "manual", "api" or "deploy_hook", whose name Hook is.
	Source, Hook string
	Branch       string
	// Commit is the hash of what it builds, and Message and Author are that commit's.
	Commit, Message, Author string
	// BuildCommand and DeployCommand are what it runs, in the directory Root of the repository.
	BuildCommand, DeployCommand, Root string
	// PreviewURL is where its version answers, and PullRequest the page of the pull request it is for; each may be empty.
	PreviewURL, PullRequest string
}

// Took is how long the build ran, zero until it ended.
func (b Build) Took() time.Duration {
	if b.Started.IsZero() || b.Ended.IsZero() {
		return 0
	}
	return max(b.Ended.Sub(b.Started), 0)
}

// ErrNoBuilds is what a script that is not there or that no repository is connected to answers.
var ErrNoBuilds = errors.New("the Worker is not connected to a repository")

// noBuild is the Builds API's code for what it does not know.
const noBuild = 12000

// UserTokenOnly reports whether err is the Builds API refusing the token of an account, which stands for no user. A user's token works, as does the global API key.
func UserTokenOnly(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool {
		return strings.EqualFold(strings.TrimRight(p.Message, "."), "invalid token")
	})
}

// apiBuild is a build as the API gives it. Any part of it can be null.
type apiBuild struct {
	ID           string     `json:"build_uuid"`
	Status       BuildState `json:"status"`
	Outcome      BuildState `json:"build_outcome"`
	Created      time.Time  `json:"created_on"`
	Initializing time.Time  `json:"initializing_on"`
	Running      time.Time  `json:"running_on"`
	Stopped      time.Time  `json:"stopped_on"`
	PreviewURL   string     `json:"preview_url"`
	PullRequest  struct {
		URL string `json:"pull_request_url"`
	} `json:"pull_request"`
	Hook struct {
		Name string `json:"deploy_hook_name"`
	} `json:"deploy_hook"`
	Metadata struct {
		Author        string `json:"author"`
		Branch        string `json:"branch"`
		BuildCommand  string `json:"build_command"`
		DeployCommand string `json:"deploy_command"`
		Root          string `json:"root_directory"`
		Source        string `json:"build_trigger_source"`
		CommitHash    string `json:"commit_hash"`
		CommitMessage string `json:"commit_message"`
	} `json:"build_trigger_metadata"`
}

func (b apiBuild) build() Build {
	m := b.Metadata
	out := Build{ID: b.ID, State: cmp.Or(b.Outcome, b.Status), Created: b.Created, Started: b.Initializing, Ended: b.Stopped, Source: m.Source, Hook: b.Hook.Name, Branch: m.Branch, Commit: m.CommitHash, Message: m.CommitMessage, Author: m.Author,
		BuildCommand: m.BuildCommand, DeployCommand: m.DeployCommand, Root: m.Root, PreviewURL: b.PreviewURL, PullRequest: b.PullRequest.URL}
	if out.Started.IsZero() {
		out.Started = b.Running
	}
	return out
}

// tag is the ID by which the Builds API knows the script. List remembers those it reads, so only a script it did not see takes a request of its own.
func (c *Client) tag(ctx context.Context, accountID, script string) (string, error) {
	known := func() string {
		c.tagging.Lock()
		defer c.tagging.Unlock()
		return c.tags[accountID][script]
	}
	if tag := known(); tag != "" {
		return tag, nil
	}
	if _, err := c.List(ctx, accountID); err != nil {
		return "", err
	}
	if tag := known(); tag != "" {
		return tag, nil
	}
	return "", ErrNoBuilds
}

// builds is the path of what the Builds API has for the script, and of what rest names under it.
func (c *Client) builds(ctx context.Context, accountID, script string, rest ...string) (string, error) {
	tag, err := c.tag(ctx, accountID, script)
	if err != nil {
		return "", err
	}
	return buildsPath(accountID, append([]string{"workers", tag}, rest...)...), nil
}

func buildsPath(accountID string, rest ...string) string {
	path := "accounts/" + url.PathEscape(accountID) + "/builds"
	for _, r := range rest {
		path += "/" + url.PathEscape(r)
	}
	return path
}

// unconnected puts ErrNoBuilds in the place of err when that says there is nothing there.
func unconnected(err error) error {
	if e, ok := session.AsAPIError(err); ok && (e.Status == http.StatusNotFound || slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == noBuild })) {
		return ErrNoBuilds
	}
	return err
}

// Builds returns the page number page, from 1, of the script's builds, the newest first, and whether there are older ones on the next.
func (c *Client) Builds(ctx context.Context, accountID, script string, page int) (list []Build, more bool, err error) {
	path, err := c.builds(ctx, accountID, script, "builds")
	if err != nil {
		return nil, false, err
	}
	var got []apiBuild
	next, err := c.page(ctx, path, page, &got)
	if err != nil {
		return nil, false, unconnected(err)
	}
	for _, b := range got {
		list = append(list, b.build())
	}
	return list, next(len(list)), nil
}

// Build returns the build id.
func (c *Client) Build(ctx context.Context, accountID, id string) (Build, error) {
	var got apiBuild
	if err := c.session.JSON(ctx, http.MethodGet, buildsPath(accountID, "builds", id), nil, nil, &got); err != nil {
		return Build{}, err
	}
	return got.build(), nil
}

// StartBuild builds the newest commit of branch with the settings of production, and deploys it.
func (c *Client) StartBuild(ctx context.Context, accountID, script, branch string) (Build, error) {
	return c.newBuild(ctx, accountID, script, map[string]any{"branch": branch}, "builds")
}

// RetryBuild runs the build id again, as a new one.
func (c *Client) RetryBuild(ctx context.Context, accountID, script, id string) (Build, error) {
	return c.newBuild(ctx, accountID, script, nil, "builds", id, "retry")
}

func (c *Client) newBuild(ctx context.Context, accountID, script string, in any, rest ...string) (Build, error) {
	path, err := c.builds(ctx, accountID, script, rest...)
	if err != nil {
		return Build{}, err
	}
	var got apiBuild
	if err := c.session.JSON(ctx, http.MethodPost, path, nil, in, &got); err != nil {
		return Build{}, err
	}
	return got.build(), nil
}

// CancelBuild stops the build id. What it deployed before that stays.
func (c *Client) CancelBuild(ctx context.Context, accountID, id string) error {
	return c.session.JSON(ctx, http.MethodPut, buildsPath(accountID, "builds", id, "cancel"), nil, nil, nil)
}

// BuildLog is what a build has printed so far.
type BuildLog struct {
	Lines []BuildLine
	// Cut says that Cloudflare left out a part of it.
	Cut bool

	// cursor is where the next lines are asked for.
	cursor string
}

// BuildLine is a line of a build's log.
type BuildLine struct {
	// Time is zero where the log does not tell it.
	Time time.Time
	Text string
}

// UnmarshalJSON reads a line, which the API gives as its time and its text. It does not say which unit the time has, which its size tells.
func (l *BuildLine) UnmarshalJSON(data []byte) error {
	var parts []any
	if err := json.Unmarshal(data, &parts); err != nil {
		return err
	}
	*l = BuildLine{}
	for _, part := range parts {
		switch v := part.(type) {
		case float64:
			if at := int64(v); at > 1e11 {
				l.Time = time.UnixMilli(at)
			} else if at > 0 {
				l.Time = time.Unix(at, 0)
			}
		case string:
			if at, err := time.Parse(time.RFC3339, v); err == nil && l.Time.IsZero() {
				l.Time = at
			} else {
				l.Text += v
			}
		}
	}
	return nil
}

// BuildLog returns the log of the build id. So is what was read of it before, whose lines are not asked for again; a zero one reads all of it.
func (c *Client) BuildLog(ctx context.Context, accountID, id string, so BuildLog) (BuildLog, error) {
	if so.cursor == "" {
		so.Lines = nil
	}
	so.Lines = slices.Clip(so.Lines)
	for {
		var query url.Values
		if so.cursor != "" {
			query = url.Values{"cursor": {so.cursor}}
		}
		var got struct {
			Cursor    string      `json:"cursor"`
			Lines     []BuildLine `json:"lines"`
			Truncated bool        `json:"truncated"`
		}
		if err := c.session.JSON(ctx, http.MethodGet, buildsPath(accountID, "builds", id, "logs"), query, nil, &got); err != nil {
			return BuildLog{}, err
		}
		last := got.Cursor == "" || got.Cursor == so.cursor || len(got.Lines) == 0
		so = BuildLog{Lines: append(so.Lines, got.Lines...), Cut: got.Truncated, cursor: got.Cursor}
		if last {
			return so, nil
		}
	}
}

// BuildConfig is how a script is built from its repository.
type BuildConfig struct {
	// Provider is where the repository is, such as "github" or "gitlab", and Repository its name with its owner's.
	Provider, Repository string
	// Branch is the one whose pushes are built and deployed with Production.
	Branch     string
	Production BuildSettings
	// Previews says that a push to another branch makes or updates a preview, which starts out with the settings Preview.
	Previews bool
	Preview  BuildSettings
}

// BuildSettings are what a build runs, and which changes start one.
type BuildSettings struct {
	// BuildCommand may be empty. Both run in the directory Root of the repository.
	BuildCommand, DeployCommand, Root string
	// Only a change of a file that one of Includes matches and none of Excludes does starts a build.
	Includes, Excludes []string
	// Caching keeps dependencies and what was built for the next build.
	Caching bool
	// Variables are there during a build alone, not when the script runs.
	Variables []BuildVariable
}

// BuildVariable is a variable of the build's environment.
type BuildVariable struct {
	Name string
	// Value is empty for a Secret, which Cloudflare never gives back.
	Value  string
	Secret bool
}

type apiBuildSettings struct {
	BuildCommand  string   `json:"build_command"`
	DeployCommand string   `json:"deploy_command"`
	Root          string   `json:"root_directory"`
	Includes      []string `json:"path_includes"`
	Excludes      []string `json:"path_excludes"`
	Caching       *bool    `json:"build_caching_enabled"`
	Variables     map[string]struct {
		Secret bool    `json:"is_secret"`
		Value  *string `json:"value"`
	} `json:"environment_variables"`
}

func (s apiBuildSettings) settings() BuildSettings {
	out := BuildSettings{BuildCommand: s.BuildCommand, DeployCommand: s.DeployCommand, Root: s.Root, Includes: s.Includes, Excludes: s.Excludes, Caching: or(s.Caching, true)}
	for name, v := range s.Variables {
		out.Variables = append(out.Variables, BuildVariable{Name: name, Value: or(v.Value, ""), Secret: v.Secret})
	}
	slices.SortFunc(out.Variables, func(a, b BuildVariable) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// BuildConfig returns how the script is built, or ErrNoBuilds while no repository is connected to it, which is done in Cloudflare's dashboard.
func (c *Client) BuildConfig(ctx context.Context, accountID, script string) (BuildConfig, error) {
	path, err := c.builds(ctx, accountID, script)
	if err != nil {
		return BuildConfig{}, err
	}
	var got struct {
		Repository *struct {
			Branch   string `json:"branch"`
			Provider string `json:"provider_type"`
			Owner    string `json:"provider_account_name"`
			Name     string `json:"repo_name"`
		} `json:"git_repository"`
		Production apiBuildSettings `json:"production_settings"`
		Previews   bool             `json:"previews_enabled"`
		Preview    apiBuildSettings `json:"previews_base_config"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, path, nil, nil, &got); err != nil {
		return BuildConfig{}, unconnected(err)
	}
	if got.Repository == nil {
		return BuildConfig{}, ErrNoBuilds
	}
	r := got.Repository
	return BuildConfig{Provider: r.Provider, Repository: strings.Trim(r.Owner+"/"+r.Name, "/"), Branch: r.Branch, Production: got.Production.settings(), Previews: got.Previews, Preview: got.Preview.settings()}, nil
}

// SetBuildConfig changes what now has other than was, and leaves the rest as it is, whatever it has become since. The repository and the variables are not among what it changes. The settings of Preview are for the previews to come.
func (c *Client) SetBuildConfig(ctx context.Context, accountID, script string, was, now BuildConfig) error {
	in := map[string]any{}
	if now.Branch != was.Branch {
		in["git_repository"] = map[string]any{"branch": now.Branch}
	}
	if now.Previews != was.Previews {
		in["previews_enabled"] = now.Previews
	}
	for key, of := range map[string][2]BuildSettings{production: {was.Production, now.Production}, previews: {was.Preview, now.Preview}} {
		if change := of[1].since(of[0]); len(change) > 0 {
			in[key] = change
		}
	}
	if len(in) == 0 {
		return nil
	}
	return c.configure(ctx, accountID, script, in)
}

// The API's names of the two sets of settings.
const (
	production = "production_settings"
	previews   = "previews_base_config"
)

// since is what s has other than was, but for the variables, in the API's words.
func (s BuildSettings) since(was BuildSettings) map[string]any {
	change := map[string]any{}
	for key, of := range map[string][2]string{"build_command": {was.BuildCommand, s.BuildCommand}, "deploy_command": {was.DeployCommand, s.DeployCommand}, "root_directory": {was.Root, s.Root}} {
		if of[0] != of[1] {
			change[key] = of[1]
		}
	}
	for key, of := range map[string][2][]string{"path_includes": {was.Includes, s.Includes}, "path_excludes": {was.Excludes, s.Excludes}} {
		if !sameSet(of[0], of[1]) {
			change[key] = append([]string{}, of[1]...)
		}
	}
	if s.Caching != was.Caching {
		change["build_caching_enabled"] = s.Caching
	}
	return change
}

// sameSet reports whether a and b have the same in whatever order.
func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

func (c *Client) configure(ctx context.Context, accountID, script string, in map[string]any) error {
	path, err := c.builds(ctx, accountID, script)
	if err != nil {
		return err
	}
	return unconnected(c.session.JSON(ctx, http.MethodPatch, path, nil, in, nil))
}

// ErrVariableExists is AddBuildVariable's answer for a name that is taken.
var ErrVariableExists = errors.New("a build variable with this name already exists")

// AddBuildVariable is SetBuildVariable for a new variable. It fails with ErrVariableExists rather than replace one.
func (c *Client) AddBuildVariable(ctx context.Context, accountID, script string, preview bool, v BuildVariable) error {
	now, err := c.BuildConfig(ctx, accountID, script)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(now.of(preview).Variables, func(had BuildVariable) bool { return had.Name == v.Name }) {
		return ErrVariableExists
	}
	return c.SetBuildVariable(ctx, accountID, script, preview, v)
}

// of is the settings of production, or those of new previews with preview.
func (b BuildConfig) of(preview bool) BuildSettings {
	if preview {
		return b.Preview
	}
	return b.Production
}

// SetBuildVariable adds v to the builds of production, or of the previews to come with preview, or takes the place of the one with its name.
func (c *Client) SetBuildVariable(ctx context.Context, accountID, script string, preview bool, v BuildVariable) error {
	return c.setBuildVariable(ctx, accountID, script, preview, v.Name, map[string]any{"value": v.Value, "is_secret": v.Secret})
}

// DeleteBuildVariable removes the variable name from the builds of production, or of the previews to come with preview.
func (c *Client) DeleteBuildVariable(ctx context.Context, accountID, script string, preview bool, name string) error {
	return c.setBuildVariable(ctx, accountID, script, preview, name, nil)
}

func (c *Client) setBuildVariable(ctx context.Context, accountID, script string, preview bool, name string, value any) error {
	key := production
	if preview {
		key = previews
	}
	return c.configure(ctx, accountID, script, map[string]any{key: map[string]any{"environment_variables": map[string]any{name: value}}})
}
