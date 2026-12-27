package kit

import (
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
)

var byteUnits = [...]string{"byte", "kilobyte", "megabyte", "gigabyte", "terabyte", "petabyte"}

// Bytes writes a size in the largest binary unit that keeps it at 1 or above: "1.5 MB".
func Bytes(cx *core.Scope, n float64) string {
	i := 0
	for math.Abs(n) >= 1024 && i < len(byteUnits)-1 {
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
	return i18n.FormatUnit(cx.Env().Language(), math.Round(n*scale)/scale, byteUnits[i], width)
}

var lengthUnits = [...]struct {
	size time.Duration
	name string
}{{365 * 24 * time.Hour, "year"}, {24 * time.Hour, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}}

// Length writes d in the largest unit that keeps it whole: "7 days".
func Length(cx *core.Scope, d time.Duration) string {
	n, unit := d.Seconds(), "second"
	if d > 0 {
		for _, u := range lengthUnits {
			if d%u.size == 0 {
				n, unit = float64(d/u.size), u.name
				break
			}
		}
	}
	return i18n.FormatUnit(cx.Env().Language(), n, unit, i18n.LongWidth)
}

// Count writes a whole number with the language's grouping.
func Count(cx *core.Scope, n float64) string { return i18n.FormatInteger(cx.Env().Language(), n) }

// agoUnits are the units Ago writes in, largest first.
var agoUnits = [...]struct {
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
	if tick := minutesKey.Use(cx); tick != nil {
		tick.Get()
	}
	d := time.Since(t)
	// Cloudflare's clock and the user's differ by a little, and what was just made is not in the future.
	if d < 0 && -d < time.Minute {
		d = 0
	}
	return formatRelativeDuration(cx, d)
}

// FromNow is Ago for a time that is to come, or was, such as when something expires.
func FromNow(cx *core.Scope, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	if tick := minutesKey.Use(cx); tick != nil {
		tick.Get()
	}
	return formatRelativeDuration(cx, time.Since(t))
}

func formatRelativeDuration(cx *core.Scope, d time.Duration) string {
	value, unit := 0.0, i18n.Seconds
	abs := d.Abs()
	for _, u := range agoUnits {
		if abs >= u.size {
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
	return Date(cx, t.Local(), "yMMMdjms")
}

// Date writes the parts of t that skeleton names, in t's own zone and with the 12 or 24 hours the user chose in the system's settings.
func Date(cx *core.Scope, t time.Time, skeleton string) string {
	return i18n.FormatDate(i18n.WithHourCycle(cx, i18n.Language(cx)), t, i18n.DateOptions{Skeleton: skeleton})
}

// Sentences is parts as one text, without the empty ones: a space comes between two, unless the first ends in a full-width mark, as Chinese and Japanese ones do. One that ends without a mark, as errors in Go do, gets a full stop before the next.
func Sentences(parts ...string) string {
	var b strings.Builder
	for _, part := range parts {
		if part == "" {
			continue
		}
		switch last, _ := utf8.DecodeLastRuneInString(b.String()); {
		case b.Len() == 0 || strings.ContainsRune("。！？；：，、）」』", last):
		case unicode.Is(unicode.Han, last):
			b.WriteString("。")
		case unicode.IsLetter(last) || unicode.IsDigit(last):
			b.WriteString(". ")
		default:
			b.WriteByte(' ')
		}
		b.WriteString(part)
	}
	return b.String()
}
