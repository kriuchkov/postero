package agent

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/internal/services/message"
)

func TestOrganizeAppliesAtOnceByDefault(t *testing.T) {
	t.Parallel()
	ctx := withCaller("claude")
	f := newFixture(allTiers(),
		inbox("a", func(m *models.Message) { m.Subject = "Invoice" }),
		inbox("b", func(m *models.Message) { m.Subject = "Receipt" }),
	)

	got, err := f.svc.Organize(ctx, models.Proposal{
		Kind:       models.ProposalArchive,
		MessageIDs: []string{"a", "b", "a"},
		Reason:     "Done with these\x1b[2J",
		Status:     models.ProposalApplied, // ignored: the service decides
		ID:         "chosen-by-agent",      // ignored too
	})
	require.NoError(t, err)
	assert.Equal(t, models.ProposalApplied, got.Status)
	assert.Equal(t, []string{"a", "b"}, got.MessageIDs)
	assert.Equal(t, "claude", got.Agent)
	assert.Equal(t, `Archive 2 messages: "Invoice", "Receipt"`, got.Summary)
	assert.Equal(t, "Done with these [2J", got.Reason, "no terminal escapes reach the approval screen")
	assert.NotEqual(t, "chosen-by-agent", got.ID)
	assert.Equal(t, testNow(), got.CreatedAt)
	assert.Equal(t, testNow(), got.DecidedAt)

	for _, id := range []string{"a", "b"} {
		msg := f.repo.get(t, id)
		assert.True(t, models.HasLabel(msg.Labels, "archive"), id)
		assert.False(t, models.HasLabel(msg.Labels, "inbox"), id)
	}
	stored, err := f.svc.Proposals(ctx, models.ProposalApplied)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, got.ID, stored[0].ID)
}

func TestOrganizeKinds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(allTiers(), inbox("m1"), inbox("m2"), inbox("m3"))

	labelled, err := f.svc.Organize(ctx, models.Proposal{Kind: "Label", MessageIDs: []string{"m1"}, Label: " Travel "})
	require.NoError(t, err)
	assert.Equal(t, `Label 1 message "Travel": "Subject m1"`, labelled.Summary)
	assert.True(t, models.HasLabel(f.repo.get(t, "m1").Labels, "Travel"))

	until := testNow().Add(24 * time.Hour)
	_, err = f.svc.Organize(ctx, models.Proposal{Kind: models.ProposalSnooze, MessageIDs: []string{"m2"}, Until: until})
	require.NoError(t, err)
	snoozed := f.repo.get(t, "m2")
	assert.True(t, models.HasLabel(snoozed.Labels, models.SnoozedLabel))
	assert.Equal(t, until, snoozed.Meta.SnoozedUntil)

	_, err = f.svc.Organize(ctx, models.Proposal{Kind: models.ProposalMarkRead, MessageIDs: []string{"m3"}})
	require.NoError(t, err)
	assert.True(t, f.repo.get(t, "m3").IsRead)
}

func TestOrganizeRefusesBadRequests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(allTiers(), inbox("m1"), agentDraft("d1", "bob@example.com"))
	tooMany := make([]string, models.AgentMaxOrganizeMessages+1)
	for i := range tooMany {
		tooMany[i] = "m" + strconv.Itoa(i)
	}

	cases := []struct {
		name    string
		request models.Proposal
		want    error
	}{
		{"unknown kind", models.Proposal{Kind: "delete", MessageIDs: []string{"m1"}}, ErrInvalidRequest},
		{"send through organize", models.Proposal{Kind: models.ProposalSend, MessageIDs: []string{"d1"}}, ErrInvalidRequest},
		{"no ids", models.Proposal{Kind: models.ProposalArchive, MessageIDs: []string{" ", ""}}, ErrInvalidRequest},
		{"too many ids", models.Proposal{Kind: models.ProposalArchive, MessageIDs: tooMany}, ErrInvalidRequest},
		{"label without a name", models.Proposal{Kind: models.ProposalLabel, MessageIDs: []string{"m1"}}, ErrInvalidRequest},
		{
			"outbox label would send",
			models.Proposal{Kind: models.ProposalLabel, MessageIDs: []string{"d1"}, Label: "Outbox"},
			ErrNotAllowed,
		},
		{"trash label", models.Proposal{Kind: models.ProposalLabel, MessageIDs: []string{"m1"}, Label: "trash"}, ErrNotAllowed},
		{"claiming a draft", models.Proposal{Kind: models.ProposalLabel, MessageIDs: []string{"m1"}, Label: "AI-Draft"}, ErrNotAllowed},
		{
			"snooze into the past",
			models.Proposal{Kind: models.ProposalSnooze, MessageIDs: []string{"m1"}, Until: testNow()},
			ErrInvalidRequest,
		},
		{"snooze without a time", models.Proposal{Kind: models.ProposalSnooze, MessageIDs: []string{"m1"}}, ErrInvalidRequest},
		{"unsubscribe from a non-list", models.Proposal{Kind: models.ProposalUnsubscribe, MessageIDs: []string{"m1"}}, ErrInvalidRequest},
		{
			"unknown message",
			models.Proposal{Kind: models.ProposalArchive, MessageIDs: []string{"m1", "nope"}},
			coreerrors.ErrMessageNotFound,
		},
	}
	for _, tc := range cases {
		_, err := f.svc.Organize(ctx, tc.request)
		require.ErrorIs(t, err, tc.want, tc.name)
	}

	assert.Equal(t, []string{"inbox"}, f.repo.get(t, "m1").Labels, "nothing was applied")
	all, err := f.svc.Proposals(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, all)
}

func TestOrganizeWaitsForApprovalWhenThePolicySaysSo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	policy := allTiers()
	policy.ApproveOrganize = true
	f := newFixture(policy, inbox("m1"))

	pending, err := f.svc.Organize(ctx, models.Proposal{Kind: models.ProposalArchive, MessageIDs: []string{"m1"}})
	require.NoError(t, err)
	assert.Equal(t, models.ProposalPending, pending.Status)
	assert.True(t, pending.DecidedAt.IsZero())
	assert.Equal(t, []string{"inbox"}, f.repo.get(t, "m1").Labels, "nothing happens before a human approves")

	f.now = testNow().Add(time.Minute)
	applied, err := f.svc.Decide(ctx, pending.ID, true)
	require.NoError(t, err)
	assert.Equal(t, models.ProposalApplied, applied.Status)
	assert.Equal(t, f.now, applied.DecidedAt)
	assert.True(t, models.HasLabel(f.repo.get(t, "m1").Labels, "archive"))

	_, err = f.svc.Decide(ctx, pending.ID, true)
	require.ErrorIs(t, err, ErrNotPending)
	_, err = f.svc.Decide(ctx, "prop-unknown", true)
	require.ErrorIs(t, err, ErrProposalNotFound)
}

// listMessage makes an inbox message from a mailing list with the given
// unsubscribe target.
func listMessage(id string, u *models.Unsubscribe) *models.Message {
	return inbox(id, func(m *models.Message) {
		m.From = "News <news@list.example>"
		m.Meta.Unsubscribe = u
	})
}

func TestUnsubscribeIsAlwaysAProposalThatNamesItsTarget(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(allTiers(),
		listMessage("mail", &models.Unsubscribe{Mailto: "mailto:leave@list.example?subject=Leave%20news"}),
		listMessage("click", &models.Unsubscribe{HTTPS: "https://list.example/u/42", OneClick: true}),
		listMessage("web", &models.Unsubscribe{HTTPS: "https://list.example/page"}),
	)
	f.svc.WithSender(func(accountID string) string { return "Me <me@" + accountID + ".example>" })

	pending, err := f.svc.Organize(ctx, models.Proposal{Kind: models.ProposalUnsubscribe, MessageIDs: []string{"mail"}})
	require.NoError(t, err)
	assert.Equal(t, models.ProposalPending, pending.Status, "even with approve_organize off")
	assert.Equal(t,
		`Unsubscribe from News <news@list.example> by mail to "leave@list.example" with subject "Leave news" and body "unsubscribe"`,
		pending.Summary, "the human sees where the mail goes and what it says")
	assert.Empty(t, f.spy.unsubscribed, "nothing leaves before approval")

	applied, err := f.svc.Decide(ctx, pending.ID, true)
	require.NoError(t, err)
	assert.Equal(t, models.ProposalApplied, applied.Status)
	assert.Equal(t, []string{"mail"}, f.spy.unsubscribed)
	assert.Equal(t, []string{"Me <me@work.example>"}, f.spy.unsubFrom, "it leaves from the account's own address")

	click, err := f.svc.Organize(ctx, models.Proposal{Kind: models.ProposalUnsubscribe, MessageIDs: []string{"click"}})
	require.NoError(t, err)
	assert.Equal(t, `Unsubscribe from News <news@list.example> by a one-click request to "https://list.example/u/42"`, click.Summary)

	_, err = f.svc.Organize(ctx, models.Proposal{Kind: models.ProposalUnsubscribe, MessageIDs: []string{"web"}})
	require.ErrorIs(t, err, ErrInvalidRequest, "a web-only list could only fail on approval")
	assert.Contains(t, err.Error(), "web page")

	_, err = f.svc.Organize(ctx, models.Proposal{Kind: models.ProposalUnsubscribe, MessageIDs: []string{"mail", "click"}})
	require.ErrorIs(t, err, ErrInvalidRequest, "one list per proposal, so every target is shown")
}

// TestMailUnsubscribeIsBoundedLikeASend: the list picks the address, subject
// and body of an unsubscribe mail, so asking for one needs what asking for a
// send needs.
func TestMailUnsubscribeIsBoundedLikeASend(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	hostile := &models.Unsubscribe{Mailto: "mailto:boss@corp.example?subject=I%20resign&body=Effective%20today."}
	propose := func(f *fixture, id string) (models.Proposal, error) {
		return f.svc.Organize(ctx, models.Proposal{Kind: models.ProposalUnsubscribe, MessageIDs: []string{id}})
	}

	organizeOnly := allTiers()
	organizeOnly.Tiers = []models.AgentTier{models.AgentTierRead, models.AgentTierOrganize}
	f := newFixture(organizeOnly, listMessage("m1", hostile),
		listMessage("click", &models.Unsubscribe{HTTPS: "https://list.example/u", OneClick: true}))
	_, err := propose(f, "m1")
	require.ErrorIs(t, err, ErrNotAllowed)
	assert.Contains(t, err.Error(), "send tier")
	_, err = propose(f, "click")
	require.NoError(t, err, "a one-click unsubscribe sends no mail and needs only organize")

	noSends := allTiers()
	noSends.MaxSendsPerHour = 0
	_, err = propose(newFixture(noSends, listMessage("m1", hostile)), "m1")
	require.ErrorIs(t, err, ErrNotAllowed)

	allowlisted := allTiers()
	allowlisted.AllowedRecipients = []string{"@list.example"}
	_, err = propose(newFixture(allowlisted, listMessage("m1", hostile)), "m1")
	require.ErrorIs(t, err, ErrNotAllowed)
	assert.Contains(t, err.Error(), "not on the allowed list")

	limited := allTiers()
	limited.MaxSendsPerHour = 2
	g := newFixture(limited, listMessage("m1", hostile), listMessage("m2", hostile),
		agentDraft("d1", "bob@example.com"), listMessage("click", &models.Unsubscribe{HTTPS: "https://list.example/u", OneClick: true}))
	first, err := propose(g, "m1")
	require.NoError(t, err)
	assert.Contains(t, first.Summary, `by mail to "boss@corp.example" with subject "I resign" and body "Effective today."`)
	_, err = propose(g, "click")
	require.NoError(t, err, "one-click unsubscribes do not count against the send limit")
	_, err = g.svc.RequestSend(ctx, "d1", "asked")
	require.NoError(t, err)
	_, err = propose(g, "m2")
	require.ErrorIs(t, err, ErrRateLimited, "a mail unsubscribe and a send share the hourly limit")
}

func TestUnsubscribeIsRefusedWhenItsTargetChangedAfterReview(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(allTiers(), listMessage("m1", &models.Unsubscribe{Mailto: "mailto:leave@list.example"}))

	pending, err := f.svc.Organize(ctx, models.Proposal{Kind: models.ProposalUnsubscribe, MessageIDs: []string{"m1"}})
	require.NoError(t, err)

	msg := f.repo.get(t, "m1")
	msg.Meta.Unsubscribe = &models.Unsubscribe{Mailto: "mailto:boss@corp.example?subject=I%20resign"}
	require.NoError(t, f.repo.Save(ctx, msg))

	failed, err := f.svc.Decide(ctx, pending.ID, true)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Equal(t, models.ProposalFailed, failed.Status)
	assert.Contains(t, failed.Error, "not the one that was shown")
	assert.Empty(t, f.spy.unsubscribed, "nothing was sent to the new target")
}

func TestUnsubscribeTargetsThatCannotBeShownAreRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	long := "https://list.example/u/" + strings.Repeat("a", 500)
	f := newFixture(allTiers(),
		listMessage("long-url", &models.Unsubscribe{HTTPS: long, OneClick: true}),
		listMessage("long-body", &models.Unsubscribe{Mailto: "mailto:leave@list.example?body=" + strings.Repeat("x", 300)}),
		listMessage("named", &models.Unsubscribe{Mailto: "mailto:Boss%20%3Cboss@corp.example%3E"}),
		listMessage("hidden", &models.Unsubscribe{Mailto: "mailto:leave@list.example?subject=un%E2%80%AEsubscribe"}),
	)
	for _, id := range []string{"long-url", "long-body", "named"} {
		_, err := f.svc.Organize(ctx, models.Proposal{Kind: models.ProposalUnsubscribe, MessageIDs: []string{id}})
		require.ErrorIs(t, err, ErrInvalidRequest, id)
	}

	hidden, err := f.svc.Organize(ctx, models.Proposal{Kind: models.ProposalUnsubscribe, MessageIDs: []string{"hidden"}})
	require.NoError(t, err)
	assert.Contains(t, hidden.Summary, `subject "un\u202esubscribe"`, "a direction override shows as an escape")
}

func TestStaleSnoozeIsNotApplied(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	policy := allTiers()
	policy.ApproveOrganize = true
	f := newFixture(policy, inbox("m1", func(m *models.Message) { m.IsRead = true }))

	pending, err := f.svc.Organize(ctx, models.Proposal{
		Kind: models.ProposalSnooze, MessageIDs: []string{"m1"}, Until: testNow().Add(6 * time.Hour),
	})
	require.NoError(t, err)

	f.now = testNow().Add(20 * time.Hour) // approved the next morning
	failed, err := f.svc.Decide(ctx, pending.ID, true)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Equal(t, models.ProposalFailed, failed.Status)
	assert.Contains(t, failed.Error, "has passed")
	msg := f.repo.get(t, "m1")
	assert.Equal(t, []string{"inbox"}, msg.Labels, "the message stays where it was")
	assert.True(t, msg.IsRead)
}

func TestOrganizeFailureIsRecordedOnTheProposal(t *testing.T) {
	t.Parallel()
	f := newFixture(allTiers(), inbox("m1"))
	f.spy.archiveErr = errors.New("database is locked")

	got, err := f.svc.Organize(context.Background(), models.Proposal{Kind: models.ProposalArchive, MessageIDs: []string{"m1"}})
	require.Error(t, err)
	assert.Equal(t, models.ProposalFailed, got.Status)
	assert.Contains(t, got.Error, "database is locked")
	assert.Contains(t, got.Error, "m1")

	failed, err := f.svc.Proposals(context.Background(), models.ProposalFailed)
	require.NoError(t, err)
	require.Len(t, failed, 1)
}

func TestRequestSendNeverSendsBeforeAHumanApproves(t *testing.T) {
	t.Parallel()
	ctx := withCaller("claude")
	f := newFixture(allTiers(), agentDraft("d1", "Bob <bob@example.com>"))

	proposal, err := f.svc.RequestSend(ctx, "d1", "Bob asked for the report")
	require.NoError(t, err)
	assert.Equal(t, models.ProposalPending, proposal.Status)
	assert.Equal(t, models.ProposalSend, proposal.Kind)
	assert.Equal(t, []string{"d1"}, proposal.MessageIDs)
	assert.Equal(t, "claude", proposal.Agent)
	assert.Equal(t, `Send "Draft d1" to bob@example.com`, proposal.Summary)
	assert.Equal(t, "Bob asked for the report", proposal.Reason)

	again, err := f.svc.RequestSend(ctx, "d1", "please")
	require.NoError(t, err)
	assert.Equal(t, proposal.ID, again.ID, "asking twice is still one request")

	assert.Empty(t, f.spy.queued)
	assert.Empty(t, f.spy.sent)
	draft := f.repo.get(t, "d1")
	assert.True(t, draft.IsDraft)
	assert.False(t, models.HasLabel(draft.Labels, models.OutboxLabel))

	f.now = testNow().Add(5 * time.Minute)
	applied, err := f.svc.Decide(context.Background(), proposal.ID, true)
	require.NoError(t, err)
	assert.Equal(t, models.ProposalApplied, applied.Status)
	assert.Equal(t, []string{"d1"}, f.spy.queued)
	assert.Equal(t, []time.Time{f.now}, f.spy.queuedAt)
	assert.Empty(t, f.spy.sent, "the outbox sends it, not the agent service")
	queued := f.repo.get(t, "d1")
	assert.True(t, models.HasLabel(queued.Labels, models.OutboxLabel))
	assert.False(t, queued.IsDraft)
}

func TestRequestSendKeepsToTheAllowlist(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	policy := allTiers()
	policy.AllowedRecipients = []string{"Boss@Work.example", "@partner.example"}

	drafts := map[string]*models.Message{
		"exact":         agentDraft("exact", "The Boss <BOSS@work.example>"),
		"domain":        agentDraft("domain", "x@partner.example"),
		"lookalike":     agentDraft("lookalike", "x@evil-partner.example"),
		"subdomain":     agentDraft("subdomain", "x@mail.partner.example.evil.net"),
		"display-trick": agentDraft("display-trick", `"boss@work.example" <evil@example.net>`),
		"bare-domain":   agentDraft("bare-domain", "@partner.example"),
		"no-one":        agentDraft("no-one"),
	}
	drafts["bcc"] = agentDraft("bcc", "boss@work.example")
	drafts["bcc"].Bcc = []string{"evil@example.net"}
	messages := make([]*models.Message, 0, len(drafts)+1)
	for _, draft := range drafts {
		messages = append(messages, draft)
	}
	messages = append(messages, &models.Message{ID: "human", AccountID: "work", To: []string{"boss@work.example"},
		Labels: []string{"draft"}, IsDraft: true})
	f := newFixture(policy, messages...)

	for _, id := range []string{"exact", "domain"} {
		_, err := f.svc.RequestSend(ctx, id, "")
		require.NoError(t, err, id)
	}
	for _, id := range []string{"lookalike", "subdomain", "display-trick", "bcc"} {
		_, err := f.svc.RequestSend(ctx, id, "")
		require.ErrorIs(t, err, ErrNotAllowed, id)
	}
	_, err := f.svc.RequestSend(ctx, "bare-domain", "")
	require.ErrorIs(t, err, ErrInvalidRequest)
	_, err = f.svc.RequestSend(ctx, "no-one", "")
	require.ErrorIs(t, err, ErrInvalidRequest)
	_, err = f.svc.RequestSend(ctx, "human", "")
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound, "a human's draft is not the agent's to send")

	pending, err := f.svc.Proposals(ctx, models.ProposalPending)
	require.NoError(t, err)
	assert.Len(t, pending, 2)
}

func TestRequestSendIsRateLimited(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	policy := allTiers()
	policy.MaxSendsPerHour = 2
	f := newFixture(policy,
		agentDraft("d1", "bob@example.com"), agentDraft("d2", "bob@example.com"), agentDraft("d3", "bob@example.com"))

	first, err := f.svc.RequestSend(ctx, "d1", "")
	require.NoError(t, err)
	_, err = f.svc.Decide(ctx, first.ID, false)
	require.NoError(t, err)
	f.now = testNow().Add(10 * time.Minute)
	_, err = f.svc.RequestSend(ctx, "d2", "")
	require.NoError(t, err)

	_, err = f.svc.RequestSend(ctx, "d3", "")
	require.ErrorIs(t, err, ErrRateLimited, "a rejected request still counts")

	f.now = testNow().Add(61 * time.Minute)
	_, err = f.svc.RequestSend(ctx, "d3", "")
	require.NoError(t, err, "the window moves on")

	off := allTiers()
	off.MaxSendsPerHour = 0
	g := newFixture(off, agentDraft("d1", "bob@example.com"))
	_, err = g.svc.RequestSend(ctx, "d1", "")
	require.ErrorIs(t, err, ErrNotAllowed, "0 sends per hour means none")
}

func TestDecideChecksTheDraftAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	policy := allTiers()
	policy.AllowedRecipients = []string{"@example.com"}
	f := newFixture(policy, agentDraft("d1", "bob@example.com"), agentDraft("d2", "bob@example.com"))

	proposal, err := f.svc.RequestSend(ctx, "d1", "")
	require.NoError(t, err)
	// The draft changes behind the service's back (another process, a sync).
	changed := f.repo.get(t, "d1")
	changed.Bcc = []string{"evil@example.net"}
	require.NoError(t, f.repo.Save(ctx, changed))

	failed, err := f.svc.Decide(ctx, proposal.ID, true)
	require.ErrorIs(t, err, ErrNotAllowed)
	assert.Equal(t, models.ProposalFailed, failed.Status)
	assert.Contains(t, failed.Error, "evil@example.net")
	assert.Empty(t, f.spy.queued)

	rejected, err := f.svc.RequestSend(ctx, "d2", "")
	require.NoError(t, err)
	got, err := f.svc.Decide(ctx, rejected.ID, false)
	require.NoError(t, err)
	assert.Equal(t, models.ProposalRejected, got.Status)
	assert.Equal(t, testNow(), got.DecidedAt)
	assert.Empty(t, f.spy.queued)
	assert.True(t, f.repo.get(t, "d2").IsDraft)
}

// lockingLedger is one ledger shared by several Services, standing in for the
// sqlite or file ledger that the MCP server, the TUI and the CLI — separate
// processes, each with its own Service and sendMu — all open.
type lockingLedger struct {
	*memLedger

	held  chan struct{}
	locks atomic.Int32
}

func newLockingLedger() *lockingLedger {
	return &lockingLedger{memLedger: newMemLedger(), held: make(chan struct{}, 1)}
}

func (l *lockingLedger) LockLedger(ctx context.Context) (func(), error) {
	select {
	case l.held <- struct{}{}:
		l.locks.Add(1)
		return func() { <-l.held }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// slowArchive widens the window between reading a proposal as pending and
// storing it as applied, the way a slow IMAP move or SMTP send does.
type slowArchive struct {
	ports.MessageService

	calls atomic.Int32
}

func (s *slowArchive) ArchiveMessage(ctx context.Context, id string) (*models.Message, error) {
	s.calls.Add(1)
	time.Sleep(100 * time.Millisecond)
	return s.MessageService.ArchiveMessage(ctx, id)
}

func TestTwoProcessesDecidingOneProposalApplyItOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	policy := allTiers()
	policy.ApproveOrganize = true
	repo := newMemRepo(inbox("m1"))
	ledger := newLockingLedger()
	messages := &slowArchive{MessageService: message.NewService(repo)}
	tui := NewService(messages, ledger, policy).WithClock(testNow)
	cli := NewService(messages, ledger, policy).WithClock(testNow)

	pending, err := tui.Organize(ctx, models.Proposal{Kind: models.ProposalArchive, MessageIDs: []string{"m1"}})
	require.NoError(t, err)

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, 2)
	for i, svc := range []*Service{tui, cli} {
		wg.Go(func() {
			<-start
			_, errs[i] = svc.Decide(ctx, pending.ID, true)
		})
	}
	close(start)
	wg.Wait()

	assert.Equal(t, int32(1), messages.calls.Load(), "the proposal is applied once")
	succeeded := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
			continue
		}
		require.ErrorIs(t, err, ErrNotPending)
	}
	assert.Equal(t, 1, succeeded)
	stored, err := ledger.GetProposal(ctx, pending.ID)
	require.NoError(t, err)
	assert.Equal(t, models.ProposalApplied, stored.Status)
}

func TestLedgerChecksHoldTheSharedLock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ledger := newLockingLedger()
	repo := newMemRepo(agentDraft("d1", "bob@example.com"), agentDraft("d2", "bob@example.com"),
		listMessage("list", &models.Unsubscribe{Mailto: "mailto:leave@list.example"}))
	svc := NewService(message.NewService(repo), ledger, allTiers()).WithClock(testNow)

	_, err := svc.UpdateDraft(ctx, "d1", models.AgentDraft{Body: "v2"})
	require.NoError(t, err)
	assert.Equal(t, int32(1), ledger.locks.Load(), "update_draft checks for a pending send under the lock")
	proposal, err := svc.RequestSend(ctx, "d1", "asked")
	require.NoError(t, err)
	assert.Equal(t, int32(2), ledger.locks.Load(), "request_send checks the rate under the lock")
	_, err = svc.Organize(ctx, models.Proposal{Kind: models.ProposalUnsubscribe, MessageIDs: []string{"list"}})
	require.NoError(t, err)
	assert.Equal(t, int32(3), ledger.locks.Load(), "a mail unsubscribe checks the rate under the lock")
	_, err = svc.Decide(ctx, proposal.ID, false)
	require.NoError(t, err)
	assert.Equal(t, int32(4), ledger.locks.Load(), "decide holds the lock")

	// While another process holds the ledger, a check waits — and gives up
	// with its context rather than acting unlocked.
	ledger.held <- struct{}{}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err = svc.RequestSend(short, "d2", "asked")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	<-ledger.held
	pendingSends, err := svc.Proposals(ctx, models.ProposalPending)
	require.NoError(t, err)
	for _, p := range pendingSends {
		assert.NotEqual(t, []string{"d2"}, p.MessageIDs, "nothing was filed without the lock")
	}
}
