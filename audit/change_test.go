package audit_test

import (
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
)

// history has the newest entry's resource changed before by an entry with resource, a JSON object.
func history(s *cftest.Server, resource string) {
	s.Handle("GET /accounts/{account}/logs/audit/{entry}/history", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"result":[{"id":"o","action":{"type":"update","result":"success","time":"2026-01-02T03:04:05Z"},"resource":`+resource+`}],"result_info":{"count":"1","history_status":"exact"}}`))
	})
}

// TestNothingLogged does not call a resource unchanged when Cloudflare logged too little of a change to tell.
func TestNothingLogged(t *testing.T) {
	for name, resource := range map[string]string{
		"no bodies":         `{"id":"9e107d9d372bb6826bd81d3542a419d6"}`,
		"only a name":       `{"id":"9e107d9d372bb6826bd81d3542a419d6","request":{"name":"www.example.com"}}`,
		"a list of answers": `{"id":"9e107d9d372bb6826bd81d3542a419d6","response":[{"code":1,"message":"x"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			history(s, resource)
			app := start(t, s, look{})
			open(t, app, newest)
			app.WaitFor("text:/did not log/", wait)
			if app.Exists("text:/^Same as/") || app.Exists("id:change") {
				t.Fatal("what was not logged is said to be the same, or to have changed")
			}
		})
	}
}
