package audit

import (
	"bufio"
	"context"
	"encoding/csv"
	"io"
	"strconv"
	"strings"
	"time"
)

// Format is what Export writes.
type Format string

const (
	// CSV has a row for each entry, with who did what to which resource, when and from where.
	CSV Format = "csv"
	// JSON is a list of the entries with everything Cloudflare tells of them.
	JSON Format = "json"
)

// exportSize is how many entries Export asks for at once, the most Cloudflare gives.
const exportSize = 1000

var columns = []string{"time", "action", "description", "result", "actor", "actor_type", "actor_ip", "through", "token", "product", "resource_type", "resource_id", "zone", "zone_id", "method", "address", "status", "ray_id", "id"}

func cells(e Entry) []string {
	when, result, status := "", string(Succeeded), ""
	if e.Failed {
		result = string(Failed)
	}
	if !e.Time.IsZero() {
		when = e.Time.UTC().Format(time.RFC3339)
	}
	if e.Request.Status != 0 {
		status = strconv.Itoa(e.Request.Status)
	}
	row := []string{when, e.Action, e.Description, result, e.Actor.Name(), e.Actor.Type, e.Actor.IP, e.Actor.Context, e.Actor.TokenName, e.Resource.Product, e.Resource.Type, e.Resource.ID, e.ZoneName, e.ZoneID, e.Request.Method, e.Request.URI, status, e.Request.Ray, e.ID}
	for i, cell := range row {
		row[i] = harmless(cell)
	}
	return row
}

// harmless keeps a spreadsheet from running a cell: names in the log are other people's choice, and one that begins like a formula would run as the file opens.
func harmless(cell string) string {
	if strings.HasPrefix(cell, "\t") || strings.HasPrefix(cell, "\r") || strings.HasPrefix(cell, "\n") || strings.ContainsAny(firstRune(strings.TrimSpace(cell)), "=+-@＝＋－＠") {
		return "'" + cell
	}
	return cell
}

func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return ""
}

// Export writes every entry that f finds to w, the newest first, page after page. progress, unless nil, hears after each page how many there are so far. When Export fails, what it wrote is only a part.
func (c *Client) Export(ctx context.Context, accountID string, f Filter, format Format, w io.Writer, progress func(entries int)) error {
	out := bufio.NewWriter(w)
	table := csv.NewWriter(out)
	if format == CSV {
		if err := table.Write(columns); err != nil {
			return err
		}
	}
	f, n := f.bounded(), 0
	if now := time.Now(); f.Before.After(now) {
		// What is logged from here on would move the entries of version 1 to later pages, and have some written twice.
		f.Before = now
	}
	for at := (Cursor{}); ; {
		page, err := c.list(ctx, accountID, f, at, exportSize)
		if err != nil {
			return err
		}
		for _, e := range page.Entries {
			if format == CSV {
				err = table.Write(cells(e))
			} else {
				_, err = out.WriteString(map[bool]string{true: "[\n", false: ",\n"}[n == 0] + e.Raw)
			}
			if err != nil {
				return err
			}
			n++
		}
		if progress != nil {
			progress(n)
		}
		if at = page.Next; !page.More {
			break
		}
	}
	if format == CSV {
		table.Flush()
		if err := table.Error(); err != nil {
			return err
		}
	} else if _, err := out.WriteString(map[bool]string{true: "[]\n", false: "\n]\n"}[n == 0]); err != nil {
		return err
	}
	return out.Flush()
}
