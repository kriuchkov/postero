package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

var _ ports.AgentService = (*fakeAgent)(nil)

// fakeAgent records every call with the caller named in its context, and
// counts the human-only methods so tests can prove they are never reached.
type fakeAgent struct {
	mu        sync.Mutex
	policy    models.AgentPolicy
	err       error
	panicOn   string
	messages  []models.AgentMessage
	proposals []models.Proposal
	applied   bool
	calls     []fakeCall
	decides   int
	audits    int
	refusals  []string
}

type fakeCall struct {
	method   string
	caller   string
	query    models.AgentQuery
	id       string
	draft    models.AgentDraft
	proposal models.Proposal
	reason   string
	status   models.ProposalStatus
}

func newFakeAgent(tiers ...models.AgentTier) *fakeAgent {
	return &fakeAgent{policy: models.AgentPolicy{Tiers: tiers}}
}

func allTiers() []models.AgentTier {
	return []models.AgentTier{models.AgentTierRead, models.AgentTierDraft, models.AgentTierOrganize, models.AgentTierSend}
}

func (f *fakeAgent) record(ctx context.Context, call fakeCall) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	call.caller = models.AgentCaller(ctx)
	f.calls = append(f.calls, call)
	if f.panicOn == call.method {
		panic("boom: " + call.method)
	}
	return f.err
}

func (f *fakeAgent) recorded() []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeCall(nil), f.calls...)
}

func (f *fakeAgent) Policy() models.AgentPolicy { return f.policy }

func (f *fakeAgent) Search(ctx context.Context, query models.AgentQuery) ([]models.AgentMessage, error) {
	if err := f.record(ctx, fakeCall{method: "Search", query: query}); err != nil {
		return nil, err
	}
	return f.messages, nil
}

func (f *fakeAgent) Read(ctx context.Context, id string) (models.AgentMessage, error) {
	if err := f.record(ctx, fakeCall{method: "Read", id: id}); err != nil {
		return models.AgentMessage{}, err
	}
	return models.AgentMessage{ID: id, From: "Stranger <x@example.com>", Subject: "hello", Body: "hi"}, nil
}

func (f *fakeAgent) Thread(ctx context.Context, id string) ([]models.AgentMessage, error) {
	if err := f.record(ctx, fakeCall{method: "Thread", id: id}); err != nil {
		return nil, err
	}
	return f.messages, nil
}

func (f *fakeAgent) CreateDraft(ctx context.Context, draft models.AgentDraft) (models.AgentMessage, error) {
	if err := f.record(ctx, fakeCall{method: "CreateDraft", draft: draft}); err != nil {
		return models.AgentMessage{}, err
	}
	return models.AgentMessage{ID: "draft-1", Draft: true, Labels: []string{models.AgentDraftLabel}, Body: draft.Body}, nil
}

func (f *fakeAgent) UpdateDraft(ctx context.Context, id string, draft models.AgentDraft) (models.AgentMessage, error) {
	if err := f.record(ctx, fakeCall{method: "UpdateDraft", id: id, draft: draft}); err != nil {
		return models.AgentMessage{}, err
	}
	return models.AgentMessage{ID: id, Draft: true, Labels: []string{models.AgentDraftLabel}}, nil
}

func (f *fakeAgent) Organize(ctx context.Context, proposal models.Proposal) (models.Proposal, error) {
	if err := f.record(ctx, fakeCall{method: "Organize", proposal: proposal}); err != nil {
		return models.Proposal{}, err
	}
	proposal.ID = "p-1"
	proposal.Status = models.ProposalPending
	if f.applied {
		proposal.Status = models.ProposalApplied
	}
	return proposal, nil
}

func (f *fakeAgent) RequestSend(ctx context.Context, draftID, reason string) (models.Proposal, error) {
	if err := f.record(ctx, fakeCall{method: "RequestSend", id: draftID, reason: reason}); err != nil {
		return models.Proposal{}, err
	}
	return models.Proposal{
		ID:         "p-send",
		Kind:       models.ProposalSend,
		MessageIDs: []string{draftID},
		Reason:     reason,
		Agent:      models.AgentCaller(ctx),
		Status:     models.ProposalPending,
	}, nil
}

func (f *fakeAgent) Proposals(ctx context.Context, status models.ProposalStatus) ([]models.Proposal, error) {
	if err := f.record(ctx, fakeCall{method: "Proposals", status: status}); err != nil {
		return nil, err
	}
	return f.proposals, nil
}

func (f *fakeAgent) Decide(_ context.Context, id string, _ bool) (models.Proposal, error) {
	f.mu.Lock()
	f.decides++
	f.mu.Unlock()
	return models.Proposal{ID: id, Status: models.ProposalApplied}, nil
}

func (f *fakeAgent) Audit(context.Context, int) ([]models.AuditEntry, error) {
	f.mu.Lock()
	f.audits++
	f.mu.Unlock()
	return nil, nil
}

// Session helpers.

// fixedNow is the clock every test server runs on.
func fixedNow() time.Time { return time.Date(2026, 9, 24, 10, 30, 0, 0, time.UTC) }

func newTestServer(agent ports.AgentService) *Server {
	srv := NewServer(agent, "1.2.3")
	srv.now = fixedNow
	return srv
}

type rpcReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

type toolReply struct {
	Content           []textContent   `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent"`
	IsError           bool            `json:"isError"`
}

// exchange runs a whole session over in-memory buffers: the lines go in,
// Serve runs until the input ends, and every output line comes back decoded.
func exchange(t *testing.T, srv *Server, lines ...string) []rpcReply {
	t.Helper()
	var out bytes.Buffer
	in := strings.NewReader(strings.Join(lines, "\n") + "\n")
	require.NoError(t, srv.Serve(t.Context(), in, &out))
	return decodeReplies(t, out.Bytes())
}

func decodeReplies(t *testing.T, output []byte) []rpcReply {
	t.Helper()
	var replies []rpcReply
	for line := range strings.SplitSeq(string(output), "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			// A batch is answered by one line holding an array.
			var batch []rpcReply
			require.NoError(t, json.Unmarshal([]byte(line), &batch), "a batch answer is one JSON array: %s", line)
			require.NotEmpty(t, batch, "an empty batch answer is never written")
			for _, reply := range batch {
				require.Equal(t, "2.0", reply.JSONRPC)
			}
			replies = append(replies, batch...)
			continue
		}
		var reply rpcReply
		require.NoError(t, json.Unmarshal([]byte(line), &reply), "every output line is one JSON message: %s", line)
		require.Equal(t, "2.0", reply.JSONRPC)
		replies = append(replies, reply)
	}
	return replies
}

func request(id any, method string, params any) string {
	message := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		message["params"] = params
	}
	data, err := json.Marshal(message)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func initRequest(id any, client string) string {
	return request(id, methodInitialize, map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": client, "version": "0.1"},
	})
}

func callRequest(id any, tool string, args any) string {
	return request(id, methodToolsCall, map[string]any{"name": tool, "arguments": args})
}

// testCaller is the name a client introducing itself as "test-agent" acts
// under: every client name is namespaced.
const testCaller = "mcp:test-agent"

// callTool initializes as "test-agent" and makes one tool call.
func callTool(t *testing.T, srv *Server, tool string, args any) toolReply {
	t.Helper()
	replies := exchange(t, srv, initRequest(1, "test-agent"), callRequest(2, tool, args))
	require.Len(t, replies, 2)
	return toolResult(t, replies[1])
}

func toolResult(t *testing.T, reply rpcReply) toolReply {
	t.Helper()
	require.Nil(t, reply.Error, "tool failures are results, not protocol errors")
	var result toolReply
	require.NoError(t, json.Unmarshal(reply.Result, &result))
	require.Len(t, result.Content, 1)
	require.Equal(t, "text", result.Content[0].Type)
	return result
}

func structured(t *testing.T, result toolReply) map[string]any {
	t.Helper()
	require.False(t, result.IsError, "unexpected tool error: %s", result.Content[0].Text)
	var content map[string]any
	require.NoError(t, json.Unmarshal(result.StructuredContent, &content))
	return content
}

func (f *fakeAgent) Refused(ctx context.Context, action, reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refusals = append(f.refusals, models.AgentCaller(ctx)+" "+action+": "+reason)
}
