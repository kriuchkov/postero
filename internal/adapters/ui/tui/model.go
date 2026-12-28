package tui

import (
	"time"

	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// Compose focus slots. The numbers are kept from before cc existed (D34);
// tab, j/k and G move through composeFocusOrder.
const (
	focusAccount = 0
	focusTo      = 1
	focusSubject = 2
	focusBody    = 3
	focusCc      = 4
)

// composeFocusOrder is the order compose's focus moves in: the account (the
// header's from segment), to, cc, subject, body.
var composeFocusOrder = []int{focusAccount, focusTo, focusCc, focusSubject, focusBody}

// SessionState defines the active screen. The zero value is the list.
type SessionState int

const (
	stateList SessionState = iota
	stateContent
	stateCompose
	stateSetup
)

//nolint:recvcheck // Bubble Tea models intentionally mix value and pointer receivers.
type Model struct {
	config *config.Config
	state  SessionState
	keys   keyMap
	help   help.Model
	styles Styles
	width  int
	height int
	// sidebarItems and sidebarCursor are the folder store: the folder rows
	// in production order and the one the list shows. The tabs (tabs.go) are
	// drawn from them in board order; there is no sidebar any more.
	sidebarItems     []string
	sidebarCursor    int
	service          ports.MessageService
	store            ports.MessageRepository
	assistant        ports.DraftAssistant
	syncer           ports.MailboxSyncer
	seeder           ports.MailboxSeeder
	watcher          ports.MailWatcher
	allMessages      []*models.Message
	sidebarTagSource []*models.Message
	messages         []*models.Message
	// mailboxCounts holds store-side totals so the ruler reports what the
	// mailbox actually contains, not how much of it is paged in.
	mailboxCounts mailboxCountsMsg
	listCursor    int
	// listOffset is the first display row of the list window (list_rows.go).
	// Update stores it (syncListWindow); View cannot, as it has a value
	// receiver.
	listOffset int
	// focusLines is the focus box excerpt of message focusFor, wrapped to
	// focusWidth cells in focusCount lines (syncFocusBox), so View never
	// renders a body.
	focusLines      []string
	focusFor        string
	focusWidth      int
	focusCount      int
	fetchOffset     int
	hasMoreMessages bool
	messagesLoading bool
	aiGenerating    bool
	loadingFrame    int
	loadingToken    int
	aiLoadingFrame  int
	aiLoadingToken  int
	aiLoadingLabel  string
	// aiRequestToken identifies the AI request in flight; a result or
	// failure carrying another token is stale and ignored (D40).
	aiRequestToken int
	// aiRequestDraft is the draft the AI request was started from (nil when
	// it was started outside compose). A result never replaces another draft.
	aiRequestDraft  *models.Message
	activeDraft     *models.Message // For compose/reply
	accountNames    []string
	accountEmails   map[string]string
	defaultFrom     string
	defaultAcctID   string
	activeAccountID string
	activeTagID     string
	statusMessage   string
	statusError     bool
	// statusKind says what statusMessage reports (info, ok, error, pending);
	// statusUndoToken ties it to the undo window that may clear it.
	statusKind      statusKind
	statusUndoToken int
	// statusRetry marks an error that ctrl+r retries (setRetryError).
	statusRetry bool
	// statusSetAt is when the status was set; a key pressed once it is stale
	// (statusStale) clears it, so the key line gets its keys back.
	statusSetAt time.Time
	// now is the clock every date on screen is measured against (time.Now
	// outside tests); read it through clock().
	now func() time.Time
	// lastSyncAt is when the last server sync succeeded; syncing is set while
	// any sync runs. Init, IDLE wakes and ctrl+r can overlap, so syncsInFlight
	// counts them and syncing clears only when the last one completes.
	lastSyncAt    time.Time
	syncing       bool
	syncsInFlight int
	// threadCounts holds conversation sizes, keyed by threadCountKey, loaded
	// in the background after the mailbox counts so View never queries.
	threadCounts map[string]int
	// threadCountsPage holds the rows of the page just loaded: only their
	// conversations are (re)counted, once, when the mailbox counts land.
	threadCountsPage []*models.Message
	composeTitle     string
	composeEditing   bool
	composeBaseline  *models.Message
	// composeDiscardArmed is set after the first esc on an unsaved draft; the
	// next esc discards it.
	composeDiscardArmed bool
	// composeReturn and composeReturnID are where compose was opened from (the
	// list or R) and the message selected there; leaving compose goes back to
	// them (D42).
	composeReturn   SessionState
	composeReturnID string
	// composeOriginal is the message a reply answers (nil for a new message,
	// a forward or a reopened draft); A asks the AI about it.
	composeOriginal *models.Message
	// composeSavedAt is when the draft was last saved in this compose session.
	composeSavedAt time.Time
	// composeSession counts compose sessions, so a late AI result is never
	// inserted into a draft opened after it was asked for (D40).
	composeSession int
	// composeBodyOffset is the first display row of the body editor's window
	// (compose_view.go); Update keeps the cursor inside it.
	composeBodyOffset int
	// composeWrap caches how the body's lines wrap (compose_view.go).
	composeWrap *composeWrapCache
	searchInput textinput.Model
	// The AI REPLY block of W (ai_block.go). aiPromptInput is its ❯ request,
	// aiInstruction the request last sent, aiInserted the text last inserted
	// into the body and aiInsertedFrom the request it came from, aiError the
	// last failure. aiShownRequest is the request the block showed before
	// the one running, put back when that one is cancelled. aiPromptReplyAll
	// and aiTemplate are how the reply is asked for.
	aiBlock          aiBlockState
	aiInstruction    string
	aiShownRequest   string
	aiInserted       string
	aiInsertedFrom   string
	aiError          string
	aiTemplate       string
	aiPromptReplyAll bool
	aiPromptInput    textinput.Model
	commandActive    bool
	commandDraft     string
	commandHistory   []string
	commandHistoryIx int
	searchActive     bool
	searchQuery      string
	searchDebouncing bool
	searchToken      int
	pendingUndo      *undoState
	undoToken        int
	contentViewport  viewport.Model
	contentMessageID string
	docs             *docCache         // the messages parsed last
	renderedDoc      *maildoc.Document // cached parsed body for renderedBodyID
	renderedBodyID   string            // message ID the cached body belongs to
	// quoteShownFor is the message whose quoted tail Q has shown in R;
	// readerQuoteLines is how many lines that tail takes in the last layout
	// (0 when the message ends in no quote).
	quoteShownFor     string
	readerQuoteLines  int
	wrappedBody       string           // renderedDoc laid out for wrappedBodyWidth
	readerLinks       []readerLink     // the links in wrappedBody, for the link panel
	wrappedBodyWidth  int              // viewport width the wrapped body was built for
	wrappedBodyExpand bool             // whether the cached wrap used expanded (full) URLs
	expandURLs        bool             // reader shows full URLs instead of collapsed labels
	threadView        bool             // the reader shows the whole conversation
	choice            *choicePrompt    // an open one-key prompt
	pendingSend       *pendingSend     // a sent message still inside its undo window
	sendToken         int              // identifies the latest pendingSend
	outboxFlushing    bool             // an outbox pass is running
	knownAddresses    []string         // recipient completions for this compose session
	attachCompletion  attachCompletion // where tab on :attach PATH is
	// Attachment panel (v) and a text attachment shown in the reader.
	attachmentPanelActive bool
	attachmentCursor      int
	attachments           []*models.Attachment
	preview               *attachmentPreview
	linkPanelActive       bool // the reader's link list is open
	linkPanelCursor       int  // selected row in the link list
	pendingMotion         string
	pendingCount          string
	lastAction            repeatableAction
	announceSearchKind    searchByKind
	announceSearchTerm    string
	visualActive          bool
	visualAnchor          int

	// The @ picker (accounts and tags) and the ? help overlay.
	pickerOpen   bool
	pickerCursor int
	helpOpen     bool
	helpOffset   int

	// D, the preview overlay over the list (preview.go). previewOffset
	// scrolls its body; previewGlyph is the row glyph the shown message had
	// when D landed on it, before D marked it read.
	previewOpen   bool
	previewOffset int
	previewGlyph  previewGlyphState
	// previewLines is the body of message previewFor laid out at
	// previewWidth cells (with previewExpand URLs), coloured; previewLinks
	// are its numbered links. syncPreview fills them, so View never renders
	// a body.
	previewLines  []string
	previewLinks  []readerNote
	previewWidth  int
	previewFor    string
	previewExpand bool
	// The thread and the files of message extrasFor, loaded once per
	// message while D or R is open (loadMessageExtras), never inside View.
	extrasFor         string
	extrasThread      []*models.Message
	extrasThreadTotal int
	extrasFiles       []models.AttachmentInfo
	// readerNotes are the numbered links of message readerNotesID as R laid
	// it out: R's LINKS section and its side column follow them.
	readerNotes   []readerNote
	readerNotesID string

	// agent is what AI agents asked for (nil when no agent is set up);
	// agentPanel is the human review of it (P).
	agent      ports.AgentService
	agentPanel agentPanelState

	// Compose inputs. focusIndex is one of the focus* constants; movement
	// follows composeFocusOrder.
	toInput      textinput.Model
	ccInput      textinput.Model
	subjectInput textinput.Model
	bodyInput    textarea.Model
	focusIndex   int

	// First-run account setup wizard
	setupEmailInput    textinput.Model
	setupPasswordInput textinput.Model
	setupIMAPInput     textinput.Model
	setupSMTPInput     textinput.Model
	setupFocus         int
	setupProvider      string
	setupErr           string
}

// Dependencies carries everything the TUI needs, assembled by the composition
// root. The UI adapter depends only on these ports (and config), never on the
// wiring package, so the dependency arrow points inward.
type Dependencies struct {
	Config    *config.Config
	Service   ports.MessageService
	Store     ports.MessageRepository
	Assistant ports.DraftAssistant
	Syncer    ports.MailboxSyncer
	Seeder    ports.MailboxSeeder
	// Watcher, when set, syncs as soon as the server announces new mail.
	Watcher ports.MailWatcher
	// Agent, when set, lets the human review what AI agents proposed. The
	// TUI only lists and decides proposals; it never acts as an agent.
	Agent ports.AgentService
}

// newModel wires the starting UI state from injected dependencies plus the
// config-derived theme, keybindings, and compose inputs.
func newModel(deps Dependencies) Model {
	cfg := deps.Config

	bindings := defaultKeyMap()
	styles := DefaultStyles()
	if cfg != nil {
		bindings = keyMapFromConfig(cfg.Keybindings)
		styles = StylesFromTheme(cfg.Theme)
	}

	m := Model{
		config:           cfg,
		state:            stateList,
		keys:             bindings,
		help:             help.New(),
		styles:           styles,
		sidebarItems:     nil,
		sidebarCursor:    0,
		service:          deps.Service,
		store:            deps.Store,
		assistant:        deps.Assistant,
		syncer:           deps.Syncer,
		seeder:           deps.Seeder,
		watcher:          deps.Watcher,
		agent:            deps.Agent,
		allMessages:      []*models.Message{},
		sidebarTagSource: []*models.Message{},
		messages:         []*models.Message{},
		listCursor:       0,
		fetchOffset:      0,
		hasMoreMessages:  false,
		messagesLoading:  false,
		aiGenerating:     false,
		loadingFrame:     0,
		loadingToken:     0,
		aiLoadingFrame:   0,
		aiLoadingToken:   0,
		aiLoadingLabel:   "",
		activeDraft:      nil,
		accountNames:     nil,
		accountEmails:    map[string]string{},
		defaultFrom:      "",
		defaultAcctID:    "",
		activeAccountID:  "",
		activeTagID:      "",
		statusMessage:    "",
		statusError:      false,
		statusKind:       statusKindInfo,
		statusUndoToken:  0,
		now:              time.Now,
		threadCounts:     map[string]int{},
		composeTitle:     "",
		composeEditing:   false,
		commandActive:    false,
		commandDraft:     "",
		commandHistory:   nil,
		commandHistoryIx: -1,
		searchInput: func() textinput.Model {
			input := textinput.New()
			input.Prompt = "/ "
			input.Placeholder = "subject, sender, body"
			return input
		}(),
		aiPromptInput: func() textinput.Model {
			input := textinput.New()
			input.Prompt = ""
			input.Placeholder = aiRequestPlaceholder
			return input
		}(),
		searchActive:     false,
		searchQuery:      "",
		searchDebouncing: false,
		searchToken:      0,
		contentViewport:  viewport.New(0, 0),
		contentMessageID: "",
		docs:             &docCache{},
		pendingMotion:    "",
		pendingCount:     "",
		lastAction:       repeatableActionNone,
		toInput:          textinput.New(),
		ccInput:          textinput.New(),
		subjectInput:     textinput.New(),
		bodyInput: func() textarea.Model {
			input := textarea.New()
			input.ShowLineNumbers = false
			return input
		}(),
		focusIndex: 0,
	}
	m.applyAccountsFromConfig(cfg)
	// Init starts a server sync whenever one is possible, and Init cannot
	// change the model, so the first sync is marked as running here.
	if m.canSyncAccounts() {
		m.syncing = true
		m.syncsInFlight = 1
	}
	if cfg == nil || len(cfg.Accounts) == 0 {
		// First run: walk the user through adding an account.
		m.enterSetupState()
	}
	return m
}

// applyAccountsFromConfig refreshes account-derived UI state (the folder
// store, account names, default sender) after the config changes.
func (m *Model) applyAccountsFromConfig(cfg *config.Config) {
	items := append([]string{}, folderMailboxes...)
	names := []string{}
	emails := map[string]string{}
	if cfg != nil {
		if len(cfg.Accounts) > 0 {
			m.defaultAcctID = cfg.Accounts[0].Name
			m.defaultFrom = cfg.Accounts[0].Email
		}
		for _, acc := range cfg.Accounts {
			names = append(names, acc.Name)
			emails[acc.Name] = acc.Email
		}
	}
	m.sidebarItems = items
	m.accountNames = names
	m.accountEmails = emails
	if m.sidebarCursor >= len(m.sidebarItems) {
		m.sidebarCursor = 0
	}
}

// applyDemoAccount sets an in-memory demo account for browsing sample mail.
// Nothing is written to the config file, so a later refresh reloads locally
// instead of attempting a real IMAP sync.
func (m *Model) applyDemoAccount() {
	name, email := models.DemoAccountName, models.DemoAccountEmail
	m.sidebarItems = append([]string{}, folderMailboxes...)
	m.accountNames = []string{name}
	m.accountEmails = map[string]string{name: email}
	m.defaultAcctID = name
	m.defaultFrom = email
	if m.sidebarCursor >= len(m.sidebarItems) {
		m.sidebarCursor = 0
	}
}

func (m Model) Init() tea.Cmd {
	// The local store renders immediately — launch must never wait on the
	// network. With real accounts a server sync additionally runs in the
	// background (also purging any leftover demo data) and refreshes the list
	// when it lands, so the inbox still populates without a manual refresh —
	// e.g. right after clearing the local store.
	// Maintenance (waking snoozed mail, sending what the outbox has due) runs
	// right away and then on a timer.
	maintenance := func() tea.Msg { return maintenanceTickMsg{} }
	if m.canSyncAccounts() {
		return tea.Batch(m.fetchMessages(), m.syncAccountsCmd(false), maintenance, m.watchMailCmd())
	}
	return tea.Batch(m.fetchMessages(), maintenance)
}

// clock is the current time as the UI sees it. Tests and the screen-dump
// harness pin it; everywhere else it is time.Now.
func (m Model) clock() time.Time {
	if m.now == nil {
		return time.Now()
	}
	return m.now()
}
