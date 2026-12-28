//go:build !race

package tui

import "time"

// perfBudget is a self-check perf guard's budget for this build; see the
// race build's perfBudget.
func perfBudget(budget time.Duration) time.Duration {
	return budget
}
