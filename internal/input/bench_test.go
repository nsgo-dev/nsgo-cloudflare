package input

import "testing"

func BenchmarkNarrowASCII(b *testing.B) {
	inputs := []string{
		"api-gateway-prod.example.com",
		"192.0.2.10",
		"v=spf1 include:_spf.example.net ~all",
		"host-0199.internal.example.com",
	}
	b.ReportAllocs()
	b.ResetTimer()
	var sink string
	for b.Loop() {
		for _, s := range inputs {
			sink = Narrow(s)
		}
	}
	_ = sink
}

func BenchmarkASCII(b *testing.B) {
	inputs := []string{
		"api-gateway-prod.example.com",
		"www.example.com",
		"_dmarc.example.com",
		"*.staging.example.com",
	}
	b.ReportAllocs()
	b.ResetTimer()
	var sink string
	for b.Loop() {
		for _, s := range inputs {
			sink = ASCII(s)
		}
	}
	_ = sink
}

func BenchmarkHostASCII(b *testing.B) {
	inputs := []string{
		"api-gateway-prod.example.com",
		"www.example.com",
		"https://app.example.com:8443/v1/items",
		"staging.internal.example.com",
	}
	b.ReportAllocs()
	b.ResetTimer()
	var sink string
	for b.Loop() {
		for _, s := range inputs {
			sink = Host(s)
		}
	}
	_ = sink
}

func BenchmarkIsDomain(b *testing.B) {
	inputs := []string{
		"api-gateway-prod.example.com",
		"www.example.com",
		"_dmarc.sub.example.co.jp",
		"192.0.2.10",
	}
	b.ReportAllocs()
	b.ResetTimer()
	var sink bool
	for b.Loop() {
		for _, s := range inputs {
			sink = IsDomain(s)
		}
	}
	_ = sink
}
