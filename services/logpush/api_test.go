package logpush_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/logpush"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	all = "/accounts/{account}/logpush/jobs"
	one = all + "/{job}"
)

var (
	account = logpush.Owner{AccountID: cftest.AccountID}
	website = logpush.Owner{AccountID: cftest.AccountID, ZoneID: cftest.ZoneID}
)

func TestJobs(t *testing.T) {
	c := logpush.NewClient(cftest.Demo().Session())
	list, err := c.Jobs(t.Context(), account)
	if err != nil || len(list) != 3 {
		t.Fatalf("got %+v, %v", list, err)
	}
	if j := list[0]; j.ID != cftest.FailingLogpushJobID || j.Destination != "https://siem.example.com" || j.Error != "error uploading to https://siem.example.com: unexpected status 503" || j.Failed.IsZero() {
		t.Errorf("the first is %+v", j)
	}
	if j := list[1]; j.Name != "" || j.Title() != "Gateway DNS" || j.Destination != "s3://acme-security/gateway" || j.Enabled || !j.Delivered.IsZero() {
		t.Errorf("the second is %+v", j)
	}
	if j := list[2]; j.ID != cftest.LogpushJobID || j.Destination != "r2://acme-logs/workers/{DATE}" || !j.Enabled || j.Sample != 1 || len(j.Fields) != 4 {
		t.Errorf("the third is %+v", j)
	}
	if list, err = c.Jobs(t.Context(), website); err != nil || len(list) != 1 || list[0].ID != cftest.ZoneLogpushJobID || list[0].Sample != 0.1 {
		t.Errorf("the website has %+v, %v", list, err)
	}
}

// TestSecrets keeps what signs in to a destination out of everything the client returns.
func TestSecrets(t *testing.T) {
	const secret = "s3cret"
	fake := cftest.New()
	var destination string
	fake.Handle("GET "+one, func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": 1, "destination_conf": destination, "error_message": "could not write to " + destination + ", try again"})
	})
	c := logpush.NewClient(fake.Session())
	for to, want := range map[string]string{
		"r2://logs/a/{DATE}?access-key-id=s3cret&secret-access-key=s3cret": "r2://logs/a/{DATE}",
		"s3://logs/a?region=x&token=s3cret":                                "s3://logs/a",
		"gs://logs":                                                        "gs://logs",
		"azure://acme.blob.core.windows.net/logs?sig=s3cret":               "azure://acme.blob.core.windows.net/logs",
		"https://user:s3cret@siem.example.com/s3cret?header_A=s3cret":      "https://siem.example.com",
		"https://siem.example.com/hook#s3cret":                             "https://siem.example.com",
		"splunk://splunk.example.com/s3cret?header_Authorization=s3cret":   "splunk://splunk.example.com",
		"datadog://http-intake.logs.example.com/v1/input?header=s3cret":    "datadog://http-intake.logs.example.com",
	} {
		destination = to
		job, err := c.Job(t.Context(), account, 1)
		if err != nil || job.Destination != want || job.Error != "could not write to "+want+", try again" {
			t.Errorf("%s shows as %+v, %v", to, job, err)
		}
	}
	destination = secret
	if job, err := c.Job(t.Context(), account, 1); err != nil || job.Destination != "" || strings.Contains(job.Error, secret) {
		t.Errorf("a destination without a scheme shows as %q with the error %q, %v", job.Destination, job.Error, err)
	}
	said := ""
	fake.Handle("GET "+one, func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": 1, "destination_conf": destination, "error_message": said})
	})
	destination = `https://siem.example.com/hook-s3cret?a="s3cret"&header_Authorization=Bearer%20s3cret&region=eu-west-1`
	for message, want := range map[string]string{
		"put to " + destination + " failed":                     "put to https://siem.example.com failed",
		`Post "` + destination + `": timeout`:                   `Post "https://siem.example.com": timeout`,
		"no such path /hook-s3cret":                             "no such path /…",
		"the header Authorization: Bearer s3cret is not taken":  "the header Authorization: … is not taken",
		"the token s3cret has expired in eu-west-1, status 401": "the token … has expired in eu-west-1, status 401",
	} {
		said = message
		if job, err := c.Job(t.Context(), account, 1); err != nil || job.Error != want {
			t.Errorf("%q shows as %q, %v", message, job.Error, err)
		}
	}
	// Turning a job on has Cloudflare look at its destination too.
	fake.Handle("PUT "+one, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1002, "error validating destination: error uploading to "+destination)
	})
	if _, err := c.Switch(t.Context(), account, 1, true); err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "https://siem.example.com") {
		t.Errorf("the refusal to turn it on is %v", err)
	}
	fake.Handle("POST "+all, func(r *cftest.Request) cftest.Response {
		var in struct {
			To string `json:"destination_conf"`
		}
		r.Decode(&in)
		header, _ := url.QueryUnescape(in.To)
		return cftest.Refuse(http.StatusBadRequest, 1002, "error validating destination: error uploading to "+in.To+" as "+header)
	})
	for _, to := range []logpush.Destination{logpush.Bucket{AccountID: "a", Name: "logs", AccessKey: secret, Secret: secret}, logpush.Endpoint{URL: "https://siem.example.com/" + secret + "?key=" + secret, Header: "Authorization", Secret: "Bearer " + secret}} {
		_, err := c.Create(t.Context(), account, "", logpush.WorkersTraces, []string{"Event"}, to)
		refused, ok := session.AsAPIError(err)
		if !ok || refused.Status != http.StatusBadRequest || strings.Contains(fmt.Sprintf("%v %+v", err, refused), secret) || !strings.Contains(err.Error(), "error validating destination") {
			t.Errorf("the refusal is %v", err)
		}
	}
}

func TestSwitchAndDelete(t *testing.T) {
	c := logpush.NewClient(cftest.Demo().Session())
	for _, on := range []bool{false, true} {
		job, err := c.Switch(t.Context(), account, cftest.LogpushJobID, on)
		if err != nil || job.Enabled != on || job.Name != "worker-traces" || job.Destination != "r2://acme-logs/workers/{DATE}" {
			t.Errorf("got %+v, %v", job, err)
		}
	}
	for range 2 {
		if err := c.Delete(t.Context(), account, cftest.LogpushJobID); err != nil {
			t.Error(err)
		}
	}
	if _, err := c.Job(t.Context(), account, cftest.LogpushJobID); session.KindOf(err) != session.KindNotFound {
		t.Errorf("got %v", err)
	}
}

// TestCreate checks the request a new job is made with, for each destination.
func TestCreate(t *testing.T) {
	type request struct {
		Name, Dataset string
		To            string `json:"destination_conf"`
		Enabled       bool
		Output        map[string]any `json:"output_options"`
	}
	fake := cftest.New()
	var in request
	fake.Handle("POST /zones/{zone}/logpush/jobs", func(r *cftest.Request) cftest.Response {
		in = request{}
		r.Decode(&in)
		return cftest.Result(map[string]any{"id": 7})
	})
	c := logpush.NewClient(fake.Session())
	for want, to := range map[string]logpush.Destination{
		"r2://logs?account-id=a&access-key-id=k&secret-access-key=s%2B%2F%3D":          logpush.Bucket{AccountID: "a", Name: "logs", AccessKey: "k", Secret: "s+/="},
		"r2://logs/web%20logs/{DATE}?account-id=a&access-key-id=k&secret-access-key=s": logpush.Bucket{AccountID: "a", Name: "logs", Path: "/web logs//", Daily: true, AccessKey: "k", Secret: "s"},
		"https://logs.example.com/in":                                           logpush.Endpoint{URL: "https://logs.example.com/in"},
		"https://logs.example.com/in?a=b&header_Authorization=Basic%20eA%3D%3D": logpush.Endpoint{URL: "https://logs.example.com/in?a=b", Header: "Authorization", Secret: "Basic eA=="},
		"https://logs.example.com?header_X-Key=k%26v":                           logpush.Endpoint{URL: "https://logs.example.com", Header: "X-Key", Secret: "k&v"},
	} {
		job, err := c.Create(t.Context(), website, "n", logpush.HTTPRequests, []string{"ClientIP", "RayID"}, to)
		if err != nil || job.ID != 7 {
			t.Errorf("got %+v, %v", job, err)
		}
		if in.To != want || in.Name != "n" || in.Dataset != "http_requests" || !in.Enabled || in.Output["timestamp_format"] != "rfc3339" || fmt.Sprint(in.Output["field_names"]) != "[ClientIP RayID]" {
			t.Errorf("the request is %+v, not to %s", in, want)
		}
	}
	if _, err := c.Create(t.Context(), website, "n", logpush.HTTPRequests, nil, logpush.Endpoint{URL: "https://logs.example.com"}); !errors.Is(err, logpush.ErrFields) {
		t.Errorf("got %v", err)
	}
}

func TestDatasets(t *testing.T) {
	c := logpush.NewClient(cftest.Demo().Session())
	fields, err := c.Fields(t.Context(), website, logpush.HTTPRequests)
	if err != nil || len(fields) != 11 || !slices.IsSorted(fields) {
		t.Errorf("got %v, %v", fields, err)
	}
	if _, err := c.Fields(t.Context(), account, "casb_findings"); session.KindOf(err) != session.KindForbidden {
		t.Errorf("got %v", err)
	}
	ofAccount, ofWebsite := account.Datasets(), website.Datasets()
	if !slices.Contains(ofAccount, logpush.WorkersTraces) || slices.Contains(ofWebsite, logpush.WorkersTraces) || !slices.Contains(ofWebsite, "dns_logs") || slices.Contains(ofAccount, "dns_logs") {
		t.Errorf("the account has %v, the website %v", ofAccount, ofWebsite)
	}
	if name := logpush.Dataset("new_logs").String(); name != "new_logs" {
		t.Errorf("an unknown dataset is called %q", name)
	}
}

// TestStrange reads answers with nothing in them, and a job from before output_options.
func TestStrange(t *testing.T) {
	fake := cftest.New()
	answer := `null`
	fake.Handle("GET "+all, func(*cftest.Request) cftest.Response { return cftest.Result(json.RawMessage(answer)) })
	c := logpush.NewClient(fake.Session())
	if list, err := c.Jobs(t.Context(), account); err != nil || len(list) != 0 {
		t.Errorf("got %+v, %v", list, err)
	}
	answer = `[{"id":1,"name":null,"output_options":{"sample_rate":0},"last_error":null},{"id":3,"output_options":null},{"id":2,"dataset":"http_requests","logpull_options":"fields=RayID,ClientIP&timestamps=rfc3339"}]`
	list, err := c.Jobs(t.Context(), account)
	if err != nil || len(list) != 3 {
		t.Fatalf("got %+v, %v", list, err)
	}
	for _, j := range list {
		if j.Sample != 1 || j.ID == 2 && !slices.Equal(j.Fields, []string{"RayID", "ClientIP"}) {
			t.Errorf("got %+v", j)
		}
	}
}
