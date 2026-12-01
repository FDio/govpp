// Copyright (c) 2026 Cisco and/or its affiliates.
// SPDX-License-Identifier: Apache-2.0

package memory

import "testing"

// The benchmark and these tests must use the same comparison rules. Keeping
// these helpers here lets us test those rules without starting Linux or VPP.
// Shared labels also keep the measured values and their limits linked by name.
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

// Keep the raw value so a failure report can show the original measurement.
type metric struct {
	value uint64
	max   uint64 // Zero disables the limit, as in the original benchmark.
}

// metrics holds the benchmark snapshots and optional growth limits.
type metrics struct {
	names         []string
	metricsByName map[string]metric
}

// diff checks growth since the baseline, not the total process memory.
// A release by GC must not look like huge growth after unsigned subtraction.
// The snapshots stay unchanged so later reports can explain a failure.
func (m *metrics) diff(before *metrics) (pass bool) {
	pass = true

	for name, entry := range m.metricsByName {

		// Do not introduce checks for metrics that have no configured limit.
		if entry.max == 0 {
			continue
		}

		previous := before.metricsByName[name].value

		if entry.value < previous {

			// GC can lower live heap and object counts. A fall alone must not
			// fail the check. Other counters cannot undo past allocations,
			// so accepting their decrease would hide invalid measurements.
			if name != heapAlloc && name != objRemain {
				pass = false
			}

			continue
		}

		// Here after >= before, so subtraction cannot wrap around.
		// Keep the strict comparison: growth exactly at the limit is allowed.
		if entry.value-previous > entry.max {
			pass = false
		}
	}

	return
}

// One MiB is 2^20 bytes. Use this unit to make the sample byte values readable.
const testMiB = 1 << 20

// TestMetricsDiff protects both sides of the fix: GC releases must pass, while
// real growth above a limit must still fail. The values are small examples,
// not new benchmark settings. A true result means the memory check passed.
func TestMetricsDiff(t *testing.T) {

	// All 64 bits set gives the largest uint64. It exposes unsafe signed casts
	// that could turn a very large increase into a negative number.
	maxUint64 := ^uint64(0)

	tests := []struct {
		name                 string
		metric               string
		before, after, limit uint64
		want                 bool
	}{

		// Releasing 1 MiB from a 2 MiB heap must not exceed a 3 MiB budget.
		{"heap_decreases", heapAlloc, 2 * testMiB, testMiB, 3 * testMiB, true},

		// Freeing 1,000 of 5,000 objects must not violate the 50,000 limit.
		{"objects_decrease", objRemain, 5000, 4000, 50000, true},

		// Zero is a valid result when all measured heap memory is released.
		{"heap_freed_completely", heapAlloc, 2 * testMiB, 0, 3 * testMiB, true},

		// An existing 2 MiB heap is harmless when there is no growth.
		{"unchanged", heapAlloc, 2 * testMiB, 2 * testMiB, 3 * testMiB, true},

		// A 1 MiB increase stays below the 3 MiB growth budget.
		{"below_limit", heapAlloc, 2 * testMiB, 3 * testMiB, 3 * testMiB, true},

		// A 3 MiB increase is exactly at the limit and must still pass.
		{"at_limit", heapAlloc, 2 * testMiB, 5 * testMiB, 3 * testMiB, true},

		// A 4 MiB increase must still fail against the same 3 MiB limit.
		{"above_limit", heapAlloc, 2 * testMiB, 6 * testMiB, 3 * testMiB, false},

		// Growth of 50,001 objects is one object above the 50,000 limit.
		{"object_growth_above_limit", objRemain, 5000, 55001, 50000, false},

		// The fix must also reject 6 MiB of new allocations with a 3 MiB limit.
		{"allocation_growth_above_limit", totalAlloc, 10 * testMiB, 16 * testMiB, 3 * testMiB, false},

		// A 20 MiB baseline is allowed: only the extra 1 MiB uses the budget.
		{"large_baseline_small_growth", heapAlloc, 20 * testMiB, 21 * testMiB, 3 * testMiB, true},

		// A zero limit must remain disabled even for the largest possible value.
		{"disabled_limit", heapAlloc, 0, maxUint64, 0, true},

		// A 10-to-9 drop is normally invalid, but a zero limit disables this check.
		{"disabled_counter_limit", totalAlloc, 10, 9, 0, true},

		// Huge positive growth must not pass because of a signed conversion.
		{"large_unsigned_growth", heapAlloc, 0, maxUint64, 3 * testMiB, false},

		// Even a full release from the largest value is a decrease, not growth.
		{"large_unsigned_decrease", heapAlloc, maxUint64, 0, 3 * testMiB, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {

			// Keep the two snapshots separate to model a real before/after sample.
			initial := metric{value: tt.before}
			current := metric{value: tt.after, max: tt.limit}
			before := &metrics{metricsByName: map[string]metric{tt.metric: initial}}
			after := &metrics{metricsByName: map[string]metric{tt.metric: current}}

			// Expected failures matter too: the fix must not hide real growth.
			if got := after.diff(before); got != tt.want {
				t.Errorf("before=%d after=%d limit=%d: pass=%v, want %v",
					tt.before, tt.after, tt.limit, got, tt.want)
			}

			// Later diagnostics need the same raw values, not rewritten deltas.
			if before.metricsByName[tt.metric] != initial || after.metricsByName[tt.metric] != current {
				t.Error("comparison changed the snapshots")
			}
		})
	}
}

// TestMetricsDiffKeepsFailure makes sure a healthy metric cannot hide a heap
// failure. Map order is not fixed, so the final result must not depend on which
// metric is visited last.
func TestMetricsDiffKeepsFailure(t *testing.T) {
	before := &metrics{metricsByName: map[string]metric{
		heapAlloc:  {value: 2 * testMiB},
		objRemain:  {value: 5000},
		totalAlloc: {value: 10 * testMiB},
	}}

	after := &metrics{metricsByName: map[string]metric{

		// From 2 to 6 MiB: this 4 MiB increase must fail the 3 MiB limit.
		heapAlloc: {value: 6 * testMiB, max: 3 * testMiB},

		// From 5,000 to 4,999: freeing one object must not cancel that failure.
		objRemain: {value: 4999, max: 50000},

		// From 10 to 11 MiB: this healthy 1 MiB increase must not cancel it either.
		totalAlloc: {value: 11 * testMiB, max: 3 * testMiB},
	}}

	if after.diff(before) {
		t.Error("a heap limit failure was lost")
	}
}

// TestMetricsDiffRejectsCounterDecrease protects the stricter rule for total
// allocations. GC can free memory, but it cannot undo allocations in the past.
// A drop from 10 to 9 MiB therefore means invalid data, not a successful check.
func TestMetricsDiffRejectsCounterDecrease(t *testing.T) {
	before := &metrics{metricsByName: map[string]metric{
		totalAlloc: {value: 10 * testMiB},
	}}

	after := &metrics{metricsByName: map[string]metric{
		totalAlloc: {value: 9 * testMiB, max: 3 * testMiB},
	}}

	if after.diff(before) {
		t.Error("a decreasing cumulative counter was accepted")
	}
}
