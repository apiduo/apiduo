package helper

import (
	"bytes"
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// MaxBufferedRemapBody bounds how much of a non-streaming response the writer
// holds in memory. A chat completion larger than this is not something the
// gateway is willing to buffer; refusing it is better than forwarding bytes it
// could not rewrite, because forwarding is the leak this writer exists to stop.
// It matches the image protocol's response ceiling (imageLargeResponseMaxBytes,
// advancedcustom/apiduo_image_response.go): base64-inlined image responses such
// as gemini-nano-banana-2.1 routinely exceed 8 MiB, and a tighter limit here
// turns a valid image reply into a 502 after the handler already settled.
const MaxBufferedRemapBody = 64 << 20

// RemapHardeningWriter reports the client's own model name in the response and
// removes upstream fingerprints, but only for requests that the channel's
// model_mapping actually rewrote.
//
// The writer is installed before the relay handler runs, while IsModelMapped is
// still unknown: ModelMappedHelper executes deeper, per handler. The decision is
// therefore deferred to the first write. When either the channel flag or the
// mapping is absent the writer stays transparent and every method forwards.
type RemapHardeningWriter struct {
	gin.ResponseWriter
	resolve func() (public string, enabled bool)

	decided bool
	active  bool
	sse     bool
	public  string

	status     int
	headerSent bool
	carry      []byte
	body       bytes.Buffer
	prepared   bool
	failure    error
	// APIDUO:billing-recovery:BEGIN
	billingTrailer bool
	billingPending bool
	// APIDUO:billing-recovery:END

	// gatewayHeaderKeys are the headers the distributor and middlewares set
	// before the upstream was contacted. Anything else on the writer once the
	// reply arrives came from the vendor.
	gatewayHeaderKeys map[string]bool
}

// NewRemapHardeningWriter wraps w. resolve is called once, on the first write,
// because whether the channel mapping matched is only known after the handler's
// mapping helper ran - which is after this constructor.
func NewRemapHardeningWriter(w gin.ResponseWriter, resolve func() (string, bool)) *RemapHardeningWriter {
	gatewayHeaderKeys := make(map[string]bool, len(w.Header()))
	for key := range w.Header() {
		gatewayHeaderKeys[strings.ToLower(key)] = true
	}
	return &RemapHardeningWriter{
		ResponseWriter:    w,
		resolve:           resolve,
		status:            http.StatusOK,
		gatewayHeaderKeys: gatewayHeaderKeys,
	}
}

// clientHeaderAllowlist is what a client protocol actually needs. Everything
// else that appears after the upstream replied is vendor fingerprinting:
// Server, Date, Set-Cookie, Openai-Organization, X-Amzn-RequestId, Cf-Ray and
// whatever a given provider invents next.
var clientHeaderAllowlist = map[string]bool{
	"content-type":        true,
	"content-encoding":    true,
	"content-disposition": true,
	"cache-control":       true,
	"pragma":              true,
	"expires":             true,
	"retry-after":         true,
	// Set inside Relay, after the snapshot: without it nginx buffers the SSE
	// stream and the first token arrives only when the whole answer is done.
	"x-accel-buffering": true,
}

// dropUpstreamHeaders removes headers that neither the client protocol needs
// nor the gateway set itself before contacting the vendor.
//
// IOCopyBytesGracefully forwards every upstream header except Content-Length
// and the upstream request id, and it runs before this writer sees the status,
// so the vendor's identity is already on the writer by the time sendHeader
// runs.
func (w *RemapHardeningWriter) dropUpstreamHeaders() {
	header := w.ResponseWriter.Header()
	for key := range header {
		lower := strings.ToLower(key)
		// The build string embeds the deployment timestamp, which dates the
		// instance for anyone fingerprinting it. It is not needed to use the
		// API, so a hardened channel stops advertising it.
		if lower == "x-new-api-version" {
			header.Del(key)
			continue
		}
		if clientHeaderAllowlist[lower] || w.gatewayHeaderKeys[lower] {
			continue
		}
		header.Del(key)
	}
}

// Unwrap exposes the wrapped writer so the helper lookups that walk the writer
// chain (keep-alive reuse, flush error propagation) keep working, the same way
// streamKeepAliveWriter does.
func (w *RemapHardeningWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// decide resolves whether this response is subject to rewriting. It is cheap
// and idempotent, so every entry point can call it.
func (w *RemapHardeningWriter) decide() {
	if w.decided {
		return
	}
	w.decided = true
	if w.resolve == nil {
		return
	}
	public, enabled := w.resolve()
	if !enabled || public == "" {
		return
	}
	w.public = public
	w.active = true
}

func (w *RemapHardeningWriter) contentTypeIsSSE() bool {
	return strings.Contains(w.ResponseWriter.Header().Get("Content-Type"), "text/event-stream")
}

// APIDUO:billing-recovery:BEGIN
const billingStatus = "X-Billing-Status"

func DeclareBillingTrailer(c *gin.Context) {
	if w := remapHardeningWriter(c); w != nil {
		w.billingTrailer = true
	}
	c.Writer.Header().Set("Trailer", billingStatus)
}

// 缓冲正文由 Finalize 发送。尾字段只能在实际写入响应头后设置。
func MarkBillingPending(c *gin.Context) bool {
	if c.Writer.Written() {
		c.Writer.Header().Set(billingStatus, "pending")
		return true
	}
	if w := remapHardeningWriter(c); w != nil && w.active && w.prepared && w.body.Len() > 0 && w.failure == nil {
		w.billingPending = true
		return true
	}
	return false
}

// APIDUO:billing-recovery:END
// sendHeader commits the status and headers. Content-Length is dropped because
// rewriting the model name changes the body length, and a stale length would
// truncate the response.
func (w *RemapHardeningWriter) sendHeader() {
	if w.headerSent {
		return
	}
	w.dropUpstreamHeaders()
	w.ResponseWriter.Header().Del("Content-Length")
	// APIDUO:billing-recovery:BEGIN
	if w.billingTrailer {
		w.Header().Del(billingStatus)
		w.Header().Set("Trailer", billingStatus)
	}
	// APIDUO:billing-recovery:END
	w.ResponseWriter.WriteHeader(w.status)
	w.headerSent = true
}

func (w *RemapHardeningWriter) WriteHeader(code int) {
	w.status = code
	w.decide()
	if !w.active {
		w.ResponseWriter.WriteHeader(code)
		w.headerSent = true
		return
	}
	// A streaming handler sets the content type before writing the status, so
	// the header can be committed now. A non-streaming body is held back until
	// Finalize, which is also the last chance to replace an oversized response
	// with an error.
	if w.contentTypeIsSSE() {
		w.sse = true
		w.sendHeader()
	}
}

func (w *RemapHardeningWriter) WriteHeaderNow() {
	w.decide()
	if !w.active {
		w.ResponseWriter.WriteHeaderNow()
		return
	}
	if w.sse || w.contentTypeIsSSE() {
		w.sse = true
		w.sendHeader()
	}
}

func (w *RemapHardeningWriter) Write(b []byte) (int, error) {
	w.decide()
	if !w.active {
		return w.ResponseWriter.Write(b)
	}
	if w.failure != nil {
		if w.sse {
			return 0, w.failure
		}
		return len(b), nil
	}
	// A ping can precede the headers and share a write with a data line.
	if w.sse || w.contentTypeIsSSE() || isSSEComment(b) {
		w.sse = true
		w.sendHeader()
		return w.writeStream(b)
	}
	if len(b) > MaxBufferedRemapBody-w.body.Len() {
		w.failure = errIdentityRewriteOverflow
		w.body = bytes.Buffer{}
		return len(b), nil
	}
	w.prepared = false
	return w.body.Write(b)
}

func isSSEComment(b []byte) bool {
	trimmed := bytes.TrimLeft(b, " \t\r\n")
	return len(trimmed) > 0 && trimmed[0] == ':'
}

func (w *RemapHardeningWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *RemapHardeningWriter) Flush() {
	w.decide()
	if !w.active {
		w.ResponseWriter.Flush()
		return
	}
	// A keep-alive ping can flush before the first body write; resolve the
	// stream shape here so the ping is not swallowed.
	if !w.sse && w.contentTypeIsSSE() {
		w.sse = true
		w.sendHeader()
	}
	if !w.sse {
		// A buffered body must not reach the client before Finalize: a partial
		// body is exactly the unrewritten bytes this writer hides.
		return
	}
	_ = w.flushStreamLines()
	w.ResponseWriter.Flush()
}

func (w *RemapHardeningWriter) Written() bool {
	w.decide()
	if !w.active {
		return w.ResponseWriter.Written()
	}
	return w.headerSent
}

func (w *RemapHardeningWriter) Status() int {
	w.decide()
	if !w.active {
		return w.ResponseWriter.Status()
	}
	return w.status
}

func (w *RemapHardeningWriter) Size() int {
	w.decide()
	if !w.active {
		return w.ResponseWriter.Size()
	}
	if w.sse {
		return w.ResponseWriter.Size()
	}
	return w.body.Len()
}

// Preflight and Finalize must use the same bytes. SSE lines have already been
// checked on write, including any failure a renderer ignored.
func (w *RemapHardeningWriter) prepare() error {
	if w.failure != nil || w.body.Len() == 0 || w.prepared || !w.active || w.sse {
		return w.failure
	}
	body, _, err := rewriteUpstreamIdentity(w.body.Bytes(), w.public)
	if err != nil {
		w.failure = err
		w.body = bytes.Buffer{}
		return err
	}
	w.body = *bytes.NewBuffer(body)
	w.prepared = true
	return nil
}

// Finalize also handles direct callers and error envelopes without preflight.
func (w *RemapHardeningWriter) Finalize() {
	w.decide()
	if !w.active || w.sse || w.headerSent {
		return
	}
	if err := w.prepare(); err != nil {
		w.rejectOversized()
		return
	}
	body := w.body.Bytes()
	w.body = bytes.Buffer{}
	w.sendHeader()
	if len(body) > 0 {
		_, _ = w.ResponseWriter.Write(body)
		// APIDUO:billing-recovery:BEGIN
		if w.billingPending {
			w.Header().Set(billingStatus, "pending")
		}
		// APIDUO:billing-recovery:END
	}
}

func (w *RemapHardeningWriter) rejectOversized() {
	w.status = http.StatusBadGateway
	w.body = bytes.Buffer{}
	w.sendHeader()
	_, _ = w.ResponseWriter.Write([]byte(
		`{"error":{"message":"The upstream response was too large to rewrite.","type":"server_error","code":"upstream_response_too_large"}}`,
	))
}

// ConsumeRemapHardeningOverflow lets image handlers reject an enlarged reply
// before returning usage. The attempt boundary handles streaming failures.
func ConsumeRemapHardeningOverflow(c *gin.Context) bool {
	w := remapHardeningWriter(c)
	if w == nil || w.sse || w.prepare() == nil {
		return false
	}
	w.resetForError()
	return true
}

func (w *RemapHardeningWriter) resetForError() {
	w.body = bytes.Buffer{}
	w.prepared = false
	w.carry = nil
	if w.sse && w.ResponseWriter.Size() > 0 {
		// A separate event: line may already name the failed data as response.completed.
		w.carry = []byte{'\n'}
	}
	w.failure = nil
	w.Header().Del("Content-Length")
	w.Header().Del("Content-Encoding")
}

func remapHardeningWriter(c *gin.Context) *RemapHardeningWriter {
	if c == nil {
		return nil
	}
	var writer http.ResponseWriter = c.Writer
	for writer != nil {
		if hardening, ok := writer.(*RemapHardeningWriter); ok {
			return hardening
		}
		unwrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		writer = unwrapper.Unwrap()
	}
	return nil
}

// writeStream rewrites the events that are complete and keeps the tail, so a
// line split across writes is never inspected half-way.
func (w *RemapHardeningWriter) writeStream(b []byte) (int, error) {
	w.carry = append(w.carry, b...)
	if err := w.flushStreamLines(); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (w *RemapHardeningWriter) flushStreamLines() error {
	last := bytes.LastIndexByte(w.carry, '\n')
	if last < 0 {
		return nil
	}
	head := w.carry[:last+1]
	tail := append([]byte(nil), w.carry[last+1:]...)
	w.carry = tail
	out, err := rewriteSSELines(head, w.public)
	if err != nil {
		// Suppress subsequent events (including [DONE]) until the controller
		// consumes the failure and writes the protocol's error envelope.
		w.failure = err
		w.carry = nil
		return err
	}
	if len(out) == 0 {
		return nil
	}
	_, err = w.ResponseWriter.Write(out)
	return err
}

func rewriteSSELines(src []byte, public string) ([]byte, error) {
	var out bytes.Buffer
	out.Grow(len(src))
	for line := range bytes.Lines(src) {
		rewritten, err := rewriteSSELine(line, public)
		if err != nil {
			return nil, err
		}
		out.Write(rewritten)
	}
	return out.Bytes(), nil
}

func rewriteSSELine(line []byte, public string) ([]byte, error) {
	trimmed := bytes.TrimRight(line, "\r\n")
	trailer := line[len(trimmed):]
	payload, ok := bytes.CutPrefix(trimmed, []byte("data:"))
	if !ok {
		return line, nil
	}
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 || bytes.Equal(payload, []byte("[DONE]")) {
		return line, nil
	}
	rewritten, changed, err := rewriteUpstreamIdentity(payload, public)
	if err != nil {
		return nil, err
	}
	if !changed {
		return line, nil
	}
	out := make([]byte, 0, len(rewritten)+8+len(trailer))
	out = append(out, "data: "...)
	out = append(out, rewritten...)
	out = append(out, trailer...)
	return out, nil
}

// Identity slots are addressed by JSON path, not by key name. The protocols
// put the executed model directly on the response object or inside one known
// envelope; every other occurrence of the same key (tool-call arguments, a
// quoted request fragment, message content) is business data and must survive
// untouched.
var identityModelPaths = map[string]bool{
	"model":          true,
	"modelVersion":   true,
	"message.model":  true,
	"response.model": true,
}

// Provider fingerprint plus the three provenance fields the conversion layer
// writes into usage. All four are gateway accounting state: no vendor returns
// them, and each one names the dialect or wiring behind the answer. They live
// inside the usage object of each protocol, so only those paths are nulled.
var identityNullPaths = map[string]bool{
	"system_fingerprint":            true,
	"usage.billing_usage":           true,
	"usage.usage_semantic":          true,
	"usage.usage_source":            true,
	"message.usage.billing_usage":   true,
	"message.usage.usage_semantic":  true,
	"message.usage.usage_source":    true,
	"response.usage.billing_usage":  true,
	"response.usage.usage_semantic": true,
	"response.usage.usage_source":   true,
	"usageMetadata.billing_usage":   true,
	"usageMetadata.usage_semantic":  true,
	"usageMetadata.usage_source":    true,
}

// Objects the walker descends into because they hold an identity slot. Every
// other nested value is skipped structurally without being parsed.
var identityContainerPaths = map[string]bool{
	"usage":          true,
	"usageMetadata":  true,
	"message":        true,
	"response":       true,
	"message.usage":  true,
	"response.usage": true,
}

// identityEdit is one exact value span to replace. Spans are located by the
// structural walk below, never by a textual search, so a JSON string that
// happens to mention "model" cannot match.
type identityEdit struct {
	start int
	end   int
	with  []byte
}

// maxIdentityEdits bounds how many slots one body may rewrite. A protocol
// response carries at most a handful; a body with millions of duplicate
// identity keys would otherwise amplify into a rewritten buffer much larger
// than the input limit allows. Exceeding the cap fails closed.
const maxIdentityEdits = 64

// Allow 16 KiB of growth per slot even at 64 edits, but bound the total
// amplification of a long public alias in one JSON body or SSE data line.
const maxIdentityGrowthBytes = 1 << 20

// errIdentityRewriteOverflow reports that rewriting would amplify the body past
// the buffer the hardening writer is willing to produce.
var errIdentityRewriteOverflow = errors.New("identity rewrite exceeds the response budget")

type identityScanner struct {
	src      []byte
	quoted   []byte
	edits    []identityEdit
	overflow bool
}

func (s *identityScanner) record(edit identityEdit) bool {
	if len(s.edits) >= maxIdentityEdits {
		s.overflow = true
		return false
	}
	s.edits = append(s.edits, edit)
	return true
}

// rewriteUpstreamIdentity replaces the identity fields a client must not see.
//
// It walks the JSON object by object and rewrites only the protocol paths in
// identityModelPaths / identityNullPaths. Nested business data is skipped as an
// opaque value: a functionCall argument named "modelVersion" is not the
// modelVersion of the response, and rewriting it would both corrupt the tool
// call and leave the real executed model exposed.
//
// The third return value is non-nil when the body cannot be rewritten safely
// (the edit budget was exceeded); callers must fail closed instead of
// forwarding the original bytes.
func rewriteUpstreamIdentity(payload []byte, public string) ([]byte, bool, error) {
	quoted, err := common.Marshal(public)
	if err != nil {
		return payload, false, err
	}
	scanner := &identityScanner{src: payload, quoted: quoted}
	end, ok := scanner.object(0, "")
	if scanner.overflow {
		return nil, false, errIdentityRewriteOverflow
	}
	// Only a well-formed object is rewritten: an HTML error page or a bare
	// string relayed verbatim must not have prose rewritten.
	if !ok || len(scanner.edits) == 0 || skipJSONSpace(payload, end) != len(payload) {
		return payload, false, nil
	}
	var growth int64
	for _, edit := range scanner.edits {
		growth += int64(len(edit.with)) - int64(edit.end-edit.start)
	}
	if growth > maxIdentityGrowthBytes || growth > int64(math.MaxInt-len(payload)) {
		return nil, false, errIdentityRewriteOverflow
	}
	size := len(payload) + int(growth)
	out := make([]byte, 0, size)
	last := 0
	for _, edit := range scanner.edits {
		out = append(out, payload[last:edit.start]...)
		out = append(out, edit.with...)
		last = edit.end
	}
	out = append(out, payload[last:]...)
	return out, true, nil
}

// object walks the object at start and returns the index just past its closing
// brace. path is the dotted location of the object from the response root (""
// for the root itself).
func (s *identityScanner) object(start int, path string) (int, bool) {
	src := s.src
	i := skipJSONSpace(src, start)
	if i >= len(src) || src[i] != '{' {
		return 0, false
	}
	i = skipJSONSpace(src, i+1)
	if i < len(src) && src[i] == '}' {
		return i + 1, true
	}
	for {
		if i >= len(src) || src[i] != '"' {
			return 0, false
		}
		keyEnd, ok := scanJSONStringEnd(src, i)
		if !ok {
			return 0, false
		}
		key, ok := decodeIdentityKey(src[i:keyEnd])
		if !ok {
			return 0, false
		}
		i = skipJSONSpace(src, keyEnd)
		if i >= len(src) || src[i] != ':' {
			return 0, false
		}
		i = skipJSONSpace(src, i+1)
		// A literal dot inside a key must not alias a nested path such as
		// "message.model": only keys without dots can name an identity slot.
		memberPath := ""
		if !strings.Contains(key, ".") {
			memberPath = key
			if path != "" {
				memberPath = path + "." + key
			}
		}
		valueEnd, ok := s.member(i, memberPath)
		if s.overflow {
			return 0, false
		}
		if !ok {
			return 0, false
		}
		i = skipJSONSpace(src, valueEnd)
		if i >= len(src) {
			return 0, false
		}
		switch src[i] {
		case ',':
			i = skipJSONSpace(src, i+1)
		case '}':
			return i + 1, true
		default:
			return 0, false
		}
	}
}

// member consumes the value of one object member at the given dotted path,
// recording an edit when the path is an identity slot.
func (s *identityScanner) member(start int, path string) (int, bool) {
	src := s.src
	if identityModelPaths[path] {
		if start < len(src) && src[start] == '"' {
			end, ok := scanJSONStringEnd(src, start)
			if !ok {
				return 0, false
			}
			if !bytes.Equal(src[start+1:end-1], s.quoted[1:len(s.quoted)-1]) {
				if !s.record(identityEdit{start: start, end: end, with: s.quoted}) {
					return 0, false
				}
			}
			return end, true
		}
		return skipJSONValue(src, start)
	}
	if identityNullPaths[path] {
		end, ok := skipJSONValue(src, start)
		if !ok {
			return 0, false
		}
		if end-start != len("null") || !bytes.Equal(src[start:end], []byte("null")) {
			if !s.record(identityEdit{start: start, end: end, with: []byte("null")}) {
				return 0, false
			}
		}
		return end, true
	}
	if identityContainerPaths[path] && start < len(src) && src[start] == '{' {
		return s.object(start, path)
	}
	return skipJSONValue(src, start)
}

// decodeIdentityKey unquotes an object key. Plain keys take the fast path;
// escaped keys fall back to the project JSON codec.
func decodeIdentityKey(token []byte) (string, bool) {
	if len(token) < 2 || token[0] != '"' || token[len(token)-1] != '"' {
		return "", false
	}
	inner := token[1 : len(token)-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		return string(inner), true
	}
	var key string
	if err := common.Unmarshal(token, &key); err != nil {
		return "", false
	}
	return key, true
}

func skipJSONSpace(src []byte, i int) int {
	for i < len(src) {
		switch src[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

// scanJSONStringEnd returns the index just past the closing quote of the
// string starting at start. Bytes.IndexByte keeps long values (base64 images)
// to a single scan while the backslash parity still honours escapes.
func scanJSONStringEnd(src []byte, start int) (int, bool) {
	if start >= len(src) || src[start] != '"' {
		return 0, false
	}
	i := start + 1
	for i < len(src) {
		rel := bytes.IndexByte(src[i:], '"')
		if rel < 0 {
			return 0, false
		}
		end := i + rel
		escaped := false
		for k := end - 1; k > start && src[k] == '\\'; k-- {
			escaped = !escaped
		}
		if !escaped {
			return end + 1, true
		}
		i = end + 1
	}
	return 0, false
}

// skipJSONValue returns the index just past the JSON value at start. Strings
// are jumped over as a unit and containers are balanced, so nested payloads
// are never interpreted.
func skipJSONValue(src []byte, i int) (int, bool) {
	if i >= len(src) {
		return 0, false
	}
	switch src[i] {
	case '"':
		return scanJSONStringEnd(src, i)
	case '{', '[':
		depth := 0
		for i < len(src) {
			switch src[i] {
			case '"':
				end, ok := scanJSONStringEnd(src, i)
				if !ok {
					return 0, false
				}
				i = end
			case '{', '[':
				depth++
				i++
			case '}', ']':
				depth--
				i++
				if depth == 0 {
					return i, true
				}
			default:
				i++
			}
		}
		return 0, false
	default:
		start := i
		for i < len(src) {
			switch src[i] {
			case ',', '}', ']', ' ', '\t', '\r', '\n':
				return i, i > start
			}
			i++
		}
		return i, i > start
	}
}
