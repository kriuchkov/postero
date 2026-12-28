package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
)

func listMessage(meta models.MessageMeta) *models.Message {
	return &models.Message{
		ID: "list-1", AccountID: "personal", From: "Shop <news@shop.example>", Subject: "Sale",
		Date: time.Now(), Labels: []string{"inbox"}, Meta: meta,
	}
}

func readerWith(service *messageServiceStub) Model {
	m := testModelWithService(service)
	m.width, m.height = 120, 40
	m.state = stateContent
	m.listCursor = 0
	m.syncContentViewport(true)
	return m
}

// runCmd executes a command and feeds its message back, as the runtime does.
func runCmd(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	require.NotNil(t, cmd)
	return updateModel(t, m, cmd())
}

func TestUnsubscribeAsksFirstThenPostsOneClick(t *testing.T) {
	service := &messageServiceStub{
		inbox:       []*models.Message{listMessage(models.MessageMeta{Unsubscribe: &models.Unsubscribe{HTTPS: "https://list.example/u", OneClick: true}})},
		unsubscribe: models.UnsubscribeResult{Method: models.UnsubscribeOneClick, Target: "https://list.example/u"},
	}
	m := readerWith(service)
	assert.Contains(t, ansi.Strip(m.View()), "X unsubscribes (one-click)")

	m = updateModel(t, m, keyRune('X'))
	require.NotNil(t, m.choice)
	prompt := ansi.Strip(m.View())
	assert.Contains(t, prompt, "one-click request to list.example")
	assert.Contains(t, prompt, "No web page is opened")
	assertNoHorizontalOverflow(t, "unsubscribe prompt", m.View(), m.width)

	m = updateModel(t, m, keyRune('d'))
	assert.NotNil(t, m.choice, "other keys do nothing while the prompt is open")
	assert.Empty(t, service.toggleDeleteCalls)

	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	assert.Nil(t, m.choice)
	m = runCmd(t, m, cmd)
	assert.Equal(t, []string{"list-1"}, service.unsubscribeCalls)
	assert.Equal(t, "me@example.com", service.unsubscribeFrom)
	assert.Equal(t, "Unsubscribed via list.example", m.statusMessage)
}

func TestUnsubscribeFromAWebOnlyListOpensTheBrowserOnlyWhenAsked(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{listMessage(models.MessageMeta{Unsubscribe: &models.Unsubscribe{HTTPS: "https://list.example/page"}})}}
	var opened string
	orig := openExternal
	openExternal = func(target string) error { opened = target; return nil }
	t.Cleanup(func() { openExternal = orig })

	m := readerWith(service)
	m = updateModel(t, m, keyRune('X'))
	assert.Contains(t, ansi.Strip(m.View()), "tells the sender this address reads its mail")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Nil(t, m.choice)
	assert.Empty(t, opened)

	m = updateModel(t, m, keyRune('X'))
	_, cmd := updateModelWithCmd(t, m, keyRune('y'))
	require.NotNil(t, cmd)
	cmd()
	assert.Equal(t, "https://list.example/page", opened)
	assert.Empty(t, service.unsubscribeCalls, "Postero itself sends nothing for a web-only list")
}

func TestFailedOneClickOffersTheListsOtherWays(t *testing.T) {
	target := &models.Unsubscribe{HTTPS: "https://list.example/u", Mailto: "mailto:leave@list.example", OneClick: true}
	service := &messageServiceStub{
		inbox:                []*models.Message{listMessage(models.MessageMeta{Unsubscribe: target})},
		unsubscribe:          models.UnsubscribeResult{Method: models.UnsubscribeOneClick, Target: "https://list.example/u"},
		unsubscribeErr:       errors.New("list.example answered 404 Not Found"),
		unsubscribeViaTarget: "leave@list.example",
	}
	var opened string
	orig := openExternal
	openExternal = func(target string) error { opened = target; return nil }
	t.Cleanup(func() { openExternal = orig })

	m := readerWith(service)
	m = updateModel(t, m, keyRune('X'))
	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	m = runCmd(t, m, cmd)

	require.NotNil(t, m.choice, "the failure opens the other ways instead of a dead end")
	screen := ansi.Strip(m.View())
	assert.Contains(t, screen, "The one-click request failed: list.example answered 404 Not Found.")
	assert.Contains(t, screen, "send an unsubscribe mail to leave@list.example from me@example.com")
	assert.Contains(t, screen, "open the page in the browser")
	assert.Contains(t, screen, "tells the sender this address reads its", "the page's cost is said before it is opened")
	assertNoHorizontalOverflow(t, "unsubscribe fallback", m.View(), m.width)
	assert.Equal(t, []models.UnsubscribeMethod{models.UnsubscribeOneClick}, service.unsubscribeVia, "nothing else was sent on its own")
	assert.Empty(t, opened)

	m, cmd = updateModelWithCmd(t, m, keyRune('m'))
	assert.Nil(t, m.choice)
	m = runCmd(t, m, cmd)
	assert.Equal(t, []models.UnsubscribeMethod{models.UnsubscribeOneClick, models.UnsubscribeMail}, service.unsubscribeVia)
	assert.Equal(t, "Unsubscribe mail sent to leave@list.example", m.statusMessage)

	// The page instead of the mail.
	m = updateModel(t, m, keyRune('X'))
	m, cmd = updateModelWithCmd(t, m, keyRune('y'))
	m = runCmd(t, m, cmd)
	require.NotNil(t, m.choice)
	_, cmd = updateModelWithCmd(t, m, keyRune('o'))
	require.NotNil(t, cmd)
	cmd()
	assert.Equal(t, "https://list.example/u", opened)
}

func TestFailedOneClickWithNoOtherWayReportsTheError(t *testing.T) {
	// A list whose only https URL is one-click still has its page to open, so
	// a list without one at all cannot fail a one-click request; the error
	// path is for a message that is gone.
	service := &messageServiceStub{
		unsubscribe:    models.UnsubscribeResult{Method: models.UnsubscribeOneClick},
		unsubscribeErr: errors.New("list.example answered 500 Internal Server Error"),
	}
	m := testModelWithService(service)
	m, _ = m.handleUnsubscribed(unsubscribedMsg{id: "gone", result: service.unsubscribe, err: service.unsubscribeErr})
	assert.Nil(t, m.choice)
	assert.Equal(t, "Unsubscribe failed: list.example answered 500 Internal Server Error", m.statusMessage)
}

func TestSnoozeHidesTheMessageAndUndoBringsItBack(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{listMessage(models.MessageMeta{}), {ID: "other", Subject: "Other", Labels: []string{"inbox"}}}}
	m := readerWith(service)
	m.state = stateList

	m = updateModel(t, m, keyRune('z'))
	require.NotNil(t, m.choice)
	assert.Contains(t, ansi.Strip(m.View()), "Tomorrow morning")
	m, _ = updateModelWithCmd(t, m, keyRune('2'))

	until, ok := service.snoozeCalls["list-1"]
	require.True(t, ok)
	assert.Equal(t, 9, until.Hour())
	assert.True(t, until.After(time.Now()))
	assert.Len(t, m.messages, 1, "the snoozed message leaves the list")
	assert.Contains(t, m.statusMessage, "u undoes")

	m = updateModel(t, m, keyRune('u'))
	assert.Equal(t, "Undo applied", m.statusMessage)
}

func TestSnoozeCommandTakesAnyTime(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{listMessage(models.MessageMeta{})}}
	m := readerWith(service)
	m = updateModel(t, m, keyRune(':'))
	for _, r := range "snooze 3h" {
		m = updateModel(t, m, keyRune(r))
	}
	updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	until := service.snoozeCalls["list-1"]
	assert.WithinDuration(t, time.Now().Add(3*time.Hour), until, time.Minute)
}

func TestAnswerInvitation(t *testing.T) {
	invite := listMessage(models.MessageMeta{Calendar: &models.CalendarEvent{
		Method: "REQUEST", UID: "evt", Summary: "Planning", Organizer: "ivan@example.com",
		Start: time.Date(2026, 9, 25, 10, 0, 0, 0, time.Local),
	}})
	service := &messageServiceStub{inbox: []*models.Message{invite}}
	m := readerWith(service)
	assert.Contains(t, ansi.Strip(m.View()), "event  Planning · Fri 25 Sep 2026 10:00")
	rows := readerMetaRows(invite, time.Now())
	require.NotEmpty(t, rows)
	assert.Equal(t, "Planning · Fri 25 Sep 2026 10:00 · I to answer", rows[len(rows)-1].value)

	m = updateModel(t, m, keyRune('I'))
	assert.Contains(t, ansi.Strip(m.View()), "The answer goes to ivan@example.com from me@example.com")
	m, cmd := updateModelWithCmd(t, m, keyRune('a'))
	m = runCmd(t, m, cmd)
	assert.Equal(t, []models.CalendarResponse{models.CalendarAccept}, service.inviteResponses)
	assert.Equal(t, "Answer sent: accepted", m.statusMessage)
}

func undoConfig(seconds int) *config.Config {
	return &config.Config{
		Accounts: []config.AccountConfig{{Name: "personal", Email: "me@example.com", Signature: "Jane\nPostero"}},
		Compose:  config.ComposeConfig{UndoSendSeconds: seconds},
	}
}

func TestSendWaitsOutTheUndoWindow(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-42"}
	m := testModelWithService(service)
	m.config = undoConfig(10)
	m.enterComposeState(&models.Message{AccountID: "personal", To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 3)

	m, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyCtrlX})
	require.NotNil(t, cmd)
	assert.Equal(t, stateList, m.state)
	assert.Empty(t, service.sendCalls, "nothing is sent yet")
	due, ok := service.queueCalls["draft-42"]
	require.True(t, ok)
	assert.WithinDuration(t, time.Now().Add(10*time.Second), due, 2*time.Second)
	assert.Equal(t, "Sending in 10s — u to undo", m.statusMessage)

	// u within the window brings the draft back.
	m = updateModel(t, m, keyRune('u'))
	assert.Equal(t, []string{"draft-42"}, service.cancelCalls)
	assert.Equal(t, stateCompose, m.state)
	assert.Nil(t, m.pendingSend)
}

func TestSendLeavesWhenTheWindowCloses(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-42", flushReport: models.OutboxReport{Sent: 1}}
	m := testModelWithService(service)
	m.config = undoConfig(10)
	m.enterComposeState(&models.Message{AccountID: "personal", To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 3)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlX})
	token := m.pendingSend.token

	m = updateModel(t, m, outboxDueMsg{token: token - 1})
	assert.NotNil(t, m.pendingSend, "a stale timer is ignored")

	m, cmd := updateModelWithCmd(t, m, outboxDueMsg{token: token})
	assert.Nil(t, m.pendingSend)
	m = runCmd(t, m, cmd)
	assert.Equal(t, 1, service.flushCalls)
	assert.Equal(t, "Message sent", m.statusMessage)
	assert.False(t, m.outboxFlushing)
}

func TestQuittingSendsWhatIsStillWaiting(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-42"}
	m := testModelWithService(service)
	m.config = undoConfig(10)
	m.enterComposeState(&models.Message{AccountID: "personal", To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 3)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlX})
	require.NotNil(t, m.pendingSend)

	m.state = stateList
	m, cmd := updateModelWithCmd(t, m, keyRune('q'))
	require.NotNil(t, cmd)
	assert.Nil(t, m.pendingSend)
	assert.Equal(t, "Sending before quitting…", m.statusMessage)
}

func TestScheduleSendFromTheComposer(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-9"}
	m := composeCommandModel(service)
	m, _ = runComposeCommand(t, m, "send-at tomorrow 8:30")
	at, ok := service.queueCalls["draft-9"]
	require.True(t, ok)
	assert.Equal(t, 8, at.Hour())
	assert.Equal(t, 30, at.Minute())
	assert.Equal(t, stateList, m.state)
	assert.Contains(t, m.statusMessage, "Scheduled to send tomorrow at 08:30")
}

func TestMaintenanceWakesAndFlushesOnATimer(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), flushReport: models.OutboxReport{Sent: 2}}
	m := testModelWithService(service)
	m, cmd := updateModelWithCmd(t, m, maintenanceTickMsg{})
	assert.True(t, m.outboxFlushing)
	m, next := updateModelWithCmd(t, m, cmd())
	assert.Equal(t, 1, service.wakeCalls)
	assert.Equal(t, 1, service.flushCalls)
	assert.Equal(t, "2 scheduled message(s) sent", m.statusMessage)
	assert.False(t, m.outboxFlushing)
	assert.NotNil(t, next, "the next tick is armed")

	// A tick while a pass is still running only re-arms.
	m.outboxFlushing = true
	_, cmd = updateModelWithCmd(t, m, maintenanceTickMsg{})
	require.NotNil(t, cmd)
	assert.Equal(t, 1, service.flushCalls)
}

func TestRecipientCompletion(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), knownAddresses: []string{
		"Anna Petrova <anna@example.com>", "Me <me@example.com>", "Andrew <andrew@example.com>", "Boris <boris@example.com>",
	}}
	m := testModelWithService(service)
	m.width, m.height = 160, 40
	m.enterComposeState(&models.Message{AccountID: "personal", To: []string{}}, 1)
	m = updateModel(t, m, keyRune('i'))
	m = updateModel(t, m, keyRune('a'))
	m = updateModel(t, m, keyRune('n'))

	assert.Equal(t, []string{"Anna Petrova <anna@example.com>", "Andrew <andrew@example.com>"}, m.recipientSuggestions(),
		"the user's own address is never offered")
	assert.Contains(t, ansi.Strip(m.View()), "tab Anna Petrova <anna@example.com>")

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, "Anna Petrova <anna@example.com>, ", m.toInput.Value())
	for _, r := range "petr" {
		m = updateModel(t, m, keyRune(r))
	}
	assert.Empty(t, m.recipientSuggestions(), "an address already on the line is not offered again")
	assert.Equal(t, "Anna Petrova <anna@example.com>", m.activeDraft.To[0])
}

func TestSignatureFollowsTheSendingAccount(t *testing.T) {
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.config = &config.Config{Accounts: []config.AccountConfig{
		{Name: "personal", Email: "me@example.com", Signature: "Jane"},
		{Name: "work", Email: "n@work.example", Signature: "Jane Doe\nACME"},
	}}
	m.accountNames = []string{"personal", "work"}
	m.state = stateList

	m = updateModel(t, m, keyRune('r'))
	body := m.bodyInput.Value()
	sig := strings.Index(body, "-- \nJane")
	quote := strings.Index(body, "wrote:")
	require.True(t, sig > 0 && quote > sig, "the signature sits between the reply and the quote:\n%s", body)

	m.activeDraft.AccountID = "personal"
	m.cycleComposeAccount(1)
	assert.Contains(t, m.bodyInput.Value(), "-- \nJane Doe\nACME")
	assert.Equal(t, 1, strings.Count(m.bodyInput.Value(), "-- \n"))
	assert.False(t, m.hasUnsavedComposeChanges() && m.composeBaseline.Body == "", "a fresh draft with only its signature is not dirty")
}

func TestAttachmentsOpenOnlyWhatIsSafe(t *testing.T) {
	cases := map[string]attachmentKind{
		"notes.txt": attachmentText, "data.csv": attachmentText, "page.html": attachmentHTML,
		"report.pdf": attachmentExternal, "photo.JPG": attachmentExternal,
		"setup.exe": attachmentRefused, "run.command": attachmentRefused, "invoice.pdf.app": attachmentRefused,
		"archive.zip": attachmentRefused, "script.sh": attachmentRefused,
	}
	for name, want := range cases {
		assert.Equalf(t, want, classifyAttachment(&models.Attachment{Filename: name}), name)
	}
	assert.Equal(t, attachmentRefused, classifyAttachment(&models.Attachment{Filename: "", MimeType: "application/x-msdownload"}))
}

func TestTextAttachmentPreviewAndBack(t *testing.T) {
	msg := listMessage(models.MessageMeta{})
	msg.Attachments = []*models.Attachment{
		{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("line one\n**not bold**")},
		{Filename: "logo.png", Inline: true, Data: []byte("PNG")},
		{Filename: "tool.exe", Data: []byte("MZ")},
	}
	service := &messageServiceStub{inbox: []*models.Message{msg}}
	m := readerWith(service)

	m = updateModel(t, m, keyRune('v'))
	require.True(t, m.attachmentPanelActive)
	panel := ansi.Strip(m.View())
	assert.Regexp(t, `FILES +2 `, panel, "images shown in the body are not listed")
	assert.Contains(t, panel, "save only")

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	body := ansi.Strip(m.wrappedBody)
	assert.Contains(t, body, "Attachment notes.txt")
	assert.Contains(t, body, "**not bold**", "attachment text is shown literally")

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Nil(t, m.preview)
	assert.NotContains(t, ansi.Strip(m.wrappedBody), "line one")

	m = updateModel(t, m, keyRune('v'))
	m = updateModel(t, m, keyRune('j'))
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	assert.True(t, m.statusError)
	assert.Contains(t, m.statusMessage, "does not open tool.exe")
}

func TestDecryptShowsPlaintextOnlyWhileReading(t *testing.T) {
	encrypted := listMessage(models.MessageMeta{Crypto: &models.CryptoStatus{Kind: models.CryptoPGP, Encrypted: true}})
	encrypted.Body = "-----BEGIN PGP MESSAGE-----\nhQEM\n-----END PGP MESSAGE-----"
	opened := cloneMessage(encrypted)
	opened.Body = "the secret plan"
	opened.Meta.Crypto = &models.CryptoStatus{Kind: models.CryptoPGP, Encrypted: true, Decrypted: true, Signed: true, SignatureValid: true, Signer: "Ivan"}
	service := &messageServiceStub{inbox: []*models.Message{encrypted, {ID: "other", Subject: "Other", Labels: []string{"inbox"}}}, decrypted: opened}
	m := readerWith(service)
	assert.Contains(t, ansi.Strip(m.View()), "crypto  PGP encrypted — D decrypts")

	m, cmd := updateModelWithCmd(t, m, keyRune('D'))
	m = runCmd(t, m, cmd)
	body := strings.Join(strings.Fields(ansi.Strip(m.wrappedBody)), " ")
	assert.Contains(t, body, "the secret plan")
	assert.Contains(t, body, "not stored")
	assert.Contains(t, body, "Signed by Ivan")

	m.state = stateList
	m = updateModel(t, m, keyRune('j'))
	m = updateModel(t, m, keyRune('k'))
	assert.Nil(t, m.preview, "leaving the message drops the plaintext")
	assert.NotContains(t, ansi.Strip(m.wrappedBody), "secret")
}

func TestReaderHeaderSaysWhoVouchesForTheSender(t *testing.T) {
	phish := listMessage(models.MessageMeta{Auth: &models.AuthResults{DMARC: "fail", DKIM: "fail", SPF: "fail"}})
	phish.From = "PayPal <service@paypal.com>"
	m := readerWith(&messageServiceStub{inbox: []*models.Message{phish}})
	assert.Contains(t, ansi.Strip(m.View()), "sender  (!) DMARC failed")

	good := listMessage(models.MessageMeta{Auth: &models.AuthResults{DKIM: "pass", DKIMDomain: "shop.example"}})
	m = readerWith(&messageServiceStub{inbox: []*models.Message{good}})
	assert.Contains(t, ansi.Strip(m.View()), "sender  ✓ verified: DKIM shop.example")
	assertNoHorizontalOverflow(t, "reader header", m.View(), m.width)
}

func TestWatcherRetriesAfterAFailure(t *testing.T) {
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	_, cmd := updateModelWithCmd(t, m, mailArrivedMsg{err: assert.AnError})
	require.NotNil(t, cmd, "a failed watch is retried after a pause")
}

func TestSendNeedsARecipient(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-42"}
	m := testModelWithService(service)
	m.enterComposeState(&models.Message{AccountID: "personal", Subject: "Hello", Body: "Body"}, focusBody)

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlX})

	assert.Equal(t, stateCompose, m.state, "the draft stays open")
	assert.Equal(t, focusTo, m.focusIndex)
	assert.True(t, m.composeEditing, "the to field takes the keys at once")
	assert.True(t, m.statusError)
	assert.Equal(t, "Add a recipient: the message has no to, cc or bcc", m.statusMessage)
	assert.Empty(t, service.composeCalls)
	assert.Empty(t, service.sendCalls)
	assert.Empty(t, service.queueCalls)
}

func TestSendWithoutASubjectAsksFirst(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-42"}
	m := testModelWithService(service)
	m.width, m.height = 100, 30
	m.enterComposeState(&models.Message{AccountID: "personal", To: []string{"user@example.com"}, Body: "Body"}, focusBody)

	m.setError("Add a recipient: the message has no to, cc or bcc")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlX})
	require.NotNil(t, m.choice)
	assert.Empty(t, m.statusMessage, "the error answered since is gone from under the question")
	assert.Contains(t, ansi.Strip(m.View()), "Send without a subject?")
	assert.Empty(t, service.sendCalls)

	// n goes back to write one.
	m = updateModel(t, m, keyRune('n'))
	assert.Nil(t, m.choice)
	assert.Equal(t, stateCompose, m.state)
	assert.Equal(t, focusSubject, m.focusIndex)
	assert.True(t, m.composeEditing)
	assert.Empty(t, service.sendCalls)

	// y sends it as it is.
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlX})
	m = updateModel(t, m, keyRune('y'))
	assert.Equal(t, []string{"draft-42"}, service.sendCalls)
	assert.Equal(t, stateList, m.state)
	assert.Equal(t, "Message sent", m.statusMessage)
}

func TestScheduledSendNeedsARecipientToo(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-42"}
	m := testModelWithService(service)
	m.enterComposeState(&models.Message{AccountID: "personal", Subject: "Hello", Body: "Body"}, focusBody)
	m.composeEditing = false

	m = updateModel(t, m, keyRune(':'))
	for _, r := range "send-at tomorrow 9:00" {
		m = updateModel(t, m, keyRune(r))
	}
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	assert.Equal(t, stateCompose, m.state)
	assert.Equal(t, focusTo, m.focusIndex)
	assert.Empty(t, service.queueCalls)
}
