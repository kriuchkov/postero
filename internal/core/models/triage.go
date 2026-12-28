package models

// TriageReport says what one triage run did.
type TriageReport struct {
	// Considered is how many messages were shown to the model.
	Considered int
	// Proposed counts organize proposals filed with the agent service.
	Proposed int
	// Drafted counts reply drafts written.
	Drafted int
	// Skipped explains every message or action that was dropped, so a run
	// that an injection tried to steer is visible rather than silent.
	Skipped []string
}
