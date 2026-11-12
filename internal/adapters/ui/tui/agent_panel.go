package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

// The agent panel is where a human reviews what an AI agent asked for. An
// agent reads mail, and mail is attacker-controlled, so everything an agent
// wrote — the summary, the reason, even its own name — is shown as untrusted
// text: sanitized for the terminal and never trusted to describe the action.
// The panel therefore shows what the action really touches (the messages an
// organize proposal names, the draft a send proposal would put on the wire)
// next to what the agent says about it.

const (
	// agentQueryTimeout bounds loading proposals and the messages they name.
	agentQueryTimeout = 15 * time.Second
	// agentDecideTimeout bounds applying a decision; an approved send may go
	// out over SMTP inside it.
	agentDecideTimeout = flushTimeout
	// agentTargetPreview is how many of an organize proposal's messages the
	// panel names before summarizing the rest.
	agentTargetPreview = 3
	// agentUnsubscribeLines bounds how many lines one part of an unsubscribe
	// target (a URL, an address, a subject, a body) may take; a longer one
	// cannot be reviewed here and blocks approval.
	agentUnsubscribeLines = 4
	// defaultUnsubscribeBody is what is sent when a list's mailto names no
	// body (see the message service).
	defaultUnsubscribeBody = "unsubscribe"
	// unsubscribeByMail describes a mail unsubscribe until the account's
	// address is known.
	unsubscribeByMail = "a mail from your account"
)

// agentPanelState is everything the proposal review needs. It lives in one
// struct so the rest of the model only carries a single field for it.
type agentPanelState struct {
	active    bool
	cursor    int
	proposals []models.Proposal
	details   map[string]proposalDetail
	loading   bool
	loadErr   string
	// deciding is the proposal whose decision is in flight; a second y or n
	// waits for it, so one keypress never becomes two decisions.
	deciding string
	// pending is the number of proposals waiting, for the footer hint.
	pending int
	// generation invalidates answers to queries started before the latest
	// load or decision, so a slow, stale answer never overwrites a newer one.
	generation int
	// bodyOffset is the first body row shown for the selected send; the body
	// scrolls when it is longer than the room it has.
	bodyOffset int
	// bodySeen records, per draft and width (bodyWindow.key), how many body
	// rows from the top have been on screen. A send is approved only once
	// every row has: the human approves the mail they read, all of it.
	bodySeen map[string]int
}

// proposalDetail is what a proposal really acts on, loaded from the mailbox
// rather than taken from the agent's description of it.
type proposalDetail struct {
	// A send proposal: the draft exactly as it would leave.
	accountID   string
	from        string
	to          []string
	cc          []string
	bcc         []string
	subject     string
	attachments []string
	// body is the text part exactly as it is sent, line by line — never a
	// rendering of it, which could hide what the recipient gets.
	body []string
	// fingerprint identifies the reviewed draft, so an approval can tell
	// whether it changed between being shown and being sent.
	fingerprint string

	// Any other proposal: the messages it would touch.
	targets []string
	// An unsubscribe: where approving it sends a request or a mail.
	unsubscribe []detailField

	// incomplete means the panel cannot show everything the decision rests
	// on (an HTML part, several lists): approving here is refused.
	incomplete bool

	warnings []string
	err      string
}

// detailField is one labelled value of a proposal's detail; warn marks what
// deserves a second look.
type detailField struct {
	label string
	value string
	warn  bool
}

type agentCountMsg struct {
	generation int
	count      int
	err        error
}

type agentProposalsLoadedMsg struct {
	generation int
	proposals  []models.Proposal
	details    map[string]proposalDetail
	err        error
}

type agentDecidedMsg struct {
	id       string
	kind     models.ProposalKind
	summary  string
	approve  bool
	proposal models.Proposal
	// changed reports that a send's draft no longer matches what was shown;
	// nothing was decided.
	changed bool
	err     error
}

// updateAgent handles the agent panel's keys and every agent message before
// any other dispatch, so no other modal or prompt can swallow a decision's
// outcome and leave the panel waiting for it.
func (m Model) updateAgent(msg tea.Msg) (Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case agentCountMsg:
		if msg.err == nil && msg.generation == m.agentPanel.generation {
			m.agentPanel.pending = msg.count
		}
		return m, nil, true
	case agentProposalsLoadedMsg:
		return m.handleAgentProposalsLoaded(msg), nil, true
	case agentDecidedMsg:
		next, cmd := m.handleAgentDecided(msg)
		return next, cmd, true
	case tea.KeyMsg:
		if m.agentPanel.active {
			next, cmd := m.updateAgentPanel(msg)
			return next, cmd, true
		}
	}
	return m, nil, false
}

// openAgentPanel shows the pending proposals. The list starts empty and fills
// when the load lands, so nothing stale can be approved while it loads.
func (m Model) openAgentPanel() (Model, tea.Cmd) {
	if m.agent == nil {
		m.setStatus("No AI agent is set up — see the agent section of the config")
		return m, nil
	}
	m.agentPanel.active = true
	m.agentPanel.cursor = 0
	m.agentPanel.bodyOffset = 0
	m.agentPanel.proposals = nil
	m.agentPanel.details = nil
	m.agentPanel.loadErr = ""
	return m, m.loadAgentProposalsCmd()
}

func (m Model) updateAgentPanel(msg tea.KeyMsg) (Model, tea.Cmd) {
	switch {
	case keyMatches(msg, m.keys.Esc), isSingleRune(msg, 'q'), keyMatches(msg, m.keys.Agent):
		m.agentPanel.active = false
	case msg.Type == tea.KeyDown, isSingleRune(msg, 'j'):
		m.agentPanel.cursor = max(min(m.agentPanel.cursor+1, len(m.agentPanel.proposals)-1), 0)
		m.agentPanel.bodyOffset = 0
	case msg.Type == tea.KeyUp, isSingleRune(msg, 'k'):
		m.agentPanel.cursor = max(m.agentPanel.cursor-1, 0)
		m.agentPanel.bodyOffset = 0
	case msg.Type == tea.KeySpace, isSingleRune(msg, ' '), msg.Type == tea.KeyPgDown:
		return m.scrollAgentBody(true), nil
	case isSingleRune(msg, 'b'), msg.Type == tea.KeyPgUp:
		return m.scrollAgentBody(false), nil
	case isSingleRune(msg, 'y'):
		return m.decideSelectedProposal(true)
	case isSingleRune(msg, 'n'):
		return m.decideSelectedProposal(false)
	}
	// Every other key stays in the panel: a d or a meant for the list must
	// not act on the message behind it.
	return m, nil
}

func (m Model) selectedProposal() (models.Proposal, bool) {
	cursor := m.agentPanel.cursor
	if cursor < 0 || cursor >= len(m.agentPanel.proposals) {
		return models.Proposal{}, false
	}
	return m.agentPanel.proposals[cursor], true
}

// decideSelectedProposal approves or rejects the proposal under the cursor.
// A send is approved only when its whole envelope is on screen and every line
// of its body has been, and its draft is re-read first and refused if it no
// longer matches what the panel showed: the human approves the mail they saw.
// An unsubscribe is approved only when its whole target is on screen.
func (m Model) decideSelectedProposal(approve bool) (Model, tea.Cmd) {
	proposal, ok := m.selectedProposal()
	if !ok || m.agent == nil {
		return m, nil
	}
	if m.agentPanel.deciding != "" {
		m.setStatus("Still applying the last decision…")
		return m, nil
	}
	expected := ""
	if approve {
		var refusal string
		expected, refusal = m.approvalRefusal(proposal)
		if refusal != "" {
			m.setError(refusal)
			return m, nil
		}
	}

	m.agentPanel.deciding = proposal.ID
	if approve {
		m.setStatus("Approving " + proposalLabel(proposal.Kind, proposal.Summary) + "…")
	} else {
		m.setStatus("Rejecting " + proposalLabel(proposal.Kind, proposal.Summary) + "…")
	}
	agent, service := m.agent, m.service
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), agentDecideTimeout)
		defer cancel()
		result := agentDecidedMsg{id: proposal.ID, kind: proposal.Kind, summary: proposal.Summary, approve: approve}
		if expected != "" {
			current := loadProposalDetail(ctx, service, proposal)
			if current.err != "" || current.fingerprint != expected {
				result.changed = true
				return result
			}
		}
		result.proposal, result.err = agent.Decide(ctx, proposal.ID, approve)
		return result
	}
}

// approvalRefusal says why the selected proposal cannot be approved from the
// panel as it is on screen ("" when it can), and for a send the fingerprint
// of the draft that was shown.
func (m Model) approvalRefusal(proposal models.Proposal) (string, string) {
	switch proposal.Kind {
	case models.ProposalSend:
		detail, found := m.agentPanel.details[proposal.ID]
		if !found || detail.err != "" || detail.fingerprint == "" {
			return "", "Cannot approve: the draft could not be shown — n rejects it"
		}
		if detail.incomplete {
			return "", "Cannot approve here: the draft has a part the panel cannot show — review and send it from Drafts"
		}
		_, view := m.agentPanelLayout()
		if view.clipped {
			return "", "Cannot approve: the whole draft does not fit — enlarge the terminal, or send it from Drafts"
		}
		if m.bodySeenThrough(view.body) < view.body.total {
			return "", "Cannot approve: part of the body has not been shown yet — space scrolls through it"
		}
		return detail.fingerprint, ""
	case models.ProposalUnsubscribe:
		detail, found := m.agentPanel.details[proposal.ID]
		if !found || detail.err != "" {
			return "", "Cannot approve: the list could not be shown — n rejects it"
		}
		if _, view := m.agentPanelLayout(); view.clipped || detail.incomplete {
			return "", "Cannot approve: the whole unsubscribe target does not fit — enlarge the terminal, or n rejects it"
		}
	case models.ProposalArchive, models.ProposalLabel, models.ProposalSnooze, models.ProposalMarkRead:
	}
	return "", ""
}

// scrollAgentBody moves a send's body a window down or up. The window on
// screen before the move has been seen; moving down continues right after it,
// so no row is skipped on the way to the end.
func (m Model) scrollAgentBody(down bool) Model {
	_, view := m.agentPanelLayout()
	window := view.body
	if window.total == 0 || window.height == 0 {
		return m
	}
	seen := maps.Clone(m.agentPanel.bodySeen)
	if seen == nil {
		seen = map[string]int{}
	}
	seen[window.key] = m.bodySeenThrough(window)
	m.agentPanel.bodySeen = seen
	if down {
		m.agentPanel.bodyOffset = min(window.offset+window.height, window.total-window.height)
	} else {
		m.agentPanel.bodyOffset = max(window.offset-window.height, 0)
	}
	return m
}

// bodySeenThrough is how many body rows, from the top, have been on screen
// for this draft at this width: what was recorded, extended by the window on
// screen now when it carries on from there.
func (m Model) bodySeenThrough(window bodyWindow) int {
	seen := m.agentPanel.bodySeen[window.key]
	if window.offset <= seen {
		seen = max(seen, window.offset+window.height)
	}
	return seen
}

func (m Model) handleAgentDecided(msg agentDecidedMsg) (Model, tea.Cmd) {
	if m.agentPanel.deciding == msg.id {
		m.agentPanel.deciding = ""
	}
	what := proposalLabel(msg.kind, msg.summary)
	switch {
	case msg.changed:
		m.setError("Not sent: the draft changed after it was shown — review it again")
	case msg.approve && msg.proposal.Status == models.ProposalFailed:
		// The service stores a failed apply and reports its error too: the
		// proposal is decided, so it leaves the list.
		m.removeProposal(msg.id)
		reason := msg.proposal.Error
		if reason == "" && msg.err != nil {
			reason = msg.err.Error()
		}
		m.setError("Approved, but it failed: " + statusText(reason))
	case msg.err != nil && msg.approve:
		m.setError("Could not approve " + what + ": " + statusText(msg.err.Error()))
	case msg.err != nil:
		m.setError("Could not reject " + what + ": " + statusText(msg.err.Error()))
	case msg.approve:
		m.removeProposal(msg.id)
		m.setStatus("Approved: " + what)
	default:
		m.removeProposal(msg.id)
		m.setStatus("Rejected: " + what)
	}

	cmds := []tea.Cmd{m.loadAgentProposalsCmd()}
	// An approval may have moved, labelled or sent mail — even one that
	// reported an error may have got part of the way — so the list catches up.
	if msg.approve && !msg.changed {
		m.prepareFreshMessageFetch()
		refetch := m.fetchMessages()
		if id := m.currentMessageID(); id != "" {
			refetch = m.fetchMessagesForID(id)
		}
		cmds = append(cmds, refetch, m.fetchMailboxCountsCmd())
	}
	return m, tea.Batch(cmds...)
}

func (m *Model) removeProposal(id string) {
	kept := m.agentPanel.proposals[:0:0]
	for _, proposal := range m.agentPanel.proposals {
		if proposal.ID != id {
			kept = append(kept, proposal)
		}
	}
	m.agentPanel.proposals = kept
	delete(m.agentPanel.details, id)
	m.agentPanel.pending = len(kept)
	m.agentPanel.cursor = clampInt(m.agentPanel.cursor, 0, max(len(kept)-1, 0))
}

// loadAgentProposalsCmd loads the pending proposals and what each one really
// touches, off the UI thread. It starts a new generation, so any older query
// still in flight is ignored when it lands.
func (m *Model) loadAgentProposalsCmd() tea.Cmd {
	if m.agent == nil {
		return nil
	}
	m.agentPanel.generation++
	m.agentPanel.loading = true
	generation := m.agentPanel.generation
	agent, service := m.agent, m.service
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), agentQueryTimeout)
		defer cancel()
		all, err := agent.Proposals(ctx, models.ProposalPending)
		if err != nil {
			return agentProposalsLoadedMsg{generation: generation, err: err}
		}
		pending := pendingOnly(all)
		details := make(map[string]proposalDetail, len(pending))
		for _, proposal := range pending {
			details[proposal.ID] = loadProposalDetail(ctx, service, proposal)
		}
		return agentProposalsLoadedMsg{generation: generation, proposals: pending, details: details}
	}
}

// agentCountCmd refreshes the pending count for the footer hint. It runs on
// the maintenance tick and costs one ledger query.
func (m Model) agentCountCmd() tea.Cmd {
	if m.agent == nil {
		return nil
	}
	generation := m.agentPanel.generation
	agent := m.agent
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), agentQueryTimeout)
		defer cancel()
		all, err := agent.Proposals(ctx, models.ProposalPending)
		return agentCountMsg{generation: generation, count: len(pendingOnly(all)), err: err}
	}
}

func (m Model) handleAgentProposalsLoaded(msg agentProposalsLoadedMsg) Model {
	if msg.generation != m.agentPanel.generation {
		return m
	}
	m.agentPanel.loading = false
	if msg.err != nil {
		m.agentPanel.loadErr = statusText(msg.err.Error())
		return m
	}
	// Keep the cursor on the proposal it was on: a refresh that reorders the
	// list must not slide a different proposal under a pending keypress.
	selectedID := ""
	if selected, ok := m.selectedProposal(); ok {
		selectedID = selected.ID
	}
	m.agentPanel.loadErr = ""
	m.agentPanel.proposals = msg.proposals
	m.agentPanel.details = msg.details
	m.agentPanel.pending = len(msg.proposals)
	m.agentPanel.cursor = clampInt(m.agentPanel.cursor, 0, max(len(msg.proposals)-1, 0))
	for i, proposal := range msg.proposals {
		if proposal.ID == selectedID {
			m.agentPanel.cursor = i
			break
		}
	}
	return m
}

// pendingOnly keeps the proposals that still wait for a human, whatever the
// ledger returned.
func pendingOnly(proposals []models.Proposal) []models.Proposal {
	pending := make([]models.Proposal, 0, len(proposals))
	for _, proposal := range proposals {
		if proposal.Status == models.ProposalPending && proposal.ID != "" {
			pending = append(pending, proposal)
		}
	}
	return pending
}

// loadProposalDetail reads what a proposal acts on from the mailbox.
func loadProposalDetail(ctx context.Context, service ports.MessageService, proposal models.Proposal) proposalDetail {
	if service == nil {
		return proposalDetail{err: "the mailbox is not available"}
	}
	if proposal.Kind == models.ProposalSend {
		return loadSendDetail(ctx, service, proposal)
	}
	if proposal.Kind == models.ProposalUnsubscribe {
		return loadUnsubscribeDetail(ctx, service, proposal)
	}
	var detail proposalDetail
	for i, id := range proposal.MessageIDs {
		if i == agentTargetPreview {
			detail.targets = append(detail.targets, fmt.Sprintf("… and %d more", len(proposal.MessageIDs)-agentTargetPreview))
			break
		}
		msg, err := service.GetMessage(ctx, id)
		if err != nil || msg == nil || msg.ID == "" {
			detail.targets = append(detail.targets, "(!) a message that is no longer in the mailbox")
			continue
		}
		detail.targets = append(detail.targets, senderName(msg.From)+" — "+msg.Subject)
	}
	if len(proposal.MessageIDs) == 0 {
		detail.warnings = append(detail.warnings, "(!) the proposal names no message")
	}
	return detail
}

// loadUnsubscribeDetail reads where an unsubscribe would go from the message
// itself. The List-Unsubscribe header is written by whoever sent the message:
// approving can mean a mail from the user's account to any address, with any
// subject and body, or a request to any URL — so all of it is shown.
func loadUnsubscribeDetail(ctx context.Context, service ports.MessageService, proposal models.Proposal) proposalDetail {
	if len(proposal.MessageIDs) == 0 {
		return proposalDetail{err: "the proposal names no message"}
	}
	msg, err := service.GetMessage(ctx, proposal.MessageIDs[0])
	if err != nil || msg == nil || msg.ID == "" {
		return proposalDetail{err: "the message could not be found"}
	}
	detail := proposalDetail{accountID: msg.AccountID, targets: []string{senderName(msg.From) + " — " + msg.Subject}}
	if len(proposal.MessageIDs) > 1 {
		detail.incomplete = true
		detail.warnings = append(detail.warnings, fmt.Sprintf("(!) names %d lists; only the first is shown", len(proposal.MessageIDs)))
	}
	target := msg.Meta.Unsubscribe
	switch target.Method() {
	case models.UnsubscribeOneClick:
		detail.unsubscribe = []detailField{
			{label: "Via:", value: "a one-click request (HTTPS POST)"},
			{label: "URL:", value: target.HTTPS, warn: true},
		}
	case models.UnsubscribeMail:
		mailto, ok := target.MailtoTarget()
		if !ok {
			detail.incomplete = true
			detail.warnings = append(detail.warnings, "(!) the list's unsubscribe address is not usable")
			break
		}
		body := strings.TrimSpace(mailto.Body)
		if body == "" {
			body = defaultUnsubscribeBody
		}
		// Quoted, so a line break or an invisible character in what the list
		// chose shows as an escape instead of hiding.
		detail.unsubscribe = []detailField{
			{label: "Via:", value: unsubscribeByMail},
			{label: "To:", value: strconv.Quote(mailto.Address), warn: true},
			{label: "Subject:", value: strconv.Quote(mailto.Subject)},
			{label: "Body:", value: strconv.Quote(body)},
		}
	case models.UnsubscribeWeb:
		detail.warnings = append(detail.warnings, "(!) the list only offers a web page; approving does nothing")
	case models.UnsubscribeNone:
		detail.warnings = append(detail.warnings, "(!) the message offers no way to unsubscribe")
	}
	return detail
}

func loadSendDetail(ctx context.Context, service ports.MessageService, proposal models.Proposal) proposalDetail {
	if len(proposal.MessageIDs) == 0 {
		return proposalDetail{err: "the proposal names no draft"}
	}
	draft, err := service.GetMessage(ctx, proposal.MessageIDs[0])
	if err != nil || draft == nil || draft.ID == "" {
		return proposalDetail{err: "the draft could not be found"}
	}
	detail := proposalDetail{
		accountID:   draft.AccountID,
		from:        draft.From,
		to:          append([]string(nil), draft.To...),
		cc:          append([]string(nil), draft.Cc...),
		bcc:         append([]string(nil), draft.Bcc...),
		subject:     draft.Subject,
		body:        draftBodyLines(draft.Body),
		fingerprint: draftFingerprint(draft),
	}
	if strings.TrimSpace(draft.HTML) != "" {
		// An HTML part is sent too, and a rendering of it would drop what its
		// markup hides: it cannot be reviewed here.
		detail.incomplete = true
		detail.warnings = append(detail.warnings, "(!) the draft has an HTML part the panel cannot show")
	}
	for _, att := range draft.Attachments {
		if att != nil && !att.Inline {
			detail.attachments = append(detail.attachments, att.Filename)
		}
	}
	if !draft.IsDraft {
		detail.warnings = append(detail.warnings, "(!) this is not a draft")
	}
	if !models.HasLabel(draft.Labels, models.AgentDraftLabel) {
		detail.warnings = append(detail.warnings, "(!) not marked as written by an agent")
	}
	if len(proposal.MessageIDs) > 1 {
		detail.warnings = append(detail.warnings, fmt.Sprintf("(!) names %d messages; only the first is shown", len(proposal.MessageIDs)))
	}
	if len(detail.to)+len(detail.cc)+len(detail.bcc) == 0 {
		detail.warnings = append(detail.warnings, "(!) the draft has no recipients")
	}
	return detail
}

// draftFingerprint identifies everything about a draft that decides where it
// goes and what it says.
func draftFingerprint(draft *models.Message) string {
	hash := sha256.New()
	write := func(parts ...string) {
		for _, part := range parts {
			hash.Write([]byte(part))
			hash.Write([]byte{0})
		}
		hash.Write([]byte{1})
	}
	write(draft.ID, draft.AccountID, draft.From, draft.Subject, draft.Body, draft.HTML)
	write(draft.To...)
	write(draft.Cc...)
	write(draft.Bcc...)
	for _, att := range draft.Attachments {
		if att == nil {
			continue
		}
		sum := sha256.Sum256(att.Data)
		write(att.Filename, att.MimeType, strconv.FormatInt(att.Size, 10), hex.EncodeToString(sum[:]))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// draftBodyLines is a draft's text part as it is sent, line by line and safe
// for the terminal. It is not rendered: a body that looks like HTML goes out
// as that text, tags, hidden parts and all, so that is what is shown. Runs of
// blank lines are folded into one and the ends trimmed — they carry no words.
func draftBodyLines(body string) []string {
	var lines []string
	blank := false
	for line := range strings.SplitSeq(sanitizeWidthText(body, true), "\n") {
		line = strings.TrimRight(line, " ")
		if strings.TrimSpace(line) == "" {
			blank = len(lines) > 0
			continue
		}
		if blank {
			lines = append(lines, "")
			blank = false
		}
		lines = append(lines, line)
	}
	return lines
}

// proposalKindLabel names a proposal kind for people.
func proposalKindLabel(kind models.ProposalKind) string {
	switch kind {
	case models.ProposalArchive:
		return "archive"
	case models.ProposalLabel:
		return "label"
	case models.ProposalSnooze:
		return "snooze"
	case models.ProposalMarkRead:
		return "mark read"
	case models.ProposalUnsubscribe:
		return "unsubscribe"
	case models.ProposalSend:
		return "send"
	}
	return sanitizeCellText(string(kind))
}

// proposalLabel is a short, safe name for a proposal in the status line.
func proposalLabel(kind models.ProposalKind, summary string) string {
	label := proposalKindLabel(kind)
	if summary = strings.TrimSpace(sanitizeCellText(summary)); summary != "" {
		label += " — " + truncateText(summary, 48)
	}
	return label
}

// statusText makes an error or agent-supplied string safe for the one-line
// status bar.
func statusText(text string) string {
	return truncateText(strings.TrimSpace(text), 120)
}

// proposalAge says how long ago an agent asked.
func proposalAge(created, now time.Time) string {
	if created.IsZero() {
		return ""
	}
	age := now.Sub(created)
	switch {
	case age < time.Minute:
		return "just now"
	case age < time.Hour:
		return strconv.Itoa(int(age.Minutes())) + "m ago"
	case age < 24*time.Hour:
		return strconv.Itoa(int(age.Hours())) + "h ago"
	default:
		return strconv.Itoa(int(age.Hours()/24)) + "d ago"
	}
}

// agentPanelBox is the modal's geometry: its inner row width and how the
// text inside is indented and bounded.
type agentPanelBox struct {
	row    lipgloss.Style
	margin string
	inner  int
}

func (m Model) agentPanelBox() agentPanelBox {
	boxWidth := min(clampInt(m.width-8, 44, 100), max(m.width, 24))
	contentWidth := max(boxWidth-2, 22)
	return agentPanelBox{
		row:    lipgloss.NewStyle().Background(m.styles.Palette.Surface).Width(contentWidth),
		margin: "  ",
		inner:  contentWidth - 4,
	}
}

func (b agentPanelBox) line(style lipgloss.Style, text string) string {
	return style.Render(b.margin + truncateText(text, b.inner))
}

// renderAgentPanel draws the proposal list as a centered modal. Like the
// other modals every row is a single style over plain text at the full width,
// so the Surface background has no gaps.
func (m Model) renderAgentPanel() string {
	rows, _ := m.agentPanelLayout()
	p := m.styles.Palette
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(p.Primary).
		BorderBackground(p.Surface).
		Render(lipgloss.JoinVertical(lipgloss.Left, rows...))
}

// agentPanelView is what the laid-out panel shows of the selected proposal:
// whether an essential row was cut, and which rows of a send's body are on
// screen.
type agentPanelView struct {
	clipped bool
	body    bodyWindow
}

// bodyWindow is the part of a send's body on screen: rows [offset,
// offset+height) of total, for the draft and width key names.
type bodyWindow struct {
	key    string
	offset int
	height int
	total  int
}

// agentPanelLayout lays the panel out to fit the terminal, leaving the header
// and the status line visible. The rows that say what a proposal really does
// win over the list and over the agent's own words, and a send's body comes
// next: it is shown whole when it fits, else through a window that scrolls.
// The view reports what did not fit, so nothing is approved half-seen.
func (m Model) agentPanelLayout() ([]string, agentPanelView) {
	p := m.styles.Palette
	box := m.agentPanelBox()
	blank := box.row.Render("")
	proposals := m.agentPanel.proposals

	title := "Agent proposals"
	if !m.agentPanel.loading || len(proposals) > 0 {
		title += " (" + strconv.Itoa(len(proposals)) + ")"
	}
	top := []string{
		blank,
		box.line(box.row.Foreground(p.Highlight).Bold(true), title),
		box.line(box.row.Foreground(p.SubText), "Nothing an agent asks for happens until you approve it."),
		blank,
	}
	help := "y approve · n reject · j/k move · esc close"
	selected, hasSelection := m.selectedProposal()
	isSend := hasSelection && selected.Kind == models.ProposalSend
	if isSend {
		help = "y approve and send · n reject · space/b scroll · j/k move · esc close"
	}
	bottom := []string{blank, box.line(box.row.Foreground(p.SubText), help), blank}

	detail := m.agentProposalDetail(box)
	essential, extra := detail.essential, detail.extra
	view := agentPanelView{clipped: detail.clipped}
	// Two border rows plus the header and footer lines stay outside the box;
	// one blank separates the list from the details.
	available := m.height - 4 - 2 - len(top) - len(bottom) - 1
	listWant := min(max(len(proposals), 1), 10)
	listFloor := min(listWant, 3)
	if isSend {
		listFloor = 1
	}
	room := available - len(essential)
	if room < 1 {
		view.clipped = true
		essential = essential[:clampInt(available-1, 0, len(essential))]
		room = 1
	}
	var body []string
	if len(detail.body) > 0 {
		body, view.body = m.agentBodyRows(box, detail, room-listFloor)
		view.clipped = view.clipped || view.body.height == 0
		room -= len(body)
	}
	listRows := max(min(listWant, max(room-len(extra), min(listFloor, room))), 1)
	extra = extra[:clampInt(room-listRows, 0, len(extra))]

	rows := append([]string{}, top...)
	switch {
	case m.agentPanel.loadErr != "":
		rows = append(rows, box.line(box.row.Foreground(p.Highlight), "(!) Could not load proposals: "+m.agentPanel.loadErr))
	case len(proposals) == 0 && m.agentPanel.loading:
		rows = append(rows, box.line(box.row.Foreground(p.SubText), "Loading…"))
	case len(proposals) == 0:
		rows = append(rows, box.line(box.row.Foreground(p.SubText), "Nothing is waiting for you."))
	default:
		rows = append(rows, m.agentProposalRows(box, listRows)...)
	}
	if len(essential)+len(extra)+len(body) > 0 {
		rows = append(rows, blank)
		rows = append(rows, essential...)
		rows = append(rows, extra...)
		rows = append(rows, body...)
	}
	rows = append(rows, bottom...)
	return rows, view
}

// agentBodyRows renders the window of a send's body that fits in room rows:
// all of it when it fits, else as many rows as fit less one, which says where
// the window is and how to move it. Too little room shows nothing, and the
// send cannot be approved until the terminal is larger.
func (m Model) agentBodyRows(box agentPanelBox, detail agentDetail, room int) ([]string, bodyWindow) {
	window := bodyWindow{key: detail.bodyKey, total: len(detail.body)}
	switch {
	case window.total <= room:
		window.height = window.total
	case room >= 2:
		window.height = room - 1
		window.offset = clampInt(m.agentPanel.bodyOffset, 0, window.total-window.height)
	default:
		return nil, window
	}
	p := m.styles.Palette
	quiet := box.row.Foreground(p.SubText)
	rows := make([]string, 0, window.height+1)
	for i := window.offset; i < window.offset+window.height; i++ {
		label := ""
		if i == window.offset {
			label = "Body:"
		}
		rows = append(rows, detail.field(quiet, label, detail.body[i]))
	}
	if window.height < window.total {
		where := fmt.Sprintf("lines %d–%d of %d · space shows more, b goes back", window.offset+1, window.offset+window.height, window.total)
		if window.offset+window.height == window.total {
			where = fmt.Sprintf("lines %d–%d of %d · end of the body · b goes back", window.offset+1, window.total, window.total)
		}
		rows = append(rows, detail.field(box.row.Foreground(p.Highlight), "", where))
	}
	return rows, window
}

// agentProposalRows renders the visible window of the list, one line per
// proposal: kind, summary, and on the right who asked and when.
func (m Model) agentProposalRows(box agentPanelBox, visible int) []string {
	p := m.styles.Palette
	proposals := m.agentPanel.proposals
	now := time.Now()
	first := clampInt(m.agentPanel.cursor-visible/2, 0, max(len(proposals)-visible, 0))
	kindWidth := len("unsubscribe")
	rightWidth := max(box.inner/3, 12)
	rows := make([]string, 0, visible)
	for i := first; i < first+visible && i < len(proposals); i++ {
		proposal := proposals[i]
		lead := "  "
		style := box.row.Foreground(p.Text)
		if i == m.agentPanel.cursor {
			lead = "› "
			style = box.row.Foreground(p.Highlight).Bold(true)
		}
		agentName := strings.TrimSpace(sanitizeCellText(proposal.Agent))
		if agentName == "" {
			agentName = "agent"
		}
		// The age is the part that is always true; the agent's name gives way.
		right := truncateText(agentName, rightWidth)
		if age := proposalAge(proposal.CreatedAt, now); age != "" {
			right = truncateText(agentName, max(rightWidth-lipgloss.Width(age)-3, 4)) + " · " + age
		}
		kind := truncateText(proposalKindLabel(proposal.Kind), kindWidth)
		kind += strings.Repeat(" ", max(kindWidth-lipgloss.Width(kind), 0))
		summary := strings.TrimSpace(sanitizeCellText(proposal.Summary))
		if summary == "" {
			summary = fallbackSummary(proposal)
		}
		summaryWidth := max(box.inner-lipgloss.Width(lead)-kindWidth-1-lipgloss.Width(right)-2, 4)
		left := lead + kind + " " + truncateText(summary, summaryWidth)
		gap := max(box.inner-lipgloss.Width(left)-lipgloss.Width(right), 1)
		rows = append(rows, style.Render(box.margin+truncateText(left+strings.Repeat(" ", gap)+right, box.inner)))
	}
	return rows
}

// fallbackSummary describes a proposal the agent gave no summary for.
func fallbackSummary(proposal models.Proposal) string {
	count := len(proposal.MessageIDs)
	noun := "messages"
	if count == 1 {
		noun = "message"
	}
	return fmt.Sprintf("%d %s", count, noun)
}

const (
	// agentDetailLabelWidth aligns the detail values after "Subject: ".
	agentDetailLabelWidth = 9
	// agentAddressLines bounds how many lines one recipient field may take;
	// a longer list cannot be reviewed here and blocks approval.
	agentAddressLines = 4
	// agentReasonLines bounds how much of the agent's reason is shown.
	agentReasonLines = 3
)

// agentDetail is the selected proposal's detail area. essential is what the
// decision rests on — the draft's sender, recipients and subject for a send;
// the target of an unsubscribe; the label, time and messages for the rest —
// and extra is what the agent says about it, shown when there is room. body
// is a send's body wrapped to the panel, shown through a scrolling window;
// bodyKey names the draft and width it was wrapped for. clipped reports that
// an essential field was cut short.
type agentDetail struct {
	essential []string
	extra     []string
	body      []string
	bodyKey   string
	clipped   bool
	field     func(style lipgloss.Style, label, value string) string
}

// agentProposalDetail says what the selected proposal would really do.
func (m Model) agentProposalDetail(box agentPanelBox) agentDetail {
	valueWidth := max(box.inner-agentDetailLabelWidth, 8)
	out := agentDetail{field: func(style lipgloss.Style, label, value string) string {
		padded := label + strings.Repeat(" ", max(agentDetailLabelWidth-lipgloss.Width(label), 0))
		return style.Render(box.margin + padded + truncateText(value, valueWidth))
	}}
	proposal, ok := m.selectedProposal()
	if !ok {
		return out
	}
	p := m.styles.Palette
	plain := box.row.Foreground(p.Text)
	quiet := box.row.Foreground(p.SubText)
	warn := box.row.Foreground(p.Highlight).Bold(true)
	field := out.field
	// wrapped lays a value over up to limit lines, labelled on the first;
	// cut reports that it needed more.
	wrapped := func(style lipgloss.Style, label, value string, limit int) ([]string, bool) {
		parts := strings.Split(wrapToWidth(sanitizeCellText(value), valueWidth), "\n")
		cut := len(parts) > limit
		if cut {
			parts = parts[:limit]
			parts[limit-1] = truncateText(parts[limit-1], max(valueWidth-2, 1)) + " …"
		}
		rows := make([]string, 0, len(parts))
		for i, part := range parts {
			if i > 0 {
				label = ""
			}
			rows = append(rows, field(style, label, part))
		}
		return rows, cut
	}

	if reason := strings.TrimSpace(proposal.Reason); reason != "" {
		out.extra, _ = wrapped(quiet, "Reason:", reason, agentReasonLines)
	}
	switch proposal.Kind {
	case models.ProposalLabel:
		out.essential = append(out.essential, field(plain, "Label:", "+"+sanitizeCellText(proposal.Label)))
	case models.ProposalSnooze:
		if !proposal.Until.IsZero() {
			out.essential = append(out.essential, field(plain, "Until:", humanTime(proposal.Until, time.Now())))
		}
	case models.ProposalArchive, models.ProposalMarkRead, models.ProposalUnsubscribe, models.ProposalSend:
	}

	outward := proposal.Kind == models.ProposalSend || proposal.Kind == models.ProposalUnsubscribe
	detail, found := m.agentPanel.details[proposal.ID]
	switch {
	case !found:
		out.clipped = outward
		return out
	case detail.err != "":
		out.essential = append(out.essential, field(warn, "", "(!) "+detail.err))
		out.clipped = outward
		return out
	}
	for _, warning := range detail.warnings {
		out.essential = append(out.essential, field(warn, "", warning))
	}
	if proposal.Kind != models.ProposalSend {
		for i, target := range detail.targets {
			label := ""
			if i == 0 {
				label = "Affects:"
			}
			out.essential = append(out.essential, field(plain, label, target))
		}
		// Every part of an unsubscribe target is shown whole, wrapped: a
		// part hidden behind an ellipsis is a part nobody approved.
		for _, part := range detail.unsubscribe {
			style := plain
			if part.warn {
				style = warn
			}
			rows, cut := wrapped(style, part.label, m.unsubscribeValue(part, detail.accountID), agentUnsubscribeLines)
			out.essential = append(out.essential, rows...)
			out.clipped = out.clipped || cut
		}
		return out
	}

	from := detail.from
	if strings.TrimSpace(from) == "" {
		from = m.senderForAccount(detail.accountID)
	}
	out.essential = append(out.essential, field(plain, "From:", from))
	// Every address is shown whole, wrapped rather than truncated: a
	// recipient hidden behind an ellipsis is a recipient nobody approved.
	for _, recipients := range []struct {
		label string
		list  []string
		style lipgloss.Style
	}{
		{"To:", detail.to, plain},
		{"Cc:", detail.cc, plain},
		{"Bcc:", detail.bcc, warn},
	} {
		if len(recipients.list) == 0 && recipients.label != "To:" {
			continue
		}
		rows, cut := wrapped(recipients.style, recipients.label, strings.Join(recipients.list, ", "), agentAddressLines)
		out.essential = append(out.essential, rows...)
		out.clipped = out.clipped || cut
	}
	subject, _ := wrapped(plain, "Subject:", detail.subject, 2)
	out.essential = append(out.essential, subject...)
	if len(detail.attachments) > 0 {
		files, cut := wrapped(warn, "Files:", strings.Join(detail.attachments, ", "), 2)
		out.essential = append(out.essential, files...)
		out.clipped = out.clipped || cut
	}
	// The body is wrapped, never truncated: a long line would otherwise hide
	// the rest of itself behind an ellipsis.
	for _, line := range detail.body {
		if line == "" {
			out.body = append(out.body, "")
			continue
		}
		out.body = append(out.body, strings.Split(wrapToWidth(line, valueWidth), "\n")...)
	}
	out.bodyKey = detail.fingerprint + "@" + strconv.Itoa(valueWidth)
	return out
}

// unsubscribeValue is a part of an unsubscribe target as shown, with a mail's
// sender filled in once the account's address is known.
func (m Model) unsubscribeValue(part detailField, accountID string) string {
	if part.value != unsubscribeByMail {
		return part.value
	}
	if from := strings.TrimSpace(m.senderForAccount(accountID)); from != "" {
		return "a mail from " + from
	}
	return part.value
}

// agentHintForms are the footer hint from widest to narrowest.
func agentHintForms(pending int) []string {
	noun := "proposals"
	if pending == 1 {
		noun = "proposal"
	}
	count := strconv.Itoa(pending)
	return []string{
		count + " agent " + noun + " — P reviews",
		count + " " + noun + " · P",
		"P " + count,
	}
}

// footerAgentHint says that an agent is waiting for a decision, in the widest
// form that fits room; when the status bar is idle the narrowest form is
// always shown, since it is no wider than the "Ready" it replaces.
func footerAgentHint(m Model, room int, idle bool) string {
	if m.agent == nil || m.agentPanel.pending <= 0 {
		return ""
	}
	style := lipgloss.NewStyle().
		Bold(true).
		Foreground(m.styles.Palette.Highlight).
		Background(m.styles.Palette.Primary).
		Padding(0, 1)
	forms := agentHintForms(m.agentPanel.pending)
	for _, form := range forms {
		if rendered := style.Render(form); lipgloss.Width(rendered) <= room {
			return rendered
		}
	}
	if idle {
		return style.Render(forms[len(forms)-1])
	}
	return ""
}

// agentDraftRow marks a message an AI agent wrote, so it is never mistaken
// for the user's own words.
func agentDraftRow(msg *models.Message) (metaRow, bool) {
	if !models.HasLabel(msg.Labels, models.AgentDraftLabel) {
		return metaRow{}, false
	}
	value := "written by an AI agent"
	if msg.IsDraft || models.HasLabel(msg.Labels, models.OutboxLabel) {
		value += " — review before sending"
	}
	return metaRow{label: "Agent", value: value, tone: toneWarning}, true
}
