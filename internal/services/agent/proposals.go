package agent

import (
	"context"
	"fmt"
	"io/fs"
	"net/mail"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-faster/errors"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
)

const (
	// summaryItems is how many subjects or recipients a summary names before
	// it says "and N more".
	summaryItems = 3
	// summaryRecipients is how many recipients a send summary names: all that
	// matter for the approval, within reason.
	summaryRecipients = 10
	sendRateWindow    = time.Hour
	maxSummaryRunes   = 1000

	// Bounds on an unsubscribe target, so its summary is never cut: the part
	// cut off would be approved unseen.
	maxUnsubscribeURLRunes     = 400
	maxUnsubscribeSubjectRunes = 150
	maxUnsubscribeBodyRunes    = 250
	// defaultUnsubscribeBody is what the message service sends when a list's
	// mailto names no body.
	defaultUnsubscribeBody = "unsubscribe"
	// unsubscribeByMail marks, in a summary, an unsubscribe that sends mail.
	unsubscribeByMail = " by mail to "
)

// Organize archives, labels, snoozes or marks mail read — at once, or as a
// pending proposal when the policy holds organize actions back. Unsubscribing
// is always a proposal: it talks to the outside world.
func (s *Service) Organize(ctx context.Context, request models.Proposal) (models.Proposal, error) {
	proposal, err := s.organize(ctx, request)
	s.record(ctx, "organize", organizeArgs{
		Kind:       clip(string(request.Kind)),
		MessageIDs: clipAll(request.MessageIDs),
		Label:      clip(request.Label),
		Until:      request.Until,
		Reason:     clip(request.Reason),
	}, proposal.MessageIDs, err)
	return proposal, err
}

// RequestSend asks for an agent draft to be sent. It never sends: it records a
// pending proposal that a human approves (Decide) or rejects.
func (s *Service) RequestSend(ctx context.Context, draftID, reason string) (models.Proposal, error) {
	proposal, err := s.requestSend(ctx, draftID, reason)
	s.record(ctx, "request_send", sendArgs{DraftID: clip(draftID), Reason: clip(reason)}, nonEmpty(proposal.MessageIDs...), err)
	return proposal, err
}

// Decide approves (applies) or rejects a pending proposal. It is for humans
// only; adapters facing an agent must never expose it.
func (s *Service) Decide(ctx context.Context, id string, approve bool) (models.Proposal, error) {
	proposal, err := s.decide(ctx, id, approve)
	s.recordAs(ctx, decider(ctx), "decide", decideArgs{ProposalID: clip(id), Approve: approve}, proposal.MessageIDs, err)
	return proposal, err
}

func (s *Service) organize(ctx context.Context, request models.Proposal) (models.Proposal, error) {
	if err := s.require(models.AgentTierOrganize); err != nil {
		return models.Proposal{}, err
	}
	kind := models.ProposalKind(strings.ToLower(strings.TrimSpace(string(request.Kind))))
	ids, err := organizeIDs(request.MessageIDs)
	if err != nil {
		return models.Proposal{}, err
	}
	if kind == models.ProposalUnsubscribe && len(ids) != 1 {
		return models.Proposal{}, invalid("unsubscribe takes one message at a time, so the user sees where each request goes")
	}
	proposal := models.Proposal{
		ID:         newID("prop"),
		Kind:       kind,
		MessageIDs: ids,
		Reason:     cleanText(request.Reason, models.AgentMaxReasonRunes),
		Agent:      models.AgentCaller(ctx),
		Status:     models.ProposalPending,
		CreatedAt:  s.now(),
	}
	if err := s.fillOrganizeKind(&proposal, request); err != nil {
		return models.Proposal{}, err
	}

	messages := make([]*models.Message, 0, len(ids))
	for _, id := range ids {
		msg, err := s.fetchVisible(ctx, id)
		if err != nil {
			return models.Proposal{}, err
		}
		messages = append(messages, msg)
	}
	if kind == models.ProposalUnsubscribe {
		return s.proposeUnsubscribe(ctx, proposal, messages[0])
	}
	proposal.Summary = s.organizeSummary(proposal, messages)

	if s.policy.ApproveOrganize {
		if err := s.ledger.SaveProposal(ctx, proposal); err != nil {
			return models.Proposal{}, errors.Wrap(err, "save proposal")
		}
		return proposal, nil
	}
	return s.settle(ctx, proposal)
}

// proposeUnsubscribe files an unsubscribe for a human to approve. The list's
// List-Unsubscribe header is written by whoever sent the message, so
// "unsubscribe" can mean a one-click request to any URL or a mail from the
// user's account to any address, with any subject and body. What approving it
// would do is therefore resolved now and spelled out in the summary the human
// approves, and a mail unsubscribe — a send in all but name — is bounded like
// one: the send tier, the recipient allowlist and the hourly send limit.
func (s *Service) proposeUnsubscribe(ctx context.Context, proposal models.Proposal, msg *models.Message) (models.Proposal, error) {
	plan, err := planUnsubscribe(msg)
	if err != nil {
		return models.Proposal{}, err
	}
	if proposal.Summary, err = unsubscribeSummary(msg, plan); err != nil {
		return models.Proposal{}, err
	}
	if plan.method != models.UnsubscribeMail {
		if err := s.ledger.SaveProposal(ctx, proposal); err != nil {
			return models.Proposal{}, errors.Wrap(err, "save proposal")
		}
		return proposal, nil
	}

	if !s.policy.Allows(models.AgentTierSend) {
		return models.Proposal{}, denied("this list unsubscribes by mail, which needs the %s tier", models.AgentTierSend)
	}
	if s.policy.MaxSendsPerHour <= 0 {
		return models.Proposal{}, denied("this list unsubscribes by mail, and sending is disabled (max sends per hour is 0)")
	}
	if len(s.policy.AllowedRecipients) > 0 && !s.recipientAllowed(plan.mailto.Address) {
		return models.Proposal{}, denied("unsubscribe address %s is not on the allowed list", clip(plan.mailto.Address))
	}
	unlock, err := s.lockLedger(ctx)
	if err != nil {
		return models.Proposal{}, err
	}
	defer unlock()
	if err := s.checkSendRate(ctx); err != nil {
		return models.Proposal{}, err
	}
	if err := s.ledger.SaveProposal(ctx, proposal); err != nil {
		return models.Proposal{}, errors.Wrap(err, "save proposal")
	}
	return proposal, nil
}

// unsubscribePlan is what approving an unsubscribe would do: a one-click POST
// to url, or the mail in mailto.
type unsubscribePlan struct {
	method models.UnsubscribeMethod
	url    string
	mailto models.MailtoTarget
}

// planUnsubscribe resolves a message's unsubscribe target the way the message
// service will act on it. A list that only offers a web page is refused up
// front: approving it could do nothing but fail.
func planUnsubscribe(msg *models.Message) (unsubscribePlan, error) {
	target := msg.Meta.Unsubscribe
	plan := unsubscribePlan{method: target.Method()}
	switch plan.method {
	case models.UnsubscribeOneClick:
		plan.url = strings.TrimSpace(target.HTTPS)
		if utf8.RuneCountInString(plan.url) > maxUnsubscribeURLRunes {
			return plan, invalid("the list's unsubscribe URL is too long to show for approval")
		}
		return plan, nil
	case models.UnsubscribeMail:
		mailto, ok := target.MailtoTarget()
		if !ok {
			return plan, invalid("the list's unsubscribe address is not usable")
		}
		// A bare address only: anything else is not what the human would
		// read as "to".
		if parsed, err := mail.ParseAddress(mailto.Address); err != nil || parsed.Address != mailto.Address {
			return plan, invalid("the list's unsubscribe address %q is not a plain email address", clip(mailto.Address))
		}
		// The message service sends "unsubscribe" when the list gives no body;
		// the summary must show what is really sent.
		if mailto.Body = strings.TrimSpace(mailto.Body); mailto.Body == "" {
			mailto.Body = defaultUnsubscribeBody
		}
		if utf8.RuneCountInString(mailto.Subject) > maxUnsubscribeSubjectRunes ||
			utf8.RuneCountInString(mailto.Body) > maxUnsubscribeBodyRunes {
			return plan, invalid("the list's unsubscribe mail is too long to show for approval")
		}
		plan.mailto = mailto
		return plan, nil
	case models.UnsubscribeWeb:
		return plan, invalid("the list of message %s only offers a web page to unsubscribe, which the user has to open", msg.ID)
	case models.UnsubscribeNone:
		return plan, invalid("message %s is not from a mailing list", msg.ID)
	}
	return plan, invalid("message %s offers no way to unsubscribe", msg.ID)
}

// unsubscribeSummary says who the list is and exactly where the request goes.
// Every value the list chose is quoted, so a control, invisible or direction
// character shows as an escape instead of hiding. A summary that would not fit
// is refused rather than cut: the part cut off would be the part approved
// unseen.
func unsubscribeSummary(msg *models.Message, plan unsubscribePlan) (string, error) {
	summary := "Unsubscribe from " + senderText(msg.From)
	if plan.method == models.UnsubscribeMail {
		summary += unsubscribeByMail + strconv.Quote(plan.mailto.Address) +
			" with subject " + strconv.Quote(plan.mailto.Subject) + " and body " + strconv.Quote(plan.mailto.Body)
	} else {
		summary += " by a one-click request to " + strconv.Quote(plan.url)
	}
	if utf8.RuneCountInString(summary) > maxSummaryRunes {
		return "", invalid("the list's unsubscribe target is too long to show for approval")
	}
	return cleanText(summary, maxSummaryRunes), nil
}

// isMailUnsubscribe reports an unsubscribe proposal that sends mail. The
// summary is the service's own words (built by unsubscribeSummary), so its
// marker tells the two kinds apart without loading the message again.
func isMailUnsubscribe(proposal models.Proposal) bool {
	return proposal.Kind == models.ProposalUnsubscribe && strings.Contains(proposal.Summary, unsubscribeByMail)
}

// fillOrganizeKind checks the kind and the fields it needs.
func (s *Service) fillOrganizeKind(proposal *models.Proposal, request models.Proposal) error {
	switch proposal.Kind {
	case models.ProposalArchive, models.ProposalMarkRead, models.ProposalUnsubscribe:
		return nil
	case models.ProposalLabel:
		label, err := checkLabel(request.Label)
		if err != nil {
			return err
		}
		proposal.Label = label
		return nil
	case models.ProposalSnooze:
		if !request.Until.After(s.now()) {
			return invalid("snooze needs a time in the future")
		}
		proposal.Until = request.Until
		return nil
	case models.ProposalSend:
		return invalid("sending is asked for with a send request, not organize")
	default:
		return invalid("unknown organize action %q (want archive, label, snooze, mark_read or unsubscribe)", clip(string(proposal.Kind)))
	}
}

// checkLabel refuses labels that are not tags but switches: a system mailbox
// label moves mail ("outbox" would even send a draft), and ai-draft would let
// an agent claim a human's draft as its own.
func checkLabel(raw string) (string, error) {
	label := cleanText(raw, models.AgentMaxLabelRunes+1)
	switch {
	case label == "":
		return "", invalid("label needs a label name")
	case len([]rune(label)) > models.AgentMaxLabelRunes:
		return "", invalid("a label may be at most %d characters", models.AgentMaxLabelRunes)
	case models.IsSystemMailboxLabel(label):
		return "", denied("%q is a mailbox, not a label", label)
	case strings.EqualFold(label, models.AgentDraftLabel), strings.EqualFold(label, models.UnsubscribedLabel):
		return "", denied("the %q label is set by Postero only", label)
	}
	return label, nil
}

func organizeIDs(raw []string) ([]string, error) {
	seen := make(map[string]struct{}, len(raw))
	ids := make([]string, 0, len(raw))
	for _, id := range raw {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	switch {
	case len(ids) == 0:
		return nil, invalid("no message ids given")
	case len(ids) > models.AgentMaxOrganizeMessages:
		return nil, invalid("at most %d messages per request", models.AgentMaxOrganizeMessages)
	}
	return ids, nil
}

func (s *Service) requestSend(ctx context.Context, draftID, reason string) (models.Proposal, error) {
	if err := s.require(models.AgentTierSend); err != nil {
		return models.Proposal{}, err
	}
	if s.policy.MaxSendsPerHour <= 0 {
		return models.Proposal{}, denied("sending is disabled (max sends per hour is 0)")
	}

	unlock, err := s.lockLedger(ctx)
	if err != nil {
		return models.Proposal{}, err
	}
	defer unlock()

	draft, err := s.fetchAgentDraft(ctx, draftID)
	if err != nil {
		return models.Proposal{}, err
	}
	pending, err := s.pendingSend(ctx, draft.ID)
	if err != nil {
		return models.Proposal{}, err
	}
	if pending != nil {
		// Asking twice is not two sends: the first request still stands.
		return *pending, nil
	}
	recipients, err := s.checkRecipients(draft)
	if err != nil {
		return models.Proposal{}, err
	}
	if err := s.checkSendRate(ctx); err != nil {
		return models.Proposal{}, err
	}

	proposal := models.Proposal{
		ID:         newID("prop"),
		Kind:       models.ProposalSend,
		MessageIDs: []string{draft.ID},
		Reason:     cleanText(reason, models.AgentMaxReasonRunes),
		Agent:      models.AgentCaller(ctx),
		Summary:    s.sendSummary(draft, recipients),
		Status:     models.ProposalPending,
		CreatedAt:  s.now(),
	}
	if err := s.ledger.SaveProposal(ctx, proposal); err != nil {
		return models.Proposal{}, errors.Wrap(err, "save proposal")
	}
	return proposal, nil
}

// checkRecipients returns every address the draft would go to, refusing a
// draft without any and, when the policy has an allowlist, any address off it.
// Addresses are compared after parsing, so a display name that looks like an
// allowed address changes nothing.
func (s *Service) checkRecipients(draft *models.Message) ([]string, error) {
	var recipients []string
	for _, value := range append(append(append([]string(nil), draft.To...), draft.Cc...), draft.Bcc...) {
		if strings.TrimSpace(value) == "" {
			continue
		}
		list, err := mail.ParseAddressList(value)
		if err != nil {
			return nil, invalid("recipient %q is not a valid address", clip(value))
		}
		for _, address := range list {
			recipients = append(recipients, address.Address)
		}
	}
	if len(recipients) == 0 {
		return nil, invalid("the draft has no recipients")
	}
	if len(s.policy.AllowedRecipients) == 0 {
		return recipients, nil
	}
	for _, address := range recipients {
		if !s.recipientAllowed(address) {
			return nil, denied("recipient %s is not on the allowed list", clip(address))
		}
	}
	return recipients, nil
}

func (s *Service) recipientAllowed(address string) bool {
	address = strings.ToLower(strings.TrimSpace(address))
	for _, allowed := range s.policy.AllowedRecipients {
		allowed = strings.ToLower(allowed)
		if strings.HasPrefix(allowed, "@") {
			if strings.HasSuffix(address, allowed) && len(address) > len(allowed) {
				return true
			}
			continue
		}
		if address == allowed {
			return true
		}
	}
	return false
}

// checkSendRate counts the proposals of the last hour that send mail — sends
// and mail unsubscribes — whatever became of them: a rejected request still
// took a human's attention. The caller holds the ledger lock, so the count and
// the proposal it allows are one step.
func (s *Service) checkSendRate(ctx context.Context) error {
	proposals, err := s.ledger.ListProposals(ctx, "")
	if err != nil {
		return errors.Wrap(err, "list proposals")
	}
	since := s.now().Add(-sendRateWindow)
	count := 0
	for _, proposal := range proposals {
		if (proposal.Kind == models.ProposalSend || isMailUnsubscribe(proposal)) && proposal.CreatedAt.After(since) {
			count++
		}
	}
	if count >= s.policy.MaxSendsPerHour {
		return errors.Wrapf(ErrRateLimited, "%d send requests in the last hour (limit %d)", count, s.policy.MaxSendsPerHour)
	}
	return nil
}

// pendingSend finds the pending send proposal for a draft, if there is one.
func (s *Service) pendingSend(ctx context.Context, draftID string) (*models.Proposal, error) {
	pending, err := s.ledger.ListProposals(ctx, models.ProposalPending)
	if err != nil {
		return nil, errors.Wrap(err, "list proposals")
	}
	for _, proposal := range pending {
		if proposal.Kind == models.ProposalSend && proposal.Status == models.ProposalPending &&
			len(proposal.MessageIDs) > 0 && proposal.MessageIDs[0] == draftID {
			return &proposal, nil
		}
	}
	return nil, nil //nolint:nilnil // no pending send is the common case, not an error.
}

// decide reads, checks and settles a proposal while holding the ledger, so two
// processes (the TUI and `pstr agent approve`) deciding the same proposal at
// once apply it once: the second sees it is no longer pending.
func (s *Service) decide(ctx context.Context, id string, approve bool) (models.Proposal, error) {
	unlock, err := s.lockLedger(ctx)
	if err != nil {
		return models.Proposal{}, err
	}
	defer unlock()

	id = strings.TrimSpace(id)
	stored, err := s.ledger.GetProposal(ctx, id)
	// Ledgers report a missing id either as (nil, nil) or as an error wrapping
	// fs.ErrNotExist (the sqlite and file ledgers); both are "not found".
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return models.Proposal{}, errors.Wrapf(err, "get proposal %s", id)
	}
	if err != nil || stored == nil {
		return models.Proposal{}, errors.Wrapf(ErrProposalNotFound, "proposal %s", id)
	}
	proposal := *stored
	if proposal.Status != models.ProposalPending {
		return proposal, errors.Wrapf(ErrNotPending, "proposal %s is %s", id, proposal.Status)
	}
	if !approve {
		proposal.Status = models.ProposalRejected
		proposal.DecidedAt = s.now()
		if err := s.ledger.SaveProposal(ctx, proposal); err != nil {
			return proposal, errors.Wrap(err, "save proposal")
		}
		return proposal, nil
	}
	return s.settle(ctx, proposal)
}

// settle applies a proposal and stores how that went: applied, or failed with
// the error. The error is returned too, so the caller hears about it.
func (s *Service) settle(ctx context.Context, proposal models.Proposal) (models.Proposal, error) {
	applyErr := s.apply(ctx, proposal)
	proposal.DecidedAt = s.now()
	proposal.Status = models.ProposalApplied
	if applyErr != nil {
		proposal.Status = models.ProposalFailed
		proposal.Error = cleanText(applyErr.Error(), models.AgentMaxReasonRunes)
	}
	if err := s.ledger.SaveProposal(ctx, proposal); err != nil {
		return proposal, errors.Join(applyErr, errors.Wrap(err, "save proposal"))
	}
	if applyErr != nil {
		return proposal, errors.Wrapf(applyErr, "%s", proposal.Kind)
	}
	return proposal, nil
}

// apply carries a proposal out through the message service. It stops at the
// first message that fails; the error names it.
func (s *Service) apply(ctx context.Context, proposal models.Proposal) error {
	if proposal.Kind == models.ProposalSend {
		return s.applySend(ctx, proposal)
	}
	for _, id := range proposal.MessageIDs {
		if err := s.applyOne(ctx, proposal, id); err != nil {
			return errors.Wrapf(err, "message %s", id)
		}
	}
	return nil
}

func (s *Service) applyOne(ctx context.Context, proposal models.Proposal, id string) error {
	var err error
	switch proposal.Kind {
	case models.ProposalArchive:
		_, err = s.messages.ArchiveMessage(ctx, id)
	case models.ProposalLabel:
		_, err = s.messages.AddLabel(ctx, id, proposal.Label)
	case models.ProposalSnooze:
		// A snooze approved after its time would hide the message until the
		// next wake-up and then bring it back unread — and be reported as
		// applied although it did nothing the agent meant.
		if !proposal.Until.After(s.now()) {
			return invalid("the snooze time %s has passed", proposal.Until.Format(time.RFC3339))
		}
		_, err = s.messages.Snooze(ctx, id, proposal.Until)
	case models.ProposalMarkRead:
		_, err = s.messages.MarkAsRead(ctx, id)
	case models.ProposalUnsubscribe:
		err = s.applyUnsubscribe(ctx, proposal, id)
	case models.ProposalSend:
		err = invalid("a send is applied as a whole")
	default:
		err = invalid("unknown proposal kind %q", proposal.Kind)
	}
	return err
}

// applyUnsubscribe carries out an approved unsubscribe only while it still does
// what the human approved: the target is resolved again from the message and
// must give the very summary that was shown. A mail unsubscribe must still pass
// the recipient allowlist, and leaves from the account's own address.
func (s *Service) applyUnsubscribe(ctx context.Context, proposal models.Proposal, id string) error {
	msg, err := s.messages.GetMessage(ctx, id)
	if err != nil || msg == nil {
		return coreerrors.MessageNotFound(id)
	}
	plan, err := planUnsubscribe(msg)
	if err != nil {
		return err
	}
	summary, err := unsubscribeSummary(msg, plan)
	if err != nil {
		return err
	}
	if summary != proposal.Summary {
		return invalid("the list's unsubscribe target is not the one that was shown for approval; nothing was sent")
	}
	if plan.method == models.UnsubscribeMail && len(s.policy.AllowedRecipients) > 0 && !s.recipientAllowed(plan.mailto.Address) {
		return denied("unsubscribe address %s is not on the allowed list", clip(plan.mailto.Address))
	}
	result, err := s.messages.Unsubscribe(ctx, id, s.senderAddress(msg.AccountID))
	if err != nil {
		return errors.Wrap(err, "unsubscribe")
	}
	if result.Method == models.UnsubscribeWeb {
		// Nothing was done: the list only offers a page for the user to open.
		return errors.Errorf("the list only offers a web page to unsubscribe: %s", result.Target)
	}
	return nil
}

// applySend queues an approved draft in the outbox, which sends it. The draft
// is checked again first: it must still be an agent draft in scope, and every
// recipient must still pass the allowlist, whatever happened since the request.
func (s *Service) applySend(ctx context.Context, proposal models.Proposal) error {
	if len(proposal.MessageIDs) != 1 {
		return invalid("a send proposal names exactly one draft")
	}
	draft, err := s.fetchAgentDraft(ctx, proposal.MessageIDs[0])
	if err != nil {
		return err
	}
	if _, err := s.checkRecipients(draft); err != nil {
		return err
	}
	if _, err := s.messages.QueueMessage(ctx, draft.ID, s.now()); err != nil {
		return errors.Wrap(err, "queue draft")
	}
	return nil
}

// organizeSummary says in words what an organize proposal does, for the human
// who approves it. Subjects are quoted as the agent saw them: neutralized and
// redacted, on one line.
func (s *Service) organizeSummary(proposal models.Proposal, messages []*models.Message) string {
	count := countOf(len(messages), "message", "messages")
	var head string
	switch proposal.Kind {
	case models.ProposalArchive:
		head = "Archive " + count
	case models.ProposalLabel:
		head = "Label " + count + " " + strconv.Quote(proposal.Label)
	case models.ProposalSnooze:
		head = "Snooze " + count + " until " + proposal.Until.Format("2006-01-02 15:04 MST")
	case models.ProposalMarkRead:
		head = "Mark " + count + " read"
	case models.ProposalUnsubscribe:
		// Described by unsubscribeSummary, which names the target.
		head = "Unsubscribe from " + countOf(len(messages), "list", "lists")
	case models.ProposalSend:
		head = "Send " + count
	default:
		head = string(proposal.Kind) + " " + count
	}
	subjects := make([]string, 0, len(messages))
	for _, msg := range messages {
		subject, _ := truncateRunes(s.sanitizeHeader(msg.Subject).text, summarySubjectRunes)
		subjects = append(subjects, strconv.Quote(subject))
	}
	return cleanText(head+": "+listSome(subjects, summaryItems), maxSummaryRunes)
}

// sendSummary names what would be sent and to whom.
func (s *Service) sendSummary(draft *models.Message, recipients []string) string {
	subject, _ := truncateRunes(s.sanitizeHeader(draft.Subject).text, summarySubjectRunes)
	return cleanText("Send "+strconv.Quote(subject)+" to "+listSome(recipients, summaryRecipients), maxSummaryRunes)
}

func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

func listSome(items []string, limit int) string {
	if len(items) <= limit {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:limit], ", ") + fmt.Sprintf(" and %d more", len(items)-limit)
}
