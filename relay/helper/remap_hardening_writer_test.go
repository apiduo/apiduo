package helper

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func decodeObject(t *testing.T, payload []byte) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := common.Unmarshal(payload, &obj); err != nil {
		t.Fatalf("decode rewritten payload: %v", err)
	}
	return obj
}

func TestRewriteUpstreamIdentityRewritesModelPerProtocol(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		assert  func(t *testing.T, obj map[string]any)
	}{
		{
			name:    "openai chat completion",
			payload: `{"id":"chatcmpl-1","object":"chat.completion","model":"deepseek-v3-250101","choices":[]}`,
			assert: func(t *testing.T, obj map[string]any) {
				if got := obj["model"]; got != "acme-pro" {
					t.Fatalf("model = %v, want acme-pro", got)
				}
			},
		},
		{
			name:    "claude message start",
			payload: `{"type":"message_start","message":{"id":"msg_1","model":"claude-sonnet-4-5-20250929","content":[]}}`,
			assert: func(t *testing.T, obj map[string]any) {
				message, _ := obj["message"].(map[string]any)
				if got := message["model"]; got != "acme-pro" {
					t.Fatalf("message.model = %v, want acme-pro", got)
				}
			},
		},
		{
			name:    "gemini model version",
			payload: `{"candidates":[],"modelVersion":"gemini-2.5-pro"}`,
			assert: func(t *testing.T, obj map[string]any) {
				if got := obj["modelVersion"]; got != "acme-pro" {
					t.Fatalf("modelVersion = %v, want acme-pro", got)
				}
			},
		},
		{
			name:    "responses object",
			payload: `{"type":"response.created","response":{"id":"resp_1","model":"gpt-5-2025-08-07"}}`,
			assert: func(t *testing.T, obj map[string]any) {
				response, _ := obj["response"].(map[string]any)
				if got := response["model"]; got != "acme-pro" {
					t.Fatalf("response.model = %v, want acme-pro", got)
				}
			},
		},
		{
			name:    "fingerprint is nulled",
			payload: `{"model":"deepseek-v3","system_fingerprint":"fp_abc123"}`,
			assert: func(t *testing.T, obj map[string]any) {
				if value, exists := obj["system_fingerprint"]; !exists || value != nil {
					t.Fatalf("system_fingerprint = %v (exists=%v), want nil", value, exists)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rewritten, changed, err := rewriteUpstreamIdentity([]byte(tc.payload), "acme-pro")
			if err != nil {
				t.Fatalf("rewrite error: %v", err)
			}
			if !changed {
				t.Fatalf("payload was not rewritten")
			}
			tc.assert(t, decodeObject(t, rewritten))
		})
	}
}

func TestRewriteUpstreamIdentityLeavesContentAlone(t *testing.T) {
	payload := `{"model":"deepseek-v3","choices":[{"message":{"content":"the model deepseek-v3 said hi"}}]}`
	rewritten, changed, err := rewriteUpstreamIdentity([]byte(payload), "acme-pro")
	if err != nil || !changed {
		t.Fatalf("model field should have been rewritten: changed=%v err=%v", changed, err)
	}
	obj := decodeObject(t, rewritten)
	choices, _ := obj["choices"].([]any)
	first, _ := choices[0].(map[string]any)
	message, _ := first["message"].(map[string]any)
	if got := message["content"]; got != "the model deepseek-v3 said hi" {
		t.Fatalf("content changed to %v", got)
	}
}

func TestRewriteUpstreamIdentityNoopCases(t *testing.T) {
	cases := []struct {
		name    string
		payload string
	}{
		{name: "no model field", payload: `{"choices":[]}`},
		{name: "model already public", payload: `{"model":"acme-pro"}`},
		{name: "not json", payload: `data: [DONE]`},
		{name: "model is not a string", payload: `{"model":null}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rewritten, changed, err := rewriteUpstreamIdentity([]byte(tc.payload), "acme-pro")
			if err != nil {
				t.Fatalf("rewrite error: %v", err)
			}
			if changed {
				t.Fatalf("payload should not be rewritten, got %s", rewritten)
			}
			if string(rewritten) != tc.payload {
				t.Fatalf("payload mutated: %s", rewritten)
			}
		})
	}
}

func TestRewriteSSELinesKeepsEnvelope(t *testing.T) {
	src := "event: message_start\n" +
		`data: {"type":"message_start","message":{"model":"deepseek-v3"}}` + "\n\n" +
		"data: [DONE]\n\n"
	rewritten, err := rewriteSSELines([]byte(src), "acme-pro")
	require.NoError(t, err)
	out := string(rewritten)

	for _, want := range []string{"event: message_start\n", `"model":"acme-pro"`, "data: [DONE]\n\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q: %q", want, out)
		}
	}
	if strings.Contains(out, "deepseek-v3") {
		t.Fatalf("upstream model leaked: %q", out)
	}
}

func newHardeningContext(t *testing.T, hardening, mapped bool) (*RemapHardeningWriter, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	writer := NewRemapHardeningWriter(c.Writer, func() (string, bool) {
		return "acme-pro", hardening && mapped
	})
	c.Writer = writer
	return writer, rec
}

func TestRemapHardeningWriterTransparentWhenDisabled(t *testing.T) {
	for _, tc := range []struct {
		name      string
		hardening bool
		mapped    bool
	}{
		{name: "flag off", hardening: false, mapped: true},
		{name: "mapping missed", hardening: true, mapped: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writer, rec := newHardeningContext(t, tc.hardening, tc.mapped)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = writer.Write([]byte(`{"model":"deepseek-v3-250101"}`))
			writer.Finalize()
			if !strings.Contains(rec.Body.String(), "deepseek-v3-250101") {
				t.Fatalf("expected untouched body, got %q", rec.Body.String())
			}
		})
	}
}

func TestRemapHardeningWriterRewritesBufferedBody(t *testing.T) {
	writer, rec := newHardeningContext(t, true, true)
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write([]byte(`{"object":"chat.completion","model":"deepseek-v3-250101"}`))
	if rec.Body.Len() != 0 {
		t.Fatalf("body reached the client before Finalize: %q", rec.Body.String())
	}
	writer.Finalize()
	body := rec.Body.String()
	if !strings.Contains(body, `"model":"acme-pro"`) {
		t.Fatalf("model not rewritten: %q", body)
	}
	if strings.Contains(body, "deepseek-v3-250101") {
		t.Fatalf("upstream model leaked: %q", body)
	}
}

func TestRemapHardeningWriterRewritesSplitSSE(t *testing.T) {
	writer, rec := newHardeningContext(t, true, true)
	writer.Header().Set("Content-Type", "text/event-stream")
	writer.WriteHeader(http.StatusOK)

	_, _ = writer.Write([]byte(`data: {"model":"deep`))
	if rec.Body.Len() != 0 {
		t.Fatalf("partial event was flushed early: %q", rec.Body.String())
	}
	_, _ = writer.Write([]byte("seek-v3\"}\n\n"))
	writer.Flush()
	writer.Finalize()

	body := rec.Body.String()
	if !strings.Contains(body, `"model":"acme-pro"`) {
		t.Fatalf("model not rewritten: %q", body)
	}
	if strings.Contains(body, "deepseek-v3") {
		t.Fatalf("upstream model leaked: %q", body)
	}
}

func TestRemapHardeningWriterBuffersImageSizedBody(t *testing.T) {
	writer, rec := newHardeningContext(t, true, true)
	writer.Header().Set("Content-Type", "application/json")
	writer.status = http.StatusOK
	// Base64-inlined image replies (e.g. gemini-nano-banana-2.1, 3.7–10 MB per
	// call) cross the old 8 MiB ceiling; the writer must buffer and rewrite them
	// instead of returning a 502 after the handler already settled.
	payload := `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"` +
		strings.Repeat("A", 10<<20) +
		`"}}]}}],"modelVersion":"google/gemini-nano-banana-2.1"}`
	_, _ = writer.Write([]byte(payload))
	writer.Finalize()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"modelVersion":"acme-pro"`) {
		t.Fatalf("modelVersion not rewritten in image-sized body")
	}
	if strings.Contains(body, "gemini-nano-banana-2.1") {
		t.Fatalf("upstream model leaked in image-sized body")
	}
}

func TestRemapHardeningWriterRejectsOversizedBody(t *testing.T) {
	writer, rec := newHardeningContext(t, true, true)
	writer.Header().Set("Content-Type", "application/json")
	writer.status = http.StatusOK
	writer.body.Write(make([]byte, MaxBufferedRemapBody))
	_, _ = writer.Write([]byte("x"))
	writer.Finalize()
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "acme-pro") {
		t.Fatalf("oversized path must not forward buffered bytes: %q", rec.Body.String())
	}
}

func TestRemapHardeningWriterCoversGinJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writer := NewRemapHardeningWriter(c.Writer, func() (string, bool) {
		return "acme-pro", true
	})
	c.Writer = writer

	c.JSON(http.StatusOK, gin.H{"object": "chat.completion", "model": "deepseek-v3-250101"})
	if rec.Body.Len() != 0 {
		t.Fatalf("gin.JSON reached the client before Finalize: %q", rec.Body.String())
	}
	writer.Finalize()

	body := rec.Body.String()
	if !strings.Contains(body, `"model":"acme-pro"`) {
		t.Fatalf("model not rewritten: %q", body)
	}
	if strings.Contains(body, "deepseek-v3-250101") {
		t.Fatalf("upstream model leaked: %q", body)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestRemapHardeningWriterPassesKeepAliveThrough(t *testing.T) {
	writer, rec := newHardeningContext(t, true, true)
	// The ping arrives before any handler set a content type.
	if _, err := writer.Write([]byte(": PING\n\n")); err != nil {
		t.Fatalf("ping write failed: %v", err)
	}
	if !strings.Contains(rec.Body.String(), "PING") {
		t.Fatalf("keep-alive was buffered: %q", rec.Body.String())
	}
	writer.Flush()

	_, _ = writer.Write([]byte("data: {\"model\":\"deepseek-v3\"}\n\n"))
	writer.Finalize()
	body := rec.Body.String()
	if !strings.Contains(body, `"model":"acme-pro"`) {
		t.Fatalf("model not rewritten after ping: %q", body)
	}
	if strings.Contains(body, "deepseek-v3") {
		t.Fatalf("upstream model leaked: %q", body)
	}
}

// newHardeningContextB mirrors newHardeningContext for benchmarks, which take
// *testing.B and cannot call a *testing.T helper.
func newHardeningContextB(b *testing.B, hardening, mapped bool) (*RemapHardeningWriter, *httptest.ResponseRecorder) {
	b.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writer := NewRemapHardeningWriter(c.Writer, func() (string, bool) {
		return "acme-pro", hardening && mapped
	})
	c.Writer = writer
	return writer, rec
}

func TestRewriteUpstreamIdentityClearsBillingUsage(t *testing.T) {
	// The Claude/Gemini conversion records which dialect produced the usage.
	// It is an object, so nulling has to balance braces rather than quotes.
	payload := []byte(`{"type":"message","model":"deepseek-v3","usage":{"input_tokens":1,"billing_usage":{"source":"oai_chat","semantic":"openai","openai_usage":{"prompt_tokens":1}}}}`)
	out, changed, err := rewriteUpstreamIdentity(payload, "acme-pro")
	if err != nil {
		t.Fatalf("rewrite error: %v", err)
	}
	if !changed {
		t.Fatal("expected a rewrite")
	}
	if strings.Contains(string(out), "oai_chat") || strings.Contains(string(out), "openai_usage") {
		t.Fatalf("conversion metadata leaked: %s", out)
	}
	if !strings.Contains(string(out), `"billing_usage":null`) {
		t.Fatalf("billing_usage not nulled: %s", out)
	}
	var probe map[string]any
	if err := common.Unmarshal(out, &probe); err != nil {
		t.Fatalf("rewritten payload is not valid JSON: %v", err)
	}
	if tokens := probe["usage"].(map[string]any)["input_tokens"]; tokens != float64(1) {
		t.Fatalf("usage member damaged: %v", tokens)
	}
}

func TestRewriteUpstreamIdentityIgnoresKeyNamesInContent(t *testing.T) {
	// A message that merely mentions the key must survive untouched.
	payload := []byte(`{"model":"deepseek-v3","choices":[{"message":{"content":"we log billing_usage: nowhere"}}]}`)
	out, _, err := rewriteUpstreamIdentity(payload, "acme-pro")
	if err != nil {
		t.Fatalf("rewrite error: %v", err)
	}
	if !strings.Contains(string(out), "billing_usage: nowhere") {
		t.Fatalf("content was damaged: %s", out)
	}
}

func TestRewriteUpstreamIdentityClearsUsageProvenance(t *testing.T) {
	// dto.Usage carries three internal markers besides the fingerprint. None is
	// a vendor field; all of them name the dialect behind the numbers.
	payload := []byte(`{"model":"deepseek-v3","usage":{"prompt_tokens":7,"usage_semantic":"anthropic","usage_source":"anthropic","billing_usage":{"source":"claude_messages","semantic":"anthropic"}}}`)
	out, changed, err := rewriteUpstreamIdentity(payload, "acme-pro")
	if err != nil {
		t.Fatalf("rewrite error: %v", err)
	}
	if !changed {
		t.Fatal("expected a rewrite")
	}
	text := string(out)
	for _, leaked := range []string{"anthropic", "claude_messages"} {
		if strings.Contains(text, leaked) {
			t.Fatalf("%s leaked: %s", leaked, text)
		}
	}
	if !strings.Contains(text, `"prompt_tokens":7`) {
		t.Fatalf("token count damaged: %s", text)
	}
	var probe map[string]any
	if err := common.Unmarshal(out, &probe); err != nil {
		t.Fatalf("not valid JSON: %v", err)
	}
	usage := probe["usage"].(map[string]any)
	for _, key := range []string{"usage_semantic", "usage_source", "billing_usage"} {
		if usage[key] != nil {
			t.Fatalf("%s should be null, got %v", key, usage[key])
		}
	}
}

func TestRewriteUpstreamIdentityIgnoresNestedModelKeys(t *testing.T) {
	// Gemini native responses are relayed byte-for-byte after parsing, so a
	// functionCall argument named modelVersion can appear before the response's
	// own modelVersion. Only the top-level field is identity; the tool
	// argument is the model's output and must stay intact.
	payload := []byte(`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"lookup","args":{"modelVersion":"keep-version","model":"keep-model","billing_usage":"keep-usage"}}}]}}],"usageMetadata":{"promptTokenCount":3,"billing_usage":{"source":"gemini_chat"},"modelVersion":"is-not-identity-here"},"modelVersion":"google/gemini-nano-banana-2.1"}`)
	out, changed, err := rewriteUpstreamIdentity(payload, "acme-pro")
	if err != nil {
		t.Fatalf("rewrite error: %v", err)
	}
	if !changed {
		t.Fatal("expected a rewrite")
	}
	var probe map[string]any
	if err := common.Unmarshal(out, &probe); err != nil {
		t.Fatalf("rewritten payload is not valid JSON: %v", err)
	}
	if got := probe["modelVersion"]; got != "acme-pro" {
		t.Fatalf("top-level modelVersion = %v, want acme-pro", got)
	}
	if strings.Contains(string(out), "google/gemini-nano-banana-2.1") {
		t.Fatalf("executed model leaked: %s", out)
	}
	usage := probe["usageMetadata"].(map[string]any)
	if usage["billing_usage"] != nil {
		t.Fatalf("usageMetadata.billing_usage should be null, got %v", usage["billing_usage"])
	}
	if usage["modelVersion"] != "is-not-identity-here" {
		t.Fatalf("usageMetadata.modelVersion is not an identity slot and was damaged: %v", usage["modelVersion"])
	}
	args := probe["candidates"].([]any)[0].(map[string]any)["content"].(map[string]any)["parts"].([]any)[0].(map[string]any)["functionCall"].(map[string]any)["args"].(map[string]any)
	for key, want := range map[string]string{
		"modelVersion":  "keep-version",
		"model":         "keep-model",
		"billing_usage": "keep-usage",
	} {
		if args[key] != want {
			t.Fatalf("functionCall.args.%s changed to %v, want %s", key, args[key], want)
		}
	}
}

func TestRewriteUpstreamIdentityRewritesEnvelopeIdentityOnly(t *testing.T) {
	// Claude message_start carries the model under message, Responses events
	// carry it under response; nested tool inputs with the same keys must not
	// be touched.
	cases := []struct {
		name    string
		payload string
		assert  func(t *testing.T, obj map[string]any)
	}{
		{
			name:    "claude message_start",
			payload: `{"type":"message_start","message":{"model":"claude-sonnet-4-5","content":[{"type":"tool_use","input":{"model":"keep"}}],"usage":{"billing_usage":{"source":"claude_messages"}}}}`,
			assert: func(t *testing.T, obj map[string]any) {
				message := obj["message"].(map[string]any)
				if message["model"] != "acme-pro" {
					t.Fatalf("message.model = %v, want acme-pro", message["model"])
				}
				input := message["content"].([]any)[0].(map[string]any)["input"].(map[string]any)
				if input["model"] != "keep" {
					t.Fatalf("tool input model changed to %v", input["model"])
				}
				if message["usage"].(map[string]any)["billing_usage"] != nil {
					t.Fatalf("message.usage.billing_usage should be null")
				}
			},
		},
		{
			name:    "responses completed event",
			payload: `{"type":"response.completed","response":{"id":"resp_1","model":"gpt-5","usage":{"usage_semantic":"openai","usage_source":"oai_chat","billing_usage":{"source":"oai_chat"}},"output":[{"type":"function_call","arguments":"{\"model\":\"keep\"}","name":"model"}]}}`,
			assert: func(t *testing.T, obj map[string]any) {
				response := obj["response"].(map[string]any)
				if response["model"] != "acme-pro" {
					t.Fatalf("response.model = %v, want acme-pro", response["model"])
				}
				usage := response["usage"].(map[string]any)
				for _, key := range []string{"usage_semantic", "usage_source", "billing_usage"} {
					if usage[key] != nil {
						t.Fatalf("response.usage.%s should be null, got %v", key, usage[key])
					}
				}
				output := response["output"].([]any)[0].(map[string]any)
				if output["name"] != "model" || output["arguments"] != `{"model":"keep"}` {
					t.Fatalf("response output damaged: %v", output)
				}
			},
		},
		{
			name:    "gemini usage metadata",
			payload: `{"candidates":[],"usageMetadata":{"promptTokenCount":3,"billing_usage":{"source":"gemini_chat"}},"modelVersion":"gemini-2.5-pro"}`,
			assert: func(t *testing.T, obj map[string]any) {
				if obj["modelVersion"] != "acme-pro" {
					t.Fatalf("modelVersion = %v, want acme-pro", obj["modelVersion"])
				}
				if obj["usageMetadata"].(map[string]any)["billing_usage"] != nil {
					t.Fatalf("usageMetadata.billing_usage should be null")
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rewritten, changed, err := rewriteUpstreamIdentity([]byte(tc.payload), "acme-pro")
			if err != nil {
				t.Fatalf("rewrite error: %v", err)
			}
			if !changed {
				t.Fatalf("payload was not rewritten")
			}
			tc.assert(t, decodeObject(t, rewritten))
		})
	}
}

func TestRewriteUpstreamIdentityClearsProvenanceInNestedUsage(t *testing.T) {
	// message_start (Claude) and usageMetadata (Gemini) each carry a usage
	// object; the provenance fields there are gateway accounting state too.
	cases := []struct {
		name    string
		payload string
		object  []string
	}{
		{
			name:    "claude message usage",
			payload: `{"type":"message_start","message":{"model":"claude-sonnet-4-5","usage":{"input_tokens":1,"usage_semantic":"anthropic","usage_source":"claude_messages","billing_usage":{"source":"claude_messages"}}}}`,
			object:  []string{"message", "usage"},
		},
		{
			name:    "gemini usage metadata",
			payload: `{"candidates":[],"usageMetadata":{"promptTokenCount":3,"usage_semantic":"gemini","usage_source":"gemini_chat","billing_usage":{"source":"gemini_chat"}},"modelVersion":"gemini-2.5-pro"}`,
			object:  []string{"usageMetadata"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, changed, err := rewriteUpstreamIdentity([]byte(tc.payload), "acme-pro")
			if err != nil || !changed {
				t.Fatalf("rewrite: changed=%v err=%v", changed, err)
			}
			var probe map[string]any
			if err := common.Unmarshal(out, &probe); err != nil {
				t.Fatalf("not valid JSON: %v", err)
			}
			container := probe
			for _, step := range tc.object {
				container = container[step].(map[string]any)
			}
			for _, key := range []string{"usage_semantic", "usage_source", "billing_usage"} {
				if value, exists := container[key]; !exists || value != nil {
					t.Fatalf("%s should be present and null, got %v (exists=%v)", key, value, exists)
				}
			}
		})
	}
}

func TestRewriteUpstreamIdentityKeepsLiteralDottedKeys(t *testing.T) {
	// Dotted names are ordinary JSON keys, not a path: a key that literally
	// contains a dot (or decodes to one) must not alias "message.model" or
	// "usage.billing_usage".
	payload := []byte(`{"message.model":"keep-1","usage.billing_usage":"keep-2","message\u002emodel":"keep-3","model":"deepseek-v3","usage":{"billing_usage":{"source":"oai_chat"}}}`)
	out, changed, err := rewriteUpstreamIdentity(payload, "acme-pro")
	if err != nil || !changed {
		t.Fatalf("rewrite: changed=%v err=%v", changed, err)
	}
	text := string(out)
	for _, keep := range []string{`"message.model":"keep-1"`, `"usage.billing_usage":"keep-2"`, `"message\u002emodel":"keep-3"`} {
		if !strings.Contains(text, keep) {
			t.Fatalf("%s was rewritten or dropped: %s", keep, text)
		}
	}
	var probe map[string]any
	if err := common.Unmarshal(out, &probe); err != nil {
		t.Fatalf("not valid JSON: %v", err)
	}
	if probe["model"] != "acme-pro" {
		t.Fatalf("model = %v, want acme-pro", probe["model"])
	}
	if probe["usage"].(map[string]any)["billing_usage"] != nil {
		t.Fatalf("real usage.billing_usage should be null")
	}
}

func TestRewriteUpstreamIdentityFailsClosedOnEditBudget(t *testing.T) {
	// Millions of duplicate identity keys would otherwise amplify the output
	// far past the input; past the budget the rewrite fails closed instead of
	// allocating or forwarding unrewritten bytes.
	var builder strings.Builder
	builder.WriteByte('{')
	for i := range maxIdentityEdits + 1 {
		if i > 0 {
			builder.WriteByte(',')
		}
		builder.WriteString(`"model":"a"`)
	}
	builder.WriteByte('}')
	out, changed, err := rewriteUpstreamIdentity([]byte(builder.String()), "acme-pro")
	if err == nil {
		t.Fatalf("over-budget rewrite returned no error: changed=%v out=%d bytes", changed, len(out))
	}
}

func TestRewriteUpstreamIdentityEscapesPublicNameAsJSON(t *testing.T) {
	// The requested model name is admin data; it still has to be encoded as a
	// JSON string, not a Go string literal, so control characters and quotes
	// produce a parsable response.
	public := "acme\"pro\x01"
	out, changed, err := rewriteUpstreamIdentity([]byte(`{"model":"deepseek-v3"}`), public)
	if err != nil || !changed {
		t.Fatalf("rewrite: changed=%v err=%v", changed, err)
	}
	var probe map[string]any
	if err := common.Unmarshal(out, &probe); err != nil {
		t.Fatalf("not valid JSON: %v (%q)", err, out)
	}
	if probe["model"] != public {
		t.Fatalf("model = %q, want %q", probe["model"], public)
	}
}

func TestConsumeRemapHardeningOverflowResetsWriterForErrorEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writer := NewRemapHardeningWriter(c.Writer, func() (string, bool) {
		return "acme-pro", true
	})
	c.Writer = writer
	writer.Header().Set("Content-Type", "application/json")
	writer.status = http.StatusOK
	writer.body.Write(make([]byte, MaxBufferedRemapBody))
	_, _ = writer.Write([]byte("x"))

	if !ConsumeRemapHardeningOverflow(c) {
		t.Fatal("overflow was not reported")
	}
	if ConsumeRemapHardeningOverflow(c) {
		t.Fatal("overflow must be consumed once")
	}
	// The caller's error envelope must now pass through the same writer rather
	// than Finalize replaying the stale 502 for the dropped body.
	writer.WriteHeader(http.StatusBadGateway)
	_, _ = writer.Write([]byte(`{"error":{"code":"upstream_response_too_large"}}`))
	writer.Finalize()
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	if got := rec.Body.String(); got != `{"error":{"code":"upstream_response_too_large"}}` {
		t.Fatalf("error envelope not written: %q", got)
	}
}

// responseWrappingWriter stands in for a reply plugin writer sitting on top of
// the hardening writer.
type responseWrappingWriter struct {
	gin.ResponseWriter
}

func (w *responseWrappingWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func TestConsumeRemapHardeningOverflowWalksWriterChain(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	writer := NewRemapHardeningWriter(c.Writer, func() (string, bool) {
		return "acme-pro", true
	})
	c.Writer = &responseWrappingWriter{ResponseWriter: writer}
	writer.Header().Set("Content-Type", "application/json")
	writer.status = http.StatusOK
	writer.body.Write(make([]byte, MaxBufferedRemapBody))
	_, _ = writer.Write([]byte("x"))

	if !ConsumeRemapHardeningOverflow(c) {
		t.Fatal("overflow must be found through the wrapping writer")
	}
	c.Writer.WriteHeader(http.StatusBadGateway)
	_, _ = c.Writer.Write([]byte(`{"error":{"code":"upstream_response_too_large"}}`))
	writer.Finalize()
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	if got := rec.Body.String(); got != `{"error":{"code":"upstream_response_too_large"}}` {
		t.Fatalf("error envelope not written through wrapper: %q", got)
	}
}

func TestSendHeaderDropsUpstreamIdentityHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	// Set before the upstream is contacted: the gateway's own headers.
	c.Writer.Header().Set("X-Oneapi-Request-Id", "local-1")
	c.Writer.Header().Set("X-New-Api-Version", "v1")
	c.Writer.Header().Set("X-Ratelimit-Limit-Requests", "10000")

	w := NewRemapHardeningWriter(c.Writer, func() (string, bool) {
		return "acme-pro", true
	})

	// Set by IOCopyBytesGracefully once the vendor replied.
	c.Writer.Header().Set("Server", "BaseHTTP/0.6 Python/3.12.16")
	c.Writer.Header().Set("Openai-Organization", "org-abc123")
	c.Writer.Header().Set("Openai-Processing-Ms", "42")
	c.Writer.Header().Set("X-Request-Id", "req_upstream")
	c.Writer.Header().Set("Set-Cookie", "session=leak")
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.Header().Set("X-Accel-Buffering", "no")

	w.WriteHeader(http.StatusOK)
	if _, err := w.Write([]byte(`{"model":"deepseek-v3"}`)); err != nil {
		t.Fatalf("write: %v", err)
	}
	w.Finalize()

	headers := rec.Result().Header
	for _, leaked := range []string{"Server", "Openai-Organization", "Openai-Processing-Ms", "X-Request-Id", "Set-Cookie"} {
		if got := headers.Get(leaked); got != "" {
			t.Fatalf("%s leaked to the client: %q", leaked, got)
		}
	}
	if got := headers.Get("X-Oneapi-Request-Id"); got != "local-1" {
		t.Fatalf("gateway request id lost: %q", got)
	}
	if got := headers.Get("X-New-Api-Version"); got != "" {
		t.Fatalf("gateway build string must not be advertised: %q", got)
	}
	if got := headers.Get("X-Ratelimit-Limit-Requests"); got != "10000" {
		t.Fatalf("gateway rate limit header lost: %q", got)
	}
	if got := headers.Get("Content-Type"); got != "application/json" {
		t.Fatalf("content type lost: %q", got)
	}
	if got := headers.Get("X-Accel-Buffering"); got != "no" {
		t.Fatalf("stream buffering hint lost: %q", got)
	}
}

func TestIdentityRewriteGrowthBudget(t *testing.T) {
	const slots = 16
	payload := []byte("{" + strings.Repeat(`"model":"x",`, slots-1) + `"model":"x"}`)
	public := strings.Repeat("p", maxIdentityGrowthBytes/slots+1)
	out, changed, err := rewriteUpstreamIdentity(payload, public)
	require.NoError(t, err)
	require.True(t, changed)
	assert.Len(t, out, len(payload)+maxIdentityGrowthBytes)
	assert.Equal(t, slots, strings.Count(string(out), public))

	for _, name := range []string{public + "p", strings.Repeat("\n", 64<<10)} {
		out, changed, err = rewriteUpstreamIdentity(payload, name)
		require.ErrorIs(t, err, errIdentityRewriteOverflow)
		assert.False(t, changed)
		assert.Nil(t, out)
		frame, err := rewriteSSELine([]byte("data: "+string(payload)+"\n"), name)
		require.ErrorIs(t, err, errIdentityRewriteOverflow)
		assert.Nil(t, frame)
	}
}

func TestRemapHardeningPreflightAfterReply(t *testing.T) {
	for _, tc := range []struct {
		name   string
		public string
		fields int
		reject bool
	}{
		{"success", "public", 1, false},
		{"edit overflow", "public", 65, true},
		{"growth overflow", strings.Repeat("p", 64<<10), 17, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{RemapHardening: true})
			writer := NewRemapHardeningWriter(c.Writer, func() (string, bool) { return tc.public, true })
			c.Writer = &responseWrappingWriter{ResponseWriter: writer}
			billing := &priceTestReservation{}
			info := &relaycommon.RelayInfo{Billing: billing, ChannelMeta: &relaycommon.ChannelMeta{
				IsModelMapped: true, ChannelOtherSettings: dto.ChannelOtherSettings{RemapHardening: true},
			}}
			finishes := 0
			finishReply := GuardRemapSettlement(c, info, func() {
				finishes++
				c.Writer.Header().Set("Content-Type", "application/json")
				_, err := io.WriteString(c.Writer, "{"+strings.Repeat(`"model":"internal",`, tc.fields)+`"id":"old"}`)
				require.NoError(t, err)
			})
			err := service.SettleBilling(c, info, 0)
			finishReply()
			apiErr := PreflightRemapHardening(c, info, nil)
			assert.Same(t, billing, info.Billing)
			assert.Equal(t, 1, finishes)
			assert.Empty(t, rec.Body.String())
			if tc.reject {
				require.ErrorIs(t, err, errIdentityRewriteOverflow)
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				assert.Equal(t, types.ErrorCodeResponseTooLarge, apiErr.GetErrorCode())
				assert.True(t, types.IsSkipRetryError(apiErr))
				assert.Equal(t, "local", service.RelayErrorSource(apiErr))
				require.Nil(t, PreflightRemapHardening(c, info, nil))
				c.JSON(apiErr.StatusCode, gin.H{"error": gin.H{"code": apiErr.GetErrorCode()}})
				writer.Finalize()
				assert.Equal(t, http.StatusBadGateway, rec.Code)
				assert.JSONEq(t, `{"error":{"code":"upstream_response_too_large"}}`, rec.Body.String())
				return
			}
			require.NoError(t, err)
			require.Nil(t, apiErr)
			writer.Finalize()
			writer.Finalize()
			assert.Equal(t, `{"model":"public","id":"old"}`, rec.Body.String())
		})
	}
}

func TestRemapHardeningStreamFailureSurvivesIgnoredWrites(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	writer := NewRemapHardeningWriter(c.Writer, func() (string, bool) { return strings.Repeat("p", 64<<10), true })
	c.Writer = writer
	SetEventStreamHeaders(c)
	info := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
	info.StreamStatus.MarkCompleted()
	const prefix = ": ping\n\nevent: response.completed\n"
	_, err := c.Writer.WriteString(prefix + "data: {" + strings.Repeat(`"model":"internal",`, 17) + `"id":"bad"}`)
	require.NoError(t, err)
	_, err = c.Writer.WriteString("\n\ndata: [DONE]\n\n")
	require.ErrorIs(t, err, errIdentityRewriteOverflow)
	Done(c)
	assert.Equal(t, prefix, rec.Body.String())
	apiErr := PreflightRemapHardening(c, info, nil)
	require.NotNil(t, apiErr)
	assert.True(t, info.StreamStatus.ResponseFailed())
	assert.Equal(t, string(types.ErrorCodeResponseTooLarge), info.StreamStatus.OutcomeSnapshot().ErrorCode)
	assert.Equal(t, "local", service.RelayErrorSource(apiErr))
	require.NoError(t, StringData(c, `{"error":{"code":"upstream_response_too_large"}}`))
	writer.Finalize()
	assert.Equal(t, prefix+"\ndata: "+`{"error":{"code":"upstream_response_too_large"}}`+"\n\n", rec.Body.String())
}

func TestRemapHardeningAttemptWithoutSettlement(t *testing.T) {
	payload := "{" + strings.Repeat(`"model":"private",`, 65) + `"id":"old"}`
	for _, tc := range []struct {
		name       string
		active     bool
		handlerErr *types.NewAPIError
	}{
		{"buffered plugin reply", true, nil},
		{"transparent writer", false, nil},
		{"handler already failed", true, types.NewErrorWithStatusCode(io.ErrUnexpectedEOF, types.ErrorCodeBadResponse, http.StatusBadGateway)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			writer := NewRemapHardeningWriter(c.Writer, func() (string, bool) { return "public", tc.active })
			c.Writer = &responseWrappingWriter{ResponseWriter: writer}
			info := &relaycommon.RelayInfo{}
			finishReply := GuardRemapSettlement(c, info, func() {
				_, err := c.Writer.WriteString(payload)
				require.NoError(t, err)
			})
			finishReply()
			apiErr := PreflightRemapHardening(c, info, tc.handlerErr)
			switch {
			case tc.handlerErr != nil:
				require.Same(t, tc.handlerErr, apiErr)
				writer.Finalize()
				assert.Equal(t, http.StatusBadGateway, rec.Code)
				assert.NotContains(t, rec.Body.String(), "private")
			case !tc.active:
				require.Nil(t, apiErr)
				assert.Equal(t, payload, rec.Body.String())
			default:
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCodeResponseTooLarge, apiErr.GetErrorCode())
				assert.False(t, c.Writer.Written())
				assert.Zero(t, c.Writer.Size())
			}
		})
	}
}
