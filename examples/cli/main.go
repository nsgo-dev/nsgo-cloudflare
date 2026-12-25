// Command cli uses the packages without their views: it prints a zone's DNS records. It reads a token from CLOUDFLARE_API_TOKEN.
//
//	cli ZONE_ID
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"text/tabwriter"

	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: cli ZONE_ID")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, session.Message(err))
		os.Exit(1)
	}
}

func run(ctx context.Context, zone string) error {
	s := session.New(session.Credentials{Token: os.Getenv("CLOUDFLARE_API_TOKEN")}, session.Config{})
	records, err := dns.NewClient(s).List(ctx, zone)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	for _, r := range records {
		fmt.Fprintf(w, "%s\t%s\t%s\n", r.Type, r.Name, r.Content)
	}
	return w.Flush()
}
