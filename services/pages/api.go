// Package pages shows and runs an account's Cloudflare Pages projects: their deployments with build logs, custom domains, variables, build settings and what their Functions run with. Client is for a program's own use, View for an app's screen.
package pages

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfpages "github.com/cloudflare/cloudflare-go/v7/pages"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Environment is what a deployment serves and a variable belongs to.
type Environment string

const (
	Production Environment = "production"
	Preview    Environment = "preview"
)

// State is where a deployment is.
type State string

const (
	// Queued waits for a builder.
	Queued State = "queued"
	// Building runs one of its stages.
	Building State = "building"
	// Deployed finished and is served at its URL.
	Deployed State = "deployed"
	Failed   State = "failed"
	Canceled State = "canceled"
	// Skipped was never built, for Deployment.SkipReason.
	Skipped State = "skipped"
)

// Finished reports whether a deployment in this state changes no more by itself.
func (s State) Finished() bool { return s != Queued && s != Building }

// Project is a Pages project.
type Project struct {
	ID, Name string
	// Subdomain is the project's own host, such as "acme-docs.pages.dev".
	Subdomain string
	// Domains are its hosts: Subdomain and the custom ones.
	Domains []string
	Created time.Time
	// ProductionBranch is the branch whose deployments are Production.
	ProductionBranch string
	// Source is the repository Cloudflare builds, nil for a project that takes uploads.
	Source *Source
	Build  BuildSettings
	// Latest is the newest deployment, and Live the one production serves; nil while there is none.
	Latest, Live *Deployment
	// Configs hold the settings of Production and Preview.
	Configs map[Environment]Config
}

// CustomDomain is the first of the project's domains that is not Subdomain, empty when it has none.
func (p Project) CustomDomain() string {
	for _, d := range p.Domains {
		if d != p.Subdomain {
			return d
		}
	}
	return ""
}

// Source is a Git repository.
type Source struct {
	// Provider is "github" or "gitlab".
	Provider    string
	Owner, Repo string
	Git         GitSettings
}

// GitSettings are which pushes to a Source are deployed by themselves. The rules for branches and paths are names that may start or end with *, which stands for anything, slashes too. Exclusions come first, and what no rule includes is skipped.
type GitSettings struct {
	// Production deploys pushes to the production branch.
	Production bool
	// Previews says which other branches are deployed, and BranchIncludes and BranchExcludes which those are for SomePreviews.
	Previews                       PreviewSetting
	BranchIncludes, BranchExcludes []string
	// PathIncludes and PathExcludes say which files a push has to change one of, to whatever branch.
	PathIncludes, PathExcludes []string
	// Comments has Cloudflare tell of the deployments of a pull request in a comment there.
	Comments bool
}

// PreviewSetting is which branches have previews.
type PreviewSetting string

const (
	AllPreviews  PreviewSetting = "all"
	NoPreviews   PreviewSetting = "none"
	SomePreviews PreviewSetting = "custom"
)

// BuildSettings are how Cloudflare builds a project of a Git repository.
type BuildSettings struct {
	// Command builds the site, empty when its files are served as they are.
	Command string
	// Output is the directory the command leaves the site in, and Root the one it runs in, empty for the repository's own.
	Output, Root string
	// Cache keeps dependencies and build output between builds.
	Cache bool
}

// Config is what an environment's builds and Functions run with.
type Config struct {
	// Variables are by name.
	Variables []Variable
	// Bindings are by name.
	Bindings []Binding
	Runtime  Runtime
	// FromFile is whether a Wrangler file in the repository sets the environment. The file then owns all of it, and only secrets are changed outside it.
	FromFile bool
}

// Variable is an environment variable of builds and Functions.
type Variable struct {
	Name string
	// Value is empty for a secret that was read: Cloudflare never gives secrets back.
	Value  string
	Secret bool
}

// Deployment is one version of a project.
type Deployment struct {
	// ShortID is the start of ID, which begins the deployment's host.
	ID, ShortID string
	Environment Environment
	State       State
	// SkipReason is why a Skipped deployment was not built, such as "path_config".
	SkipReason string
	URL        string
	// Aliases are more URLs that reach it, as its branch's.
	Aliases []string
	Branch  string
	// Commit is the commit's hash, and Message what it says.
	Commit, Message string
	// Trigger is "github:push", "ad_hoc" or "deploy_hook".
	Trigger string
	Created time.Time
	Stages  []Stage
	// NoFunctions is set when Cloudflare says that the deployment has files alone, so that Tail would stay silent.
	NoFunctions bool
}

// Stage is a step of a deployment.
type Stage struct {
	// Name is "queued", "initialize", "clone_repo", "build" or "deploy".
	Name string
	// Status is "success", "idle", "active", "failure", "canceled" or "skipped".
	Status string
	// Started and Ended are zero until they happen.
	Started, Ended time.Time
}

// DeploymentPage is a part of a project's deployments, newest first.
type DeploymentPage struct {
	Deployments []Deployment
	// More is whether a later page has some.
	More bool
}

// Log is what a deployment's build printed.
type Log struct {
	Lines []LogLine
	// Total counts the lines Cloudflare has, which is more than Lines when it gave only some.
	Total int
}

// LogLine is a line of a Log. Text may hold a terminal's escape sequences.
type LogLine struct {
	Time time.Time
	Text string
}

// Domain is a custom domain of a project.
type Domain struct {
	ID, Name string
	// Status is "initializing", "pending", "active", "deactivated", "blocked" or "error".
	Status string
	// TXTName and TXTValue are a DNS record that proves who owns the domain, when Cloudflare asks for one.
	TXTName, TXTValue string
	// Problem is why Cloudflare could not validate the domain, in its words.
	Problem string
	Created time.Time
}

var (
	// ErrVariableExists is AddVariable's for a name that a variable or a binding has.
	ErrVariableExists = errors.New("a variable or a binding with this name exists already")
	// ErrEmptySecret refuses to replace a secret by nothing, which is what a secret read from Cloudflare holds.
	ErrEmptySecret = errors.New("a secret needs a value")
	// ErrNoSource is SetGit's for a project that takes uploads.
	ErrNoSource = errors.New("the project has no repository")
)

// Client reads and changes the Pages projects of accounts.
type Client struct {
	// Dial opens the socket of a tail. NewClient's connects with the session's HTTP client; a test puts a fake here.
	Dial Dialer

	upkeep   socket.Upkeep
	session  *session.Session
	projects *cfpages.ProjectService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{Dial: socket.Dialer(s.HTTPClient()), upkeep: socket.Usual, session: s, projects: cfpages.NewProjectService(s.Options()...)}
}

func deploymentOf(d *cfpages.Deployment) Deployment {
	out := Deployment{ID: d.ID, ShortID: d.ShortID, Environment: Environment(d.Environment), SkipReason: string(d.SkipReason), URL: d.URL, Aliases: d.Aliases,
		Branch: d.DeploymentTrigger.Metadata.Branch, Commit: d.DeploymentTrigger.Metadata.CommitHash, Message: d.DeploymentTrigger.Metadata.CommitMessage,
		Trigger: string(d.DeploymentTrigger.Type), Created: d.CreatedOn, State: stateOf(d),
		// A null or an absent answer says nothing.
		NoFunctions: d.JSON.UsesFunctions.Raw() == "false"}
	for _, s := range d.Stages {
		out.Stages = append(out.Stages, Stage{Name: string(s.Name), Status: string(s.Status), Started: s.StartedOn, Ended: s.EndedOn})
	}
	return out
}

// stateOf reads the state off the latest stage: a stage that succeeded ends the deployment only when it is the last one.
func stateOf(d *cfpages.Deployment) State {
	if d.IsSkipped {
		return Skipped
	}
	stage := d.LatestStage
	switch stage.Status {
	case cfpages.StageStatusFailure:
		return Failed
	case cfpages.StageStatusCanceled:
		return Canceled
	case cfpages.StageStatusSkipped:
		return Skipped
	case cfpages.StageStatusSuccess:
		if stage.Name == cfpages.StageNameDeploy {
			return Deployed
		}
	}
	if stage.Name == cfpages.StageNameQueued || stage.Name == "" {
		return Queued
	}
	return Building
}

func projectOf(p *cfpages.Project) Project {
	out := Project{ID: p.ID, Name: p.Name, Subdomain: p.Subdomain, Domains: p.Domains, Created: p.CreatedOn, ProductionBranch: p.ProductionBranch,
		Build:   BuildSettings{Command: p.BuildConfig.BuildCommand, Output: p.BuildConfig.DestinationDir, Root: p.BuildConfig.RootDir, Cache: p.BuildConfig.BuildCaching},
		Configs: map[Environment]Config{}}
	if p.Source.Type != "" {
		out.Source = &Source{Provider: string(p.Source.Type), Owner: p.Source.Config.Owner, Repo: p.Source.Config.RepoName, Git: gitOf(&p.Source.Config)}
		out.ProductionBranch = cmp.Or(out.ProductionBranch, p.Source.Config.ProductionBranch)
	}
	if p.LatestDeployment.ID != "" {
		d := deploymentOf(&p.LatestDeployment)
		out.Latest = &d
	}
	if p.CanonicalDeployment.ID != "" {
		d := deploymentOf(&p.CanonicalDeployment)
		out.Live = &d
	}
	production, preview := Config{FromFile: p.DeploymentConfigs.Production.WranglerConfigHash != ""}, Config{FromFile: p.DeploymentConfigs.Preview.WranglerConfigHash != ""}
	for name, v := range p.DeploymentConfigs.Production.EnvVars {
		production.add(name, string(v.Type), v.Value)
	}
	for name, v := range p.DeploymentConfigs.Preview.EnvVars {
		preview.add(name, string(v.Type), v.Value)
	}
	for env, c := range map[Environment]Config{Production: production, Preview: preview} {
		raw := p.DeploymentConfigs.Production.JSON.RawJSON()
		if env == Preview {
			raw = p.DeploymentConfigs.Preview.JSON.RawJSON()
		}
		var now envConfig
		_ = segjson.Unmarshal([]byte(raw), &now)
		c.Bindings, c.Runtime = now.bindings(), now.runtime()
		slices.SortFunc(c.Variables, func(a, b Variable) int { return strings.Compare(a.Name, b.Name) })
		out.Configs[env] = c
	}
	return out
}

func gitOf(c *cfpages.ProjectSourceConfig) GitSettings {
	g := GitSettings{Production: c.ProductionDeploymentsEnabled, Previews: cmp.Or(PreviewSetting(c.PreviewDeploymentSetting), AllPreviews), BranchIncludes: c.PreviewBranchIncludes, BranchExcludes: c.PreviewBranchExcludes,
		PathIncludes: c.PathIncludes, PathExcludes: c.PathExcludes, Comments: c.PrCommentsEnabled}
	if f := c.JSON.DeploymentsEnabled; !f.IsMissing() && !f.IsNull() && !c.DeploymentsEnabled {
		// The older setting, which turns off both.
		g.Production, g.Previews = false, NoPreviews
	}
	return g
}

// add keeps no value of a secret, whatever stands for it in the answer.
func (c *Config) add(name, kind, value string) {
	v := Variable{Name: name, Value: value, Secret: kind == "secret_text"}
	if v.Secret {
		v.Value = ""
	}
	c.Variables = append(c.Variables, v)
}

// projectsPerPage is the most Cloudflare lists at once.
const projectsPerPage = 10

type stageJSON struct {
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	StartedOn time.Time `json:"started_on"`
	EndedOn   time.Time `json:"ended_on"`
}

type deploymentJSON struct {
	ID            string    `json:"id"`
	ShortID       string    `json:"short_id"`
	Environment   string    `json:"environment"`
	SkipReason    string    `json:"skip_reason"`
	URL           string    `json:"url"`
	Aliases       []string  `json:"aliases"`
	IsSkipped     bool      `json:"is_skipped"`
	UsesFunctions *bool     `json:"uses_functions"`
	CreatedOn     time.Time `json:"created_on"`
	Trigger       struct {
		Type     string `json:"type"`
		Metadata struct {
			Branch        string `json:"branch"`
			CommitHash    string `json:"commit_hash"`
			CommitMessage string `json:"commit_message"`
		} `json:"metadata"`
	} `json:"deployment_trigger"`
	LatestStage stageJSON   `json:"latest_stage"`
	Stages      []stageJSON `json:"stages"`
}

func (d *deploymentJSON) state() State {
	if d.IsSkipped {
		return Skipped
	}
	switch d.LatestStage.Status {
	case string(cfpages.StageStatusFailure):
		return Failed
	case string(cfpages.StageStatusCanceled):
		return Canceled
	case string(cfpages.StageStatusSkipped):
		return Skipped
	case string(cfpages.StageStatusSuccess):
		if d.LatestStage.Name == string(cfpages.StageNameDeploy) {
			return Deployed
		}
	}
	if d.LatestStage.Name == string(cfpages.StageNameQueued) || d.LatestStage.Name == "" {
		return Queued
	}
	return Building
}

func (d *deploymentJSON) deployment() Deployment {
	out := Deployment{
		ID: d.ID, ShortID: d.ShortID, Environment: Environment(d.Environment), SkipReason: d.SkipReason, URL: d.URL, Aliases: d.Aliases,
		Branch: d.Trigger.Metadata.Branch, Commit: d.Trigger.Metadata.CommitHash, Message: d.Trigger.Metadata.CommitMessage,
		Trigger: d.Trigger.Type, Created: d.CreatedOn, State: d.state(),
		NoFunctions: d.UsesFunctions != nil && !*d.UsesFunctions,
	}
	if len(d.Stages) > 0 {
		out.Stages = make([]Stage, len(d.Stages))
		for i := range d.Stages {
			s := &d.Stages[i]
			out.Stages[i] = Stage{Name: s.Name, Status: s.Status, Started: s.StartedOn, Ended: s.EndedOn}
		}
	}
	return out
}

type wireBinding struct {
	NamespaceID   string `json:"namespace_id"`
	ID            string `json:"id"`
	Name          string `json:"name"`
	Service       string `json:"service"`
	IndexName     string `json:"index_name"`
	Dataset       string `json:"dataset"`
	ProjectID     string `json:"project_id"`
	CertificateID string `json:"certificate_id"`
	Jurisdiction  string `json:"jurisdiction"`
	Entrypoint    string `json:"entrypoint"`
	Environment   string `json:"environment"`
}

type envConfigJSON struct {
	WranglerConfigHash string `json:"wrangler_config_hash"`
	EnvVars            map[string]struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	} `json:"env_vars"`
	CompatibilityDate  string   `json:"compatibility_date"`
	AlwaysUseLatest    bool     `json:"always_use_latest_compatibility_date"`
	CompatibilityFlags []string `json:"compatibility_flags"`
	FailOpen           bool     `json:"fail_open"`
	Limits             struct {
		CPU float64 `json:"cpu_ms"`
	} `json:"limits"`
	Placement struct {
		Mode string `json:"mode"`
	} `json:"placement"`
	KVNamespaces    map[string]wireBinding `json:"kv_namespaces"`
	D1Databases     map[string]wireBinding `json:"d1_databases"`
	R2Buckets       map[string]wireBinding `json:"r2_buckets"`
	QueueProducers  map[string]wireBinding `json:"queue_producers"`
	Services        map[string]wireBinding `json:"services"`
	DurableObjects  map[string]wireBinding `json:"durable_object_namespaces"`
	Vectorize       map[string]wireBinding `json:"vectorize_bindings"`
	Hyperdrive      map[string]wireBinding `json:"hyperdrive_bindings"`
	AnalyticsEngine map[string]wireBinding `json:"analytics_engine_datasets"`
	AIBindings      map[string]wireBinding `json:"ai_bindings"`
	Browsers        map[string]wireBinding `json:"browsers"`
	Certificates    map[string]wireBinding `json:"mtls_certificates"`
}

func (e *envConfigJSON) config() Config {
	c := Config{FromFile: e.WranglerConfigHash != ""}
	if len(e.EnvVars) > 0 {
		c.Variables = make([]Variable, 0, len(e.EnvVars))
		for name, v := range e.EnvVars {
			c.add(name, v.Type, v.Value)
		}
		if len(c.Variables) > 1 {
			slices.SortFunc(c.Variables, func(a, b Variable) int { return strings.Compare(a.Name, b.Name) })
		}
	}
	n := len(e.KVNamespaces) + len(e.D1Databases) + len(e.R2Buckets) + len(e.QueueProducers) +
		len(e.Services) + len(e.DurableObjects) + len(e.Vectorize) + len(e.Hyperdrive) +
		len(e.AnalyticsEngine) + len(e.AIBindings) + len(e.Browsers) + len(e.Certificates)
	if n > 0 {
		list := make([]Binding, 0, n)
		addMap := func(kind BindingKind, m map[string]wireBinding, target func(wireBinding) string) {
			for name, wb := range m {
				b := Binding{Name: name, Kind: kind, Target: target(wb)}
				switch kind {
				case R2Bucket:
					b.Jurisdiction = wb.Jurisdiction
				case Service:
					b.Entrypoint, b.Environment = wb.Entrypoint, wb.Environment
				}
				list = append(list, b)
			}
		}
		addMap(KVNamespace, e.KVNamespaces, func(w wireBinding) string { return w.NamespaceID })
		addMap(D1Database, e.D1Databases, func(w wireBinding) string { return w.ID })
		addMap(R2Bucket, e.R2Buckets, func(w wireBinding) string { return w.Name })
		addMap(Queue, e.QueueProducers, func(w wireBinding) string { return w.Name })
		addMap(Service, e.Services, func(w wireBinding) string { return w.Service })
		addMap(DurableObject, e.DurableObjects, func(w wireBinding) string { return w.NamespaceID })
		addMap(VectorizeIndex, e.Vectorize, func(w wireBinding) string { return w.IndexName })
		addMap(Hyperdrive, e.Hyperdrive, func(w wireBinding) string { return w.ID })
		addMap(AnalyticsEngine, e.AnalyticsEngine, func(w wireBinding) string { return w.Dataset })
		addMap(AI, e.AIBindings, func(w wireBinding) string { return w.ProjectID })
		addMap(Browser, e.Browsers, func(wireBinding) string { return "" })
		addMap(Certificate, e.Certificates, func(w wireBinding) string { return w.CertificateID })
		if len(list) > 1 {
			slices.SortFunc(list, func(a, b Binding) int {
				return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(string(a.Kind), string(b.Kind)))
			})
		}
		c.Bindings = list
	}
	compatDate, _, _ := strings.Cut(e.CompatibilityDate, "T")
	c.Runtime = Runtime{
		CompatibilityDate:  compatDate,
		LatestDate:         e.AlwaysUseLatest,
		CompatibilityFlags: e.CompatibilityFlags,
		Placement:          e.Placement.Mode,
		CPULimit:           time.Duration(e.Limits.CPU * float64(time.Millisecond)),
		FailOpen:           e.FailOpen,
	}
	return c
}

type projectJSON struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Subdomain        string    `json:"subdomain"`
	Domains          []string  `json:"domains"`
	CreatedOn        time.Time `json:"created_on"`
	ProductionBranch string    `json:"production_branch"`
	BuildConfig      struct {
		BuildCommand   string `json:"build_command"`
		DestinationDir string `json:"destination_dir"`
		RootDir        string `json:"root_dir"`
		BuildCaching   bool   `json:"build_caching"`
	} `json:"build_config"`
	Source struct {
		Type   string `json:"type"`
		Config struct {
			Owner                        string   `json:"owner"`
			RepoName                     string   `json:"repo_name"`
			ProductionBranch             string   `json:"production_branch"`
			ProductionDeploymentsEnabled bool     `json:"production_deployments_enabled"`
			PreviewDeploymentSetting     string   `json:"preview_deployment_setting"`
			PreviewBranchIncludes        []string `json:"preview_branch_includes"`
			PreviewBranchExcludes        []string `json:"preview_branch_excludes"`
			PathIncludes                 []string `json:"path_includes"`
			PathExcludes                 []string `json:"path_excludes"`
			PrCommentsEnabled            bool     `json:"pr_comments_enabled"`
			DeploymentsEnabled           *bool    `json:"deployments_enabled"`
		} `json:"config"`
	} `json:"source"`
	LatestDeployment    deploymentJSON `json:"latest_deployment"`
	CanonicalDeployment deploymentJSON `json:"canonical_deployment"`
	DeploymentConfigs   struct {
		Production envConfigJSON `json:"production"`
		Preview    envConfigJSON `json:"preview"`
	} `json:"deployment_configs"`
}

func (p *projectJSON) project() Project {
	out := Project{
		ID: p.ID, Name: p.Name, Subdomain: p.Subdomain, Domains: p.Domains, Created: p.CreatedOn, ProductionBranch: p.ProductionBranch,
		Build: BuildSettings{Command: p.BuildConfig.BuildCommand, Output: p.BuildConfig.DestinationDir, Root: p.BuildConfig.RootDir, Cache: p.BuildConfig.BuildCaching},
		Configs: map[Environment]Config{
			Production: p.DeploymentConfigs.Production.config(),
			Preview:    p.DeploymentConfigs.Preview.config(),
		},
	}
	if p.Source.Type != "" {
		sc := &p.Source.Config
		g := GitSettings{
			Production: sc.ProductionDeploymentsEnabled, Previews: cmp.Or(PreviewSetting(sc.PreviewDeploymentSetting), AllPreviews),
			BranchIncludes: sc.PreviewBranchIncludes, BranchExcludes: sc.PreviewBranchExcludes,
			PathIncludes: sc.PathIncludes, PathExcludes: sc.PathExcludes, Comments: sc.PrCommentsEnabled,
		}
		if sc.DeploymentsEnabled != nil && !*sc.DeploymentsEnabled {
			g.Production, g.Previews = false, NoPreviews
		}
		out.Source = &Source{Provider: p.Source.Type, Owner: sc.Owner, Repo: sc.RepoName, Git: g}
		out.ProductionBranch = cmp.Or(out.ProductionBranch, sc.ProductionBranch)
	}
	if p.LatestDeployment.ID != "" {
		d := p.LatestDeployment.deployment()
		out.Latest = &d
	}
	if p.CanonicalDeployment.ID != "" {
		d := p.CanonicalDeployment.deployment()
		out.Live = &d
	}
	return out
}

// Projects returns every project of the account, by name.
func (c *Client) Projects(ctx context.Context, accountID string) ([]Project, error) {
	list, listed := []Project{}, map[string]struct{}{}
	// The SDK's own pager drops ctx after the first page.
	for page := int64(1); ; page++ {
		var got struct {
			sdk.Status
			Result []projectJSON `json:"result"`
		}
		var resp *http.Response
		if _, err := c.projects.List(ctx, cfpages.ProjectListParams{AccountID: sdk.String(accountID), Page: sdk.Int(page), PerPage: sdk.Int(int64(projectsPerPage))}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &got); err != nil {
			return nil, err
		}
		before := len(list)
		if len(got.Result) > 0 {
			list = slices.Grow(list, len(got.Result))
		}
		for i := range got.Result {
			name := got.Result[i].Name
			if _, ok := listed[name]; !ok {
				listed[name] = struct{}{}
				list = append(list, got.Result[i].project())
			}
		}
		// A page with nothing new is one that came before, and would come for ever.
		if len(got.Result) < projectsPerPage || len(list) == before {
			break
		}
	}
	slices.SortFunc(list, func(a, b Project) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// Project returns the project called name.
func (c *Client) Project(ctx context.Context, accountID, name string) (Project, error) {
	p, err := c.projects.Get(ctx, name, cfpages.ProjectGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Project{}, err
	}
	return projectOf(p), nil
}

// DeleteProject removes the project with all its deployments. One that is not there counts as deleted.
func (c *Client) DeleteProject(ctx context.Context, accountID, name string) error {
	_, err := c.projects.Delete(ctx, name, cfpages.ProjectDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// PurgeBuildCache has the next build start without what earlier ones kept.
func (c *Client) PurgeBuildCache(ctx context.Context, accountID, name string) error {
	_, err := c.projects.PurgeBuildCache(ctx, name, cfpages.ProjectPurgeBuildCacheParams{AccountID: sdk.String(accountID)})
	return err
}

func projectPath(accountID, name string) string {
	return "accounts/" + url.PathEscape(accountID) + "/pages/projects/" + url.PathEscape(name)
}

// SetBuild changes how the project is built, from its next deployment on.
func (c *Client) SetBuild(ctx context.Context, accountID, name string, b BuildSettings) error {
	// The build config is one object, and Cloudflare does not say whether a field left out of it stays: those this package does not know, such as the analytics token, go back as they came.
	var now struct {
		Build map[string]any `json:"build_config"`
	}
	path := projectPath(accountID, name)
	if err := c.session.JSON(ctx, http.MethodGet, path, nil, nil, &now); err != nil {
		return err
	}
	build := map[string]any{}
	maps.Copy(build, now.Build)
	maps.DeleteFunc(build, func(_ string, v any) bool { return v == nil })
	build["build_command"], build["destination_dir"], build["root_dir"], build["build_caching"] = b.Command, b.Output, b.Root, b.Cache
	return c.session.JSON(ctx, http.MethodPatch, path, nil, map[string]any{"build_config": build}, nil)
}

// gitSource is a project's source as Cloudflare has it.
type gitSource struct {
	Type   string         `json:"type"`
	Config map[string]any `json:"config"`
}

// source returns the project's source to change and send back, nil for a project without one. It goes back whole: Cloudflare does not say whether a field left out of it stays.
func (c *Client) source(ctx context.Context, path string) (*gitSource, error) {
	var now struct {
		Source *gitSource `json:"source"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, path, nil, nil, &now); err != nil || now.Source == nil || now.Source.Type == "" {
		return nil, err
	}
	config := map[string]any{}
	maps.Copy(config, now.Source.Config)
	maps.DeleteFunc(config, func(_ string, v any) bool { return v == nil })
	now.Source.Config = config
	return now.Source, nil
}

// SetGit changes which pushes to the project's Source are deployed, from the next push on, or returns ErrNoSource.
func (c *Client) SetGit(ctx context.Context, accountID, name string, g GitSettings) error {
	path := projectPath(accountID, name)
	source, err := c.source(ctx, path)
	if err != nil {
		return err
	}
	if source == nil {
		return ErrNoSource
	}
	config := source.Config
	if _, ok := config["deployments_enabled"]; ok {
		// Off, it would keep the two others from working.
		config["deployments_enabled"] = g.Production || g.Previews != NoPreviews
	}
	config["production_deployments_enabled"], config["preview_deployment_setting"], config["pr_comments_enabled"] = g.Production, g.Previews, g.Comments
	for key, rules := range map[string][]string{"preview_branch_includes": g.BranchIncludes, "preview_branch_excludes": g.BranchExcludes, "path_includes": g.PathIncludes, "path_excludes": g.PathExcludes} {
		// Without a list everything is included, where an empty one may include nothing: one that was never set stays so.
		if _, ok := config[key]; ok || len(rules) > 0 {
			config[key] = append([]string{}, rules...)
		}
	}
	return c.session.JSON(ctx, http.MethodPatch, path, nil, map[string]any{"source": source}, nil)
}

// SetProductionBranch has the deployments of branch be Production, from the next one on. What production serves stays until then.
func (c *Client) SetProductionBranch(ctx context.Context, accountID, name, branch string) error {
	path := projectPath(accountID, name)
	source, err := c.source(ctx, path)
	if err != nil {
		return err
	}
	change := map[string]any{"production_branch": branch}
	if source != nil {
		// The source names the branch too.
		source.Config["production_branch"] = branch
		change["source"] = source
	}
	return c.session.JSON(ctx, http.MethodPatch, path, nil, change, nil)
}

// AddVariable adds v to env, or returns ErrVariableExists.
func (c *Client) AddVariable(ctx context.Context, accountID, project string, env Environment, v Variable) error {
	return c.changeVariable(ctx, accountID, project, env, v.Name, &v, true)
}

// SetVariable adds v to env, or replaces the one of its name. A secret needs its whole value again: there is no reading it back, and an empty one returns ErrEmptySecret.
func (c *Client) SetVariable(ctx context.Context, accountID, project string, env Environment, v Variable) error {
	return c.changeVariable(ctx, accountID, project, env, v.Name, &v, false)
}

// DeleteVariable removes the variable name from env.
func (c *Client) DeleteVariable(ctx context.Context, accountID, project string, env Environment, name string) error {
	return c.changeVariable(ctx, accountID, project, env, name, nil, false)
}

// changeVariable sends the one variable that changes.
func (c *Client) changeVariable(ctx context.Context, accountID, project string, env Environment, name string, v *Variable, adding bool) error {
	var change any
	if v != nil {
		if v.Secret && v.Value == "" {
			return ErrEmptySecret
		}
		kind := "plain_text"
		if v.Secret {
			kind = "secret_text"
		}
		change = map[string]string{"type": kind, "value": v.Value}
	}
	now, err := c.config(ctx, accountID, project, env)
	if err != nil {
		return err
	}
	if adding && len(now.kinds(name)) > 0 {
		return ErrVariableExists
	}
	config := map[string]any{variablesKey: map[string]any{name: change}}
	if hash := now.text(hashKey); hash != "" {
		// Wrangler sends the hash of the project's file back with each such change, so the environment stays the file's.
		config[hashKey] = hash
	}
	_, err = c.patch(ctx, accountID, project, env, config)
	return err
}

// deploymentsPerPage is Cloudflare's own page size.
const deploymentsPerPage = 25

// Deployments returns a page of the project's deployments, the first being 1. An empty env takes both environments.
func (c *Client) Deployments(ctx context.Context, accountID, project string, env Environment, page int) (DeploymentPage, error) {
	params := cfpages.ProjectDeploymentListParams{AccountID: sdk.String(accountID), Page: sdk.Int(int64(max(page, 1))), PerPage: sdk.Int(int64(deploymentsPerPage))}
	if env != "" {
		params.Env.Value, params.Env.Present = cfpages.ProjectDeploymentListParamsEnv(env), true
	}
	var got struct {
		sdk.Status
		Result []deploymentJSON `json:"result"`
	}
	var resp *http.Response
	if _, err := c.projects.Deployments.List(ctx, project, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return DeploymentPage{}, err
	}
	if err := session.Read(resp, &got); err != nil {
		return DeploymentPage{}, err
	}
	out := DeploymentPage{Deployments: make([]Deployment, len(got.Result)), More: len(got.Result) >= deploymentsPerPage}
	for i := range got.Result {
		out.Deployments[i] = got.Result[i].deployment()
	}
	return out, nil
}

// Deployment returns the deployment id.
func (c *Client) Deployment(ctx context.Context, accountID, project, id string) (Deployment, error) {
	d, err := c.projects.Deployments.Get(ctx, project, id, cfpages.ProjectDeploymentGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Deployment{}, err
	}
	return deploymentOf(d), nil
}

// Deploy builds the head of branch, the production branch when empty. The project needs a Source.
func (c *Client) Deploy(ctx context.Context, accountID, project, branch string) (Deployment, error) {
	params := cfpages.ProjectDeploymentNewParams{AccountID: sdk.String(accountID)}
	if branch != "" {
		params.Branch = sdk.String(branch)
	}
	d, err := c.projects.Deployments.New(ctx, project, params, session.Once())
	if err != nil {
		return Deployment{}, err
	}
	return deploymentOf(d), nil
}

// Retry builds the commit of the deployment id again, as a new deployment.
func (c *Client) Retry(ctx context.Context, accountID, project, id string) (Deployment, error) {
	d, err := c.projects.Deployments.Retry(ctx, project, id, cfpages.ProjectDeploymentRetryParams{AccountID: sdk.String(accountID)}, session.Once())
	if err != nil {
		return Deployment{}, err
	}
	return deploymentOf(d), nil
}

// Rollback has production serve the deployment id, which must be a Production one that is Deployed.
func (c *Client) Rollback(ctx context.Context, accountID, project, id string) error {
	_, err := c.projects.Deployments.Rollback(ctx, project, id, cfpages.ProjectDeploymentRollbackParams{AccountID: sdk.String(accountID)}, session.Once())
	return err
}

// DeleteDeployment removes the deployment id. Cloudflare never deletes the live one, and a preview that an alias reaches only with force. One that is not there counts as deleted.
func (c *Client) DeleteDeployment(ctx context.Context, accountID, project, id string, force bool) error {
	params := cfpages.ProjectDeploymentDeleteParams{AccountID: sdk.String(accountID)}
	if force {
		params.Force = sdk.Bool(true)
	}
	_, err := c.projects.Deployments.Delete(ctx, project, id, params)
	return session.Gone(err)
}

// Log returns what the build of the deployment id has printed so far.
func (c *Client) Log(ctx context.Context, accountID, project, id string) (Log, error) {
	var got struct {
		sdk.Status
		Result struct {
			Total int64 `json:"total"`
			Data  []struct {
				Ts   string `json:"ts"`
				Line string `json:"line"`
			} `json:"data"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.projects.Deployments.History.Logs.Get(ctx, project, id, cfpages.ProjectDeploymentHistoryLogGetParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return Log{}, err
	}
	if err := session.Read(resp, &got); err != nil {
		return Log{}, err
	}
	out := Log{Total: max(int(got.Result.Total), len(got.Result.Data))}
	if len(got.Result.Data) > 0 {
		out.Lines = make([]LogLine, len(got.Result.Data))
		for i, l := range got.Result.Data {
			at, _ := time.Parse(time.RFC3339, l.Ts)
			out.Lines[i] = LogLine{Time: at, Text: l.Line}
		}
	}
	return out, nil
}

// domain is a custom domain as every request answers it. The SDK has a type of its own for each, so these requests go past it.
type domain struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Created    string `json:"created_on"`
	Validation struct {
		Problem  string `json:"error_message"`
		TXTName  string `json:"txt_name"`
		TXTValue string `json:"txt_value"`
	} `json:"validation_data"`
	Verification struct {
		Problem string `json:"error_message"`
	} `json:"verification_data"`
}

func (d domain) public() Domain {
	at, _ := time.Parse(time.RFC3339, d.Created)
	return Domain{ID: d.ID, Name: d.Name, Status: d.Status, Created: at, TXTName: d.Validation.TXTName, TXTValue: d.Validation.TXTValue,
		Problem: cmp.Or(d.Verification.Problem, d.Validation.Problem)}
}

func domainsPath(accountID, project string) string {
	return projectPath(accountID, project) + "/domains"
}

// Domains returns every custom domain of the project, by name.
func (c *Client) Domains(ctx context.Context, accountID, project string) ([]Domain, error) {
	const perPage = 10
	list := []Domain{}
	seen := map[string]struct{}{}
	for page := 1; ; page++ {
		var got []domain
		query := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)}}
		if err := c.session.JSON(ctx, http.MethodGet, domainsPath(accountID, project), query, nil, &got); err != nil {
			return nil, err
		}
		before := len(list)
		for _, d := range got {
			if _, ok := seen[d.ID]; !ok {
				seen[d.ID] = struct{}{}
				list = append(list, d.public())
			}
		}
		// Cloudflare did not always page this list: a page with nothing new is the whole list again.
		if len(got) < perPage || len(list) == before {
			break
		}
	}
	slices.SortFunc(list, func(a, b Domain) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// AddDomain has the project answer at the host name. It makes no DNS record: a CNAME from name to the project's Subdomain has to follow, by the dns package for a zone of the account.
func (c *Client) AddDomain(ctx context.Context, accountID, project, name string) (Domain, error) {
	var d domain
	err := c.session.JSON(ctx, http.MethodPost, domainsPath(accountID, project), nil, map[string]string{"name": name}, &d)
	return d.public(), err
}

// RetryDomain has Cloudflare validate the domain name again.
func (c *Client) RetryDomain(ctx context.Context, accountID, project, name string) (Domain, error) {
	var d domain
	err := c.session.JSON(ctx, http.MethodPatch, domainsPath(accountID, project)+"/"+url.PathEscape(name), nil, struct{}{}, &d)
	return d.public(), err
}

// DeleteDomain takes the domain name off the project. Its DNS record stays. A domain that is not there counts as removed.
func (c *Client) DeleteDomain(ctx context.Context, accountID, project, name string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, domainsPath(accountID, project)+"/"+url.PathEscape(name), nil, nil, nil))
}
