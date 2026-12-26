package dns

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns/locales"
)

// part is a field of the dialog for one value of a record's Data, called key in its JSON.
type part struct {
	key   string
	label func(cx *core.Scope) string
	// first is what a new record has.
	first string
	kind  partKind
	// low and high are the least and the most a number may be.
	low, high float64
	// choices are the numbers or words to pick from. One the record has beside them can be picked too.
	choices []ui.Option[string]
	// optional is left empty by some records.
	optional bool
	// example stands in an empty field.
	example string
}

type partKind uint8

const (
	partText partKind = iota
	partWhole
	// partDecimal is a number that may have a fraction.
	partDecimal
	// partKey is a key, a digest or a certificate, whose spaces and colons go.
	partKey
)

// line is one or more parts side by side. With a label of its own the parts are named to screen readers alone, and rule says what they take.
type line struct {
	label func(cx *core.Scope) string
	rule  string
	parts []part
}

func one(p part) line        { return line{parts: []part{p}} }
func side(p ...part) line    { return line{parts: p} }
func (p part) opt() part     { p.optional = true; return p }
func (p part) numeric() bool { return p.kind == partWhole || p.kind == partDecimal }

func text(key string, label func(cx *core.Scope) string, first, example string) part {
	return part{key: key, label: label, first: first, example: example}
}

func key(name string, label func(cx *core.Scope) string) part {
	return part{key: name, label: label, kind: partKey}
}

func whole(key string, label func(cx *core.Scope) string, first string, high float64) part {
	return part{key: key, label: label, first: first, kind: partWhole, high: high}
}

func decimal(key string, label func(cx *core.Scope) string, first string, low, high float64) part {
	return part{key: key, label: label, first: first, kind: partDecimal, low: low, high: high}
}

// coded is a number picked by what it stands for, whose names are those of its registry: pairs of the number and the name.
func coded(key string, label func(cx *core.Scope) string, first string, high float64, pairs ...string) part {
	p := whole(key, label, first, high)
	for pair := range slices.Chunk(pairs, 2) {
		p.choices = append(p.choices, ui.Option[string]{Value: pair[0], Label: pair[0] + " " + pair[1]})
	}
	return p
}

// words is a text picked from a few.
func words(key string, label func(cx *core.Scope) string, first string, all ...string) part {
	p := text(key, label, first, "")
	for _, w := range all {
		p.choices = append(p.choices, ui.Option[string]{Value: w, Label: w})
	}
	return p
}

const (
	max8  = 1<<8 - 1
	max16 = 1<<16 - 1
	// maxLength is the longest size and precision of a LOC record in meters, maxAltitude the highest it takes.
	maxLength   = 90_000_000
	maxAltitude = 42_849_672.95
	minAltitude = -100_000
	maxSeconds  = 59.999
)

// algorithms are the DNSSEC algorithms in use.
var algorithms = []string{"5", "RSASHA1", "7", "RSASHA1-NSEC3-SHA1", "8", "RSASHA256", "10", "RSASHA512", "13", "ECDSAP256SHA256", "14", "ECDSAP384SHA384", "15", "ED25519", "16", "ED448"}

// lines are the dialog's fields for the Data of each type, with the limits of Cloudflare's API.
var lines = map[string][]line{
	"CAA":   {side(words("tag", locales.Tag, "issue", "issue", "issuewild", "iodef"), whole("flags", locales.Flags, "0", max8)), one(text("value", locales.Value, "", "letsencrypt.org"))},
	"SRV":   {side(whole("priority", locales.Priority, "10", max16), whole("weight", locales.Weight, "0", max16), whole("port", locales.Port, "", max16)), one(text("target", locales.Target, "", "sip.example.com"))},
	"HTTPS": binding, "SVCB": binding,
	"TLSA": association, "SMIMEA": association,
	"DS": {side(whole("key_tag", locales.KeyTag, "", max16), coded("algorithm", locales.Algorithm, "13", max8, algorithms...)),
		one(coded("digest_type", locales.DigestType, "2", max8, "1", "SHA-1", "2", "SHA-256", "4", "SHA-384")), one(key("digest", locales.Digest))},
	"DNSKEY": {side(coded("flags", locales.Flags, "256", max16, "256", "ZSK", "257", "KSK"), whole("protocol", locales.Protocol, "3", max8)),
		one(coded("algorithm", locales.Algorithm, "13", max8, algorithms...)), one(key("public_key", locales.PublicKey))},
	"SSHFP": {side(coded("algorithm", locales.Algorithm, "4", max8, "1", "RSA", "2", "DSA", "3", "ECDSA", "4", "Ed25519", "6", "Ed448"), coded("type", locales.FingerprintType, "2", max8, "1", "SHA-1", "2", "SHA-256")),
		one(key("fingerprint", locales.Fingerprint))},
	"URI": {one(whole("weight", locales.Weight, "1", max16)), one(text("target", locales.Target, "", "https://example.com/"))},
	"NAPTR": {side(whole("order", locales.Order, "100", max16), whole("preference", locales.Preference, "10", max16)), side(text("flags", locales.Flags, "", "S").opt(), text("service", locales.Service, "", "SIP+D2U").opt()),
		one(text("regex", locales.Regex, "", "").opt()), one(text("replacement", locales.Replacement, ".", ""))},
	"CERT": {one(coded("type", locales.CertificateType, "1", max16, "1", "PKIX", "2", "SPKI", "3", "PGP", "4", "IPKIX", "5", "ISPKI", "6", "IPGP", "7", "ACPKIX", "8", "IACPKIX", "253", "URI", "254", "OID")),
		side(whole("key_tag", locales.KeyTag, "0", max16), whole("algorithm", locales.Algorithm, "0", max8)), one(key("certificate", locales.Certificate))},
	"LOC": {
		{label: locales.Latitude, rule: `0–90°, 0–59′, 0–59.999″`, parts: []part{whole("lat_degrees", locales.LatDegrees, "", 90), whole("lat_minutes", locales.LatMinutes, "0", 59), decimal("lat_seconds", locales.LatSeconds, "0", 0, maxSeconds), words("lat_direction", locales.LatDirection, "N", "N", "S")}},
		{label: locales.Longitude, rule: `0–180°, 0–59′, 0–59.999″`, parts: []part{whole("long_degrees", locales.LongDegrees, "", 180), whole("long_minutes", locales.LongMinutes, "0", 59), decimal("long_seconds", locales.LongSeconds, "0", 0, maxSeconds), words("long_direction", locales.LongDirection, "E", "E", "W")}},
		side(decimal("altitude", locales.Altitude, "0", minAltitude, maxAltitude), decimal("size", locales.Size, "1", 0, maxLength)),
		side(decimal("precision_horz", locales.PrecisionHorz, "10000", 0, maxLength), decimal("precision_vert", locales.PrecisionVert, "10", 0, maxLength)),
	},
}

var (
	binding = []line{side(whole("priority", locales.Priority, "1", max16), text("target", locales.Target, ".", "")), one(text("value", locales.Params, "", `alpn="h3,h2"`).opt())}

	association = []line{one(coded("usage", locales.Usage, "3", max8, "0", "PKIX-TA", "1", "PKIX-EE", "2", "DANE-TA", "3", "DANE-EE")),
		side(coded("selector", locales.Selector, "1", max8, "0", "Cert", "1", "SPKI"), coded("matching_type", locales.MatchingType, "1", max8, "0", "Full", "1", "SHA2-256", "2", "SHA2-512")), one(key("certificate", locales.Certificate))}
)

// names are what a record of the type is usually called, for those that are not called like a host.
var names = map[string]string{"SRV": "_sip._tcp", "TLSA": "_443._tcp", "URI": "_http._tcp"}

// details are what the dialog holds for the Data of each type, by the type and the part's key: what is typed for one type stays while another is looked at.
type details map[string]map[string]*core.Signal[string]

func newDetails(cx *core.Scope) details {
	d := details{}
	for t, all := range lines {
		d[t] = map[string]*core.Signal[string]{}
		for _, l := range all {
			for _, p := range l.parts {
				d[t][p.key] = core.NewSignal(cx, p.first)
			}
		}
	}
	return d
}

// show fills the fields with r's Data, and those of the other types with what a new record has.
func (d details) show(r Record) {
	now := texts(r.Data)
	for t, all := range lines {
		for _, l := range all {
			for _, p := range l.parts {
				v := p.first
				if t == r.Type && r.Data != nil {
					v = now[p.key]
				}
				d[t][p.key].Set(v)
			}
		}
	}
}

// texts are the values of data as the fields show them.
func texts(data any) map[string]string {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil
	}
	values := map[string]any{}
	in := json.NewDecoder(bytes.NewReader(raw))
	in.UseNumber()
	_ = in.Decode(&values)
	out := map[string]string{}
	for k, v := range values {
		out[k] = fmt.Sprint(v)
	}
	return out
}

// data is what the fields of type t hold, with was where nobody touched it, or false while something is missing or out of range.
func (d details) data(t string, was any) (any, bool) {
	before, values := texts(was), map[string]any{}
	for _, l := range lines[t] {
		for _, p := range l.parts {
			v, ok := p.read(d[t][p.key].Get(), before[p.key])
			if !ok {
				return nil, false
			}
			values[p.key] = v
		}
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return nil, false
	}
	return structures[t](raw), true
}

// read is what text stands for, and whether p takes it.
func (p part) read(text, was string) (any, bool) {
	switch p.kind {
	case partWhole:
		n, ok := input.Number(text)
		return n, ok && float64(n) >= p.low && float64(n) <= p.high
	case partDecimal:
		f, err := strconv.ParseFloat(strings.TrimSpace(input.Narrow(text)), 64)
		// What is not a number compares with nothing.
		return f, err == nil && f >= p.low && f <= p.high
	case partKey:
		if text != was {
			text = solid(text)
		}
	}
	text = typed(text, was)
	return text, text != "" || p.optional
}

// solid is a key, a digest or a certificate without what is there to make it easier to read.
func solid(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == ':' {
			return -1
		}
		return r
	}, text)
}

// fields are the dialog's rows for the Data of a record of type t, which was r before.
func (d details) fields(cx *core.Scope, t string, r Record) core.Node {
	now := map[string]string{}
	if t == r.Type {
		now = texts(r.Data)
	}
	var rows core.Group
	for _, l := range lines[t] {
		var cells []core.Node
		var wrong []func() bool
		for _, p := range l.parts {
			control, invalid := p.control(cx, d[t][p.key], now[p.key])
			wrong = append(wrong, invalid)
			if l.label != nil {
				share := cell
				if p.kind == partDecimal {
					// Its thousandths need more room than whole degrees and minutes.
					share.FlexGrow = 1.5
				}
				cells = append(cells, core.VStack(share, control))
				continue
			}
			f := kit.Field{Label: p.label(cx), Control: control}
			if p.numeric() && p.choices == nil {
				f.Invalid, f.Rule = invalid, locales.Range(cx, number(p.low), number(p.high))
			}
			cells = append(cells, core.VStack(cell, f))
		}
		row := core.HStack(core.Style{Gap: 8, AlignItems: core.AlignStart}, cells...)
		if l.label != nil {
			rows = append(rows, kit.Field{Label: l.label(cx), Control: row, Rule: l.rule, Invalid: func() bool { return slices.ContainsFunc(wrong, func(is func() bool) bool { return is() }) }})
			continue
		}
		rows = append(rows, row)
	}
	return rows
}

// cell gives the parts of a line the same width.
var cell = core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}

func number(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// control edits value, which was now before, and tells whether something was typed that p does not take. An empty field is only not filled in yet.
func (p part) control(cx *core.Scope, value *core.Signal[string], now string) (core.Node, func() bool) {
	id := "record-" + strings.ReplaceAll(p.key, "_", "-")
	if p.choices != nil {
		choices := p.choices
		if now != "" && !slices.ContainsFunc(choices, func(o ui.Option[string]) bool { return o.Value == now }) {
			choices = append(slices.Clone(choices), ui.Option[string]{Value: now, Label: now})
		}
		return ui.Select[string]{Options: choices, Value: value.Get, OnChange: value.Set, Label: p.label(cx), Style: core.Style{Width: core.Pct(100)}, TestID: id}, func() bool { return false }
	}
	invalid := func() bool {
		if strings.TrimSpace(value.Get()) == "" {
			return false
		}
		_, ok := p.read(value.Get(), now)
		return !ok
	}
	in := ui.Input{Label: p.label(cx), Value: value.Get, OnChange: value.Set, Invalid: invalid, Placeholder: p.example, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: id}
	switch {
	case p.kind == partWhole:
		in.KeyboardType = core.KeyboardNumber
	case p.kind == partDecimal && p.low >= 0:
		// The keyboards of numbers have no minus.
		in.KeyboardType = core.KeyboardDecimal
	case p.kind == partKey:
		in.Style = core.Style{FontFamily: ui.Mono, FontSize: 12}
	}
	return kit.Entry{Input: in}, invalid
}
