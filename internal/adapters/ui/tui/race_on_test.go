//go:build race

package tui

import "time"

// perfBudget is a self-check perf guard's budget for this build: the race
// detector slows rendering several times over, so a race build gets five
// times the budget. A per-frame regression (O(n²), a re-parse or re-wrap
// per frame) still costs far more than that.
func perfBudget(budget time.Duration) time.Duration {
	return 5 * budget
}
