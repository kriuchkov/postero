package file

import (
	"bufio"
	"bytes"
	"container/heap"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-faster/errors"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

const (
	agentDirName       = "agent"
	agentProposalsDir  = "proposals"
	agentAuditFileName = "audit.jsonl"
	// agentAuditDefaultLimit is what ListAudit returns when the caller asks for
	// no particular number: enough to review a session, not the whole history.
	agentAuditDefaultLimit = 100
	// agentRecordMaxBytes bounds one stored proposal or audit line. Their text
	// fields (reasons, arguments) can carry words lifted from attacker-written
	// mail through an agent, so an unbounded record would let a single message
	// bloat the ledger or make reading it back exhaust memory. A legitimate
	// record is a few hundred bytes.
	agentRecordMaxBytes = 1 << 20
	// agentAuditCheckEvery is how many audit lines ListAudit reads between
	// checks for a cancelled context.
	agentAuditCheckEvery = 256
	// agentLockFileName is the lock one process holds while it checks the
	// ledger and acts on what it found (see LockLedger).
	agentLockFileName = "proposals.lock"
	// agentLockLease bounds how long a lock outlives a process that died
	// holding it. It is far longer than any decision takes — one SMTP send at
	// most — so a live holder never loses it.
	agentLockLease = 10 * time.Minute
	// agentLockPoll is how often a waiting process tries the lock again.
	agentLockPoll = 20 * time.Millisecond
)

// agentLedger is the JSON-on-disk ports.AgentLedger: one file per proposal,
// written atomically, and an append-only JSON-lines audit log. The mutex
// orders writers within a process; atomic renames and O_APPEND writes keep a
// second process (the TUI next to an MCP server) from seeing torn records.
type agentLedger struct {
	proposalsDir string
	auditPath    string
	lockPath     string
	mu           sync.Mutex
	seq          atomic.Uint64
	// lockLease overrides agentLockLease (tests).
	lockLease time.Duration
}

// NewAgentLedger opens (creating when needed) the ledger under
// <basePath>/agent. Directories are owner-only (0700) and files 0600: proposals
// and the audit log describe the user's mail. Existing entries are tightened
// too, because MkdirAll and O_CREATE leave an existing mode as it was.
func NewAgentLedger(basePath string) (ports.AgentLedger, error) {
	if strings.TrimSpace(basePath) == "" {
		return nil, errors.New("agent ledger base path is empty")
	}
	agentDir := filepath.Join(basePath, agentDirName)
	proposalsDir := filepath.Join(agentDir, agentProposalsDir)
	if err := os.MkdirAll(proposalsDir, 0o700); err != nil {
		return nil, errors.Wrap(err, "create agent ledger directory")
	}
	for _, dir := range []string{agentDir, proposalsDir} {
		//nolint:gosec // G302: a directory needs its execute bit; 0700 is owner-only.
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, errors.Wrap(err, "restrict agent ledger directory permissions")
		}
	}
	auditPath := filepath.Join(agentDir, agentAuditFileName)
	if err := os.Chmod(auditPath, 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, errors.Wrap(err, "restrict agent audit log permissions")
	}
	return &agentLedger{proposalsDir: proposalsDir, auditPath: auditPath, lockPath: filepath.Join(agentDir, agentLockFileName)}, nil
}

// SaveProposal writes a proposal, replacing any with the same id. An update
// that leaves CreatedAt zero keeps the original creation time, so re-saving a
// decided proposal never moves it to the top of the list.
func (l *agentLedger) SaveProposal(ctx context.Context, proposal models.Proposal) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if strings.TrimSpace(proposal.ID) == "" {
		id, err := l.newID("prop")
		if err != nil {
			return err
		}
		proposal.ID = id
	}
	path := l.proposalPath(proposal.ID)
	if proposal.CreatedAt.IsZero() {
		// An unreadable old record is about to be replaced anyway; it only
		// loses the chance to lend its creation time.
		proposal.CreatedAt = time.Now()
		if existing, err := readAgentProposal(path); err == nil && existing.ID == proposal.ID && !existing.CreatedAt.IsZero() {
			proposal.CreatedAt = existing.CreatedAt
		}
	}

	data, err := json.MarshalIndent(proposal, "", "  ")
	if err != nil {
		return errors.Wrap(err, "encode agent proposal")
	}
	if len(data) > agentRecordMaxBytes {
		return errors.Errorf("agent proposal is %d bytes, over the %d byte limit", len(data), agentRecordMaxBytes)
	}
	return writeFileAtomic(l.proposalsDir, path, data)
}

// GetProposal returns the proposal with the id, or a proposal_not_found
// domain error (matching fs.ErrNotExist) when there is none.
func (l *agentLedger) GetProposal(ctx context.Context, id string) (*models.Proposal, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	proposal, err := readAgentProposal(l.proposalPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, agentProposalNotFound(id)
	}
	if err != nil {
		return nil, err
	}
	// The file name is a hash of the id; a file whose content names another id
	// was copied or planted there and is not this proposal.
	if proposal.ID != id {
		return nil, agentProposalNotFound(id)
	}
	return proposal, nil
}

// ListProposals returns proposals with the status (all when empty), newest
// first; equal creation times fall back to the (time-ordered) id, descending.
func (l *agentLedger) ListProposals(ctx context.Context, status models.ProposalStatus) ([]models.Proposal, error) {
	entries, err := os.ReadDir(l.proposalsDir)
	if err != nil {
		return nil, errors.Wrap(err, "read agent proposals directory")
	}

	proposals := []models.Proposal{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Only regular *.json files: this skips in-flight temp files and never
		// follows a symlink out of the ledger.
		name := entry.Name()
		if !entry.Type().IsRegular() || filepath.Ext(name) != ".json" || strings.HasPrefix(name, ".") {
			continue
		}
		proposal, err := readAgentProposal(filepath.Join(l.proposalsDir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue // replaced or removed since ReadDir
		}
		if err != nil {
			return nil, errors.Wrapf(err, "agent proposal %s", name)
		}
		// A file not named after its own id could not be fetched or decided by
		// id, so it is not listed either.
		if agentProposalFileName(proposal.ID) != name {
			continue
		}
		if status != "" && proposal.Status != status {
			continue
		}
		proposals = append(proposals, *proposal)
	}

	sort.SliceStable(proposals, func(left, right int) bool {
		if proposals[left].CreatedAt.Equal(proposals[right].CreatedAt) {
			return proposals[left].ID > proposals[right].ID
		}
		return proposals[left].CreatedAt.After(proposals[right].CreatedAt)
	})
	return proposals, nil
}

// AppendAudit adds one JSON line to the audit log. JSON encoding escapes
// newlines and every other control character, so no field — however hostile —
// can end its line early and forge a second entry.
func (l *agentLedger) AppendAudit(ctx context.Context, entry models.AuditEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()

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

	line, err := json.Marshal(entry)
	if err != nil {
		return errors.Wrap(err, "encode agent audit entry")
	}
	if len(line) > agentRecordMaxBytes {
		return errors.Errorf("agent audit entry is %d bytes, over the %d byte limit", len(line), agentRecordMaxBytes)
	}
	return appendAuditLine(l.auditPath, line)
}

// ListAudit returns up to limit entries, most recent first (by At, then by
// position in the log); limit <= 0 means agentAuditDefaultLimit. It streams
// the log and keeps only the newest limit entries in memory, skipping lines
// it cannot decode (a line torn by a crash must not hide the rest).
func (l *agentLedger) ListAudit(ctx context.Context, limit int) ([]models.AuditEntry, error) {
	if limit <= 0 {
		limit = agentAuditDefaultLimit
	}

	file, err := os.Open(l.auditPath)
	if errors.Is(err, fs.ErrNotExist) {
		return []models.AuditEntry{}, nil
	}
	if err != nil {
		return nil, errors.Wrap(err, "open agent audit log")
	}
	defer file.Close()

	newest := &auditHeap{}
	reader := bufio.NewReader(file)
	for position := 0; ; position++ {
		if position%agentAuditCheckEvery == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		line, tooLong, readErr := readBoundedLine(reader, agentRecordMaxBytes)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, errors.Wrap(readErr, "read agent audit log")
		}
		if !tooLong {
			newest.offer(line, position, limit)
		}
		if readErr != nil {
			break
		}
	}

	items := *newest
	sort.Slice(items, func(left, right int) bool { return items[right].olderThan(items[left]) })
	entries := make([]models.AuditEntry, 0, len(items))
	for _, item := range items {
		entries = append(entries, item.entry)
	}
	return entries, nil
}

// LockLedger holds the ledger for one process until the returned func is
// called. The MCP server, the TUI and the CLI each open this directory with
// their own agent service; this is what keeps two of them from approving one
// proposal twice, or from both passing the send rate check (see
// agent.LedgerLocker).
//
// The lock is a file created with O_EXCL, which is atomic on every platform
// Postero builds for (flock is not available on Windows). It holds a random
// token, so only its owner removes it; one older than the lease belongs to a
// process that died, and is taken over.
func (l *agentLedger) LockLedger(ctx context.Context) (func(), error) {
	token, err := l.newID("lock")
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, errors.Wrap(err, "wait for the agent ledger lock")
		}
		acquired, err := l.tryLock(token)
		if err != nil {
			return nil, err
		}
		if acquired {
			return func() { l.unlock(token) }, nil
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

// tryLock creates the lock file, or removes it when its lease has run out so
// the next attempt can.
func (l *agentLedger) tryLock(token string) (bool, error) {
	file, err := os.OpenFile(l.lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, writeErr := file.WriteString(token)
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil {
			_ = os.Remove(l.lockPath)
			return false, errors.Wrap(errors.Join(writeErr, closeErr), "write agent ledger lock")
		}
		return true, nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return false, errors.Wrap(err, "create agent ledger lock")
	}
	info, statErr := os.Lstat(l.lockPath)
	if statErr == nil && time.Since(info.ModTime()) > l.lease() {
		_ = os.Remove(l.lockPath)
	}
	return false, nil
}

// unlock removes the lock file if it is still this holder's.
func (l *agentLedger) unlock(token string) {
	data, err := os.ReadFile(l.lockPath)
	if err == nil && string(data) == token {
		_ = os.Remove(l.lockPath)
	}
}

func (l *agentLedger) lease() time.Duration {
	if l.lockLease > 0 {
		return l.lockLease
	}
	return agentLockLease
}

func (l *agentLedger) proposalPath(id string) string {
	return filepath.Join(l.proposalsDir, agentProposalFileName(id))
}

// newID makes a unique, time-ordered id. The counter keeps ids from one
// process distinct; the random suffix keeps two processes sharing the ledger
// from colliding in the same clock tick.
func (l *agentLedger) newID(prefix string) (string, error) {
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", errors.Wrap(err, "generate agent ledger id")
	}
	return fmt.Sprintf("%s-%s-%d-%s",
		prefix, time.Now().UTC().Format("20060102T150405.000000000"), l.seq.Add(1), hex.EncodeToString(suffix[:])), nil
}

// agentProposalFileName names a proposal file by a hash of its id, so an id
// (which an agent may have chosen) can never traverse out of the directory or
// collide with another file name.
func agentProposalFileName(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:]) + ".json"
}

// readAgentProposal decodes one proposal file, refusing anything that is not
// a regular file of sane size.
func readAgentProposal(path string) (*models.Proposal, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.Errorf("agent proposal %s is not a regular file", filepath.Base(path))
	}
	if info.Size() > agentRecordMaxBytes {
		return nil, errors.Errorf("agent proposal %s is %d bytes, over the %d byte limit",
			filepath.Base(path), info.Size(), agentRecordMaxBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var proposal models.Proposal
	if err := json.Unmarshal(data, &proposal); err != nil {
		return nil, errors.Wrap(err, "decode agent proposal")
	}
	return &proposal, nil
}

// writeFileAtomic replaces path with data via a synced temp file in the same
// directory and a rename, so a reader (or a crash) sees the old record or the
// new one, never half of either. CreateTemp picks an unpredictable name with
// O_EXCL and mode 0600.
func writeFileAtomic(dir, path string, data []byte) error {
	temp, err := os.CreateTemp(dir, ".proposal-*.tmp")
	if err != nil {
		return errors.Wrap(err, "create temp agent proposal")
	}
	tempPath := temp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tempPath)
		}
	}()

	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return errors.Wrap(err, "write temp agent proposal")
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return errors.Wrap(err, "sync temp agent proposal")
	}
	if err := temp.Close(); err != nil {
		return errors.Wrap(err, "close temp agent proposal")
	}
	if err := os.Rename(tempPath, path); err != nil {
		return errors.Wrap(err, "replace agent proposal")
	}
	committed = true
	return nil
}

const (
	// auditTailChecks and auditTailWait are how often, and how far apart, a log
	// that does not end a line is looked at before it counts as torn.
	auditTailChecks = 5
	auditTailWait   = 2 * time.Millisecond
)

// auditTailTorn reports whether the log ends in the middle of a line that
// nobody is writing any more. On Linux a reader sees another process's write
// grow the file page by page, so an unfinished line is looked at again before
// it is taken for one a crash left behind.
func auditTailTorn(file *os.File) (bool, error) {
	last := make([]byte, 1)
	for check := 1; ; check++ {
		info, err := file.Stat()
		if err != nil {
			return false, errors.Wrap(err, "stat agent audit log")
		}
		if info.Size() == 0 {
			return false, nil
		}
		if _, err := file.ReadAt(last, info.Size()-1); err != nil {
			return false, errors.Wrap(err, "read agent audit log tail")
		}
		if last[0] == '\n' {
			return false, nil
		}
		if check == auditTailChecks {
			return true, nil
		}
		time.Sleep(auditTailWait)
	}
}

// appendAuditLine appends line plus a newline in a single O_APPEND write. If
// the log ends in a torn line (a previous writer crashed), a newline goes
// first so that line cannot swallow this entry.
func appendAuditLine(path string, line []byte) error {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return errors.Wrap(err, "open agent audit log")
	}

	record := make([]byte, 0, len(line)+2)
	torn, err := auditTailTorn(file)
	if err != nil {
		_ = file.Close()
		return err
	}
	if torn {
		record = append(record, '\n')
	}
	record = append(record, line...)
	record = append(record, '\n')

	if _, err := file.Write(record); err != nil {
		_ = file.Close()
		return errors.Wrap(err, "append agent audit entry")
	}
	if err := file.Close(); err != nil {
		return errors.Wrap(err, "close agent audit log")
	}
	return nil
}

// readBoundedLine reads through the next newline. A line longer than maxLen
// is consumed but not kept (tooLong is true), so a planted giant line cannot
// make ListAudit buffer it whole.
func readBoundedLine(reader *bufio.Reader, maxLen int) ([]byte, bool, error) {
	var line []byte
	tooLong := false
	for {
		chunk, err := reader.ReadSlice('\n')
		if !tooLong {
			if len(line)+len(chunk) > maxLen+1 {
				tooLong, line = true, nil
			} else {
				line = append(line, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, tooLong, err
	}
}

// auditItem is a decoded entry and its line position, which breaks ties
// between entries with the same At in log (append) order.
type auditItem struct {
	entry    models.AuditEntry
	position int
}

func (a auditItem) olderThan(b auditItem) bool {
	if a.entry.At.Equal(b.entry.At) {
		return a.position < b.position
	}
	return a.entry.At.Before(b.entry.At)
}

// auditHeap is a min-heap by age: its root is the oldest entry kept, the first
// to drop when a newer one arrives and the heap is full.
type auditHeap []auditItem

func (h *auditHeap) Len() int           { return len(*h) }
func (h *auditHeap) Less(i, j int) bool { return (*h)[i].olderThan((*h)[j]) }
func (h *auditHeap) Swap(i, j int)      { (*h)[i], (*h)[j] = (*h)[j], (*h)[i] }

func (h *auditHeap) Push(x any) {
	item, ok := x.(auditItem)
	if ok {
		*h = append(*h, item)
	}
}

func (h *auditHeap) Pop() any {
	old := *h
	last := old[len(old)-1]
	*h = old[:len(old)-1]
	return last
}

// offer decodes a line and keeps it if it is among the newest limit entries.
func (h *auditHeap) offer(line []byte, position, limit int) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	var entry models.AuditEntry
	if err := json.Unmarshal(line, &entry); err != nil {
		return
	}
	item := auditItem{entry: entry, position: position}
	if h.Len() < limit {
		heap.Push(h, item)
		return
	}
	if (*h)[0].olderThan(item) {
		(*h)[0] = item
		heap.Fix(h, 0)
	}
}

// agentProposalNotFound matches fs.ErrNotExist so callers can tell "no such
// proposal" apart from a storage failure without importing this package; %q
// keeps a hostile id from injecting control characters into logs.
func agentProposalNotFound(id string) error {
	return coreerrors.NewDomainError("proposal_not_found", fmt.Sprintf("proposal %q not found", id), fs.ErrNotExist)
}
