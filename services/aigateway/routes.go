package aigateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// DynamicRoute is a flow of models, conditions and limits that a request asks for in place of a model, by RouteModel. Its versions never change: another flow is another version, and one of them is live.
type DynamicRoute struct {
	ID, Name string
	// Live is the ID of the version requests get, empty while none is deployed.
	Live string
	// Flow is what the route does: the JSON of its elements, an array.
	Flow              json.RawMessage
	Created, Modified time.Time
}

// RouteVersion is a flow a dynamic route had, has or may have.
type RouteVersion struct {
	ID      string
	Created time.Time
	// Invalid is set where Cloudflare says that the flow does not work.
	Invalid bool
	// Flow is as a DynamicRoute's. RouteVersions leaves it out.
	Flow json.RawMessage
}

// RouteModel is what a request names as its model to go through the dynamic route called name.
func RouteModel(name string) string { return "dynamic/" + name }

// rawRoute is a dynamic route as the API writes it.
type rawRoute struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Elements   json.RawMessage `json:"elements"`
	Created    stamp           `json:"created_at"`
	Modified   stamp           `json:"modified_at"`
	Deployment struct {
		VersionID string `json:"version_id"`
	} `json:"deployment"`
}

func (r rawRoute) route() DynamicRoute {
	return DynamicRoute{ID: r.ID, Name: r.Name, Live: r.Deployment.VersionID, Flow: r.Elements, Created: r.Created.Time, Modified: r.Modified.Time}
}

type rawVersion struct {
	ID       string          `json:"version_id"`
	Created  stamp           `json:"created_at"`
	Valid    *bool           `json:"is_valid"`
	Elements json.RawMessage `json:"elements"`
}

func (r rawVersion) version() RouteVersion {
	return RouteVersion{ID: r.ID, Created: r.Created.Time, Invalid: r.Valid != nil && !*r.Valid, Flow: r.Elements}
}

func (c *Client) routesPath(id string) string { return c.path(id) + "/routes" }

func (c *Client) routePath(id, routeID string) string {
	return c.routesPath(id) + "/" + url.PathEscape(routeID)
}

// routesPage is how many routes, or versions of one, are asked for at once.
const routesPage = 100

// listed reads every page of a list that stands in the answer's data under name, as those of dynamic routes do, rather than in its result.
func listed[T any](ctx context.Context, c *Client, path, name string, id func(T) string) ([]T, error) {
	list := []T{}
	for page := 1; ; page++ {
		resp, err := c.session.Do(ctx, http.MethodGet, path, url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(routesPage)}}, "", nil)
		if err != nil {
			return nil, err
		}
		var answer struct {
			sdk.Status
			Data map[string]json.RawMessage `json:"data"`
		}
		if err := session.Read(resp, &answer); err != nil {
			return nil, err
		}
		var some []T
		if raw := answer.Data[name]; raw != nil {
			if err := segjson.Unmarshal(raw, &some); err != nil {
				return nil, fmt.Errorf("reading Cloudflare's answer: %w", err)
			}
		}
		fresh := false
		for _, one := range some {
			if !slices.ContainsFunc(list, func(o T) bool { return id(o) == id(one) }) {
				fresh = true
				list = append(list, one)
			}
		}
		if !fresh || len(some) < routesPage {
			return list, nil
		}
	}
}

// Routes returns the dynamic routes of the gateway called id, by name.
func (c *Client) Routes(ctx context.Context, id string) ([]DynamicRoute, error) {
	raw, err := listed(ctx, c, c.routesPath(id), "routes", func(r rawRoute) string { return r.ID })
	if err != nil {
		return nil, err
	}
	list := make([]DynamicRoute, len(raw))
	for i, r := range raw {
		list[i] = r.route()
	}
	slices.SortFunc(list, func(a, b DynamicRoute) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// Route returns a dynamic route, with the flow of its live version.
func (c *Client) Route(ctx context.Context, id, routeID string) (DynamicRoute, error) {
	var raw rawRoute
	if err := c.session.JSON(ctx, http.MethodGet, c.routePath(id, routeID), nil, nil, &raw); err != nil {
		return DynamicRoute{}, err
	}
	r := raw.route()
	if r.Live == "" {
		return r, nil
	}
	// The reference does not say whether the route's own elements are those of the version deployed or of the newest.
	v, err := c.RouteVersion(ctx, id, routeID, r.Live)
	r.Flow = v.Flow
	return r, err
}

// CreateRoute makes a dynamic route called name that does what flow says, which Cloudflare checks. Where it does not deploy it by itself, Live is empty and Deploy makes it live.
func (c *Client) CreateRoute(ctx context.Context, id, name string, flow json.RawMessage) (DynamicRoute, error) {
	var raw rawRoute
	err := c.session.JSON(ctx, http.MethodPost, c.routesPath(id), nil, map[string]any{"name": name, "elements": flow}, &raw)
	return raw.route(), err
}

// RenameRoute calls a dynamic route name. Requests that use the old one fail from then on.
func (c *Client) RenameRoute(ctx context.Context, id, routeID, name string) error {
	return c.session.JSON(ctx, http.MethodPatch, c.routePath(id, routeID), nil, map[string]string{"name": name}, nil)
}

// DeleteRoute deletes a dynamic route with all its versions. Requests that name it fail from then on.
func (c *Client) DeleteRoute(ctx context.Context, id, routeID string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, c.routePath(id, routeID), nil, nil, nil))
}

// RouteVersions returns the versions of a dynamic route, the newest first, without what they do: see RouteVersion.
func (c *Client) RouteVersions(ctx context.Context, id, routeID string) ([]RouteVersion, error) {
	raw, err := listed(ctx, c, c.routePath(id, routeID)+"/versions", "versions", func(v rawVersion) string { return v.ID })
	if err != nil {
		return nil, err
	}
	list := make([]RouteVersion, len(raw))
	for i, r := range raw {
		list[i] = r.version()
	}
	slices.SortStableFunc(list, func(a, b RouteVersion) int { return b.Created.Compare(a.Created) })
	return list, nil
}

// RouteVersion returns a version of a dynamic route, with its flow.
func (c *Client) RouteVersion(ctx context.Context, id, routeID, versionID string) (RouteVersion, error) {
	var raw rawVersion
	err := c.session.JSON(ctx, http.MethodGet, c.routePath(id, routeID)+"/versions/"+url.PathEscape(versionID), nil, nil, &raw)
	return raw.version(), err
}

// ErrVersionUnknown is AddRouteVersion's failure when the version was made but cannot be told from others made at the same time.
var ErrVersionUnknown = errors.New("the new version cannot be told from the others")

// AddRouteVersion gives a dynamic route another version that does what flow says, which Cloudflare checks. No request gets it before Deploy makes it live.
func (c *Client) AddRouteVersion(ctx context.Context, id, routeID string, flow json.RawMessage) (RouteVersion, error) {
	before, err := c.RouteVersions(ctx, id, routeID)
	if err != nil {
		return RouteVersion{}, err
	}
	if err := c.session.JSON(ctx, http.MethodPost, c.routePath(id, routeID)+"/versions", nil, map[string]any{"elements": flow}, nil); err != nil {
		return RouteVersion{}, err
	}
	// The answer is the route, and does not name the version.
	after, err := c.RouteVersions(ctx, id, routeID)
	if err != nil {
		return RouteVersion{}, err
	}
	added := slices.DeleteFunc(after, func(v RouteVersion) bool {
		return slices.ContainsFunc(before, func(o RouteVersion) bool { return o.ID == v.ID })
	})
	if len(added) == 1 {
		// It is the one, even where Cloudflare writes the flow in another way than it was sent.
		added[0].Flow = flow
		return added[0], nil
	}
	for _, v := range added {
		if v, err = c.RouteVersion(ctx, id, routeID, v.ID); err != nil {
			return RouteVersion{}, err
		}
		if SameFlow(v.Flow, flow) {
			return v, nil
		}
	}
	return RouteVersion{}, ErrVersionUnknown
}

// Deploy makes a version of a dynamic route live, be it a new one or one from before.
func (c *Client) Deploy(ctx context.Context, id, routeID, versionID string) error {
	return c.session.JSON(ctx, http.MethodPost, c.routePath(id, routeID)+"/deployments", nil, map[string]string{"version_id": versionID}, nil)
}

// SameFlow reports whether two flows are the same, however they are written.
func SameFlow(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// ChainModel is a model of a fallback chain.
type ChainModel struct {
	// Provider is a slug such as "openai", and Model the provider's name for the model.
	Provider, Model string
	// Timeout is how long it may take to begin its answer.
	Timeout time.Duration
	// Retries is how often it is asked again before the next model is.
	Retries int
}

// element is a part of a flow, as the API writes it.
type element struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	Properties json.RawMessage `json:"properties,omitempty"`
	Outputs    outputs         `json:"outputs"`
}

type outputs map[string]target

type target struct {
	ID string `json:"elementId"`
}

type modelProperties struct {
	Provider string  `json:"provider"`
	Model    string  `json:"model"`
	Timeout  float64 `json:"timeout"`
	Retries  float64 `json:"retries"`
}

// Chain writes the flow that asks the first of models, and each next one when the one before failed.
func Chain(models []ChainModel) json.RawMessage {
	name := func(i int) string {
		if i < len(models) {
			return "model_" + strconv.Itoa(i+1)
		}
		return "end"
	}
	flow := []element{{ID: "start", Type: "start", Outputs: outputs{"next": {name(0)}}}}
	for i, m := range models {
		// Of these four, none is what JSON cannot write.
		properties, _ := json.Marshal(modelProperties{m.Provider, m.Model, float64(m.Timeout.Milliseconds()), float64(m.Retries)})
		flow = append(flow, element{ID: name(i), Type: "model", Properties: properties, Outputs: outputs{"success": {"end"}, "fallback": {name(i + 1)}}})
	}
	out, _ := json.MarshalIndent(append(flow, element{ID: "end", Type: "end", Outputs: outputs{}}), "", "  ")
	return out
}

// strict reads JSON that has nothing v does not know.
func strict(data []byte, v any) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil
}

// ChainOf returns the models of a flow that is a chain as Chain writes it, whatever its elements are called, and false for one that does or says anything more.
func ChainOf(flow json.RawMessage) ([]ChainModel, bool) {
	var elements []element
	if !strict(flow, &elements) {
		return nil, false
	}
	byID := map[string]element{}
	for _, e := range elements {
		byID[e.ID] = e
	}
	start := slices.IndexFunc(elements, func(e element) bool { return e.Type == "start" })
	if start < 0 || len(byID) != len(elements) || len(elements[start].Outputs) != 1 {
		return nil, false
	}
	ends := func(id string) bool { return byID[id].Type == "end" }
	seen := map[string]bool{elements[start].ID: true}
	var models []ChainModel
	at := elements[start].Outputs["next"].ID
	for !ends(at) {
		e := byID[at]
		var p modelProperties
		if e.Type != "model" || seen[at] || !strict(e.Properties, &p) || !ends(e.Outputs["success"].ID) || p.Timeout < 0 || p.Retries < 0 || p.Timeout != float64(int64(p.Timeout)) || p.Retries != float64(int(p.Retries)) {
			return nil, false
		}
		seen[at], seen[e.Outputs["success"].ID] = true, true
		models = append(models, ChainModel{p.Provider, p.Model, time.Duration(p.Timeout) * time.Millisecond, int(p.Retries)})
		next, falls := e.Outputs["fallback"]
		if outs := len(e.Outputs); outs > 2 || outs == 2 && !falls {
			return nil, false
		}
		if !falls {
			break
		}
		at = next.ID
		if ends(at) {
			seen[at] = true
		}
	}
	return models, len(models) > 0 && len(seen) == len(elements)
}

// Step is an element of a flow in the order requests reach it, for a program that describes one.
type Step struct {
	// Kind is "model", "conditional", "percentage", "rate", or one Cloudflare added since.
	Kind string
	// Model is what a "model" asks.
	Model ChainModel
	// Conditions is the JSON of what a "conditional" asks of the request's metadata.
	Conditions string
	// Limit is how many requests, or US dollars when Cost is set, a "rate" lets through each Window for each value of Key.
	Limit  float64
	Cost   bool
	Window time.Duration
	Key    string
	// Next are where a request goes from here, by how it went.
	Next []Exit
}

// Exit is a way out of a Step: its Name, such as "true", "10%" or "fallback", and the Step it leads to by its index, -1 where the flow ends.
type Exit struct {
	Name string
	To   int
}

// Steps returns what a flow does, one after the other, without its start and end. It has nothing for what it cannot read.
func Steps(flow json.RawMessage) []Step {
	var elements []element
	if json.Unmarshal(flow, &elements) != nil {
		return nil
	}
	byID, first := map[string]element{}, ""
	for _, e := range elements {
		byID[e.ID] = e
		if e.Type == "start" {
			first = e.Outputs["next"].ID
		}
	}
	var steps []Step
	index := map[string]int{}
	var visit func(id string) int
	visit = func(id string) int {
		e, ok := byID[id]
		if !ok || id == "" || e.Type == "end" || e.Type == "start" {
			return -1
		}
		if i, ok := index[id]; ok {
			return i
		}
		i := len(steps)
		index[id] = i
		steps = append(steps, e.step())
		names := slices.SortedFunc(maps.Keys(e.Outputs), func(a, b string) int { return cmp.Or(exitOrder(a)-exitOrder(b), strings.Compare(a, b)) })
		var next []Exit
		for _, name := range names {
			next = append(next, Exit{name, visit(e.Outputs[name].ID)})
		}
		steps[i].Next = next
		return i
	}
	visit(first)
	return steps
}

// exitOrder puts what went well before what did not, and shares by their size.
func exitOrder(name string) int {
	switch name {
	case "success", "true":
		return -1
	case "fallback", "false":
		return 1000
	}
	share, _ := strconv.ParseFloat(strings.TrimSuffix(name, "%"), 64)
	return 100 - int(share)
}

func (e element) step() Step {
	s := Step{Kind: e.Type}
	var p struct {
		modelProperties
		Conditions json.RawMessage `json:"conditions"`
		LimitType  string          `json:"limitType"`
		Key        string          `json:"key"`
		Limit      float64         `json:"limit"`
		Window     float64         `json:"window"`
	}
	if json.Unmarshal(e.Properties, &p) != nil {
		return s
	}
	s.Model = ChainModel{p.Provider, p.Model, time.Duration(p.Timeout * float64(time.Millisecond)), int(p.Retries)}
	var conditions bytes.Buffer
	if json.Compact(&conditions, p.Conditions) == nil {
		s.Conditions = conditions.String()
	}
	s.Limit, s.Cost, s.Window, s.Key = p.Limit, p.LimitType == "cost", time.Duration(p.Window*float64(time.Second)), p.Key
	return s
}
