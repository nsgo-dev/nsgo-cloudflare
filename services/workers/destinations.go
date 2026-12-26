package workers

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Telemetry is what a Destination takes.
type Telemetry string

const (
	TelemetryTraces  Telemetry = "opentelemetry-traces"
	TelemetryLogs    Telemetry = "opentelemetry-logs"
	TelemetryMetrics Telemetry = "opentelemetry-metrics"
)

// Destination is an OpenTelemetry endpoint of another service, to which scripts send their logs or traces by its name: see Recording.Destinations.
type Destination struct {
	// Slug names it to the API, and Name to a script's settings.
	Slug, Name string
	Telemetry  Telemetry
	URL        string
	// Headers are the names of the headers sent along. Their values are credentials, which this package reads past.
	Headers []string
	Enabled bool
	// Scripts are those that send to it.
	Scripts []string
	// Delivered is when something last arrived, and Failed when something last did not, for the reason Problem. Each is zero while it never happened.
	Delivered, Failed time.Time
	Problem           string
}

// Failing reports whether the last delivery failed.
func (d Destination) Failing() bool { return d.Failed.After(d.Delivered) }

// rawDestination is a destination as the API writes it.
type rawDestination struct {
	Slug    string   `json:"slug"`
	Name    string   `json:"name"`
	Enabled bool     `json:"enabled"`
	Scripts []string `json:"scripts"`
	Config  struct {
		URL       string         `json:"url"`
		Telemetry Telemetry      `json:"logpushDataset"`
		Headers   map[string]any `json:"headers"`
		Status    struct {
			Complete string `json:"last_complete"`
			Error    string `json:"last_error"`
			Message  string `json:"error_message"`
		} `json:"jobStatus"`
	} `json:"configuration"`
}

func (r rawDestination) destination() Destination {
	// A time that is not one, as of what never happened, is none.
	at := func(text string) time.Time { t, _ := time.Parse(time.RFC3339, text); return t }
	return Destination{Slug: r.Slug, Name: r.Name, Telemetry: r.Config.Telemetry, URL: r.Config.URL, Headers: slices.Sorted(maps.Keys(r.Config.Headers)), Enabled: r.Enabled, Scripts: r.Scripts,
		Delivered: at(r.Config.Status.Complete), Failed: at(r.Config.Status.Error), Problem: r.Config.Status.Message}
}

func destinationsPath(accountID string, slug ...string) string {
	path := "accounts/" + url.PathEscape(accountID) + "/workers/observability/destinations"
	for _, s := range slug {
		path += "/" + url.PathEscape(s)
	}
	return path
}

// Destinations returns the account's destinations, by name.
func (c *Client) Destinations(ctx context.Context, accountID string) ([]Destination, error) {
	raw, err := pagesOf(ctx, c, destinationsPath(accountID), "perPage", 50, func(r rawDestination) string { return r.Slug })
	if err != nil {
		return nil, err
	}
	list := make([]Destination, len(raw))
	for i, r := range raw {
		list[i] = r.destination()
	}
	slices.SortFunc(list, func(a, b Destination) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

var destinationName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$`)

// ValidDestination reports whether Cloudflare takes name for a destination: lowercase letters, digits and hyphens between them, two at least.
func ValidDestination(name string) bool { return destinationName.MatchString(name) }

// AddDestination makes a destination called name, turned on. headers are sent along with everything, as the key of the service that takes it. Cloudflare first sends it a test, and refuses one that does not answer it.
func (c *Client) AddDestination(ctx context.Context, accountID, name string, telemetry Telemetry, address string, headers map[string]string) error {
	if headers == nil {
		headers = map[string]string{}
	}
	return c.session.JSON(ctx, http.MethodPost, destinationsPath(accountID), nil, map[string]any{"name": name, "enabled": true, "configuration": map[string]any{"type": "logpush", "logpushDataset": telemetry, "url": address, "headers": headers}}, nil)
}

// ErrDestinationChanged is ChangeDestination's failure when somebody else changed it since it was read.
var ErrDestinationChanged = errors.New("the destination was changed elsewhere since it was read")

// ErrHeadersLost is ChangeDestination's failure when the change was made and headers that were to stay are gone.
var ErrHeadersLost = errors.New("Cloudflare did not keep the headers")

// ChangeDestination turns the destination that is as was on or off, and sends what it takes to address. headers replace all of its headers, and leave them as they are when nil.
func (c *Client) ChangeDestination(ctx context.Context, accountID string, was Destination, address string, enabled bool, headers map[string]string) error {
	var now rawDestination
	if err := c.session.JSON(ctx, http.MethodGet, destinationsPath(accountID, was.Slug), nil, nil, &now); err != nil {
		return err
	}
	if d := now.destination(); d.URL != was.URL || d.Enabled != was.Enabled || !slices.Equal(d.Headers, was.Headers) {
		return ErrDestinationChanged
	}
	body := map[string]any{"enabled": enabled}
	if address != was.URL || headers != nil {
		// The reference wants the headers with every other change, and does not say what one without them does to those it has: the answer tells.
		config := map[string]any{"type": "logpush", "url": address, "headers": map[string]string{}, "replaceHeaders": headers != nil}
		if headers != nil {
			config["headers"] = headers
		}
		body["configuration"] = config
	}
	var saved rawDestination
	if err := c.session.JSON(ctx, http.MethodPatch, destinationsPath(accountID, was.Slug), nil, body, &saved); err != nil {
		return err
	}
	if headers == nil && body["configuration"] != nil && !slices.Equal(saved.destination().Headers, was.Headers) {
		return ErrHeadersLost
	}
	return nil
}

// DeleteDestination deletes a destination. What scripts send to it goes nowhere from then on.
func (c *Client) DeleteDestination(ctx context.Context, accountID, slug string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, destinationsPath(accountID, slug), nil, nil, nil))
}
