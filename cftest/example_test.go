package cftest_test

import (
	"context"
	"fmt"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// A test refuses a request, and then lets the user try again.
func ExampleServer_Fail() {
	fake := cftest.Demo()
	client := dns.NewClient(fake.Session())

	restore := fake.Fail("GET /zones/{zone}/dns_records", cftest.Refuse(403, 9109, "Unauthorized to access requested resource"))
	_, err := client.List(context.Background(), cftest.ZoneID)
	fmt.Println(session.Message(err))

	restore()
	records, err := client.List(context.Background(), cftest.ZoneID)
	fmt.Println(len(records) > 0, err)
	// Output:
	// Unauthorized to access requested resource (9109)
	// true <nil>
}
