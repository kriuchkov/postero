package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/go-faster/errors"
	_ "github.com/mattn/go-sqlite3" // required for database/sql SQLite driver registration.

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

type Repository struct {
	db *sql.DB
}

func NewRepository(dbPath string) (ports.MessageRepository, error) {
	dsn := dbPath
	if !strings.Contains(dsn, "?") {
		dsn += "?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000"
	} else {
		dsn += "&_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000"
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, errors.Wrap(err, "failed to open database")
	}

	repo := &Repository{db: db}
	if err := repo.initSchema(); err != nil {
		if closeErr := db.Close(); closeErr != nil {
			return nil, errors.Wrap(closeErr, "failed to close database after schema init error")
		}
		return nil, errors.Wrap(err, "failed to init schema")
	}

	// The database holds message bodies (personal data); keep it owner-only.
	// The driver creates the file with the process umask (often world-readable).
	if dbPath != "" && dbPath != ":memory:" {
		if err := os.Chmod(dbPath, 0o600); err != nil && !os.IsNotExist(err) {
			if closeErr := db.Close(); closeErr != nil {
				return nil, errors.Wrap(closeErr, "failed to close database after chmod error")
			}
			return nil, errors.Wrap(err, "failed to restrict database file permissions")
		}
	}

	return repo, nil
}

func (r *Repository) initSchema() error {
	query := `
	CREATE TABLE IF NOT EXISTS messages (
		id TEXT PRIMARY KEY,
		account_id TEXT,
		subject TEXT,
		from_addr TEXT,
		to_addrs TEXT,
		cc_addrs TEXT,
		bcc_addrs TEXT,
		body TEXT,
		html TEXT,
		date DATETIME,
		labels TEXT,
		thread_id TEXT,
		is_read BOOLEAN,
		is_spam BOOLEAN,
		is_draft BOOLEAN,
		is_starred BOOLEAN,
		is_pinned BOOLEAN DEFAULT 0,
		size INTEGER,
		flags_seen BOOLEAN,
		flags_answered BOOLEAN,
		flags_flagged BOOLEAN,
		flags_draft BOOLEAN,
		flags_deleted BOOLEAN,
		flags_junk BOOLEAN,
		attachments TEXT,
		uid INTEGER DEFAULT 0,
		mailbox TEXT DEFAULT '',
		meta TEXT DEFAULT ''
	);
	`
	if _, err := r.db.ExecContext(context.Background(), query); err != nil {
		return err
	}

	// Best-effort migrations for databases created before these columns existed.
	migrations := []string{
		"ALTER TABLE messages ADD COLUMN attachments TEXT",
		"ALTER TABLE messages ADD COLUMN uid INTEGER DEFAULT 0",
		"ALTER TABLE messages ADD COLUMN mailbox TEXT DEFAULT ''",
		"ALTER TABLE messages ADD COLUMN meta TEXT DEFAULT ''",
		"ALTER TABLE messages ADD COLUMN is_pinned BOOLEAN DEFAULT 0",
	}
	for _, stmt := range migrations {
		if _, err := r.db.ExecContext(context.Background(), stmt); err != nil &&
			!strings.Contains(err.Error(), "duplicate column name") {
			return err
		}
	}

	// List and Search always order by date and commonly filter by account; these
	// indexes keep those queries off a full table scan as the mailbox grows.
	indexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_messages_date ON messages(date DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_acct_date ON messages(account_id, date DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_thread ON messages(thread_id)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_pinned_date ON messages(is_pinned DESC, date DESC)`,
	}
	for _, stmt := range indexes {
		if _, err := r.db.ExecContext(context.Background(), stmt); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) GetByID(ctx context.Context, id string) (*models.Message, error) {
	query := `
		SELECT id, account_id, subject, from_addr, to_addrs, cc_addrs, bcc_addrs, body, html, date, labels, thread_id,
		       is_read, is_spam, is_draft, is_starred, is_pinned, size,
		       flags_seen, flags_answered, flags_flagged, flags_draft, flags_deleted, flags_junk, uid, mailbox, meta, attachments
		FROM messages WHERE id = ?`

	row := r.db.QueryRowContext(ctx, query, id)
	msg, err := r.scanMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		// The same domain error the file store returns, so callers can tell a
		// missing message from a broken database.
		return nil, coreerrors.MessageNotFound(id)
	}
	return msg, err
}

func (r *Repository) List(ctx context.Context, limit, offset int) ([]*models.Message, error) {
	// Attachment blobs are intentionally excluded from list views; use GetByID
	// to load a full message.
	query := `
		SELECT id, account_id, subject, from_addr, to_addrs, cc_addrs, bcc_addrs, body, html, date, labels, thread_id,
		       is_read, is_spam, is_draft, is_starred, is_pinned, size,
		       flags_seen, flags_answered, flags_flagged, flags_draft, flags_deleted, flags_junk, uid, mailbox, meta
		FROM messages
		ORDER BY date DESC
		LIMIT ? OFFSET ?`

	rows, err := r.db.QueryContext(ctx, query, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []*models.Message
	for rows.Next() {
		msg, err := r.scanMessageSummary(rows)
		if err != nil {
			return nil, err
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return messages, nil
}

// searchFilter renders the WHERE fragment (and its bound arguments) for a
// criteria. Search and Count share it so a mailbox's list and its reported
// total can never drift apart.
func searchFilter(criteria models.SearchCriteria) (string, []any) {
	var (
		filter strings.Builder
		args   []any
	)

	if criteria.Query != "" {
		filter.WriteString(" AND (subject LIKE ? ESCAPE '\\' OR from_addr LIKE ? ESCAPE '\\' OR to_addrs LIKE ? ESCAPE '\\' OR body LIKE ? ESCAPE '\\')")
		for range 4 {
			args = append(args, containsPattern(criteria.Query))
		}
	}

	if criteria.Subject != "" {
		filter.WriteString(" AND subject LIKE ? ESCAPE '\\'")
		args = append(args, containsPattern(criteria.Subject))
	}
	if criteria.From != "" {
		filter.WriteString(" AND from_addr LIKE ? ESCAPE '\\'")
		args = append(args, containsPattern(criteria.From))
	}
	if criteria.To != "" {
		filter.WriteString(" AND to_addrs LIKE ? ESCAPE '\\'")
		args = append(args, containsPattern(criteria.To))
	}
	if criteria.Body != "" {
		filter.WriteString(" AND body LIKE ? ESCAPE '\\'")
		args = append(args, containsPattern(criteria.Body))
	}
	if criteria.Since != nil {
		filter.WriteString(" AND date >= ?")
		args = append(args, *criteria.Since)
	}
	if criteria.Before != nil {
		filter.WriteString(" AND date <= ?")
		args = append(args, *criteria.Before)
	}

	if criteria.IsDraft != nil {
		filter.WriteString(" AND is_draft = ?")
		args = append(args, *criteria.IsDraft)
	}
	if criteria.IsStarred != nil {
		filter.WriteString(" AND is_starred = ?")
		args = append(args, *criteria.IsStarred)
	}
	if criteria.IsRead != nil {
		filter.WriteString(" AND is_read = ?")
		args = append(args, *criteria.IsRead)
	}
	if criteria.IsSpam != nil {
		filter.WriteString(" AND is_spam = ?")
		args = append(args, *criteria.IsSpam)
	}
	// logical deletion (flag)
	if criteria.IsDeleted != nil {
		filter.WriteString(" AND flags_deleted = ?")
		args = append(args, *criteria.IsDeleted)
	}
	if criteria.AccountID != "" {
		filter.WriteString(" AND account_id = ?")
		args = append(args, criteria.AccountID)
	}
	if criteria.ThreadID != "" {
		filter.WriteString(" AND thread_id = ?")
		args = append(args, criteria.ThreadID)
	}

	// Handle Labels (Naive JSON string match for now)
	// Stored as ["label1","label2"].
	for _, label := range criteria.Labels {
		filter.WriteString(" AND labels LIKE ? ESCAPE '\\'")
		args = append(args, containsPattern(`"`+label+`"`))
	}

	return filter.String(), args
}

// containsPattern is a LIKE pattern matching text anywhere, with the text's
// own % and _ taken literally. Unescaped, a search for "code is 4_2" would be a
// wildcard probe — a way to guess text the caller was never shown (an agent
// searching for a redacted one-time code, digit by digit).
func containsPattern(text string) string {
	escaped := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(text)
	return "%" + escaped + "%"
}

// Count reports how many messages match the criteria, ignoring Limit/Offset.
func (r *Repository) Count(ctx context.Context, criteria models.SearchCriteria) (int, error) {
	filter, args := searchFilter(criteria)
	// Only constant fragments with ? placeholders are concatenated here; every
	// value is bound via args, so there is no SQL injection surface.
	query := "SELECT COUNT(*) FROM messages WHERE 1=1" + filter

	var count int
	if err := r.db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, errors.Wrap(err, "count messages")
	}
	return count, nil
}

// attachmentSummaryColumn projects the attachments column down to the
// metadata a list row shows (name, size, type, inline), leaving the data out.
// A column that is NULL, not JSON or holds no objects yields "[]". JSON true
// comes out of json_extract as 1, so inline is turned back into a JSON bool.
const attachmentSummaryColumn = `(
		SELECT json_group_array(json_object(
			'filename', json_extract(value, '$.filename'),
			'size', json_extract(value, '$.size'),
			'mime_type', json_extract(value, '$.mime_type'),
			'inline', CASE WHEN json_extract(value, '$.inline') THEN json('true') ELSE json('false') END))
		FROM json_each(CASE WHEN json_valid(messages.attachments) THEN messages.attachments ELSE '[]' END)
		WHERE json_type(value) = 'object'
	) AS att_meta`

func (r *Repository) Search(ctx context.Context, criteria models.SearchCriteria) ([]*models.Message, error) {
	// Attachment blobs are intentionally excluded from search results; use
	// GetByID to load a full message. Their metadata comes along as the
	// read-only AttachmentSummary.
	query := `
		SELECT id, account_id, subject, from_addr, to_addrs, cc_addrs, bcc_addrs, body, html, date, labels, thread_id,
		       is_read, is_spam, is_draft, is_starred, is_pinned, size,
		       flags_seen, flags_answered, flags_flagged, flags_draft, flags_deleted, flags_junk, uid, mailbox, meta,
		       ` + attachmentSummaryColumn + `
		FROM messages
		WHERE 1=1
	`
	filter, args := searchFilter(criteria)
	// Only constant fragments with ? placeholders are concatenated here; the
	// values are bound via args, so there is no SQL injection surface.
	query += filter //nolint:gosec // G202: parameterized, constant fragments only

	if criteria.PinnedFirst {
		query += " ORDER BY is_pinned DESC, date DESC"
	} else {
		query += " ORDER BY date DESC"
	}

	if criteria.Limit > 0 {
		query += " LIMIT ?"
		args = append(args, criteria.Limit)
	}
	if criteria.Offset > 0 {
		query += " OFFSET ?"
		args = append(args, criteria.Offset)
	}

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []*models.Message
	for rows.Next() {
		msg, err := r.scanMessageWithAttachmentSummary(rows)
		if err != nil {
			return nil, err
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return messages, nil
}

func (r *Repository) Save(ctx context.Context, msg *models.Message) error {
	return saveMessage(ctx, r.db, msg)
}

// SaveBatch persists many messages in a single transaction, so a full sync pays
// one fsync instead of one per message.
func (r *Repository) SaveBatch(ctx context.Context, messages []*models.Message) error {
	if len(messages) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.Wrap(err, "begin batch save transaction")
	}
	for _, msg := range messages {
		if err := saveMessage(ctx, tx, msg); err != nil {
			if rbErr := tx.Rollback(); rbErr != nil {
				return errors.Wrapf(err, "save message in batch (rollback failed: %v)", rbErr)
			}
			return errors.Wrap(err, "save message in batch")
		}
	}
	if err := tx.Commit(); err != nil {
		return errors.Wrap(err, "commit batch save")
	}
	return nil
}

// execContext is satisfied by both *sql.DB and *sql.Tx, letting saveMessage run
// standalone or inside a transaction.
type execContext interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func saveMessage(ctx context.Context, exec execContext, msg *models.Message) error {
	if strings.TrimSpace(msg.ID) == "" {
		msg.ID = fmt.Sprintf("msg-%d", time.Now().UnixNano())
	}
	if msg.Date.IsZero() {
		msg.Date = time.Now()
	}
	if msg.ThreadID == "" {
		msg.ThreadID = msg.ID
	}

	query := `
		INSERT INTO messages (
			id, account_id, subject, from_addr, to_addrs, cc_addrs, bcc_addrs, body, html, date, labels, thread_id,
			is_read, is_spam, is_draft, is_starred, is_pinned, size,
			flags_seen, flags_answered, flags_flagged, flags_draft, flags_deleted, flags_junk, attachments,
			uid, mailbox, meta
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			subject=excluded.subject,
			from_addr=excluded.from_addr,
			to_addrs=excluded.to_addrs,
			cc_addrs=excluded.cc_addrs,
			bcc_addrs=excluded.bcc_addrs,
			body=excluded.body,
			html=excluded.html,
			date=excluded.date,
			labels=excluded.labels,
			thread_id=excluded.thread_id,
			is_read=excluded.is_read,
			is_spam=excluded.is_spam,
			is_draft=excluded.is_draft,
			is_starred=excluded.is_starred,
			is_pinned=excluded.is_pinned,
			size=excluded.size,
			flags_seen=excluded.flags_seen,
			flags_answered=excluded.flags_answered,
			flags_flagged=excluded.flags_flagged,
			flags_draft=excluded.flags_draft,
			flags_deleted=excluded.flags_deleted,
			flags_junk=excluded.flags_junk,
			attachments=COALESCE(excluded.attachments, messages.attachments),
			uid=excluded.uid,
			mailbox=excluded.mailbox,
			meta=excluded.meta
	`

	toAddrs, _ := json.Marshal(msg.To)
	ccAddrs, _ := json.Marshal(msg.Cc)
	bccAddrs, _ := json.Marshal(msg.Bcc)
	labels, _ := json.Marshal(msg.Labels)
	// nil means "attachments unknown" (e.g. a summary loaded without blobs) and
	// must not wipe stored data; an empty non-nil slice explicitly clears it.
	var attachments any
	if msg.Attachments != nil {
		encoded, _ := json.Marshal(msg.Attachments)
		attachments = string(encoded)
	}

	meta, _ := json.Marshal(msg.Meta)

	// Sync flags before save
	msg.Flags.Deleted = msg.IsDeleted

	_, err := exec.ExecContext(
		ctx,
		query,
		msg.ID,
		msg.AccountID,
		msg.Subject,
		msg.From,
		string(toAddrs),
		string(ccAddrs),
		string(bccAddrs),
		msg.Body,
		msg.HTML,
		msg.Date,
		string(labels),
		msg.ThreadID,
		msg.IsRead,
		msg.IsSpam,
		msg.IsDraft,
		msg.IsStarred,
		msg.IsPinned,
		msg.Size,
		msg.Flags.Seen,
		msg.Flags.Answered,
		msg.Flags.Flagged,
		msg.Flags.Draft,
		msg.Flags.Deleted,
		msg.Flags.Junk,
		attachments,
		msg.UID,
		msg.Mailbox,
		string(meta),
	)
	return err
}

func (r *Repository) Delete(ctx context.Context, id string) error {
	query := "DELETE FROM messages WHERE id = ?"
	_, err := r.db.ExecContext(ctx, query, id)
	return err
}

func (r *Repository) MarkAsRead(ctx context.Context, id string) error {
	query := "UPDATE messages SET is_read = TRUE, flags_seen = TRUE WHERE id = ?"
	_, err := r.db.ExecContext(ctx, query, id)
	return err
}

func (r *Repository) MarkAsSpam(ctx context.Context, id string) error {
	query := "UPDATE messages SET is_spam = TRUE WHERE id = ?"
	_, err := r.db.ExecContext(ctx, query, id)
	return err
}

type scanner interface {
	Scan(dest ...any) error
}

// scanMessage reads a full row, including attachment blobs.
func (r *Repository) scanMessage(row scanner) (*models.Message, error) {
	var attachments sql.NullString
	msg, err := r.scanMessageInto(row, &attachments)
	if err != nil {
		return nil, err
	}
	if attachments.Valid && attachments.String != "" {
		_ = json.Unmarshal([]byte(attachments.String), &msg.Attachments)
	}
	return msg, nil
}

// scanMessageSummary reads a row selected without the attachments column.
func (r *Repository) scanMessageSummary(row scanner) (*models.Message, error) {
	return r.scanMessageInto(row)
}

// scanMessageWithAttachmentSummary reads a summary row followed by the
// att_meta projection. The metadata goes into AttachmentSummary only:
// Attachments stays nil, so a later Save keeps the stored blobs.
func (r *Repository) scanMessageWithAttachmentSummary(row scanner) (*models.Message, error) {
	var summary sql.NullString
	msg, err := r.scanMessageInto(row, &summary)
	if err != nil {
		return nil, err
	}
	if summary.Valid && summary.String != "" {
		var rows []attachmentMetaRow
		if json.Unmarshal([]byte(summary.String), &rows) == nil && len(rows) > 0 {
			infos := make([]models.AttachmentInfo, 0, len(rows))
			for _, row := range rows {
				infos = append(infos, models.AttachmentInfo{
					Filename: row.Filename, Size: row.Size, MimeType: row.MimeType, Inline: row.Inline,
				})
			}
			msg.AttachmentSummary = infos
		}
	}
	return msg, nil
}

// attachmentMetaRow is one object of the att_meta projection: this
// adapter's wire format, mapped onto the domain's AttachmentInfo.
type attachmentMetaRow struct {
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
	MimeType string `json:"mime_type"`
	Inline   bool   `json:"inline"`
}

func (r *Repository) scanMessageInto(row scanner, extra ...any) (*models.Message, error) {
	var msg models.Message
	var toAddrs, ccAddrs, bccAddrs, labels []byte
	var meta sql.NullString

	dest := []any{
		&msg.ID,
		&msg.AccountID,
		&msg.Subject,
		&msg.From,
		&toAddrs,
		&ccAddrs,
		&bccAddrs,
		&msg.Body,
		&msg.HTML,
		&msg.Date,
		&labels,
		&msg.ThreadID,
		&msg.IsRead,
		&msg.IsSpam,
		&msg.IsDraft,
		&msg.IsStarred,
		&msg.IsPinned,
		&msg.Size,
		&msg.Flags.Seen,
		&msg.Flags.Answered,
		&msg.Flags.Flagged,
		&msg.Flags.Draft,
		&msg.Flags.Deleted,
		&msg.Flags.Junk,
		&msg.UID,
		&msg.Mailbox,
		&meta,
	}
	dest = append(dest, extra...)

	if err := row.Scan(dest...); err != nil {
		return nil, err
	}

	_ = json.Unmarshal(toAddrs, &msg.To)
	_ = json.Unmarshal(ccAddrs, &msg.Cc)
	_ = json.Unmarshal(bccAddrs, &msg.Bcc)
	_ = json.Unmarshal(labels, &msg.Labels)
	if meta.Valid && meta.String != "" {
		_ = json.Unmarshal([]byte(meta.String), &msg.Meta)
	}

	// Sync generic fields with flags
	msg.IsDeleted = msg.Flags.Deleted

	return &msg, nil
}

// RecentAddresses lists the address columns of the most recent mail without
// loading bodies, for ranking recipient completions.
func (r *Repository) RecentAddresses(ctx context.Context, limit int) ([]models.AddressUse, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT from_addr, to_addrs, cc_addrs, labels FROM messages
		WHERE flags_deleted = FALSE
		ORDER BY date DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, errors.Wrap(err, "list recent addresses")
	}
	defer rows.Close()

	var uses []models.AddressUse
	for rows.Next() {
		var (
			from                 string
			to, cc, labelsColumn []byte
			recipients, extra    []string
			labels               []string
		)
		if err := rows.Scan(&from, &to, &cc, &labelsColumn); err != nil {
			return nil, errors.Wrap(err, "scan recent addresses")
		}
		_ = json.Unmarshal(to, &recipients)
		_ = json.Unmarshal(cc, &extra)
		_ = json.Unmarshal(labelsColumn, &labels)
		uses = append(uses, models.AddressUse{
			From:       from,
			Recipients: append(recipients, extra...),
			Sent:       models.HasLabel(labels, string(models.MailboxSent)),
		})
	}
	return uses, rows.Err()
}

// Close releases the database. Closing the last connection lets SQLite
// checkpoint its write-ahead log and remove the -wal/-shm sidecar files.
func (r *Repository) Close() error {
	return r.db.Close()
}
