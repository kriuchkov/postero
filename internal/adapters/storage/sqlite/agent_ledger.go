package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-faster/errors"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

const (
	// agentAuditDefaultLimit is what ListAudit returns when the caller asks for
	// no particular number: enough to review a session, not the whole history.
	agentAuditDefaultLimit = 100
	// agentRecordMaxBytes bounds one stored proposal or audit entry. Their text
	// fields (reasons, arguments) can carry words lifted from attacker-written
	// mail through an agent, so an unbounded record would let a single message
	// bloat the ledger. A legitimate record is a few hundred bytes.
	agentRecordMaxBytes = 1 << 20

	// agentLockName names the one lock the agent ledger has: over proposals.
	agentLockName = "proposals"
	// agentLockLease bounds how long a lock outlives a process that died
	// holding it. It is far longer than any decision takes — one SMTP send at
	// most — so a live holder never loses it.
	agentLockLease = 10 * time.Minute
	// agentLockPoll is how often a waiting process tries the lock again.
	agentLockPoll = 20 * time.Millisecond
)

// agentLedger is the SQLite ports.AgentLedger. Every query is parameterized:
// ids, statuses and payloads may originate from an agent that read hostile mail.
type agentLedger struct {
	db  *sql.DB
	seq atomic.Uint64
	// lockLease overrides agentLockLease (tests).
	lockLease time.Duration
}

// AgentLedger returns the proposal and audit store backed by this repository's
// database, creating its tables on first use. It shares the repository's
// connection pool, so it lives exactly as long as the repository does.
func (r *Repository) AgentLedger() (ports.AgentLedger, error) {
	// The tables live in the message database so the agent state inherits its
	// owner-only file mode and its WAL/busy-timeout settings. Timestamps are
	// Unix nanoseconds (not DATETIME text) so ordering never depends on how a
	// time zone was spelled; the JSON in data is the record of truth.
	schema := []string{
		`CREATE TABLE IF NOT EXISTS agent_proposals (
			id TEXT PRIMARY KEY,
			status TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			data TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_proposals_status_created ON agent_proposals(status, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_proposals_created ON agent_proposals(created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS agent_audit (
			id TEXT PRIMARY KEY,
			at INTEGER NOT NULL,
			data TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_audit_at ON agent_audit(at DESC)`,
		`CREATE TABLE IF NOT EXISTS agent_locks (
			name TEXT PRIMARY KEY,
			token TEXT NOT NULL,
			expires_at INTEGER NOT NULL
		)`,
	}
	ctx := context.Background()
	for _, stmt := range schema {
		if _, err := r.db.ExecContext(ctx, stmt); err != nil {
			return nil, errors.Wrap(err, "create agent ledger schema")
		}
	}
	return &agentLedger{db: r.db}, nil
}

// SaveProposal inserts or replaces a proposal by id. An update that leaves
// CreatedAt zero keeps the original creation time, so re-saving a decided
// proposal never moves it to the top of the list.
func (l *agentLedger) SaveProposal(ctx context.Context, proposal models.Proposal) error {
	if strings.TrimSpace(proposal.ID) == "" {
		id, err := l.newID("prop")
		if err != nil {
			return err
		}
		proposal.ID = id
	}
	if proposal.CreatedAt.IsZero() {
		createdAt, err := l.storedCreatedAt(ctx, proposal.ID)
		if err != nil {
			return err
		}
		proposal.CreatedAt = createdAt
	}

	data, err := encodeAgentRecord(proposal, "proposal")
	if err != nil {
		return err
	}

	// ON CONFLICT DO UPDATE (unlike INSERT OR REPLACE) keeps the rowid, which
	// breaks created_at ties in insertion order.
	const query = `
		INSERT INTO agent_proposals (id, status, created_at, data) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET status = excluded.status, created_at = excluded.created_at, data = excluded.data`
	if _, err := l.db.ExecContext(ctx, query, proposal.ID, string(proposal.Status), proposal.CreatedAt.UnixNano(), data); err != nil {
		return errors.Wrap(err, "save agent proposal")
	}
	return nil
}

// GetProposal returns the proposal with the id, or a proposal_not_found
// domain error (matching fs.ErrNotExist) when there is none.
func (l *agentLedger) GetProposal(ctx context.Context, id string) (*models.Proposal, error) {
	var data string
	err := l.db.QueryRowContext(ctx, `SELECT data FROM agent_proposals WHERE id = ?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, agentProposalNotFound(id)
	}
	if err != nil {
		return nil, errors.Wrap(err, "load agent proposal")
	}

	var proposal models.Proposal
	if err := json.Unmarshal([]byte(data), &proposal); err != nil {
		return nil, errors.Wrap(err, "decode agent proposal")
	}
	return &proposal, nil
}

// ListProposals returns proposals with the status (all when empty), newest
// first.
func (l *agentLedger) ListProposals(ctx context.Context, status models.ProposalStatus) ([]models.Proposal, error) {
	query := `SELECT data FROM agent_proposals ORDER BY created_at DESC, rowid DESC`
	var args []any
	if status != "" {
		query = `SELECT data FROM agent_proposals WHERE status = ? ORDER BY created_at DESC, rowid DESC`
		args = append(args, string(status))
	}

	rows, err := l.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errors.Wrap(err, "list agent proposals")
	}
	defer rows.Close()

	proposals := []models.Proposal{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, errors.Wrap(err, "scan agent proposal")
		}
		var proposal models.Proposal
		if err := json.Unmarshal([]byte(data), &proposal); err != nil {
			return nil, errors.Wrap(err, "decode agent proposal")
		}
		proposals = append(proposals, proposal)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Wrap(err, "iterate agent proposals")
	}
	return proposals, nil
}

// AppendAudit records an entry. The log is append-only: an entry whose id is
// already taken is refused rather than allowed to overwrite history.
func (l *agentLedger) AppendAudit(ctx context.Context, entry models.AuditEntry) error {
	if strings.TrimSpace(entry.ID) == "" {
		id, err := l.newID("audit")
		if err != nil {
			return err
		}
		entry.ID = id
	}
	if entry.At.IsZero() {
		entry.At = time.Now()
	}

	data, err := encodeAgentRecord(entry, "audit entry")
	if err != nil {
		return err
	}
	if _, err := l.db.ExecContext(ctx, `INSERT INTO agent_audit (id, at, data) VALUES (?, ?, ?)`, entry.ID, entry.At.UnixNano(), data); err != nil {
		return errors.Wrap(err, "append agent audit entry")
	}
	return nil
}

// ListAudit returns up to limit entries, most recent first; limit <= 0 means
// agentAuditDefaultLimit.
func (l *agentLedger) ListAudit(ctx context.Context, limit int) ([]models.AuditEntry, error) {
	if limit <= 0 {
		limit = agentAuditDefaultLimit
	}

	rows, err := l.db.QueryContext(ctx, `SELECT data FROM agent_audit ORDER BY at DESC, rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, errors.Wrap(err, "list agent audit")
	}
	defer rows.Close()

	entries := []models.AuditEntry{}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, errors.Wrap(err, "scan agent audit entry")
		}
		var entry models.AuditEntry
		if err := json.Unmarshal([]byte(data), &entry); err != nil {
			return nil, errors.Wrap(err, "decode agent audit entry")
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.Wrap(err, "iterate agent audit")
	}
	return entries, nil
}

// LockLedger holds the ledger for one process until the returned func is
// called. The MCP server, the TUI and the CLI each open this database with their
// own agent service; this is what keeps two of them from approving one proposal
// twice, or from both passing the send rate check (see agent.LedgerLocker).
//
// The lock is a leased row rather than a transaction: a decision sends mail and
// saves messages while it holds the lock, and an open write transaction would
// block those very saves. A row whose lease ran out belongs to a process that
// died, and is taken over.
func (l *agentLedger) LockLedger(ctx context.Context) (func(), error) {
	token, err := l.newID("lock")
	if err != nil {
		return nil, err
	}
	const acquire = `
		INSERT INTO agent_locks (name, token, expires_at) VALUES (?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET token = excluded.token, expires_at = excluded.expires_at
		WHERE agent_locks.expires_at <= ?`
	for {
		now := time.Now()
		result, err := l.db.ExecContext(ctx, acquire, agentLockName, token, now.Add(l.lease()).UnixNano(), now.UnixNano())
		if err != nil {
			return nil, errors.Wrap(err, "lock agent ledger")
		}
		if taken, err := result.RowsAffected(); err == nil && taken == 1 {
			return func() {
				// Released even when the caller's context is gone; a failure
				// only leaves the lease to run out.
				_, _ = l.db.ExecContext(context.Background(),
					`DELETE FROM agent_locks WHERE name = ? AND token = ?`, agentLockName, token)
			}, nil
		}
		timer := time.NewTimer(agentLockPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, errors.Wrap(ctx.Err(), "wait for the agent ledger lock")
		case <-timer.C:
		}
	}
}

func (l *agentLedger) lease() time.Duration {
	if l.lockLease > 0 {
		return l.lockLease
	}
	return agentLockLease
}

// storedCreatedAt is the creation time already on record for id, or now for
// a proposal not seen before.
func (l *agentLedger) storedCreatedAt(ctx context.Context, id string) (time.Time, error) {
	var nanos int64
	err := l.db.QueryRowContext(ctx, `SELECT created_at FROM agent_proposals WHERE id = ?`, id).Scan(&nanos)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return time.Now(), nil
	case err != nil:
		return time.Time{}, errors.Wrap(err, "load agent proposal creation time")
	case nanos == 0:
		return time.Now(), nil
	default:
		return time.Unix(0, nanos), nil
	}
}

// newID makes a unique, time-ordered id. The counter keeps ids from one
// process distinct; the random suffix keeps two processes sharing the database
// (the TUI and an MCP server) from colliding in the same clock tick.
func (l *agentLedger) newID(prefix string) (string, error) {
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", errors.Wrap(err, "generate agent ledger id")
	}
	return fmt.Sprintf("%s-%s-%d-%s",
		prefix, time.Now().UTC().Format("20060102T150405.000000000"), l.seq.Add(1), hex.EncodeToString(suffix[:])), nil
}

// encodeAgentRecord marshals a record, refusing one over agentRecordMaxBytes.
func encodeAgentRecord(record any, what string) (string, error) {
	data, err := json.Marshal(record)
	if err != nil {
		return "", errors.Wrapf(err, "encode agent %s", what)
	}
	if len(data) > agentRecordMaxBytes {
		return "", errors.Errorf("agent %s is %d bytes, over the %d byte limit", what, len(data), agentRecordMaxBytes)
	}
	return string(data), nil
}

// agentProposalNotFound matches fs.ErrNotExist so callers can tell "no such
// proposal" apart from a storage failure without importing this package; %q
// keeps a hostile id from injecting control characters into logs.
func agentProposalNotFound(id string) error {
	return coreerrors.NewDomainError("proposal_not_found", fmt.Sprintf("proposal %q not found", id), fs.ErrNotExist)
}
