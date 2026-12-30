package vectorize_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize"
)

func makeBenchVectors(n, dims int) []vectorize.Vector {
	vecs := make([]vectorize.Vector, n)
	for i := range vecs {
		vals := make([]float32, dims)
		for j := range vals {
			vals[j] = float32((i+j)%100) * 0.01
		}
		vecs[i] = vectorize.Vector{
			ID:        fmt.Sprintf("vec-%05d", i),
			Namespace: "docs",
			Values:    vals,
			Metadata:  json.RawMessage(`{"source":"handbook","chunk":1}`),
		}
	}
	return vecs
}

func BenchmarkVectorizeCheck500(b *testing.B) {
	vecs := makeBenchVectors(500, 128)
	ndjson, err := vectorize.Encode(vecs...)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		n, err := vectorize.Check(ctx, bytes.NewReader(ndjson), 128)
		if err != nil || n != 500 {
			b.Fatalf("Check = %d, %v", n, err)
		}
	}
}

func BenchmarkVectorizeEncode500(b *testing.B) {
	vecs := makeBenchVectors(500, 128)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		out, err := vectorize.Encode(vecs...)
		if err != nil || len(out) == 0 {
			b.Fatalf("Encode = %d, %v", len(out), err)
		}
	}
}
