package kit

import (
	"math"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
)

// Bytes writes a size in the largest binary unit that keeps it at 1 or above: "1.5 MB".
func Bytes(cx *core.Scope, n float64) string {
	units := []string{"byte", "kilobyte", "megabyte", "gigabyte", "terabyte", "petabyte"}
	i := 0
	for math.Abs(n) >= 1024 && i < len(units)-1 {
		n /= 1024
		i++
	}
	scale := 10.0
	if n >= 100 || i == 0 {
		scale = 1
	}
	// The short form of a byte does not agree with its number.
	width := i18n.ShortWidth
	if i == 0 {
		width = i18n.LongWidth
	}
	return i18n.FormatUnit(cx.Env().Language(), math.Round(n*scale)/scale, units[i], width)
}

// Length writes d in the largest unit that keeps it whole: "7 days".
func Length(cx *core.Scope, d time.Duration) string {
	const day = 24 * time.Hour
	n, unit := d.Seconds(), "second"
	for _, u := range []struct {
		size time.Duration
		name string
	}{{365 * day, "year"}, {day, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}} {
		if d > 0 && d%u.size == 0 {
			n, unit = float64(d/u.size), u.name
			break
		}
	}
	return i18n.FormatUnit(cx.Env().Language(), n, unit, i18n.LongWidth)
}

// Count writes a whole number with the language's grouping.
func Count(cx *core.Scope, n float64) string { return i18n.FormatInteger(cx.Env().Language(), n) }

// agoUnits are the units Ago writes in, largest first.
var agoUnits = []struct {
	size time.Duration
	unit i18n.RelativeUnit
}{
	{365 * 24 * time.Hour, i18n.Years}, {30 * 24 * time.Hour, i18n.Months}, {24 * time.Hour, i18n.Days},
	{time.Hour, i18n.Hours}, {time.Minute, i18n.Minutes}, {time.Second, i18n.Seconds},
}

// Ago writes how long before now t was, in its largest whole unit; a time never set is empty.
func Ago(cx *core.Scope, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	value, unit := 0.0, i18n.Seconds
	for _, u := range agoUnits {
		if d.Abs() >= u.size {
			value, unit = math.Trunc(float64(d)/float64(u.size)), u.unit
			break
		}
	}
	return i18n.FormatRelativeTime(cx.Env().Language(), -value, unit, i18n.RelativeOptions{Named: value == 0, Width: i18n.ShortWidth})
}

// Time writes t's date and time in the user's zone; a time never set is empty.
func Time(cx *core.Scope, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return i18n.FormatDate(cx.Env().Language(), t.Local(), i18n.DateOptions{Skeleton: "yMMMdjms"})
}
