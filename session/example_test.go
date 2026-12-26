package session_test

import (
	"context"
	"fmt"
	"log"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
)

// One session serves the clients of all services.
func Example() {
	ctx := context.Background()
	// The sample account's. A program's own is session.New(session.Credentials{Token: os.Getenv("CLOUDFLARE_API_TOKEN")}, session.Config{}).
	s := cftest.Demo().Session()

	websites, err := zones.NewClient(s).List(ctx, cftest.AccountID)
	if err != nil {
		log.Fatal(err)
	}
	for _, z := range websites {
		if z.Name != "example.com" {
			continue
		}
		records, err := dns.NewClient(s).List(ctx, z.ID)
		if err != nil {
			log.Fatal(err)
		}
		for _, r := range records {
			if r.Type == "CNAME" {
				fmt.Println(r.Name, "leads to", r.Content)
			}
		}
	}
	// Output:
	// docs.example.com leads to acme-docs.pages.dev
	// www.example.com leads to example.com
}

// Cloudflare's analytics answer GraphQL queries. The fields of the struct take the names before the colons.
func ExampleSession_GraphQL() {
	s := cftest.Demo().Session()
	const query = `query ($zone: string, $since: Date, $until: Date) {
  viewer {
    zones(filter: {zoneTag: $zone}) {
      points: httpRequests1dGroups(limit: 31, orderBy: [date_ASC], filter: {date_geq: $since, date_lt: $until}) {
        dimensions { time: date }
        sum { requests }
      }
    }
  }
}`
	var data struct {
		Viewer struct {
			Zones []struct {
				Points []struct {
					Dimensions struct{ Time string }
					Sum        struct{ Requests int }
				}
			}
		}
	}
	err := s.GraphQL(context.Background(), query, map[string]any{"zone": cftest.ZoneID, "since": "2026-03-06", "until": "2026-03-09"}, &data)
	if err != nil {
		log.Fatal(err)
	}
	for _, zone := range data.Viewer.Zones {
		for _, day := range zone.Points {
			fmt.Println(day.Dimensions.Time, day.Sum.Requests)
		}
	}
	// Output:
	// 2026-03-06 129707
	// 2026-03-07 82336
	// 2026-03-08 74120
}
