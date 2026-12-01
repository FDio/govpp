// Copyright (c) 2026 Cisco and/or its affiliates.
// SPDX-License-Identifier: Apache-2.0

package memory

import "testing"

// These helpers are shared by the benchmark and its tests. Keeping the pure
// comparison here also lets us test it without starting VPP.
const (
	totalAlloc = "Total alloc"
	memFreed   = "Memory freed"
	heapAlloc  = "Heap alloc"
	objAlloc   = "Objects alloc"
	objFreed   = "Objects freed"
	objRemain  = "Objects remain"
	msgRate    = "Message rate"
	numGo      = "Num goroutines"
	duration   = "Duration"
)

type metric struct {
	value uint64
	max   uint64
}

// metrics holds the benchmark snapshots and optional growth limits.
type metrics struct {
	names         []string
	metricsByName map[string]metric
}

// Compare growth, not the total process memory.
func (m *metrics) diff(before *metrics) (pass bool) {
	pass = true
	for name, entry := range m.metricsByName {
		if entry.max == 0 {
			continue
		}
		previous := before.metricsByName[name].value
		if entry.value < previous {
			// GC can lower these live values; that is not a memory leak.
			// Other counters must not go backwards and hide invalid data.
			if name != heapAlloc && name != objRemain {
				pass = false
			}
			continue
		}
		// Subtract only in this direction to avoid unsigned wraparound.
		if entry.value-previous > entry.max {
			pass = false
		}
	}
	return
}

// A leak check must accept memory released by GC and still reject real growth.
func TestMetricsDiff(t *testing.T) {
	maxUint64 := ^uint64(0)
	tests := []struct {
		name                 string
		metric               string
		before, after, limit uint64
		want                 bool
	}{
		{"heap_decreases", heapAlloc, 2 << 20, 1 << 20, 3 << 20, true},
		{"objects_decrease", objRemain, 5000, 4000, 50000, true},
		{"heap_freed_completely", heapAlloc, 2 << 20, 0, 3 << 20, true},
		{"unchanged", heapAlloc, 2 << 20, 2 << 20, 3 << 20, true},
		{"below_limit", heapAlloc, 2 << 20, 3 << 20, 3 << 20, true},
		{"at_limit", heapAlloc, 2 << 20, 5 << 20, 3 << 20, true},
		{"above_limit", heapAlloc, 2 << 20, 6 << 20, 3 << 20, false},
		{"object_growth_above_limit", objRemain, 5000, 55001, 50000, false},
		{"allocation_growth_above_limit", totalAlloc, 10 << 20, 16 << 20, 3 << 20, false},
		// The limit applies to growth, not to the total process heap.
		{"large_baseline_small_growth", heapAlloc, 20 << 20, 21 << 20, 3 << 20, true},
		{"disabled_limit", heapAlloc, 0, maxUint64, 0, true},
		{"disabled_counter_limit", totalAlloc, 10, 9, 0, true},
		// Do not turn large unsigned growth into a negative signed value.
		{"large_unsigned_growth", heapAlloc, 0, maxUint64, 3 << 20, false},
		{"large_unsigned_decrease", heapAlloc, maxUint64, 0, 3 << 20, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			initial := metric{value: tt.before}
			current := metric{value: tt.after, max: tt.limit}
			before := &metrics{metricsByName: map[string]metric{tt.metric: initial}}
			after := &metrics{metricsByName: map[string]metric{tt.metric: current}}
			if got := after.diff(before); got != tt.want {
				t.Errorf("before=%d after=%d limit=%d: pass=%v, want %v",
					tt.before, tt.after, tt.limit, got, tt.want)
			}
			// Reporting needs the original snapshots after the comparison.
			if before.metricsByName[tt.metric] != initial || after.metricsByName[tt.metric] != current {
				t.Error("comparison changed the snapshots")
			}
		})
	}
}

func TestMetricsDiffKeepsFailure(t *testing.T) {
	// One healthy metric must not hide another metric exceeding its limit.
	before := &metrics{metricsByName: map[string]metric{
		heapAlloc: {value: 2 << 20}, objRemain: {value: 5000}, totalAlloc: {value: 10 << 20},
	}}
	after := &metrics{metricsByName: map[string]metric{
		heapAlloc: {value: 6 << 20, max: 3 << 20}, objRemain: {value: 4999, max: 50000}, totalAlloc: {value: 11 << 20, max: 3 << 20},
	}}
	if after.diff(before) {
		t.Error("a heap limit failure was lost")
	}
}

func TestMetricsDiffRejectsCounterDecrease(t *testing.T) {
	// GC may lower live memory, but it cannot undo past allocations.
	before := &metrics{metricsByName: map[string]metric{
		totalAlloc: {value: 10 << 20},
	}}
	after := &metrics{metricsByName: map[string]metric{
		totalAlloc: {value: 9 << 20, max: 3 << 20},
	}}
	if after.diff(before) {
		t.Error("a decreasing cumulative counter was accepted")
	}
}
