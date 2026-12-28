package mcp

import "encoding/json"

// JSON-RPC 2.0 error codes the server answers with.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

const (
	jsonrpcVersion = "2.0"

	methodInitialize = "initialize"
	methodPing       = "ping"
	methodToolsList  = "tools/list"
	methodToolsCall  = "tools/call"

	protocolVersion20250618 = "2025-06-18"
	protocolVersion20250326 = "2025-03-26"
	protocolVersion20241105 = "2024-11-05"

	// latestProtocolVersion is answered when a client asks for a revision this
	// server does not know: the client then decides whether it can go on.
	latestProtocolVersion = protocolVersion20250618

	serverName  = "postero"
	serverTitle = "Postero"
)

// supportedProtocolVersion reports whether the server speaks a protocol
// revision, so initialize can echo the client's choice back.
func supportedProtocolVersion(version string) bool {
	switch version {
	case protocolVersion20250618, protocolVersion20250326, protocolVersion20241105:
		return true
	default:
		return false
	}
}

// nullID is the id of an error answering a message whose own id could not be
// read (a parse error, a batch, an oversized line).
func nullID() json.RawMessage { return json.RawMessage("null") }

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func newRPCError(code int, message string) *rpcError {
	return &rpcError{Code: code, Message: message}
}

// envelope is a JSON-RPC message reduced to what the dispatcher needs. id is
// nil for a notification; response marks a reply from the client.
type envelope struct {
	id       json.RawMessage
	method   string
	params   json.RawMessage
	response bool
}

type initializeParams struct {
	ProtocolVersion string         `json:"protocolVersion"`
	ClientInfo      implementation `json:"clientInfo"`
}

type implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

type initializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    serverCapabilities `json:"capabilities"`
	ServerInfo      implementation     `json:"serverInfo"`
	Instructions    string             `json:"instructions"`
}

type serverCapabilities struct {
	Tools toolsCapability `json:"tools"`
}

type toolsCapability struct {
	ListChanged bool `json:"listChanged"`
}

type emptyResult struct{}

type listToolsParams struct {
	Cursor string `json:"cursor"`
}

type listToolsResult struct {
	Tools []toolDescriptor `json:"tools"`
}

type toolDescriptor struct {
	Name        string          `json:"name"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	InputSchema inputSchema     `json:"inputSchema"`
	Annotations toolAnnotations `json:"annotations"`
}

// toolAnnotations are hints for the client. Every hint is written out, never
// omitted: the protocol's defaults for destructiveHint and openWorldHint are
// true, so leaving them out would claim the opposite of what these tools do.
type toolAnnotations struct {
	Title           string `json:"title"`
	ReadOnlyHint    bool   `json:"readOnlyHint"`
	DestructiveHint bool   `json:"destructiveHint"`
	IdempotentHint  bool   `json:"idempotentHint"`
	OpenWorldHint   bool   `json:"openWorldHint"`
}

type callToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type callToolResult struct {
	Content           []textContent   `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
	IsError           bool            `json:"isError"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}
