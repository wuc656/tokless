package commands

import (
	"strings"
	"testing"
)

func TestHeadroomStatsRowsIncludesNewInputAndTopModels(t *testing.T) {
	savingsJSON := `{
		"lifetime": {
			"tokens_saved": 7800000,
			"tokens_before": 1100000000,
			"cost_usd": 21.70,
			"calls": 31900,
			"savings_percent": 0.7,
			"new_input_tokens": 500000000,
			"new_input_savings_percent": 6.4
		},
		"windows": {
			"today": {"tokens_saved": 72500, "cost_usd": 0.35, "calls": 91}
		},
		"by_model": [
			{"model": "gemini-4-hydrogen-high", "tokens_saved": 1620394, "savings_percent": 6.4, "new_input_savings_percent": 6.4},
			{"model": "gpt-6-luna", "tokens_saved": 1411616, "savings_percent": 0.9, "new_input_savings_percent": 9.0},
			{"model": "gpt-6.1-sol", "tokens_saved": 1370973, "savings_percent": 0.7, "new_input_savings_percent": 8.5},
			{"model": "zero-model", "tokens_saved": 0, "savings_percent": 0.0, "new_input_savings_percent": 0.0}
		]
	}`

	perfJSON := `{"total_requests":100,"cache_hit_pct":80.0,"total_tokens_saved":50000,"tool_saved":0,"by_model":[{"model":"passthrough:cloudcode_passthrough","requests":40},{"model":"gemini-4-hydrogen-high","requests":60}]}`
	rows := headroomStatsRows(savingsJSON, perfJSON)
	joined := strings.Join(rows, "\n")

	if !strings.Contains(joined, "perf: 100 (excl. 40 passthrough) requests") {
		t.Fatalf("missing passthrough exclusion in perf row:\n%s", joined)
	}
}

func TestHeadroomStatsRowsGracefulWithoutNewFields(t *testing.T) {
	savingsJSON := `{
		"lifetime": {"tokens_saved": 1000, "cost_usd": 0.01, "calls": 2, "savings_percent": 5.0},
		"windows": {}
	}`
	perfJSON := `{"total_requests":100,"cache_hit_pct":80.0,"total_tokens_saved":50000,"tool_saved":0,"by_model":[{"model":"passthrough:cloudcode_passthrough","requests":40},{"model":"gemini-4-hydrogen-high","requests":60}]}`
	rows := headroomStatsRows(savingsJSON, perfJSON)
	joined := strings.Join(rows, "\n")

	if !strings.Contains(joined, "perf: 100 (excl. 40 passthrough) requests") {
		t.Fatalf("missing passthrough exclusion in perf row:\n%s", joined)
	}
	if !strings.Contains(joined, "lifetime: 1.0K saved, $0.01, 2 calls, 5.0%") {
		t.Fatalf("unexpected lifetime row:\n%s", joined)
	}
	if strings.Contains(joined, "top models:") || strings.Contains(joined, "new-input") {
		t.Fatalf("unexpected extra rows when fields absent:\n%s", joined)
	}
}

func TestHeadroomRecentHealthRowFiltersFalsePositives(t *testing.T) {
	statsJSON := `{
		"ccr_retrievals": 3,
		"recent_requests": [
			{"provider": "gemini", "model": "m1", "original_tokens": 25000, "cache_read_tokens": 24000, "timestamp": 1000},
			{"provider": "gemini", "model": "m1", "original_tokens": 26000, "cache_read_tokens": 0, "timestamp": 1060},
			{"provider": "gemini", "model": "m2", "original_tokens": 25000, "cache_read_tokens": 24000, "timestamp": 1000},
			{"provider": "gemini", "model": "m2", "original_tokens": 26000, "cache_read_tokens": 0, "timestamp": 1400},
			{"provider": "gemini", "model": "m3", "original_tokens": 5000, "cache_read_tokens": 4000, "timestamp": 1000},
			{"provider": "gemini", "model": "m3", "original_tokens": 5000, "cache_read_tokens": 0, "timestamp": 1030}
		]
	}`
	got := headroomRecentHealthRow(statsJSON)
	if got != "cache-drop warnings: 1, headroom_retrieve: 3 calls" {
		t.Fatalf("headroomRecentHealthRow() = %q", got)
	}
}
