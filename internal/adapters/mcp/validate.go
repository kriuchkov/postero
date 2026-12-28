package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/mail"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/when"
)

// Bounds on what an agent may send. The line cap already bounds a message;
// these keep each field to a size that makes sense for it, so a runaway or
// hostile agent cannot write a megabyte into a subject or a label.
const (
	maxEchoRunes    = 64
	maxErrorRunes   = 500
	maxIDRunes      = 256
	maxAccountRunes = 128
	maxMailboxRunes = 32
	maxAddressRunes = 320
	maxUntilRunes   = 64

	// maxSnoozeAhead bounds a snooze. A message snoozed for decades is as
	// good as deleted, which organize does not grant.
	maxSnoozeAhead = 366 * 24 * time.Hour
)

// The bounds the agent service enforces, taken from it rather than restated:
// the schemas advertise them and the arguments are checked against them, so an
// agent that follows a schema never meets a refusal it could not predict, nor
// has its subject, reason or query cut short without being told.
const (
	maxIDs             = models.AgentMaxOrganizeMessages
	maxQueryRunes      = models.AgentMaxQueryRunes
	maxSubjectRunes    = models.AgentMaxSubjectRunes
	maxBodyRunes       = models.AgentMaxDraftBodyRunes
	maxReasonRunes     = models.AgentMaxReasonRunes
	maxLabelRunes      = models.AgentMaxLabelRunes
	maxRecipients      = models.AgentMaxRecipients
	maxSearchLimit     = models.AgentMaxSearchLimit
	defaultSearchLimit = models.AgentDefaultSearchLimit
)

// Unicode code points unsafeRune refuses beyond control characters. They are
// numbers, not literals, so this file carries none of the characters itself.
const (
	lineSeparator      = 0x2028
	paragraphSeparator = 0x2029
	bidiEmbeddingFirst = 0x202A // LRE, RLE, PDF, LRO, RLO
	bidiEmbeddingLast  = 0x202E
	bidiIsolateFirst   = 0x2066 // LRI, RLI, FSI, PDI
	bidiIsolateLast    = 0x2069
)

const (
	schemaObject  = "object"
	schemaString  = "string"
	schemaArray   = "array"
	schemaBoolean = "boolean"
	schemaInteger = "integer"
)

type inputSchema struct {
	Type                 string              `json:"type"`
	Properties           map[string]property `json:"properties"`
	Required             []string            `json:"required,omitempty"`
	AdditionalProperties bool                `json:"additionalProperties"`
}

type property struct {
	Type        string    `json:"type"`
	Description string    `json:"description,omitempty"`
	Items       *property `json:"items,omitempty"`
	Enum        []string  `json:"enum,omitempty"`
	MinLength   int       `json:"minLength,omitempty"`
	MaxLength   int       `json:"maxLength,omitempty"`
	MinItems    int       `json:"minItems,omitempty"`
	MaxItems    int       `json:"maxItems,omitempty"`
	Minimum     int       `json:"minimum,omitempty"`
	Maximum     int       `json:"maximum,omitempty"`
}

// object is a closed schema: arguments outside properties are refused, both
// by the schema the client sees and by checkArguments.
func object(required []string, properties map[string]property) inputSchema {
	return inputSchema{Type: schemaObject, Properties: properties, Required: required, AdditionalProperties: false}
}

func stringProp(description string, maxLength int) property {
	return property{Type: schemaString, Description: description, MaxLength: maxLength}
}

func requiredString(description string, maxLength int) property {
	p := stringProp(description, maxLength)
	p.MinLength = 1
	return p
}

func boolProp(description string) property {
	return property{Type: schemaBoolean, Description: description}
}

func intProp(description string, minimum, maximum int) property {
	return property{Type: schemaInteger, Description: description, Minimum: minimum, Maximum: maximum}
}

func enumProp(description string, values []string) property {
	return property{Type: schemaString, Description: description, Enum: values}
}

func idsProp(description string) property {
	item := requiredString("", maxIDRunes)
	return property{Type: schemaArray, Description: description, Items: &item, MinItems: 1, MaxItems: maxIDs}
}

func addressesProp(description string) property {
	item := requiredString("", maxAddressRunes)
	return property{
		Type:        schemaArray,
		Description: fmt.Sprintf("%s Email addresses; to and cc together at most %d.", description, maxRecipients),
		Items:       &item,
		MaxItems:    maxRecipients,
	}
}

// checkArguments holds the arguments to the tool's schema by exact member
// name — encoding/json alone matches names case-insensitively, which would let
// "ID" or "Status" through — and returns them ready for decodeArgs.
func checkArguments(raw json.RawMessage, schema inputSchema) (json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		raw = json.RawMessage("{}")
	}
	var fields map[string]json.RawMessage
	if raw[0] != '{' || json.Unmarshal(raw, &fields) != nil {
		return nil, argError("%s", "arguments must be a JSON object")
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if _, ok := schema.Properties[key]; !ok {
			return nil, argError("unknown argument %q", cleanText(key, maxEchoRunes))
		}
	}
	for _, key := range schema.Required {
		if _, ok := fields[key]; !ok {
			return nil, argError("missing required argument %q", key)
		}
	}
	return raw, nil
}

func decodeArgs(raw json.RawMessage, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return argError("invalid arguments: %s", describeJSONError(err))
	}
	return nil
}

// describeJSONError says what was wrong in the agent's terms (argument and
// JSON type), not in Go's.
func describeJSONError(err error) string {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		if typeErr.Field == "" {
			return "a value has the wrong type"
		}
		return fmt.Sprintf("%s must be %s", cleanText(typeErr.Field, maxEchoRunes), jsonTypeName(typeErr.Type))
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return "malformed JSON"
	}
	return cleanText(err.Error(), maxErrorRunes)
}

func jsonTypeName(t reflect.Type) string {
	if t == nil {
		return "of another type"
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() { //nolint:exhaustive // only the kinds tool arguments decode into are named
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "a boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "an integer"
	case reflect.Slice, reflect.Array:
		return "an array"
	case reflect.Map, reflect.Struct:
		return "an object"
	default:
		return "of another type"
	}
}

// unsafeRune reports characters that have no place in what an agent writes:
// control characters (terminal escapes reach the TUI; CR/LF in a header is
// header injection), line separators, and bidirectional overrides that make
// text read differently from what it is — the human approving a send must see
// what will be sent.
func unsafeRune(r rune) bool {
	switch {
	case unicode.IsControl(r):
		return true
	case r == lineSeparator, r == paragraphSeparator:
		return true
	case r >= bidiEmbeddingFirst && r <= bidiEmbeddingLast, r >= bidiIsolateFirst && r <= bidiIsolateLast:
		return true
	default:
		return false
	}
}

// cleanText makes text safe to echo back or store as a name: unsafe runes
// dropped, bounded to maxRunes.
func cleanText(value string, maxRunes int) string {
	var b strings.Builder
	count := 0
	for _, r := range value {
		if unsafeRune(r) {
			continue
		}
		if count == maxRunes {
			b.WriteString("...")
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

func errorText(err error) string {
	text := cleanText(err.Error(), maxErrorRunes)
	if text == "" {
		return "the tool failed"
	}
	return text
}

func requireLine(name, value string, maxRunes int) (string, error) {
	value, err := optionalLine(name, value, maxRunes)
	if err != nil {
		return "", err
	}
	if value == "" {
		return "", argError("%s is required", name)
	}
	return value, nil
}

// optionalLine checks a single-line value: bounded, and free of control and
// direction characters. Surrounding space is trimmed; empty is allowed.
func optionalLine(name, value string, maxRunes int) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if utf8.RuneCountInString(value) > maxRunes {
		return "", argError("%s is longer than %d characters", name, maxRunes)
	}
	if strings.ContainsFunc(value, unsafeRune) {
		return "", argError("%s must be a single line without control or text-direction characters", name)
	}
	return value, nil
}

// checkBody accepts multi-line text: newlines and tabs are fine, other
// control and direction characters are not.
func checkBody(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", argError("%s is required", argBody)
	}
	if utf8.RuneCountInString(value) > maxBodyRunes {
		return "", argError("%s is longer than %d characters", argBody, maxBodyRunes)
	}
	if strings.ContainsFunc(value, func(r rune) bool { return r != '\n' && r != '\r' && r != '\t' && unsafeRune(r) }) {
		return "", argError("%s contains control or text-direction characters", argBody)
	}
	return value, nil
}

// checkIDs validates message ids and drops repeats, keeping the agent's order.
func checkIDs(ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, argError("%s needs at least one message id", argIDs)
	}
	if len(ids) > maxIDs {
		return nil, argError("%s takes at most %d message ids", argIDs, maxIDs)
	}
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for i, raw := range ids {
		id, err := requireLine(fmt.Sprintf("%s[%d]", argIDs, i), raw, maxIDRunes)
		if err != nil {
			return nil, err
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

// checkAddresses validates recipients one address per item, so a single item
// cannot smuggle in a list ("a@x, b@y") or a header. A nil list stays nil;
// an empty one stays empty.
func checkAddresses(name string, addresses []string) ([]string, error) {
	if addresses == nil {
		return nil, nil
	}
	if len(addresses) > maxRecipients {
		return nil, argError("%s takes at most %d addresses", name, maxRecipients)
	}
	out := make([]string, 0, len(addresses))
	for i, raw := range addresses {
		field := fmt.Sprintf("%s[%d]", name, i)
		address, err := requireLine(field, raw, maxAddressRunes)
		if err != nil {
			return nil, err
		}
		if _, err := mail.ParseAddress(address); err != nil {
			return nil, argError("%s is not a single email address", field)
		}
		out = append(out, address)
	}
	return out, nil
}

// checkLabel refuses labels that carry meaning beyond a tag. Mailbox names
// move mail between folders — "outbox" would queue a message for sending, a
// send the send tier alone may only ask for — and ai-draft would make a human's
// draft editable and sendable by the agent. IMAP system flags (\Seen) and
// keywords ($Junk) are reserved as well.
func checkLabel(value string) (string, error) {
	label, err := requireLine(argLabel, value, maxLabelRunes)
	if err != nil {
		return "", err
	}
	_, isMailbox := models.ParseMailbox(label)
	if isMailbox || strings.EqualFold(label, models.AgentDraftLabel) ||
		strings.HasPrefix(label, `\`) || strings.HasPrefix(label, "$") {
		return "", argError("label %q is reserved; choose another name", label)
	}
	return label, nil
}

// parseUntil reads a snooze time: RFC 3339, or what people type ("2h",
// "tomorrow 9:00") relative to now. It must lie ahead, within maxSnoozeAhead.
func parseUntil(value string, now time.Time) (time.Time, error) {
	value, err := requireLine(argUntil, value, maxUntilRunes)
	if err != nil {
		return time.Time{}, err
	}
	until, err := time.Parse(time.RFC3339, value)
	if err != nil {
		if until, err = when.Parse(value, now); err != nil {
			return time.Time{}, errors.Wrapf(err, "%s %q is neither RFC 3339 nor a time phrase", argUntil, value)
		}
	}
	if !until.After(now) {
		return time.Time{}, argError("%s must be in the future", argUntil)
	}
	if until.After(now.Add(maxSnoozeAhead)) {
		return time.Time{}, argError("%s must be within a year", argUntil)
	}
	return until, nil
}

// marshalCompact encodes a result for the model without HTML escaping, which
// would turn every "<address>" into \u003c...\u003e noise.
func marshalCompact(value any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, errors.Wrap(err, "encode tool result")
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// errArguments marks a call refused by argument validation here, before the
// service saw it — so the refusal is recorded in the audit log by the server,
// not twice or never.
var errArguments = errors.New("invalid arguments")

// argumentError is a validation failure the agent caused and can fix. Its
// text is exactly what the agent is told; errors.Is recognises it.
type argumentError struct{ message string }

func (e argumentError) Error() string { return e.message }

func (e argumentError) Is(target error) bool { return target == errArguments }

func argError(format string, args ...any) error {
	return argumentError{message: fmt.Sprintf(format, args...)}
}
