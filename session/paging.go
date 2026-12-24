package session

import "context"

// Pager is what the SDK's ListAutoPaging methods return.
type Pager[T any] interface {
	Next() bool
	Current() T
	Err() error
}

// All reads every page of p. The SDK asks for the pages after the first without the caller's context, so a list given up, as by leaving the page that shows it, would be read to its end; All stops at ctx instead.
func All[T any](ctx context.Context, p Pager[T]) ([]T, error) {
	var all []T
	for p.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		all = append(all, p.Current())
	}
	return all, p.Err()
}
