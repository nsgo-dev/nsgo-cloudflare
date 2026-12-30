// Package loadbalancing spreads the requests to a hostname of a website over pools of servers, and passes over the servers that do not answer: a client for Cloudflare Load Balancing, and a view of it.
package loadbalancing

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/load_balancers"
	"github.com/cloudflare/cloudflare-go/v7/option"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// How a load balancer picks among its pools.
const (
	// SteerOff takes the first pool that is healthy.
	SteerOff    = "off"
	SteerRandom = "random"
	// The rest take the Traffic Steering option of Load Balancing or the Enterprise plan.
	SteerFastest     = "dynamic_latency"
	SteerNearest     = "proximity"
	SteerRequests    = "least_outstanding_requests"
	SteerConnections = "least_connections"
	SteerRegion      = "geo"
)

// SteerHash has a pool pick the server by the visitor's address. A pool also takes SteerRandom, SteerRequests and SteerConnections.
const SteerHash = "hash"

// How a visitor stays with one server.
const (
	AffinityNone   = "none"
	AffinityCookie = "cookie"
	// AffinityAddress begins with the server that the visitor's address leads to.
	AffinityAddress = "ip_cookie"
	AffinityHeader  = "header"
)

// Balancer is a load balancer of a zone.
type Balancer struct {
	ID string
	// Name is the hostname it answers at, before the DNS records of that name.
	Name, Description string
	Enabled           bool
	// Proxied has the requests go through Cloudflare. Else it only answers DNS queries.
	Proxied bool
	// Pools are the IDs of its pools, the first one first, and Fallback the ID of the one that serves when none is healthy.
	Pools    []string
	Fallback string
	// Steering is one of the Steer constants, and Affinity of the Affinity ones.
	Steering, Affinity string
	// Mapped tells that some requests go to other pools by where they come from or by a rule, which only Cloudflare's dashboard and its API show.
	Mapped bool
}

// Pool is a group of servers of an account, any of which can answer.
type Pool struct {
	ID string
	// Name has letters, digits, hyphens and underscores.
	Name, Description string
	Enabled           bool
	// Least is how many servers have to be healthy for the pool to be.
	Least int
	// Monitor is the ID of what checks the servers, empty for none, and Group that of a group of monitors in its place.
	Monitor, Group string
	// Regions are where it checks from, of CheckRegions. None is every data center.
	Regions []string
	// Steering is SteerRandom, SteerHash, SteerRequests or SteerConnections.
	Steering string
	Origins  []Origin
}

// Origin is a server of a pool.
type Origin struct {
	Name string
	// Address is its IP address or its host name, which no other origin of the pool has.
	Address string
	// Port is 0 for the usual one of the request.
	Port    int
	Enabled bool
	// Weight is its share of the requests against the others', from 0 to 1.
	Weight float64
	// Host is the Host header it is sent. Empty leaves the one of the request.
	Host string
	// was is the address it had as it was read, by which wire finds what else Cloudflare has of it.
	was string
}

// CheckRegions are where Cloudflare can check from. AllRegions is every one of its data centers, for the Enterprise plan.
var CheckRegions = []string{"WNAM", "ENAM", "NSAM", "SSAM", "WEU", "EEU", "NAF", "SAF", "ME", "SAS", "SEAS", "NEAS", "OC", AllRegions}

const AllRegions = "ALL_REGIONS"

// What a monitor speaks to the servers. The Enterprise plan has more.
const (
	CheckHTTPS = "https"
	CheckHTTP  = "http"
	CheckTCP   = "tcp"
)

// Monitor has Cloudflare ask the servers of pools, over and over, whether they still answer.
type Monitor struct {
	ID, Description string
	// Type is CheckHTTPS, CheckHTTP, CheckTCP or a name of the Enterprise plan's.
	Type string
	// Port is 0 for the usual one of Type.
	Port int
	// Interval and Timeout are in seconds. Retries is how often a check that got no answer in time is made again at once.
	Interval, Timeout, Retries int
	// Fails and Successes are how many checks in a row have to fail, or to succeed, until a server's health changes. 0 leaves it to Cloudflare.
	Fails, Successes int
	HTTP             HTTPCheck
}

// HTTPCheck is what a monitor of the types CheckHTTPS and CheckHTTP asks, and what it takes for an answer.
type HTTPCheck struct {
	// Method is GET or HEAD, and Host the Host header.
	Method, Path, Host string
	// Codes is the status of a good answer, such as "200", or "2xx" for all that start with 2, and Body a text that is in the first 10 KB of it, in upper or lower case.
	Codes, Body string
	// Redirects follows an answer that leads elsewhere, and AnyCertificate takes one that nobody vouches for.
	Redirects, AnyCertificate bool
}

// Health is how a pool or a server of it is doing.
type Health string

const (
	// Unknown is before the first check, and for what nothing checks.
	Unknown Health = ""
	Healthy Health = "healthy"
	// Degraded is a pool that still serves with a server down.
	Degraded Health = "degraded"
	Down     Health = "down"
)

// PoolHealth is what the monitor of a pool found.
type PoolHealth struct {
	Pool Health
	// Origins has the servers by their address.
	Origins map[string]OriginHealth
}

// OriginHealth is what most of the regions that asked a server found.
type OriginHealth struct {
	Health Health
	// Failure is why it is down, in Cloudflare's words, and Took how long it needs to answer.
	Failure string
	Took    time.Duration
}

// Client is the load balancers of zones and the pools and monitors of accounts.
type Client struct {
	session   *session.Session
	balancers *load_balancers.LoadBalancerService
	pools     *load_balancers.PoolService
	monitors  *load_balancers.MonitorService
}

// NewClient returns a client that sends its requests with s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, balancers: load_balancers.NewLoadBalancerService(s.Options()...), pools: load_balancers.NewPoolService(s.Options()...), monitors: load_balancers.NewMonitorService(s.Options()...)}
}

func balancersPath(zoneID string, id ...string) string {
	return path("zones", zoneID, append([]string{"load_balancers"}, id...)...)
}

func poolsPath(accountID string, id ...string) string {
	return path("accounts", accountID, append([]string{"load_balancers", "pools"}, id...)...)
}

func monitorsPath(accountID string, id ...string) string {
	return path("accounts", accountID, append([]string{"load_balancers", "monitors"}, id...)...)
}

func path(kind, owner string, parts ...string) string {
	path := kind + "/" + url.PathEscape(owner)
	for _, part := range parts {
		path += "/" + url.PathEscape(part)
	}
	return path
}

type object = map[string]any

func balancerOf(b *load_balancers.LoadBalancer) Balancer {
	v := Balancer{ID: b.ID, Name: b.Name, Description: b.Description, Enabled: b.Enabled || b.JSON.Enabled.IsMissing(), Proxied: b.Proxied, Fallback: b.FallbackPool, Steering: string(b.SteeringPolicy), Affinity: cmp.Or(string(b.SessionAffinity), AffinityNone),
		Mapped: len(b.RegionPools)+len(b.CountryPools)+len(b.POPPools)+len(b.PoolSets)+len(b.Rules) > 0}
	// Cloudflare leaves it empty where it follows from the pools.
	if v.Steering == "" {
		v.Steering = SteerOff
		if len(b.RegionPools)+len(b.CountryPools)+len(b.POPPools) > 0 {
			v.Steering = SteerRegion
		}
	}
	for _, p := range b.DefaultPools {
		v.Pools = append(v.Pools, string(p))
	}
	return v
}

func (b Balancer) wire() object {
	return object{"name": b.Name, "description": b.Description, "enabled": b.Enabled, "proxied": b.Proxied, "default_pools": append([]string{}, b.Pools...), "fallback_pool": b.Fallback, "steering_policy": b.Steering, "session_affinity": b.Affinity}
}

func poolOf(p *load_balancers.Pool) Pool {
	v := Pool{ID: p.ID, Name: p.Name, Description: p.Description, Enabled: p.Enabled || p.JSON.Enabled.IsMissing(), Least: int(p.MinimumOrigins), Monitor: p.Monitor, Group: p.MonitorGroup, Steering: cmp.Or(string(p.OriginSteering.Policy), SteerRandom)}
	for _, r := range p.CheckRegions {
		v.Regions = append(v.Regions, string(r))
	}
	for _, o := range p.Origins {
		origin := Origin{Name: o.Name, Address: o.Address, Port: int(o.Port), Enabled: o.Enabled || o.JSON.Enabled.IsMissing(), Weight: o.Weight, was: o.Address}
		if o.JSON.Weight.IsMissing() {
			origin.Weight = 1
		}
		if len(o.Header.Host) > 0 {
			origin.Host = string(o.Header.Host[0])
		}
		v.Origins = append(v.Origins, origin)
	}
	return v
}

// wire is p as Cloudflare takes it, whose parts keep what raw, the pool as it is, has in them besides.
func (p Pool) wire(raw object) object {
	var monitor, regions any
	if p.Monitor != "" {
		monitor = p.Monitor
	}
	if len(p.Regions) > 0 {
		regions = p.Regions
	}
	steering := part(raw, "origin_steering")
	steering["policy"] = p.Steering
	old := map[string]object{}
	list, _ := raw["origins"].([]any)
	for _, one := range list {
		if o, ok := one.(object); ok {
			address, _ := o["address"].(string)
			old[address] = o
		}
	}
	origins := make([]object, len(p.Origins))
	for i, o := range p.Origins {
		origin := object{}
		for name, value := range old[cmp.Or(o.was, o.Address)] {
			// When it was switched off is Cloudflare's to say.
			if name != "disabled_at" {
				origin[name] = value
			}
		}
		origin["name"], origin["address"], origin["port"], origin["enabled"], origin["weight"] = o.Name, o.Address, o.Port, o.Enabled, o.Weight
		delete(origin, "header")
		if o.Host != "" {
			origin["header"] = object{"Host": []string{o.Host}}
		}
		origins[i] = origin
	}
	return object{"name": p.Name, "description": p.Description, "enabled": p.Enabled, "minimum_origins": p.Least, "monitor": monitor, "check_regions": regions, "origin_steering": steering, "origins": origins}
}

// part is a copy of the object name of raw, empty when there is none.
func part(raw object, name string) object {
	copied := object{}
	of, _ := raw[name].(object)
	for k, v := range of {
		copied[k] = v
	}
	return copied
}

func monitorOf(m *load_balancers.Monitor) Monitor {
	v := Monitor{ID: m.ID, Description: m.Description, Type: strings.ToLower(string(m.Type)), Port: int(m.Port), Interval: int(m.Interval), Timeout: int(m.Timeout), Retries: int(m.Retries), Fails: int(m.ConsecutiveDown), Successes: int(m.ConsecutiveUp)}
	if !v.overHTTP() {
		return v
	}
	v.HTTP = HTTPCheck{Method: m.Method, Path: m.Path, Codes: m.ExpectedCodes, Body: m.ExpectedBody, Redirects: m.FollowRedirects, AnyCertificate: m.AllowInsecure}
	for name, values := range m.Header {
		if strings.EqualFold(name, "Host") && len(values) > 0 {
			v.HTTP.Host = values[0]
		}
	}
	return v
}

func (m Monitor) overHTTP() bool { return m.Type == CheckHTTPS || m.Type == CheckHTTP }

// usualPort is where a monitor of the type typ asks when it is told no port, 0 when it has to be told one.
func usualPort(typ string) int {
	switch typ {
	case CheckHTTPS:
		return 443
	case CheckHTTP:
		return 80
	}
	return 0
}

// wire is m as Cloudflare takes it. raw is the monitor as it is, whose other headers stay.
func (m Monitor) wire(raw object) object {
	body := object{"description": m.Description, "type": m.Type, "interval": m.Interval, "timeout": m.Timeout, "retries": m.Retries, "consecutive_down": m.Fails, "consecutive_up": m.Successes}
	if port := cmp.Or(m.Port, usualPort(m.Type)); port > 0 {
		body["port"] = port
	}
	if !m.overHTTP() {
		if m.Type == CheckTCP {
			body["method"] = "connection_established"
		}
		return body
	}
	header := object{}
	for name, values := range part(raw, "header") {
		if !strings.EqualFold(name, "Host") {
			header[name] = values
		}
	}
	if m.HTTP.Host != "" {
		header["Host"] = []string{m.HTTP.Host}
	}
	body["method"], body["path"], body["expected_codes"], body["expected_body"], body["follow_redirects"], body["allow_insecure"], body["header"] = m.HTTP.Method, m.HTTP.Path, m.HTTP.Codes, m.HTTP.Body, m.HTTP.Redirects, m.HTTP.AnyCertificate, header
	return body
}

type wireBalancer struct {
	ID              string                     `json:"id"`
	Name            string                     `json:"name"`
	Description     string                     `json:"description"`
	Enabled         *bool                      `json:"enabled"`
	Proxied         bool                       `json:"proxied"`
	DefaultPools    []string                   `json:"default_pools"`
	FallbackPool    string                     `json:"fallback_pool"`
	SteeringPolicy  string                     `json:"steering_policy"`
	SessionAffinity string                     `json:"session_affinity"`
	RegionPools     map[string]json.RawMessage `json:"region_pools"`
	CountryPools    map[string]json.RawMessage `json:"country_pools"`
	POPPools        map[string]json.RawMessage `json:"pop_pools"`
	PoolSets        map[string]json.RawMessage `json:"pool_sets"`
	Rules           []json.RawMessage          `json:"rules"`
}

func (b *wireBalancer) balancer() Balancer {
	v := Balancer{ID: b.ID, Name: b.Name, Description: b.Description, Enabled: b.Enabled == nil || *b.Enabled, Proxied: b.Proxied, Pools: b.DefaultPools, Fallback: b.FallbackPool, Steering: b.SteeringPolicy, Affinity: cmp.Or(b.SessionAffinity, AffinityNone),
		Mapped: len(b.RegionPools)+len(b.CountryPools)+len(b.POPPools)+len(b.PoolSets)+len(b.Rules) > 0}
	if v.Steering == "" {
		v.Steering = SteerOff
		if len(b.RegionPools)+len(b.CountryPools)+len(b.POPPools) > 0 {
			v.Steering = SteerRegion
		}
	}
	return v
}

type wirePool struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Enabled        *bool    `json:"enabled"`
	MinimumOrigins int64    `json:"minimum_origins"`
	Monitor        string   `json:"monitor"`
	MonitorGroup   string   `json:"monitor_group"`
	CheckRegions   []string `json:"check_regions"`
	OriginSteering struct {
		Policy string `json:"policy"`
	} `json:"origin_steering"`
	Origins []struct {
		Name    string   `json:"name"`
		Address string   `json:"address"`
		Port    int64    `json:"port"`
		Enabled *bool    `json:"enabled"`
		Weight  *float64 `json:"weight"`
		Header  struct {
			Host []string `json:"Host"`
		} `json:"header"`
	} `json:"origins"`
}

func (p *wirePool) pool() Pool {
	v := Pool{ID: p.ID, Name: p.Name, Description: p.Description, Enabled: p.Enabled == nil || *p.Enabled, Least: int(p.MinimumOrigins), Monitor: p.Monitor, Group: p.MonitorGroup, Regions: p.CheckRegions, Steering: cmp.Or(p.OriginSteering.Policy, SteerRandom)}
	if len(p.Origins) > 0 {
		v.Origins = make([]Origin, len(p.Origins))
		for i := range p.Origins {
			o := &p.Origins[i]
			weight := 1.0
			if o.Weight != nil {
				weight = *o.Weight
			}
			origin := Origin{Name: o.Name, Address: o.Address, Port: int(o.Port), Enabled: o.Enabled == nil || *o.Enabled, Weight: weight, was: o.Address}
			if len(o.Header.Host) > 0 {
				origin.Host = o.Header.Host[0]
			}
			v.Origins[i] = origin
		}
	}
	return v
}

type wireMonitor struct {
	ID              string              `json:"id"`
	Description     string              `json:"description"`
	Type            string              `json:"type"`
	Port            int64               `json:"port"`
	Interval        int64               `json:"interval"`
	Timeout         int64               `json:"timeout"`
	Retries         int64               `json:"retries"`
	ConsecutiveDown int64               `json:"consecutive_down"`
	ConsecutiveUp   int64               `json:"consecutive_up"`
	Method          string              `json:"method"`
	Path            string              `json:"path"`
	ExpectedCodes   string              `json:"expected_codes"`
	ExpectedBody    string              `json:"expected_body"`
	FollowRedirects bool                `json:"follow_redirects"`
	AllowInsecure   bool                `json:"allow_insecure"`
	Header          map[string][]string `json:"header"`
}

func (m *wireMonitor) monitor() Monitor {
	v := Monitor{ID: m.ID, Description: m.Description, Type: strings.ToLower(m.Type), Port: int(m.Port), Interval: int(m.Interval), Timeout: int(m.Timeout), Retries: int(m.Retries), Fails: int(m.ConsecutiveDown), Successes: int(m.ConsecutiveUp)}
	if !v.overHTTP() {
		return v
	}
	v.HTTP = HTTPCheck{Method: m.Method, Path: m.Path, Codes: m.ExpectedCodes, Body: m.ExpectedBody, Redirects: m.FollowRedirects, AnyCertificate: m.AllowInsecure}
	for name, values := range m.Header {
		if strings.EqualFold(name, "Host") && len(values) > 0 {
			v.HTTP.Host = values[0]
		}
	}
	return v
}

// Balancers returns the zone's load balancers by name.
func (c *Client) Balancers(ctx context.Context, zoneID string) ([]Balancer, error) {
	var page struct {
		sdk.Status
		Result []wireBalancer `json:"result"`
	}
	var resp *http.Response
	if _, err := c.balancers.List(ctx, load_balancers.LoadBalancerListParams{ZoneID: sdk.String(zoneID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	return listOf(page.Result, (*wireBalancer).balancer, func(b Balancer) string { return b.Name }, nil)
}

// Pools returns the account's pools by name.
func (c *Client) Pools(ctx context.Context, accountID string) ([]Pool, error) {
	var page struct {
		sdk.Status
		Result []wirePool `json:"result"`
	}
	var resp *http.Response
	if _, err := c.pools.List(ctx, load_balancers.PoolListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	return listOf(page.Result, (*wirePool).pool, func(p Pool) string { return p.Name }, nil)
}

// Monitors returns the account's monitors by description.
func (c *Client) Monitors(ctx context.Context, accountID string) ([]Monitor, error) {
	var page struct {
		sdk.Status
		Result []wireMonitor `json:"result"`
	}
	var resp *http.Response
	if _, err := c.monitors.List(ctx, load_balancers.MonitorListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	return listOf(page.Result, (*wireMonitor).monitor, func(m Monitor) string { return m.Description }, nil)
}

func listOf[W, T any](found []W, of func(*W) T, name func(T) string, err error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	list := make([]T, len(found))
	for i := range found {
		list[i] = of(&found[i])
	}
	slices.SortStableFunc(list, func(a, b T) int { return strings.Compare(name(a), name(b)) })
	return list, nil
}

// create sends body to path. The session never sends it again by itself: the second one would be another.
func create[W, T any](ctx context.Context, c *Client, path string, body object, of func(*W) T) (T, error) {
	var made W
	if err := c.session.JSON(ctx, http.MethodPost, path, nil, body, &made); err != nil {
		var none T
		return none, err
	}
	return of(&made), nil
}

// update reads what is at path again, has change edit it and saves what is different, so the rest stays as it is, whether this package knows it or not.
func update[W, T any](ctx context.Context, c *Client, path string, of func(*W) T, wire func(T, object) object, change func(*T) error) (T, error) {
	var none T
	var raw object
	if err := c.session.JSON(ctx, http.MethodGet, path, nil, nil, &raw); err != nil {
		return none, err
	}
	text, err := segjson.Marshal(raw)
	if err != nil {
		return none, err
	}
	var was W
	if err := segjson.Unmarshal(text, &was); err != nil {
		return none, err
	}
	old := of(&was)
	next := of(&was)
	if err := change(&next); err != nil {
		return none, err
	}
	before, body := wire(old, raw), wire(next, raw)
	for name, value := range body {
		if alike(before[name], value) {
			delete(body, name)
		}
	}
	if len(body) == 0 {
		return old, nil
	}
	var saved W
	if err := c.session.JSON(ctx, http.MethodPatch, path, nil, body, &saved); err != nil {
		return none, err
	}
	return of(&saved), nil
}

func alike(a, b any) bool {
	x, errX := segjson.Marshal(a)
	y, errY := segjson.Marshal(b)
	return errX == nil && errY == nil && string(x) == string(y)
}

// CreateBalancer adds b, whose ID is ignored, to the zone. A hostname with DNS records leaves them for it.
func (c *Client) CreateBalancer(ctx context.Context, zoneID string, b Balancer) (Balancer, error) {
	return create(ctx, c, balancersPath(zoneID), b.wire(), balancerOf)
}

// UpdateBalancer has change edit the load balancer id. An error of change saves nothing.
func (c *Client) UpdateBalancer(ctx context.Context, zoneID, id string, change func(*Balancer) error) (Balancer, error) {
	return update(ctx, c, balancersPath(zoneID, id), balancerOf, func(b Balancer, _ object) object { return b.wire() }, change)
}

// DeleteBalancer removes the load balancer id. Its pools stay.
func (c *Client) DeleteBalancer(ctx context.Context, zoneID, id string) error {
	_, err := c.balancers.Delete(ctx, id, load_balancers.LoadBalancerDeleteParams{ZoneID: sdk.String(zoneID)})
	return session.Gone(err)
}

// CreatePool adds p, whose ID is ignored, to the account.
func (c *Client) CreatePool(ctx context.Context, accountID string, p Pool) (Pool, error) {
	return create(ctx, c, poolsPath(accountID), p.wire(nil), poolOf)
}

// UpdatePool has change edit the pool id. An error of change saves nothing.
func (c *Client) UpdatePool(ctx context.Context, accountID, id string, change func(*Pool) error) (Pool, error) {
	return update(ctx, c, poolsPath(accountID, id), poolOf, Pool.wire, change)
}

// DeletePool removes the pool id. Cloudflare refuses while a load balancer uses it.
func (c *Client) DeletePool(ctx context.Context, accountID, id string) error {
	_, err := c.pools.Delete(ctx, id, load_balancers.PoolDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// CreateMonitor adds m, whose ID is ignored, to the account.
func (c *Client) CreateMonitor(ctx context.Context, accountID string, m Monitor) (Monitor, error) {
	return create(ctx, c, monitorsPath(accountID), m.wire(nil), monitorOf)
}

// UpdateMonitor has change edit the monitor id. An error of change saves nothing.
func (c *Client) UpdateMonitor(ctx context.Context, accountID, id string, change func(*Monitor) error) (Monitor, error) {
	return update(ctx, c, monitorsPath(accountID, id), monitorOf, Monitor.wire, change)
}

// DeleteMonitor removes the monitor id. Cloudflare refuses while a pool uses it.
func (c *Client) DeleteMonitor(ctx context.Context, accountID, id string) error {
	_, err := c.monitors.Delete(ctx, id, load_balancers.MonitorDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// found is what one region has of a server.
type found struct {
	Healthy bool   `json:"healthy"`
	Failure string `json:"failure_reason"`
	Took    string `json:"rtt"`
}

// Health returns how the servers of p are doing.
func (c *Client) Health(ctx context.Context, accountID string, p Pool) (PoolHealth, error) {
	// The SDK takes the regions for one, and every address for the word "ip".
	var answer *struct {
		Regions map[string]struct {
			Origins []map[string]*found `json:"origins"`
		} `json:"pop_health"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, poolsPath(accountID, p.ID, "health"), nil, nil, &answer); err != nil {
		return PoolHealth{}, err
	}
	seen := map[string][]found{}
	if answer != nil {
		for _, name := range slices.Sorted(maps.Keys(answer.Regions)) {
			for _, one := range answer.Regions[name].Origins {
				for address, f := range one {
					if f != nil {
						seen[address] = append(seen[address], *f)
					}
				}
			}
		}
	}
	h := PoolHealth{Origins: map[string]OriginHealth{}}
	for address, all := range seen {
		h.Origins[address] = most(all)
	}
	h.Pool = p.health(h.Origins)
	return h, nil
}

// most is what the greater part of the regions found, as Cloudflare counts them.
func most(all []found) OriginHealth {
	good := 0
	for _, f := range all {
		if f.Healthy {
			good++
		}
	}
	h := OriginHealth{Health: Down}
	if good*2 > len(all) {
		h.Health = Healthy
	}
	for _, f := range all {
		if f.Healthy != (h.Health == Healthy) {
			continue
		}
		if took, err := time.ParseDuration(f.Took); err == nil && h.Took == 0 {
			h.Took = took
		}
		if h.Health == Down && h.Failure == "" {
			h.Failure = f.Failure
		}
	}
	return h
}

// health is how p is doing with its servers in the state of origins.
func (p Pool) health(origins map[string]OriginHealth) Health {
	on, good, known := 0, 0, 0
	for _, o := range p.Origins {
		if !o.Enabled {
			continue
		}
		on++
		switch origins[o.Address].Health {
		case Healthy:
			good++
			known++
		case Down:
			known++
		}
	}
	switch {
	case known == 0:
		return Unknown
	case good < max(p.Least, 1):
		return Down
	case good < on:
		return Degraded
	}
	return Healthy
}

// Healths returns how the pools are doing by their IDs. One that nothing checks or whose health cannot be read is not among them.
func (c *Client) Healths(ctx context.Context, accountID string, pools []Pool) map[string]PoolHealth {
	var lock sync.Mutex
	var wait sync.WaitGroup
	known, slots := map[string]PoolHealth{}, make(chan struct{}, 4)
	for _, p := range pools {
		if !p.Enabled || p.Monitor == "" && p.Group == "" {
			continue
		}
		wait.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if h, err := c.Health(ctx, accountID, p); err == nil {
				lock.Lock()
				defer lock.Unlock()
				known[p.ID] = h
			}
		})
	}
	wait.Wait()
	return known
}
