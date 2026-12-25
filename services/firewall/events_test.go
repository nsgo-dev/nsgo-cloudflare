package firewall_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
)

// TestOlderEventsFail offers to ask again for older events that did not come, which the list itself asks for once, and asks by itself after a refresh.
func TestOlderEventsFail(t *testing.T) {
	s := cftest.Demo()
	now := time.Now().UTC()
	var events []map[string]any
	for i := range 130 {
		events = append(events, map[string]any{"action": "block", "clientIP": "192.0.2.1", "datetime": now.Add(-time.Duration(i+1) * time.Minute), "clientRequestPath": fmt.Sprintf("/%d", i), "clientRequestHTTPMethodName": "GET", "rayName": fmt.Sprintf("8f%014x", i)})
	}
	var failing atomic.Bool
	failing.Store(true)
	s.HandleGraphQL("firewallEventsAdaptive", func(r *cftest.Request) cftest.Response {
		var in struct {
			Variables struct{ Since, Until time.Time }
		}
		r.Decode(&in)
		if strings.Contains(string(r.Body), "AdaptiveGroups") {
			return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"zones":[{"firewallEventsAdaptiveGroups":[]}]}},"errors":null}`))
		}
		found := slices.DeleteFunc(slices.Clone(events), func(e map[string]any) bool { return e["datetime"].(time.Time).After(in.Variables.Until) })
		if len(found) < len(events) && failing.Load() {
			return cftest.Refuse(http.StatusInternalServerError, 1, "Try later")
		}
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"zones": []any{map[string]any{"firewallEventsAdaptive": found[:min(len(found), firewall.EventLimit)]}}}}, "errors": nil})
		return cftest.Raw("application/json", body)
	})
	for name, again := range map[string]string{"retry": "id:try-again", "refresh": "id:refresh"} {
		t.Run(name, func(t *testing.T) {
			failing.Store(true)
			app := start(t, s)
			app.Press("text:Events")
			app.WaitFor("text:GET /0", wait)
			app.Scroll("id:event", 8000)
			app.WaitFor("id:trouble", 30*time.Second)
			failing.Store(false)
			app.Press(again)
			app.WaitForGone("id:trouble", 30*time.Second)
			// The list has nowhere to scroll until the older events are in it.
			app.WaitUntil(wait, func() bool {
				list := app.Find("id:event").Children[0]
				return list.Offset.Y < list.Content.Height-list.Frame.Size.Height
			})
			app.Scroll("id:event", 8000)
			app.WaitFor("text:GET /129", wait)
		})
	}
}
