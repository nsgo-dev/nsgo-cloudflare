package zones

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/healthchecks"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// What a health check speaks to the server.
const (
	CheckHTTPS = "HTTPS"
	CheckHTTP  = "HTTP"
	CheckTCP   = "TCP"
)

// How a server is doing, by its health check.
const (
	Healthy   = "healthy"
	Unhealthy = "unhealthy"
	// Suspended is for a check that does not run.
	Suspended = "suspended"
)

// CheckRegions are where Cloudflare can check from. AllRegions is every one of its data centers, for the Business and Enterprise plans.
var CheckRegions = []string{"WNAM", "ENAM", "NSAM", "SSAM", "WEU", "EEU", "NAF", "SAF", "ME", "IN", "SEAS", "NEAS", "OC", AllRegions}

const AllRegions = "ALL_REGIONS"

// HealthCheck has Cloudflare ask a server of the zone, over and over, whether it still answers.
type HealthCheck struct {
	ID string
	// Name has letters, digits, hyphens and underscores.
	Name, Description string
	// Address is the server's host name or IP address.
	Address string
	// Type is CheckHTTPS, CheckHTTP or CheckTCP.
	Type string
	// Port is 0 for the usual one of Type, which is 443 for CheckHTTPS and 80 for the others.
	Port int
	// Regions are where it checks from, of CheckRegions; Cloudflare picks one when there are none.
	Regions []string
	// Interval and Timeout are in seconds. Retries is how often a check that got no answer in time is made again at once.
	Interval, Timeout, Retries int
	// Fails and Successes are how many checks in a row have to fail, or to succeed, until Status changes.
	Fails, Successes int
	Suspended        bool
	HTTP             HTTPCheck

	// Status is how the server is doing, and Failure why it is unhealthy, in Cloudflare's words.
	Status, Failure string
	Modified        time.Time
}

// HTTPCheck is what a check of the types CheckHTTPS and CheckHTTP asks, and what it takes for an answer.
type HTTPCheck struct {
	// Method is GET or HEAD.
	Method, Path string
	// Host is the Host header, which names the website to a server that has several. Empty leaves it to Cloudflare.
	Host string
	// Codes are the statuses of a good answer, such as "200" or "2xx" for all that start with 2, and Body a text that is in the first 10 KB of it, in upper or lower case.
	Codes []string
	Body  string
	// Redirects follows an answer that leads elsewhere, and AnyCertificate takes one that nobody vouches for.
	Redirects, AnyCertificate bool
}

// usualPort is where Cloudflare checks when it is told no port.
func usualPort(typ string) int {
	if typ == CheckHTTPS {
		return 443
	}
	return 80
}

func healthOf(h *healthchecks.Healthcheck) HealthCheck {
	c := HealthCheck{ID: h.ID, Name: h.Name, Description: h.Description, Address: h.Address, Type: h.Type, Port: int(h.HTTPConfig.Port), Interval: int(h.Interval), Timeout: int(h.Timeout), Retries: int(h.Retries),
		Fails: int(h.ConsecutiveFails), Successes: int(h.ConsecutiveSuccesses), Suspended: h.Suspended, Status: string(h.Status), Failure: h.FailureReason, Modified: h.ModifiedOn}
	for _, r := range h.CheckRegions {
		c.Regions = append(c.Regions, string(r))
	}
	if h.Type == CheckTCP {
		c.Port = int(h.TCPConfig.Port)
		return c
	}
	c.HTTP = HTTPCheck{Method: string(h.HTTPConfig.Method), Path: h.HTTPConfig.Path, Codes: h.HTTPConfig.ExpectedCodes, Body: h.HTTPConfig.ExpectedBody, Redirects: h.HTTPConfig.FollowRedirects, AnyCertificate: h.HTTPConfig.AllowInsecure}
	for name, values := range h.HTTPConfig.Header {
		if strings.EqualFold(name, "Host") && len(values) > 0 {
			c.HTTP.Host = values[0]
		}
	}
	return c
}

// HealthChecks returns the zone's checks by name. The free plan has none.
func (c *Client) HealthChecks(ctx context.Context, zoneID string) ([]HealthCheck, error) {
	found, err := session.All(ctx, c.health.ListAutoPaging(ctx, healthchecks.HealthcheckListParams{ZoneID: cloudflare.F(zoneID)}))
	if err != nil {
		return nil, err
	}
	list := make([]HealthCheck, len(found))
	for i := range found {
		list[i] = healthOf(&found[i])
	}
	slices.SortStableFunc(list, func(a, b HealthCheck) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// wire puts h into now, a check as Cloudflare keeps it, whose other parts stay.
func (h HealthCheck) wire(now map[string]any) map[string]any {
	body := map[string]any{}
	for name, value := range now {
		// What Cloudflare says of a check is not for it to be told.
		if !slices.Contains([]string{"id", "status", "failure_reason", "created_on", "modified_on"}, name) {
			body[name] = value
		}
	}
	var regions any
	if len(h.Regions) > 0 {
		regions = h.Regions
	}
	for name, value := range map[string]any{"name": h.Name, "description": h.Description, "address": h.Address, "type": h.Type, "check_regions": regions, "interval": h.Interval, "timeout": h.Timeout, "retries": h.Retries,
		"consecutive_fails": h.Fails, "consecutive_successes": h.Successes, "suspended": h.Suspended} {
		body[name] = value
	}
	part := func(name string) map[string]any {
		of, _ := body[name].(map[string]any)
		if of == nil {
			of = map[string]any{}
		}
		body[name] = of
		// The usual port is another one for another type.
		delete(of, "port")
		if h.Port > 0 {
			of["port"] = h.Port
		}
		return of
	}
	if h.Type == CheckTCP {
		part("tcp_config")["method"] = "connection_established"
		delete(body, "http_config")
		return body
	}
	ask := part("http_config")
	delete(body, "tcp_config")
	header, _ := ask["header"].(map[string]any)
	other := map[string]any{}
	for name, values := range header {
		if !strings.EqualFold(name, "Host") {
			other[name] = values
		}
	}
	if h.HTTP.Host != "" {
		other["Host"] = []string{h.HTTP.Host}
	}
	ask["header"] = nil
	if len(other) > 0 {
		ask["header"] = other
	}
	ask["method"], ask["path"], ask["expected_codes"], ask["expected_body"], ask["follow_redirects"], ask["allow_insecure"] = h.HTTP.Method, h.HTTP.Path, append([]string{}, h.HTTP.Codes...), h.HTTP.Body, h.HTTP.Redirects, h.HTTP.AnyCertificate
	return body
}

// CreateHealthCheck adds a check, whose ID, Status and Failure are ignored, and returns it as Cloudflare keeps it.
func (c *Client) CreateHealthCheck(ctx context.Context, zoneID string, h HealthCheck) (HealthCheck, error) {
	// The session never sends this again by itself: the second one would be another check.
	var made healthchecks.Healthcheck
	if err := c.session.JSON(ctx, http.MethodPost, healthPath(zoneID), nil, h.wire(nil), &made); err != nil {
		return HealthCheck{}, err
	}
	return healthOf(&made), nil
}

// UpdateHealthCheck reads the check id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does what HealthCheck does not hold. An error of change saves nothing.
func (c *Client) UpdateHealthCheck(ctx context.Context, zoneID, id string, change func(*HealthCheck) error) (HealthCheck, error) {
	var raw map[string]any
	if err := c.session.JSON(ctx, http.MethodGet, healthPath(zoneID, id), nil, nil, &raw); err != nil {
		return HealthCheck{}, err
	}
	text, err := json.Marshal(raw)
	if err != nil {
		return HealthCheck{}, err
	}
	var now healthchecks.Healthcheck
	if err := json.Unmarshal(text, &now); err != nil {
		return HealthCheck{}, err
	}
	h := healthOf(&now)
	if err := change(&h); err != nil {
		return HealthCheck{}, err
	}
	var saved healthchecks.Healthcheck
	if err := c.session.JSON(ctx, http.MethodPut, healthPath(zoneID, id), nil, h.wire(raw), &saved); err != nil {
		return HealthCheck{}, err
	}
	return healthOf(&saved), nil
}

// DeleteHealthCheck removes the check id.
func (c *Client) DeleteHealthCheck(ctx context.Context, zoneID, id string) error {
	_, err := c.health.Delete(ctx, id, healthchecks.HealthcheckDeleteParams{ZoneID: cloudflare.F(zoneID)})
	return session.Gone(err)
}

func healthPath(zoneID string, id ...string) string {
	path := "zones/" + url.PathEscape(zoneID) + "/healthchecks"
	for _, one := range id {
		path += "/" + url.PathEscape(one)
	}
	return path
}
