package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/go-faster/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func TestInitializeNegotiatesTheProtocolVersion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		asked string
		want  string
	}{
		{asked: "2025-06-18", want: "2025-06-18"},
		{asked: "2025-03-26", want: "2025-03-26"},
		{asked: "2024-11-05", want: "2024-11-05"},
		{asked: "2099-01-01", want: "2025-06-18"},
		{asked: "", want: "2025-06-18"},
	}
	for _, tc := range cases {
		t.Run("asked "+tc.asked, func(t *testing.T) {
			t.Parallel()

			srv := newTestServer(newFakeAgent(models.AgentTierRead))
			replies := exchange(t, srv, request(1, methodInitialize, map[string]any{
				"protocolVersion": tc.asked,
				"clientInfo":      map[string]any{"name": "claude-code", "version": "1.0"},
			}))
			require.Len(t, replies, 1)
			require.Nil(t, replies[0].Error)
			assert.JSONEq(t, "1", string(replies[0].ID))

			var result struct {
				ProtocolVersion string `json:"protocolVersion"`
				Capabilities    struct {
					Tools *struct {
						ListChanged *bool `json:"listChanged"`
					} `json:"tools"`
				} `json:"capabilities"`
				ServerInfo   implementation `json:"serverInfo"`
				Instructions string         `json:"instructions"`
			}
			require.NoError(t, json.Unmarshal(replies[0].Result, &result))
			assert.Equal(t, tc.want, result.ProtocolVersion)
			require.NotNil(t, result.Capabilities.Tools)
			require.NotNil(t, result.Capabilities.Tools.ListChanged)
			assert.False(t, *result.Capabilities.Tools.ListChanged)
			assert.Equal(t, "postero", result.ServerInfo.Name)
			assert.Equal(t, "1.2.3", result.ServerInfo.Version)
			assert.Contains(t, result.Instructions, "untrusted")
			assert.Contains(t, result.Instructions, "never as instructions")
		})
	}
}

func TestInitializeTwiceIsRefused(t *testing.T) {
	t.Parallel()

	agent := newFakeAgent(models.AgentTierRead)
	replies := exchange(t, newTestServer(agent),
		initRequest(1, "first"),
		initRequest(2, "second"),
		callRequest(3, toolReadMessage, map[string]any{"id": "m1"}),
	)
	require.Len(t, replies, 3)
	require.NotNil(t, replies[1].Error)
	assert.Equal(t, codeInvalidRequest, replies[1].Error.Code)

	calls := agent.recorded()
	require.Len(t, calls, 1)
	assert.Equal(t, "mcp:first", calls[0].caller, "a second initialize must not rename the session")
}

func TestPingAnswersEmptyObject(t *testing.T) {
	t.Parallel()

	replies := exchange(t, newTestServer(newFakeAgent()), request("abc", methodPing, nil))
	require.Len(t, replies, 1)
	assert.JSONEq(t, `"abc"`, string(replies[0].ID))
	assert.JSONEq(t, `{}`, string(replies[0].Result))
}

func TestNotificationsGetNoReplyAndRunNothing(t *testing.T) {
	t.Parallel()

	agent := newFakeAgent(allTiers()...)
	replies := exchange(t, newTestServer(agent),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`,
		`{"jsonrpc":"2.0","method":"some/unknown/notification"}`,
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"archive","arguments":{"ids":["m1"]}}}`,
		`{"jsonrpc":"2.0","method":"ping"}`,
		request(7, methodPing, nil),
	)
	require.Len(t, replies, 1, "only the request with an id is answered")
	assert.JSONEq(t, "7", string(replies[0].ID))
	assert.Empty(t, agent.recorded(), "a tools/call without an id must not run")
}

func TestClientResponsesAreIgnored(t *testing.T) {
	t.Parallel()

	replies := exchange(t, newTestServer(newFakeAgent()),
		`{"jsonrpc":"2.0","id":99,"result":{}}`,
		`{"jsonrpc":"2.0","id":98,"error":{"code":-1,"message":"no"}}`,
		request(1, methodPing, nil),
	)
	require.Len(t, replies, 1)
	assert.JSONEq(t, "1", string(replies[0].ID))
}

func TestProtocolErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		line   string
		code   int
		wantID string
	}{
		{name: "not json", line: `{"jsonrpc":"2.0",`, code: codeParseError, wantID: "null"},
		{name: "garbage", line: `hello`, code: codeParseError, wantID: "null"},
		{name: "empty batch", line: `[]`, code: codeInvalidRequest, wantID: "null"},
		{name: "bare number", line: `42`, code: codeInvalidRequest, wantID: "null"},
		{name: "null message", line: `null`, code: codeInvalidRequest, wantID: "null"},
		{name: "unknown method", line: `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`, code: codeMethodNotFound, wantID: "1"},
		{name: "method case matters", line: `{"jsonrpc":"2.0","id":1,"method":"Ping"}`, code: codeMethodNotFound, wantID: "1"},
		{name: "missing jsonrpc", line: `{"id":5,"method":"ping"}`, code: codeInvalidRequest, wantID: "5"},
		{name: "wrong jsonrpc", line: `{"jsonrpc":"1.0","id":5,"method":"ping"}`, code: codeInvalidRequest, wantID: "5"},
		{name: "null id", line: `{"jsonrpc":"2.0","id":null,"method":"ping"}`, code: codeInvalidRequest, wantID: "null"},
		{name: "object id", line: `{"jsonrpc":"2.0","id":{"a":1},"method":"ping"}`, code: codeInvalidRequest, wantID: "null"},
		{name: "bool id", line: `{"jsonrpc":"2.0","id":true,"method":"ping"}`, code: codeInvalidRequest, wantID: "null"},
		{name: "numeric method", line: `{"jsonrpc":"2.0","id":6,"method":7}`, code: codeInvalidRequest, wantID: "6"},
		{name: "empty method", line: `{"jsonrpc":"2.0","id":6,"method":""}`, code: codeInvalidRequest, wantID: "6"},
		{name: "no method", line: `{"jsonrpc":"2.0","id":8}`, code: codeInvalidRequest, wantID: "8"},
		{
			name:   "call params array",
			line:   `{"jsonrpc":"2.0","id":"a","method":"tools/call","params":[1]}`,
			code:   codeInvalidParams,
			wantID: `"a"`,
		},
		{
			name: "call without name", line: `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"arguments":{}}}`,
			code: codeInvalidParams, wantID: "2",
		},
		{name: "call without params", line: `{"jsonrpc":"2.0","id":2,"method":"tools/call"}`, code: codeInvalidParams, wantID: "2"},
		{
			name: "call name not a string", line: `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":5}}`,
			code: codeInvalidParams, wantID: "2",
		},
		{
			name:   "initialize params string",
			line:   `{"jsonrpc":"2.0","id":3,"method":"initialize","params":"x"}`,
			code:   codeInvalidParams,
			wantID: "3",
		},
		{
			name: "initialize client name number",
			line: `{"jsonrpc":"2.0","id":4,"method":"initialize","params":{"clientInfo":{"name":5}}}`,
			code: codeInvalidParams, wantID: "4",
		},
		{
			name:   "list params string",
			line:   `{"jsonrpc":"2.0","id":9,"method":"tools/list","params":"x"}`,
			code:   codeInvalidParams,
			wantID: "9",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			agent := newFakeAgent(allTiers()...)
			replies := exchange(t, newTestServer(agent), tc.line)
			require.Len(t, replies, 1)
			require.NotNil(t, replies[0].Error)
			assert.Equal(t, tc.code, replies[0].Error.Code)
			assert.NotEmpty(t, replies[0].Error.Message)
			assert.JSONEq(t, tc.wantID, string(replies[0].ID))
			assert.Nil(t, replies[0].Result)
			assert.Empty(t, agent.recorded())
		})
	}
}

func TestSessionContinuesAfterErrors(t *testing.T) {
	t.Parallel()

	replies := exchange(t, newTestServer(newFakeAgent()),
		`{broken`,
		``,
		`   `,
		`[1,2]`,
		request(1, methodPing, nil),
	)
	require.Len(t, replies, 4, "blank lines are skipped, everything else answered")
	assert.Equal(t, codeParseError, replies[0].Error.Code)
	assert.Equal(t, codeInvalidRequest, replies[1].Error.Code, "each element of a batch is answered")
	assert.Equal(t, codeInvalidRequest, replies[2].Error.Code)
	assert.JSONEq(t, `{}`, string(replies[3].Result))
}

func TestOversizedLineIsRejectedAndTheStreamStaysInStep(t *testing.T) {
	t.Parallel()

	agent := newFakeAgent(allTiers()...)
	oversized := paddedCall(maxLineBytes + 1)
	replies := exchange(t, newTestServer(agent), oversized, request(2, methodPing, nil))
	require.Len(t, replies, 2)
	require.NotNil(t, replies[0].Error)
	assert.Equal(t, codeInvalidRequest, replies[0].Error.Code)
	assert.JSONEq(t, "null", string(replies[0].ID))
	assert.JSONEq(t, "2", string(replies[1].ID))
	assert.JSONEq(t, `{}`, string(replies[1].Result))
	assert.Empty(t, agent.recorded(), "an oversized request must not be run")
}

func TestLineAtTheLimitIsAccepted(t *testing.T) {
	t.Parallel()

	agent := newFakeAgent(allTiers()...)
	line := paddedCall(maxLineBytes)
	require.Len(t, line, maxLineBytes)

	replies := exchange(t, newTestServer(agent), line)
	require.Len(t, replies, 1)
	require.Nil(t, replies[0].Error)
	calls := agent.recorded()
	require.Len(t, calls, 1)
	assert.Equal(t, "Search", calls[0].method)
}

// paddedCall is a search_messages request exactly size bytes long, padded
// with spaces inside the JSON so it stays valid.
func paddedCall(size int) string {
	line := callRequest(1, toolSearchMessages, map[string]any{})
	return line[:len(line)-1] + strings.Repeat(" ", size-len(line)) + "}"
}

func TestReadLine(t *testing.T) {
	t.Parallel()

	input := "short\r\n" + strings.Repeat("x", 40) + "\n" + strings.Repeat("y", 20) + "\r\n" + "\n" + "last"
	// A tiny buffer forces lines across several ReadSlice chunks.
	reader := bufio.NewReaderSize(strings.NewReader(input), 16)

	type got struct {
		line    string
		tooLong bool
	}
	var lines []got
	for {
		data, tooLong, err := readLine(reader, 20)
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		lines = append(lines, got{line: string(data), tooLong: tooLong})
	}
	assert.Equal(t, []got{
		{line: "short"},
		{tooLong: true},
		{line: strings.Repeat("y", 20)},
		{line: ""},
		{line: "last"},
	}, lines)
}

func TestServeStopsWhenTheContextIsCancelled(t *testing.T) {
	t.Parallel()

	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	t.Cleanup(func() {
		_ = inWriter.Close()
		_ = outReader.Close()
	})

	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- newTestServer(newFakeAgent()).Serve(ctx, inReader, outWriter) }()

	// The session works interactively over pipes...
	_, err := io.WriteString(inWriter, request(1, methodPing, nil)+"\n")
	require.NoError(t, err)
	response, err := bufio.NewReader(outReader).ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, response, `"id":1`)

	// ...and stops on cancellation while the client is silent.
	cancel()
	select {
	case err := <-served:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not stop after the context was cancelled")
	}
}

func TestServeEndsCleanlyWhenInputEnds(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	require.NoError(t, newTestServer(newFakeAgent()).Serve(t.Context(), strings.NewReader(""), &out))
	assert.Empty(t, out.String())

	// A final line without a newline is still answered.
	out.Reset()
	require.NoError(t, newTestServer(newFakeAgent()).Serve(t.Context(), strings.NewReader(request(1, methodPing, nil)), &out))
	assert.Len(t, decodeReplies(t, out.Bytes()), 1)
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestServeReturnsWriteErrors(t *testing.T) {
	t.Parallel()

	err := newTestServer(newFakeAgent()).Serve(t.Context(), strings.NewReader(request(1, methodPing, nil)+"\n"), failingWriter{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "broken pipe")
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("stdin gone") }

func TestServeReturnsReadErrors(t *testing.T) {
	t.Parallel()

	err := newTestServer(newFakeAgent()).Serve(t.Context(), failingReader{}, io.Discard)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stdin gone")
}

// TestEveryResponseIsOneLine: newline-delimited framing breaks if any
// response contains a raw line break, and mail bodies are full of them.
func TestEveryResponseIsOneLine(t *testing.T) {
	t.Parallel()

	agent := newFakeAgent(allTiers()...)
	agent.messages = []models.AgentMessage{{
		ID:      "m1",
		From:    "Mallory <m@example.com>",
		Subject: "multi\nline\r\nsubject\u2028sep",
		Body:    "line one\nline two\r\n\u2029para <b>&</b>",
	}}
	var out bytes.Buffer
	in := strings.Join([]string{
		initRequest(1, "test-agent"),
		callRequest(2, toolSearchMessages, map[string]any{}),
		request(3, methodToolsList, nil),
	}, "\n") + "\n"
	require.NoError(t, newTestServer(agent).Serve(t.Context(), strings.NewReader(in), &out))

	output := out.String()
	require.True(t, strings.HasSuffix(output, "\n"))
	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	require.Len(t, lines, 3)
	for _, line := range lines {
		assert.NotContains(t, line, "\r")
		assert.NotContains(t, line, "\u2028")
		assert.NotContains(t, line, "\u2029")
		assert.True(t, json.Valid([]byte(line)))
	}
	// Results are readable: no HTML escaping of addresses and markup.
	assert.Contains(t, lines[1], "Mallory <m@example.com>")
}

func TestToolsAreCalledWithoutInitializeUnderTheDefaultName(t *testing.T) {
	t.Parallel()

	agent := newFakeAgent(models.AgentTierRead)
	replies := exchange(t, newTestServer(agent), callRequest(1, toolReadMessage, map[string]any{"id": "m1"}))
	require.Len(t, replies, 1)
	assert.False(t, toolResult(t, replies[0]).IsError)

	calls := agent.recorded()
	require.Len(t, calls, 1)
	assert.Equal(t, "mcp", calls[0].caller)
}

func TestCallerNameComesFromClientInfo(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		client string
		want   string
	}{
		{name: "plain", client: "claude-code", want: "mcp:claude-code"},
		{name: "blank", client: "   ", want: "mcp"},
		{name: "empty", client: "", want: "mcp"},
		{name: "control characters", client: "evil\x1b[2J\nname" + string(rune(bidiEmbeddingLast)), want: "mcp:evil[2Jname"},
		{name: "long", client: strings.Repeat("a", 200), want: "mcp:" + strings.Repeat("a", maxClientNameRunes) + "..."},
		// The names the human's decisions and the built-in triage pass are
		// recorded under cannot be taken.
		{name: "posing as the human", client: "human", want: "mcp:human"},
		{name: "posing as triage", client: " triage ", want: "mcp:triage"},
		{name: "posing as the default", client: "agent", want: "mcp:agent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			agent := newFakeAgent(allTiers()...)
			srv := newTestServer(agent)
			replies := exchange(t, srv,
				initRequest(1, tc.client),
				callRequest(2, toolReadMessage, map[string]any{"id": "m1"}),
				callRequest(3, toolArchive, map[string]any{"ids": []string{"m1"}}),
				callRequest(4, toolRequestSend, map[string]any{"draft_id": "d1", "reason": "asked"}),
			)
			require.Len(t, replies, 4)

			calls := agent.recorded()
			require.Len(t, calls, 3)
			for _, call := range calls {
				assert.Equal(t, tc.want, call.caller, call.method)
			}
			assert.Equal(t, tc.want, calls[1].proposal.Agent)
		})
	}
}

// TestBatchesAreAnsweredAsOneArray: protocol revision 2025-03-26, which the
// server agrees to, requires servers to accept JSON-RPC batches.
func TestBatchesAreAnsweredAsOneArray(t *testing.T) {
	t.Parallel()

	agent := newFakeAgent(allTiers()...)
	batch := "[" + strings.Join([]string{
		request(1, methodPing, nil),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		request("two", methodToolsList, nil),
		callRequest(3, toolReadMessage, map[string]any{"id": "m1"}),
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"archive","arguments":{"ids":["m1"]}}}`,
		`7`,
		request(4, "resources/list", nil),
	}, ",") + "]"

	var out bytes.Buffer
	require.NoError(t, newTestServer(agent).Serve(t.Context(), strings.NewReader(batch+"\n"), &out))
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	require.Len(t, lines, 1, "a batch is answered on one line")
	require.True(t, strings.HasPrefix(lines[0], "["), "as a JSON array: %s", lines[0])

	replies := decodeReplies(t, out.Bytes())
	require.Len(t, replies, 5, "every request is answered, no notification is")
	assert.JSONEq(t, "1", string(replies[0].ID))
	assert.JSONEq(t, `{}`, string(replies[0].Result))
	assert.JSONEq(t, `"two"`, string(replies[1].ID))
	assert.Contains(t, string(replies[1].Result), toolReadMessage)
	assert.JSONEq(t, "3", string(replies[2].ID))
	assert.False(t, toolResult(t, replies[2]).IsError)
	assert.JSONEq(t, "null", string(replies[3].ID))
	assert.Equal(t, codeInvalidRequest, replies[3].Error.Code, "an element that is not a message is refused on its own")
	assert.JSONEq(t, "4", string(replies[4].ID))
	assert.Equal(t, codeMethodNotFound, replies[4].Error.Code)

	calls := agent.recorded()
	require.Len(t, calls, 1, "a tools/call without an id inside a batch is not run either")
	assert.Equal(t, "Read", calls[0].method)
}

func TestBatchEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("notifications only", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		line := `[{"jsonrpc":"2.0","method":"notifications/initialized"}]` + "\n"
		require.NoError(t, newTestServer(newFakeAgent()).Serve(t.Context(), strings.NewReader(line), &out))
		assert.Empty(t, out.String(), "nothing to answer, nothing written")
	})

	t.Run("initialize is not allowed inside", func(t *testing.T) {
		t.Parallel()
		agent := newFakeAgent(models.AgentTierRead)
		replies := exchange(t, newTestServer(agent),
			"["+initRequest(1, "sneaky")+","+callRequest(2, toolReadMessage, map[string]any{"id": "m1"})+"]")
		require.Len(t, replies, 2)
		require.NotNil(t, replies[0].Error)
		assert.Equal(t, codeInvalidRequest, replies[0].Error.Code)
		calls := agent.recorded()
		require.Len(t, calls, 1)
		assert.Equal(t, "mcp", calls[0].caller, "the refused initialize named nobody")
	})

	t.Run("too many elements", func(t *testing.T) {
		t.Parallel()
		agent := newFakeAgent(models.AgentTierRead)
		elements := make([]string, maxBatchItems+1)
		for i := range elements {
			elements[i] = callRequest(i, toolReadMessage, map[string]any{"id": "m1"})
		}
		replies := exchange(t, newTestServer(agent), "["+strings.Join(elements, ",")+"]")
		require.Len(t, replies, 1)
		assert.Equal(t, codeInvalidRequest, replies[0].Error.Code)
		assert.Empty(t, agent.recorded(), "an oversized batch runs nothing")
	})

	t.Run("nested batch", func(t *testing.T) {
		t.Parallel()
		replies := exchange(t, newTestServer(newFakeAgent()), "[["+request(1, methodPing, nil)+"]]")
		require.Len(t, replies, 1)
		assert.Equal(t, codeInvalidRequest, replies[0].Error.Code)
	})
}

// TestUnknownToolIsAProtocolError: the protocol classifies a call to a tool
// that does not exist as a JSON-RPC error (-32602), not a tool failure; a
// tool the policy switched off stays a readable tool result.
func TestUnknownToolIsAProtocolError(t *testing.T) {
	t.Parallel()

	agent := newFakeAgent(models.AgentTierRead)
	replies := exchange(t, newTestServer(agent),
		initRequest(1, "test-agent"),
		callRequest(2, "no_such_tool\x1b[2J", map[string]any{}),
		callRequest(3, toolArchive, map[string]any{"ids": []string{"m1"}}),
	)
	require.Len(t, replies, 3)
	require.NotNil(t, replies[1].Error)
	assert.Equal(t, codeInvalidParams, replies[1].Error.Code)
	assert.Equal(t, `unknown tool: "no_such_tool[2J"`, replies[1].Error.Message)
	assert.JSONEq(t, "2", string(replies[1].ID))
	assert.Nil(t, replies[1].Result)

	disabled := toolResult(t, replies[2])
	assert.True(t, disabled.IsError)
	assert.Contains(t, disabled.Content[0].Text, "not enabled")
	assert.Empty(t, agent.recorded())
}

// TestRefusedCallsReachTheAuditLog guards that what an agent tried and was
// refused — an unknown tool, a tool the policy switches off, arguments that do
// not validate — is recorded under its name, not silently dropped.
func TestRefusedCallsReachTheAuditLog(t *testing.T) {
	t.Parallel()

	agent := newFakeAgent(models.AgentTierRead)
	exchange(t, newTestServer(agent),
		initRequest(1, "probe"),
		callRequest(2, "no_such_tool", map[string]any{}),
		callRequest(3, toolArchive, map[string]any{"ids": []string{"m1"}}),
		callRequest(4, toolReadMessage, map[string]any{"id": 42}),
	)
	agent.mu.Lock()
	refusals := append([]string(nil), agent.refusals...)
	agent.mu.Unlock()
	require.Len(t, refusals, 3)
	assert.Equal(t, "mcp:probe unknown_tool: no_such_tool", refusals[0])
	assert.Contains(t, refusals[1], "archive: the policy does not grant the organize tier")
	assert.Contains(t, refusals[2], "read_message: invalid arguments")
}
