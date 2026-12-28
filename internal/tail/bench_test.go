package tail_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/tail"
)

func BenchmarkParseTailEvents(b *testing.B) {
	messages := make([][]byte, 100)
	for i := range messages {
		raw, err := json.Marshal(map[string]any{
			"outcome":        "ok",
			"entrypoint":     "ApiWorker",
			"eventTimestamp": float64(1764581400000 + i*100),
			"cpuTime":        1.25,
			"wallTime":       14.5,
			"event": map[string]any{
				"request": map[string]any{
					"method": "post",
					"url":    fmt.Sprintf("https://api.example.com/v1/items/%d?limit=50", i),
				},
				"response": map[string]any{
					"status": 200,
				},
			},
			"logs": []map[string]any{
				{"timestamp": float64(1764581400010 + i*100), "level": "log", "message": []any{"handling request", fmt.Sprintf("req-%04d", i), map[string]any{"user": "alice", "ms": 12}}},
				{"timestamp": float64(1764581400020 + i*100), "level": "info", "message": []any{"cache miss for key", "items:latest"}},
				{"timestamp": float64(1764581400030 + i*100), "level": "warn", "message": []any{"slow upstream", 420}},
			},
			"exceptions": []map[string]any{},
		})
		if err != nil {
			b.Fatal(err)
		}
		messages[i] = raw
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		for _, m := range messages {
			e, ok := tail.Parse(m)
			if !ok || len(e.Logs) != 3 {
				b.Fatalf("Parse = %+v, %v", e, ok)
			}
		}
	}
}
