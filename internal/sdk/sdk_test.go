package sdk

import (
	"fmt"
	"sync"
	"testing"

	"github.com/cloudflare/cloudflare-go/v7/dns"
	"github.com/cloudflare/cloudflare-go/v7/zones"
)

func TestFields(t *testing.T) {
	list := zones.ZoneListParams{Name: String("example.com"), PerPage: Float(50)}
	list.Status.Value, list.Status.Present = zones.ZoneListParamsStatusActive, true
	if got, want := list.URLQuery().Encode(), "name=example.com&per_page=50&status=active"; got != want {
		t.Errorf("the query is %q, want %q", got, want)
	}
	record := dns.CNAMERecordParam{Name: String(""), Proxied: Bool(false)}
	body, err := record.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(body), `{"name":"","proxied":false}`; got != want {
		t.Errorf("the body is %s, want %s", got, want)
	}
	if n := Int(1000); !n.Present || n.Value != 1000 || n.Null {
		t.Errorf("Int(1000) is %+v", n)
	}
}

// TestFieldsKeepNothing says that a value, which may be a secret, stays only in the field it was made for.
func TestFieldsKeepNothing(t *testing.T) {
	made := String("secret")
	if made.Value != "secret" || text.Value != "" || text.Present {
		t.Errorf("String made %+v and keeps %+v", made, text)
	}
}

func TestFieldsAtOnce(t *testing.T) {
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			for range 200 {
				if s := fmt.Sprint(i); String(s).Value != s {
					t.Errorf("String(%q) has the value of another call", s)
				}
				if n := Int(int64(i)); n.Value != int64(i) {
					t.Errorf("Int(%d) is %d", i, n.Value)
				}
			}
		})
	}
	wg.Wait()
}
