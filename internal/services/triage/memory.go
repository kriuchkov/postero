package triage

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

const (
	// RunAction names the audit entry a finished triage run leaves: which
	// messages it considered, so the next run does not triage them again.
	RunAction = "triage_run"
	// memoryWindow is how many recent audit entries are searched for earlier
	// triage runs. Older runs are forgotten, so mail that stayed unread that
	// long is looked at again.
	memoryWindow = 5000
	// searchCap is the most a triage search asks the agent service for (its
	// own ceiling), to make room for mail an earlier run already saw.
	searchCap = models.AgentMaxSearchLimit
)

// Runner runs the triage pass and remembers what each run considered, so mail
// is triaged once rather than on every run while it stays unread.
type Runner struct {
	service *Service
	memory  *memory
	ledger  ports.AgentLedger
	now     func() time.Time
	mu      sync.Mutex
}

var _ ports.Triager = (*Runner)(nil)

// NewRunner builds a remembering triage pass over the agent boundary. The
// ledger must be the one the agent service records into: the runs are kept
// next to everyone else's audit entries.
func NewRunner(
	agent ports.AgentService,
	ledger ports.AgentLedger,
	provider ports.PromptCompletionProvider,
	settings Settings,
) *Runner {
	memory := &memory{AgentService: agent, ledger: ledger}
	return &Runner{
		service: NewService(memory, provider, settings),
		memory:  memory,
		ledger:  ledger,
		now:     time.Now,
	}
}

// Run triages the unread inbox once and records the run in the audit log with
// the messages it considered; the next run skips those. That holds for a run
// that failed too: a message that keeps breaking the model's answer must not
// have the same batch re-sent (and paid for) on every new mail. Only a run
// that was cancelled before it filed anything is forgotten, so its mail is
// tried again.
func (r *Runner) Run(ctx context.Context) (models.TriageReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.memory.begin()
	report, err := r.service.Run(ctx)
	considered := r.memory.end()
	if len(considered) == 0 || (ctx.Err() != nil && report.Proposed+report.Drafted == 0) {
		return report, err
	}

	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	args, _ := json.Marshal(struct {
		Considered int `json:"considered"`
		Proposed   int `json:"proposed"`
		Drafted    int `json:"drafted"`
		Skipped    int `json:"skipped"`
	}{report.Considered, report.Proposed, report.Drafted, len(report.Skipped)})
	entry := models.AuditEntry{
		At:         r.now(),
		Agent:      CallerName,
		Action:     RunAction,
		Args:       string(args),
		Outcome:    outcome,
		MessageIDs: considered,
	}
	// The run already happened; remembering it must not depend on the
	// caller's context still being alive.
	if auditErr := r.ledger.AppendAudit(context.WithoutCancel(ctx), entry); auditErr != nil {
		return report, errors.Join(err, errors.Wrap(auditErr, "remember triaged mail"))
	}
	return report, err
}

// memory is the agent service a triage run sees. It hides mail an earlier run
// already considered, and notes what this run reads. Only Runner writes
// triage_run entries, straight into the ledger, so an MCP client — whatever
// name it gives itself — cannot make triage skip mail.
type memory struct {
	ports.AgentService

	ledger ports.AgentLedger
	mu     sync.Mutex
	read   []string
}

func (m *memory) begin() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.read = nil
}

func (m *memory) end() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	read := m.read
	m.read = nil
	return read
}

// Search leaves out mail earlier runs considered. It asks the service for more
// than the caller wants, so a mailbox of already-triaged unread mail does not
// hide the new mail behind it.
func (m *memory) Search(ctx context.Context, query models.AgentQuery) ([]models.AgentMessage, error) {
	seen, err := m.considered(ctx)
	if err != nil {
		return nil, err
	}
	want := query.Limit
	if want <= 0 {
		want = DefaultMaxMessages
	}
	query.Limit = min(want+len(seen), searchCap)
	found, err := m.AgentService.Search(ctx, query)
	if err != nil {
		return nil, err
	}
	fresh := make([]models.AgentMessage, 0, min(len(found), want))
	for _, message := range found {
		if _, done := seen[message.ID]; done {
			continue
		}
		fresh = append(fresh, message)
		if len(fresh) == want {
			break
		}
	}
	return fresh, nil
}

// Read notes each message the run read: those are what the model was shown.
func (m *memory) Read(ctx context.Context, id string) (models.AgentMessage, error) {
	message, err := m.AgentService.Read(ctx, id)
	if err == nil && message.ID != "" {
		m.mu.Lock()
		if !slices.Contains(m.read, message.ID) {
			m.read = append(m.read, message.ID)
		}
		m.mu.Unlock()
	}
	return message, err
}

// considered collects the messages recent triage runs considered.
func (m *memory) considered(ctx context.Context) (map[string]struct{}, error) {
	entries, err := m.ledger.ListAudit(ctx, memoryWindow)
	if err != nil {
		return nil, errors.Wrap(err, "read earlier triage runs")
	}
	seen := make(map[string]struct{})
	for _, entry := range entries {
		if entry.Action != RunAction || entry.Agent != CallerName {
			continue
		}
		for _, id := range entry.MessageIDs {
			seen[id] = struct{}{}
		}
	}
	return seen, nil
}
