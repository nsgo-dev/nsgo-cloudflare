// Package workflows shows and runs Cloudflare Workflows: Client for a program's own use, View for an app's screen.
package workflows

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfworkflows "github.com/cloudflare/cloudflare-go/v7/workflows"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Cloudflare's limits, for checking before a request is refused.
const (
	// MaxID is the longest ID an instance can be given, and the longest type of an event.
	MaxID = 100
	// MaxPayload is the most an instance's parameters or an event's payload hold, in bytes.
	MaxPayload = 1 << 20
	// MaxStepOutput is the most a step returns, in bytes, unless it returns a stream.
	MaxStepOutput = 1 << 20
)

// Status is where an instance is in its life.
type Status string

// The statuses Cloudflare has.
const (
	Queued          Status = "queued"
	Running         Status = "running"
	Waiting         Status = "waiting"
	WaitingForPause Status = "waitingForPause"
	Paused          Status = "paused"
	RollingBack     Status = "rollingBack"
	Complete        Status = "complete"
	Errored         Status = "errored"
	Terminated      Status = "terminated"
)

// Statuses are all of them: those still going, then failures, then the rest.
func Statuses() []Status {
	return []Status{Running, Queued, Waiting, WaitingForPause, Paused, RollingBack, Errored, Complete, Terminated}
}

// Finished reports whether an instance has come to its end, from which only a restart takes it.
func (s Status) Finished() bool { return s == Complete || s == Errored || s == Terminated }

// CanPause reports whether an instance can be paused.
func (s Status) CanPause() bool { return s == Queued || s == Running || s == Waiting }

// CanResume reports whether an instance is paused, or about to be.
func (s Status) CanResume() bool { return s == Paused || s == WaitingForPause }

// CanTerminate reports whether an instance can be stopped.
func (s Status) CanTerminate() bool { return s != "" && !s.Finished() }

// CanRestart reports whether an instance can start again: not before it started, and not while it changes state.
func (s Status) CanRestart() bool {
	return s != "" && s != Queued && s != WaitingForPause && s != RollingBack
}

// CanReceive reports whether an instance takes events, which it keeps for a step still to come when none waits for them.
func (s Status) CanReceive() bool { return s != "" && !s.Finished() && s != RollingBack }

// The sources of an instance.
const (
	SourceAPI     = "api"
	SourceBinding = "binding"
	SourceEvent   = "event"
	SourceCron    = "cron"
)

// Workflow is a class of a Worker's whose instances Cloudflare runs step by step.
type Workflow struct {
	ID   string
	Name string
	// Script is the Worker, and Class the class in it.
	Script, Class string
	// ScriptDeleted says that the Worker is gone, so that no instance can start.
	ScriptDeleted bool
	// Jurisdiction is where its data must stay, such as "eu"; empty for anywhere.
	Jurisdiction string
	// Instances counts them by status, those Cloudflare still keeps.
	Instances map[Status]int
	Schedules []Schedule
	Created   time.Time
	Modified  time.Time
	// Triggered is when an instance last started, zero for never.
	Triggered time.Time
}

// Schedule starts an instance at each time Cron names.
type Schedule struct {
	Cron string
	Next time.Time
}

// Instance is a run of a workflow, as a list has it.
type Instance struct {
	ID      string
	Status  Status
	Version string
	// Source is what started it, SourceAPI and so on, and Event the type of the event that did for SourceEvent.
	Source, Event                     string
	Created, Modified, Started, Ended time.Time
}

// Failure is an error a workflow's code threw, or Cloudflare did in its place.
type Failure struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

// String is the failure on one line, empty for nil.
func (f *Failure) String() string {
	switch {
	case f == nil:
		return ""
	case f.Name == "" || f.Message == "":
		return f.Name + f.Message
	}
	return f.Name + ": " + f.Message
}

// Details is an instance with what it was given, what it returned and what its steps did.
type Details struct {
	ID      string
	Status  Status
	Version string
	// Source and Event are an Instance's. Cron and Scheduled are the schedule that started it and the time it was for.
	Source, Event string
	Cron          string
	Scheduled     time.Time
	// Params and Output are text as it is and anything else as JSON, both empty for none.
	Params, Output string
	Error          *Failure
	// Rollback is how undoing the steps went, nil when nothing was undone.
	Rollback           *Rollback
	Queued, Start, End time.Time
	Steps              []Step
	// StepCount is how many steps the instance took so far.
	StepCount int
}

// Rollback is the outcome of undoing an instance's steps.
type Rollback struct {
	Failed bool
	Error  *Failure
}

// StepType is what a step does.
type StepType string

// The types of a step.
const (
	StepDo          StepType = "step"
	StepSleep       StepType = "sleep"
	StepWait        StepType = "waitForEvent"
	StepRollback    StepType = "rollback"
	StepTermination StepType = "termination"
)

// Step is an entry of an instance's log.
type Step struct {
	Type StepType
	// Name is the log's: what the code calls the step, "-" and how many steps of that name there were by then.
	Name string
	// End is when it ended, or for a sleep or a wait still going when it will at the latest.
	Start, End time.Time
	// Done says that it is over, and Failed that it did not succeed.
	Done, Failed bool
	Error        *Failure
	// Output is what the log has of what the step returned, or of the event it waited for. It may be cut short: StepOutput has all of it.
	Output string
	// Sensitive says that Cloudflare hides the output from everybody.
	Sensitive bool
	Attempts  []Attempt
	// Retry is what the code set for a StepDo or a StepRollback, nil for the others.
	Retry *Retry
	// Event is the type of the event a StepWait waits for.
	Event string
	// Source is who ended the instance, for a StepTermination.
	Source string
}

// Attempt is one try of a step.
type Attempt struct {
	Start, End   time.Time
	Done, Failed bool
	Error        *Failure
}

// Retry is when a step is tried again.
type Retry struct {
	// Limit is how often it is tried after the first attempt.
	Limit int
	// Delay and Timeout are lengths as the code wrote them: milliseconds, or a number and its unit such as "10 seconds". DynamicDelay is a delay the code works out each time.
	Delay, Timeout string
	// Backoff is "constant", "linear" or "exponential".
	Backoff string
}

// DynamicDelay is a Retry's Delay that a function in the code gives.
const DynamicDelay = "[dynamic]"

// counted splits a step's name in the log into the code's and which step of that name it is.
func (s Step) counted() (name string, n int) {
	if i := strings.LastIndexByte(s.Name, '-'); i > 0 {
		if n, err := strconv.Atoi(s.Name[i+1:]); err == nil && n > 0 {
			return s.Name[:i], n
		}
	}
	return s.Name, 1
}

// Title is the step's name in the code, with how many of that name there were by then after the first.
func (s Step) Title() string {
	name, n := s.counted()
	if n > 1 {
		return name + " #" + strconv.Itoa(n)
	}
	return name
}

// CanRestart reports whether an instance can start again from this step.
func (s Step) CanRestart() bool {
	return s.Name != "" && (s.Type == StepDo || s.Type == StepSleep || s.Type == StepWait)
}

// HasOutput reports whether StepOutput may have more than the log.
func (s Step) HasOutput() bool {
	return s.Name != "" && (s.Type == StepDo || s.Type == StepWait) && s.Done && !s.Failed
}

// Version is the workflow as a deployment of its Worker left it. An instance keeps to the one it started with.
type Version struct {
	ID    string
	Class string
	// Language is "javascript" or "python".
	Language          string
	Created, Modified time.Time
	// Concurrency is how many instances run at once, and Steps how many steps one may take, both 0 for the account's limit.
	Concurrency, Steps int
	Retention          Retention
}

// Retention is how long Cloudflare keeps an instance after its end, 0 for the default.
type Retention struct {
	// Success is for instances that completed or were terminated, Error for those that failed.
	Success, Error time.Duration
}

// Or fills what r leaves to the default from other.
func (r Retention) Or(other Retention) Retention {
	return Retention{Success: cmp.Or(r.Success, other.Success), Error: cmp.Or(r.Error, other.Error)}
}

// Client reads and runs an account's workflows.
type Client struct{ session *session.Session }

// NewClient returns a client of the session's credentials.
func NewClient(s *session.Session) *Client { return &Client{s} }

func at(account string, parts ...string) string {
	path := "accounts/" + url.PathEscape(account) + "/workflows"
	for _, p := range parts {
		path += "/" + url.PathEscape(p)
	}
	return path
}

// List returns the account's workflows.
func (c *Client) List(ctx context.Context, account string) ([]Workflow, error) {
	svc := cfworkflows.NewWorkflowService(c.session.Options()...)
	var list []Workflow
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []struct {
				ID            string             `json:"id"`
				Name          string             `json:"name"`
				ScriptName    string             `json:"script_name"`
				ClassName     string             `json:"class_name"`
				ScriptDeleted bool               `json:"script_deleted"`
				Jurisdiction  string             `json:"jurisdiction"`
				Instances     map[string]float64 `json:"instances"`
				CreatedOn     time.Time          `json:"created_on"`
				ModifiedOn    time.Time          `json:"modified_on"`
				TriggeredOn   time.Time          `json:"triggered_on"`
				Schedules     []struct {
					Cron         string `json:"cron"`
					NextInstance string `json:"next_instance"`
				} `json:"schedules"`
			} `json:"result"`
			Info struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := svc.List(ctx, cfworkflows.WorkflowListParams{AccountID: sdk.String(account), Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(100.0)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]Workflow, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum > 1 && seen == nil {
			seen = make(map[string]struct{}, len(list)+len(page.Result))
			for i := range list {
				if list[i].ID != "" {
					seen[list[i].ID] = struct{}{}
				}
			}
		}
		added := 0
		for i := range page.Result {
			w := &page.Result[i]
			if seen != nil && w.ID != "" {
				if _, dup := seen[w.ID]; dup {
					continue
				}
				seen[w.ID] = struct{}{}
			}
			item := Workflow{ID: w.ID, Name: w.Name, Script: w.ScriptName, Class: w.ClassName, ScriptDeleted: w.ScriptDeleted, Jurisdiction: w.Jurisdiction, Instances: counts(w.Instances), Created: w.CreatedOn, Modified: w.ModifiedOn, Triggered: w.TriggeredOn}
			if len(w.Schedules) > 0 {
				item.Schedules = make([]Schedule, len(w.Schedules))
				for j, s := range w.Schedules {
					item.Schedules[j] = schedule(s.Cron, s.NextInstance)
				}
			}
			list = append(list, item)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []Workflow{}
	}
	return list, nil
}

// Get returns the workflow called name.
func (c *Client) Get(ctx context.Context, account, name string) (Workflow, error) {
	w, err := cfworkflows.NewWorkflowService(c.session.Options()...).Get(ctx, name, cfworkflows.WorkflowGetParams{AccountID: sdk.String(account)})
	if err != nil {
		return Workflow{}, err
	}
	out := Workflow{ID: w.ID, Name: w.Name, Script: w.ScriptName, Class: w.ClassName, ScriptDeleted: w.ScriptDeleted, Jurisdiction: string(w.Jurisdiction), Instances: counts(w.Instances), Created: w.CreatedOn, Modified: w.ModifiedOn, Triggered: w.TriggeredOn}
	for _, s := range w.Schedules {
		out.Schedules = append(out.Schedules, schedule(s.Cron, s.NextInstance))
	}
	return out, nil
}

func counts(in map[string]float64) map[Status]int {
	out := make(map[Status]int, len(in))
	for s, n := range in {
		out[Status(s)] = int(n)
	}
	return out
}

func schedule(cron, next string) Schedule {
	t, _ := time.Parse(time.RFC3339, next)
	return Schedule{Cron: cron, Next: t}
}

// Delete deletes a workflow with its instances, and stops those still running, which may take minutes. Its Worker stays, and deploying that again makes the workflow anew.
func (c *Client) Delete(ctx context.Context, account, name string) error {
	_, err := cfworkflows.NewWorkflowService(c.session.Options()...).Delete(ctx, name, cfworkflows.WorkflowDeleteParams{AccountID: sdk.String(account)})
	return session.Gone(err)
}

// PageSize is how many instances Instances returns at once.
const PageSize = 50

// stamp is a time that is left zero where Cloudflare has none.
type stamp struct{ time.Time }

func (t *stamp) UnmarshalJSON(data []byte) error {
	var s string
	if segjson.Unmarshal(data, &s) == nil {
		t.Time, _ = time.Parse(time.RFC3339, s)
	}
	return nil
}

type trigger struct {
	Source string `json:"source"`
	Event  *struct {
		Type string `json:"type"`
	} `json:"event"`
}

func (t trigger) event() string {
	if t.Event == nil {
		return ""
	}
	return t.Event.Type
}

// Filter is which instances Find returns, all of them when zero.
type Filter struct {
	Status Status
	// From and To bound when they were created.
	From, To time.Time
}

// Instances returns a page of a workflow's instances, the newest first, those with status alone when it is set. It starts after next, empty for the first page, and returns the next page's, empty after the last.
func (c *Client) Instances(ctx context.Context, account, workflow string, status Status, next string) ([]Instance, string, error) {
	return c.Find(ctx, account, workflow, Filter{Status: status}, next)
}

// Find is Instances with a filter by more than the status.
func (c *Client) Find(ctx context.Context, account, workflow string, f Filter, next string) ([]Instance, string, error) {
	query, err := url.ParseQuery(next)
	if err != nil {
		return nil, "", err
	}
	query.Set("per_page", strconv.Itoa(PageSize))
	query.Set("direction", "desc")
	if f.Status != "" {
		query.Set("status", string(f.Status))
	}
	if !f.From.IsZero() {
		query.Set("date_start", f.From.UTC().Format(time.RFC3339))
	}
	if !f.To.IsZero() {
		query.Set("date_end", f.To.UTC().Format(time.RFC3339))
	}
	// The SDK reads the pages by number, which Cloudflare has given up for cursors, and keeps the cursor to itself.
	resp, err := c.session.Do(ctx, http.MethodGet, at(account, workflow, "instances"), query, "", nil)
	if err != nil {
		return nil, "", err
	}
	var envelope struct {
		sdk.Status
		Result []struct {
			ID            string  `json:"id"`
			Status        Status  `json:"status"`
			VersionID     string  `json:"version_id"`
			CreatedOn     stamp   `json:"created_on"`
			ModifiedOn    stamp   `json:"modified_on"`
			StartedOn     stamp   `json:"started_on"`
			EndedOn       stamp   `json:"ended_on"`
			TriggerSource string  `json:"trigger_source"`
			Trigger       trigger `json:"trigger"`
		} `json:"result"`
		Info struct {
			Cursor     string `json:"cursor"`
			TotalPages int    `json:"total_pages"`
		} `json:"result_info"`
	}
	if err := session.Read(resp, &envelope); err != nil {
		return nil, "", err
	}
	list := make([]Instance, len(envelope.Result))
	for i, one := range envelope.Result {
		list[i] = Instance{ID: one.ID, Status: one.Status, Version: one.VersionID, Source: cmp.Or(one.TriggerSource, one.Trigger.Source), Event: one.Trigger.event(),
			Created: one.CreatedOn.Time, Modified: one.ModifiedOn.Time, Started: one.StartedOn.Time, Ended: one.EndedOn.Time}
	}
	page := 1
	if n, err := strconv.Atoi(query.Get("page")); err == nil {
		page = n
	}
	switch cursor := envelope.Info.Cursor; {
	case len(list) == 0:
		return list, "", nil
	case cursor != "" && cursor != query.Get("cursor"):
		return list, url.Values{"cursor": {cursor}}.Encode(), nil
	case cursor == "" && query.Get("cursor") == "" && page < envelope.Info.TotalPages:
		// The pages by number are what is left where an answer has no cursor.
		return list, url.Values{"page": {strconv.Itoa(page + 1)}}.Encode(), nil
	}
	return list, "", nil
}

// nameable is what Cloudflare takes as an instance's ID or an event's type.
var nameable = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]*$`)

// ValidID reports whether id can name an instance or a type of event.
func ValidID(id string) bool { return len(id) <= MaxID && nameable.MatchString(id) }

// codeExists is the code of a new instance's ID that another has.
const codeExists = 10405

// IsTaken reports whether err says that the ID given to Start is another instance's.
func IsTaken(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == codeExists })
}

// Start starts an instance with JSON parameters, none when empty, and returns it. Cloudflare makes up its ID when that is empty.
func (c *Client) Start(ctx context.Context, account, workflow, id, params string) (Instance, error) {
	in := map[string]any{}
	if id != "" {
		in["instance_id"] = id
	}
	if strings.TrimSpace(params) != "" {
		// The SDK sends them as a string, which is then what the Worker gets.
		in["params"] = json.RawMessage(params)
	}
	var made struct {
		ID      string `json:"id"`
		Status  Status `json:"status"`
		Version string `json:"version_id"`
		Source  string `json:"trigger_source"`
	}
	if err := c.session.JSON(ctx, http.MethodPost, at(account, workflow, "instances"), nil, in, &made); err != nil {
		return Instance{}, err
	}
	return Instance{ID: made.ID, Status: made.Status, Version: made.Version, Source: made.Source}, nil
}

// words is a value's text: a string as it is, null as nothing, and anything else as its JSON.
func words(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	var s string
	switch {
	case len(raw) == 0 || string(raw) == "null":
		return ""
	case segjson.Unmarshal(raw, &s) == nil:
		return s
	}
	return string(raw)
}

// Instance returns an instance with its log.
func (c *Client) Instance(ctx context.Context, account, workflow, id string) (Details, error) {
	var got struct {
		Status   Status          `json:"status"`
		Version  string          `json:"versionId"`
		Params   json.RawMessage `json:"params"`
		Output   json.RawMessage `json:"output"`
		Error    *Failure        `json:"error"`
		Rollback *struct {
			Outcome string   `json:"outcome"`
			Error   *Failure `json:"error"`
		} `json:"rollback"`
		Queued    stamp   `json:"queued"`
		Start     stamp   `json:"start"`
		End       stamp   `json:"end"`
		StepCount int     `json:"step_count"`
		Trigger   trigger `json:"trigger"`
		Schedule  *struct {
			Cron          string `json:"cron"`
			ScheduledTime int64  `json:"scheduledTime"`
		} `json:"schedule"`
		Steps []loggedStep `json:"steps"`
	}
	// The SDK does not escape the ID, and that of an instance a schedule started has the slashes of its cron expression.
	if err := c.session.JSON(ctx, http.MethodGet, at(account, workflow, "instances", id), url.Values{"order": {"asc"}}, nil, &got); err != nil {
		return Details{}, err
	}
	d := Details{ID: id, Status: got.Status, Version: got.Version, Source: got.Trigger.Source, Event: got.Trigger.event(), Params: words(got.Params), Output: words(got.Output), Error: got.Error,
		Queued: got.Queued.Time, Start: got.Start.Time, End: got.End.Time, StepCount: max(got.StepCount, len(got.Steps))}
	if got.Rollback != nil {
		d.Rollback = &Rollback{Failed: got.Rollback.Outcome == "failed", Error: got.Rollback.Error}
	}
	if got.Schedule != nil {
		d.Cron = got.Schedule.Cron
		if ms := got.Schedule.ScheduledTime; ms > 0 {
			d.Scheduled = time.UnixMilli(ms)
		}
	}
	for _, s := range got.Steps {
		d.Steps = append(d.Steps, s.step())
	}
	return d, nil
}

// loggedStep has the fields of every type of step.
type loggedStep struct {
	Type      StepType        `json:"type"`
	Name      string          `json:"name"`
	Start     stamp           `json:"start"`
	End       stamp           `json:"end"`
	Success   *bool           `json:"success"`
	Finished  bool            `json:"finished"`
	Error     *Failure        `json:"error"`
	Output    json.RawMessage `json:"output"`
	EventType string          `json:"event_type"`
	Trigger   trigger         `json:"trigger"`
	Attempts  []struct {
		Start   stamp    `json:"start"`
		End     stamp    `json:"end"`
		Success *bool    `json:"success"`
		Error   *Failure `json:"error"`
	} `json:"attempts"`
	Config *struct {
		Retries struct {
			Limit   float64         `json:"limit"`
			Delay   json.RawMessage `json:"delay"`
			Backoff string          `json:"backoff"`
		} `json:"retries"`
		Timeout   json.RawMessage `json:"timeout"`
		Sensitive string          `json:"sensitive"`
	} `json:"config"`
}

func (s loggedStep) step() Step {
	out := Step{Type: s.Type, Name: s.Name, Start: s.Start.Time, End: s.End.Time, Error: s.Error, Output: words(s.Output), Event: s.EventType, Source: s.Trigger.Source}
	switch s.Type {
	case StepSleep, StepWait:
		out.Done, out.Failed = s.Finished, s.Error != nil
	case StepTermination:
		out.Done = true
	default:
		out.Done = s.Success != nil
		out.Failed = out.Done && !*s.Success
	}
	for _, a := range s.Attempts {
		out.Attempts = append(out.Attempts, Attempt{Start: a.Start.Time, End: a.End.Time, Done: a.Success != nil, Failed: a.Success != nil && !*a.Success, Error: a.Error})
	}
	if n := len(out.Attempts); out.Error == nil && out.Failed && n > 0 {
		out.Error = out.Attempts[n-1].Error
	}
	if s.Config != nil {
		out.Sensitive = s.Config.Sensitive == "output"
		out.Retry = &Retry{Limit: int(s.Config.Retries.Limit), Delay: words(s.Config.Retries.Delay), Timeout: words(s.Config.Timeout), Backoff: s.Config.Retries.Backoff}
	}
	return out
}

// MaxStream is how much of a step's stream StepOutput reads, in bytes.
const MaxStream = 32 << 20

// StepOutput is all a step returned, or the event it waited for. Data is a text as it is and anything else as JSON, or the bytes of a stream.
type StepOutput struct {
	Data   []byte
	Stream bool
	// Cut says that the stream went on after MaxStream.
	Cut bool
}

// StepOutput returns the output of a step of an instance's log, which has it cut short when it is long.
func (c *Client) StepOutput(ctx context.Context, account, workflow, instance string, step Step) (StepOutput, error) {
	resp, err := c.session.Do(ctx, http.MethodGet, at(account, workflow, "instances", instance, "step"), url.Values{"name": {step.Name}, "type": {string(step.Type)}}, "", nil)
	if err != nil {
		return StepOutput{}, err
	}
	defer resp.Body.Close()
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind != "application/json" {
		data, err := io.ReadAll(io.LimitReader(resp.Body, MaxStream+1))
		if err != nil {
			return StepOutput{}, err
		}
		if len(data) > MaxStream {
			return StepOutput{Data: data[:MaxStream], Stream: true, Cut: true}, nil
		}
		return StepOutput{Data: data, Stream: true}, nil
	}
	var envelope struct {
		sdk.Status
		Result struct {
			Output json.RawMessage `json:"output"`
		} `json:"result"`
	}
	if err := session.Read(resp, &envelope); err != nil {
		return StepOutput{}, err
	}
	return StepOutput{Data: []byte(words(envelope.Result.Output))}, nil
}

// change asks for another status and returns the one the instance has now.
func (c *Client) change(ctx context.Context, account, workflow, id string, body map[string]any) (Status, error) {
	var now struct {
		Status Status `json:"status"`
	}
	// The SDK's type of the body cannot name a status but pause and terminate.
	err := c.session.JSON(ctx, http.MethodPatch, at(account, workflow, "instances", id, "status"), nil, body, &now)
	return now.Status, err
}

// Pause holds an instance once the steps it is in are over, and returns its status until then.
func (c *Client) Pause(ctx context.Context, account, workflow, id string) (Status, error) {
	return c.change(ctx, account, workflow, id, map[string]any{"status": "pause"})
}

// Resume lets a paused instance go on.
func (c *Client) Resume(ctx context.Context, account, workflow, id string) (Status, error) {
	return c.change(ctx, account, workflow, id, map[string]any{"status": "resume"})
}

// Terminate stops an instance for good, and with rollback undoes its steps first where the code says how.
func (c *Client) Terminate(ctx context.Context, account, workflow, id string, rollback bool) (Status, error) {
	body := map[string]any{"status": "terminate"}
	if rollback {
		body["rollback"] = true
	}
	return c.change(ctx, account, workflow, id, body)
}

// Restart runs an instance again with the parameters it had, from its first step or, keeping what the steps before returned, from the one given. What it had logged and returned from there on is lost.
func (c *Client) Restart(ctx context.Context, account, workflow, id string, from *Step) (Status, error) {
	body := map[string]any{"status": "restart"}
	if from != nil {
		name, n := from.counted()
		kind := string(from.Type)
		if from.Type == StepDo {
			kind = "do"
		}
		body["from"] = map[string]any{"name": name, "count": n, "type": kind}
	}
	return c.change(ctx, account, workflow, id, body)
}

// SendEvent sends an instance an event with a JSON payload, an empty object when that is empty.
func (c *Client) SendEvent(ctx context.Context, account, workflow, id, kind, payload string) error {
	if strings.TrimSpace(payload) == "" {
		payload = "{}"
	}
	return c.session.JSON(ctx, http.MethodPost, at(account, workflow, "instances", id, "events", kind), nil, json.RawMessage(payload), nil)
}

// Versions returns a workflow's versions, the newest first.
func (c *Client) Versions(ctx context.Context, account, workflow string) ([]Version, error) {
	found, err := session.All(ctx, cfworkflows.NewVersionService(c.session.Options()...).ListAutoPaging(ctx, workflow, cfworkflows.VersionListParams{AccountID: sdk.String(account), PerPage: sdk.Float(100.0)}))
	list := make([]Version, len(found))
	for i, v := range found {
		list[i] = Version{ID: v.ID, Class: v.ClassName, Language: string(v.Language), Created: v.CreatedOn, Modified: v.ModifiedOn, Concurrency: int(v.Concurrency.Limit), Steps: int(v.Limits.Steps),
			Retention: retention(v.DefaultRetention.SuccessRetention, v.DefaultRetention.ErrorRetention)}
	}
	slices.SortStableFunc(list, func(a, b Version) int { return b.Created.Compare(a.Created) })
	return list, err
}

func retention(success, failed int64) Retention {
	return Retention{Success: time.Duration(success) * time.Millisecond, Error: time.Duration(failed) * time.Millisecond}
}

// Retention returns the account's own default, for workflows that set none. Zero is Cloudflare's, which goes by the plan.
func (c *Client) Retention(ctx context.Context, account string) (Retention, error) {
	var got struct {
		Default struct {
			Success int64 `json:"success_retention"`
			Error   int64 `json:"error_retention"`
		} `json:"default_retention"`
	}
	err := c.session.JSON(ctx, http.MethodGet, at(account, "settings"), nil, nil, &got)
	return retention(got.Default.Success, got.Default.Error), err
}

// MaxRetention is the longest an instance is kept, which takes the Paid plan.
const MaxRetention = 30 * 24 * time.Hour

// ErrChanged says that somebody changed what was to be changed since it was read.
var ErrChanged = errors.New("workflows: changed elsewhere meanwhile")

// SetRetention changes how long a workflow's new instances are kept, 0 for the account's default, from was to now, and returns what the workflow has then. It leaves alone what is the same in both. When the newest version has something else than was in what is not, it changes nothing and returns ErrChanged with what that has. Cloudflare makes a new version of the workflow for it with the same code. The next deployment of the Worker brings the retention of its configuration back.
func (c *Client) SetRetention(ctx context.Context, account, workflow string, was, now Retention) (Retention, error) {
	versions, err := c.Versions(ctx, account, workflow)
	if err != nil {
		return Retention{}, err
	}
	if len(versions) == 0 {
		return Retention{}, ErrChanged
	}
	var w struct {
		Class     string `json:"class_name"`
		Script    string `json:"script_name"`
		Schedules []struct {
			Cron string `json:"cron"`
		} `json:"schedules"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, at(account, workflow), nil, nil, &w); err != nil {
		return Retention{}, err
	}
	// The request takes the place of all that is set, so that what is not in it is gone: a limit goes back as it came, with what this package does not know of it.
	var version struct {
		Concurrency json.RawMessage            `json:"concurrency"`
		Limits      json.RawMessage            `json:"limits"`
		Retention   map[string]json.RawMessage `json:"default_retention"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, at(account, workflow, "versions", versions[0].ID), nil, nil, &version); err != nil {
		return Retention{}, err
	}
	var kept struct{ Success, Error int64 }
	_ = segjson.Unmarshal(version.Retention["success_retention"], &kept.Success)
	_ = segjson.Unmarshal(version.Retention["error_retention"], &kept.Error)
	found := retention(kept.Success, kept.Error)
	next := found
	if now.Success != was.Success {
		next.Success = now.Success
	}
	if now.Error != was.Error {
		next.Error = now.Error
	}
	switch {
	case now.Success != was.Success && found.Success != was.Success, now.Error != was.Error && found.Error != was.Error:
		return found, ErrChanged
	case next == found:
		return found, nil
	}
	body := map[string]any{"class_name": w.Class, "script_name": w.Script}
	for name, raw := range map[string]json.RawMessage{"concurrency": version.Concurrency, "limits": version.Limits} {
		if words(raw) != "" {
			body[name] = raw
		}
	}
	if w.Schedules != nil {
		body["schedules"] = w.Schedules
	}
	set := map[string]any{}
	for name, raw := range version.Retention {
		set[name] = raw
	}
	for name, d := range map[string]time.Duration{"success_retention": next.Success, "error_retention": next.Error} {
		delete(set, name)
		if d > 0 {
			set[name] = d.Milliseconds()
		}
	}
	if len(set) > 0 {
		body["default_retention"] = set
	}
	return next, c.session.JSON(ctx, http.MethodPut, at(account, workflow), nil, body, nil)
}
