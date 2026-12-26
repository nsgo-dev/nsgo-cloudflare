package billing

import (
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
)

// money writes m to the cent: "$1,234.50" in English, "US$1,234.50" elsewhere. What is less than half a cent and not nothing is "<$0.01", since "$0.00" says it is free.
func money(cx *core.Scope, m Money) string {
	digits, perUnit := decimals(m.Currency), int64(1)
	for range digits {
		perUnit *= 10
	}
	cent := 1e9 / perUnit
	nanos, sign := m.Nanos, ""
	if nanos < 0 {
		nanos, sign = -nanos, "-"
	}
	// Whole cents, so that what is written is what the sum is.
	n := (nanos + cent/2) / cent
	if n == 0 && nanos > 0 {
		n, sign = 1, "<"+sign
	}
	return sign + withCurrency(cx, m.Currency, float64(n)/float64(perUnit), i18n.NumberOptions{MinFraction: digits, MaxFraction: digits, Integer: digits == 0})
}

// moneyBriefly writes m, a round amount, without the cents it does not have.
func moneyBriefly(cx *core.Scope, m Money) string {
	return withCurrency(cx, m.Currency, float64(m.Nanos)/1e9, i18n.NumberOptions{MinFraction: decimals(m.Currency), MaxFraction: 9, StripIfInteger: true})
}

// decimals is how many a currency is written with. Those with none are the ones card payments are common in.
func decimals(currency string) int {
	switch currency {
	case "JPY", "KRW", "VND", "CLP":
		return 0
	}
	return 2
}

// withCurrency writes n after its currency, which is a dollar sign for the dollars Cloudflare's prices are in and a code for any other.
func withCurrency(cx *core.Scope, currency string, n float64, o i18n.NumberOptions) string {
	lang := i18n.Language(cx)
	switch {
	case currency == "":
	case currency != "USD":
		currency += "\u00a0"
	case strings.HasPrefix(lang, "en"):
		currency = "$"
	default:
		currency = "US$"
	}
	return currency + i18n.FormatNumberWith(lang, n, o)
}
