package console_test

import (
	"encoding/csv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
)

// TestExportLists saves the lists of an account that a report is made of, each with the rows the page shows, and with nothing secret.
func TestExportLists(t *testing.T) {
	headless(t)
	for _, list := range []struct{ service, row, menu, name, columns, holds string }{
		{"zones", "id:zone", "id:menu", "websites.csv", "name,status,paused,plan,type,name_servers,created,activated,id", "example.com"},
		{"workers", "id:script", "id:more", "workers.csv", "name,handlers,usage_model,compatibility_date,deployed_from,created,modified", "acme-api"},
		{"members", "id:member", "id:menu", "members.csv", "name,email,status,roles,two_factor,id", "@example.com"},
		{"tokens", "id:token", "id:menu", "api-tokens.csv", "name,status,expires,last_used,created,modified,creator,id", "active"},
		{"r2", "id:bucket", "id:more", "r2-buckets.csv", "name,jurisdiction,created", "default"},
	} {
		t.Run(list.service, func(t *testing.T) {
			t.Parallel()
			app := startService(t, faulty.New(cftest.Demo()), list.service)
			app.WaitFor(list.row, wait)
			walk(app, list.menu, "id:export-csv")
			app.WaitUntil(wait, func() bool { return len(app.Saves) == 1 })
			save := app.Saves[0]
			rows, err := csv.NewReader(strings.NewReader(string(save.Data))).ReadAll()
			if err != nil || save.Name != list.name || len(rows) < 2 {
				t.Fatalf("%s has %d rows, %v", save.Name, len(rows), err)
			}
			if got := strings.Join(rows[0], ","); got != list.columns {
				t.Errorf("the columns are %s", got)
			}
			if !strings.Contains(string(save.Data), list.holds) || strings.Contains(string(save.Data), cftest.Token) {
				t.Errorf("the file is\n%s", save.Data)
			}
		})
	}
}
