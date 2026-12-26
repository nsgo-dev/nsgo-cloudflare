package kv_test

import (
	"context"
	"fmt"
	"log"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
)

// A namespace can hold any number of keys, so they come in pages, each with a cursor for the next one.
func ExampleClient_List() {
	ctx := context.Background()
	client := kv.NewClient(cftest.Demo().Session())
	namespaces, err := client.Namespaces(ctx, cftest.AccountID)
	if err != nil {
		log.Fatal(err)
	}
	for _, ns := range namespaces {
		if ns.Title != "sessions" {
			continue
		}
		pages, keys := 0, 0
		query := kv.Query{Prefix: "session:"}
		for {
			page, err := client.List(ctx, cftest.AccountID, ns.ID, query)
			if err != nil {
				log.Fatal(err)
			}
			pages++
			keys += len(page.Keys)
			if page.Cursor == "" {
				break
			}
			query.Cursor = page.Cursor
		}
		fmt.Println(keys, "keys in", pages, "pages")
	}
	// Output: 1240 keys in 2 pages
}
