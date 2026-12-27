package zones

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/speed"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// How far a SpeedReport is.
const (
	SpeedRunning  = "RUNNING"
	SpeedComplete = "COMPLETE"
	SpeedFailed   = "FAILED"
)

// How often Cloudflare repeats a speed test by itself.
const (
	SpeedDaily  = "DAILY"
	SpeedWeekly = "WEEKLY"
)

// SpeedReport is what Google Lighthouse measured of a page on one kind of device.
type SpeedReport struct {
	// State is one of the constants of this package, empty while the test has none for the device.
	State string
	// Score is from 0 to 100, the more the faster.
	Score int
	// LargestPaint, FirstPaint and VisualSpeed are when the largest part, the first part and most of the page showed, Interactive when it answered the user reliably, and FirstByte when its server began to answer. Blocking is how long scripts kept it from answering in between.
	LargestPaint, FirstPaint, VisualSpeed, Interactive, FirstByte, Blocking time.Duration
	// LayoutShift is how much of the page moved by itself while it loaded, 0 for nothing.
	LayoutShift float64
	// Problem is why a test failed, such as "DNS_FAILURE", and Detail that in Lighthouse's words.
	Problem, Detail string
}

// SpeedRegion is a place that tests run from.
type SpeedRegion struct{ ID, Name string }

// SpeedTest is one test of a page, on a phone and on a computer.
type SpeedTest struct {
	ID              string
	Time            time.Time
	Region          SpeedRegion
	Mobile, Desktop SpeedReport
}

// Running reports whether a result of the test is still to come.
func (t SpeedTest) Running() bool {
	return t.Mobile.State == SpeedRunning || t.Desktop.State == SpeedRunning
}

// TestedPage is a page that was tested from a region.
type TestedPage struct {
	// URL has no scheme, as in "example.com/blog".
	URL    string
	Region SpeedRegion
	// Every is SpeedDaily or SpeedWeekly where Cloudflare repeats the test, and empty where it does not.
	Every string
	// Tests are the latest ones, the newest first.
	Tests []SpeedTest
}

// SpeedQuota is what the zone's plan has left for speed tests.
type SpeedQuota struct {
	// Tests is how many more can run this month, and Schedules how many more pages can be tested again and again.
	Tests, Schedules int
	Regions          []SpeedRegion
}

func speedRegion(r speed.LabeledRegion) SpeedRegion {
	return SpeedRegion{ID: string(r.Value), Name: r.Label}
}

func speedReport(r speed.LighthouseReport) SpeedReport {
	took := func(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }
	return SpeedReport{State: string(r.State), Score: int(r.PerformanceScore), LargestPaint: took(r.LCP), FirstPaint: took(r.FCP), VisualSpeed: took(r.Si), Interactive: took(r.TTI), FirstByte: took(r.TTFB), Blocking: took(r.TBT), LayoutShift: r.CLS,
		Problem: string(r.Error.Code), Detail: r.Error.Detail}
}

func speedTests(list []speed.Test) []SpeedTest {
	tests := make([]SpeedTest, len(list))
	for i, t := range list {
		tests[i] = speedTest(t)
	}
	slices.SortStableFunc(tests, func(a, b SpeedTest) int { return b.Time.Compare(a.Time) })
	return tests
}

func speedTest(t speed.Test) SpeedTest {
	return SpeedTest{ID: t.ID, Time: t.Date, Region: speedRegion(t.Region), Mobile: speedReport(t.MobileReport), Desktop: speedReport(t.DesktopReport)}
}

// SpeedAddress is how the speed tests write a page's address: without its scheme, and without the slash that a home page ends in. The page itself is on host, which is empty for what is no address.
func SpeedAddress(typed string) (address, host string) {
	typed = strings.TrimSpace(typed)
	if _, rest, ok := strings.Cut(typed, "://"); ok {
		typed = rest
	}
	u, err := url.Parse("https://" + typed)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(typed, " \t") {
		return "", ""
	}
	address = strings.ToLower(u.Host)
	if path := u.EscapedPath(); path != "/" || u.RawQuery != "" {
		address += path
	}
	if u.RawQuery != "" {
		address += "?" + u.RawQuery
	}
	return address, strings.ToLower(u.Hostname())
}

// SpeedQuota returns what the zone may still test.
func (c *Client) SpeedQuota(ctx context.Context, zoneID string) (SpeedQuota, error) {
	a, err := c.speed.Availabilities.List(ctx, speed.AvailabilityListParams{ZoneID: sdk.String(zoneID)})
	if err != nil {
		return SpeedQuota{}, err
	}
	q := SpeedQuota{Tests: int(a.Quota.RemainingTests), Schedules: int(a.Quota.RemainingSchedules)}
	for _, r := range a.Regions {
		q.Regions = append(q.Regions, speedRegion(r))
	}
	return q, nil
}

// TestedPages returns the zone's pages that were tested, a page once for each region.
func (c *Client) TestedPages(ctx context.Context, zoneID string) ([]TestedPage, error) {
	list, err := session.All(ctx, c.speed.Pages.ListAutoPaging(ctx, speed.PageListParams{ZoneID: sdk.String(zoneID)}))
	if err != nil {
		return nil, err
	}
	pages := make([]TestedPage, len(list))
	for i, p := range list {
		pages[i] = TestedPage{URL: p.URL, Region: speedRegion(p.Region), Every: string(p.ScheduleFrequency), Tests: speedTests(p.Tests)}
	}
	return pages, nil
}

// speedTestsPerPage is how many tests SpeedTests returns at once.
const speedTestsPerPage = 50

// SpeedTests returns the tests of the page address from region, the newest first, 50 for each number from 1 on; more reports whether others may follow.
func (c *Client) SpeedTests(ctx context.Context, zoneID, address, region string, number int) (tests []SpeedTest, more bool, err error) {
	// The SDK puts the address into the path as it is.
	params := speed.PageTestListParams{ZoneID: sdk.String(zoneID), Page: sdk.Int(int64(number)), PerPage: sdk.Int(int64(speedTestsPerPage))}
	params.Region.Value, params.Region.Present = speed.PageTestListParamsRegion(region), true
	found, err := c.speed.Pages.Tests.List(ctx, url.PathEscape(address), params)
	if err != nil {
		return nil, false, err
	}
	return speedTests(found.Result), len(found.Result) == speedTestsPerPage, nil
}

// TestSpeed starts a test of the page address from region, which takes a minute or so and counts against the plan's.
func (c *Client) TestSpeed(ctx context.Context, zoneID, address, region string) (SpeedTest, error) {
	params := speed.PageTestNewParams{ZoneID: sdk.String(zoneID)}
	params.Region.Value, params.Region.Present = speed.PageTestNewParamsRegion(region), true
	t, err := c.speed.Pages.Tests.New(ctx, url.PathEscape(address), params, session.Once())
	if err != nil {
		return SpeedTest{}, err
	}
	return speedTest(*t), nil
}

// RepeatSpeedTest has Cloudflare test the page address from region every day or week, and returns the first of those tests.
func (c *Client) RepeatSpeedTest(ctx context.Context, zoneID, address, region, every string) (SpeedTest, error) {
	params := speed.ScheduleNewParams{ZoneID: sdk.String(zoneID)}
	params.Region.Value, params.Region.Present = speed.ScheduleNewParamsRegion(region), true
	params.Frequency.Value, params.Frequency.Present = speed.ScheduleNewParamsFrequency(every), true
	s, err := c.speed.Schedule.New(ctx, url.PathEscape(address), params, session.Once())
	if err != nil {
		return SpeedTest{}, err
	}
	return speedTest(s.Test), nil
}

// StopSpeedTest ends what RepeatSpeedTest began. The tests so far stay.
func (c *Client) StopSpeedTest(ctx context.Context, zoneID, address, region string) error {
	params := speed.ScheduleDeleteParams{ZoneID: sdk.String(zoneID)}
	params.Region.Value, params.Region.Present = speed.ScheduleDeleteParamsRegion(region), true
	_, err := c.speed.Schedule.Delete(ctx, url.PathEscape(address), params)
	return session.Gone(err)
}
