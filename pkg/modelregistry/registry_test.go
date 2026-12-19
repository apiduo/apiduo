package modelregistry

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Endpoint IDs: relaykit/types/endpoint_type.go:13,18,20.
// Images: pkg/endpoint/async.go:43,58 and mcp/protocol.go:49-58 (submit and poll).
// relaykit/dto/openai_image.go:15,24-30,52,58-67 (model, prompt, n, size, quality, response_format, image).
// relay/helper/valid_request.go:269-295 (model, size, n, quality), relay/channel/advancedcustom/apiduo_image_canonical.go:217-226 (formats).
// mcp/protocol_tools.go:1403-1416 accepts a single image string too. Formats: relay/channel/openai/relay_image.go:55-64.
// Ark: router/apiduo_ark_task_alias.go:35,140-142 and mcp/protocol.go:60-65.
// plugins/tasks/doubao/plugin.js:780-791,850-859 (model, content and native body passthrough),
// :438-446,875 (resolution and duration). mcp/protocol_tools.go:1375-1401 (ratio, resolution, text/image_url parts),
// mcp/protocol_observe.go:89 and mcp/observations_batch_test.go:88-99 (watermark, optional provider flag).
// Speech: router/relay-router.go:171, relaykit/dto/audio.go:11-17 and relay/channel/openai/adaptor.go:454-461.
// mcp/protocol_tools.go:545-575 builds model/input/voice/response_format/speed, :672-675 recognizes encodings.
// Search: pkg/endpoint/registry.go:68-72 and relay/helper/valid_request.go:175-194 forward raw JSON.
// mcp/protocol_tools.go:199-200,249-257,276-278 supplies query and optional count, without a model.
// The 4000-character image cap, positive duration, required voice and speech speed range are catalog policy.
func TestContractTemplates(t *testing.T) {
	templates := ListTemplates()
	require.Len(t, templates, 4)
	for i, id := range []string{"images.generate@1", "video.ark.create@1", "audio.speech@1", "tools.search@1"} {
		tpl, ok := GetTemplate(id)
		require.True(t, ok)
		assert.Equal(t, tpl, templates[i])
		raw, err := files.ReadFile("templates/" + id + ".json")
		require.NoError(t, err)
		encoded, err := json.Marshal(tpl)
		require.NoError(t, err)
		assert.JSONEq(t, string(raw), string(encoded))
		op, v, ok := SplitTemplateID(id)
		assert.True(t, ok)
		assert.Equal(t, tpl.Operation, op)
		assert.Equal(t, tpl.Version, v)
		latest, ok := LatestForOperation(op)
		require.True(t, ok)
		assert.Equal(t, id, latest.ID)
		for _, p := range tpl.Params {
			assert.NotEmpty(t, p.Note)
		}
	}
	for _, bad := range []string{"", "@1", "op", "a@b", "op@0", "a@-1", "a@01", "a@1@1"} {
		_, _, ok := SplitTemplateID(bad)
		assert.False(t, ok, bad)
	}
	tpl, ok := DeriveTemplate([]string{"openai-video", "image-generation"})
	require.True(t, ok)
	assert.Equal(t, "images.generate@1", tpl.ID)
	require.NotNil(t, tpl.AsyncOperation)
	assert.Equal(t, "/async/v1/images/generations/{id}", tpl.AsyncOperation.Poll.Path)
	assert.Equal(t, []any{"url", "b64_json"}, tpl.Params["response_format"].Enum)
	_, ok = DeriveTemplate([]string{"audio", "openai"})
	assert.False(t, ok)
	video, ok := DeriveTemplate([]string{"openai-video"})
	require.True(t, ok)
	eff, issues := Resolve(video, Delta{})
	require.Empty(t, issues)
	assert.True(t, eff.Async)
	assert.Equal(t, "/v1/contents/generations/tasks/{id}", eff.AsyncOperation.Poll.Path)
	assert.Equal(t, []any{}, Example(*eff, "a")["content"])
	assert.Equal(t, "object", JSONSchema(*eff)["properties"].(map[string]any)["content"].(map[string]any)["items"].(map[string]any)["type"])
	search, ok := DeriveTemplate([]string{"deepseek-tools-search"})
	require.True(t, ok)
	eff, issues = Resolve(search, Delta{})
	require.Empty(t, issues)
	assert.Equal(t, map[string]any{"query": "koi pond care"}, Example(*eff, "a"))
	audio, _ := GetTemplate("audio.speech@1")
	assert.Equal(t, []any{"mp3", "opus", "aac", "flac", "wav", "pcm", "ogg"}, audio.Params["response_format"].Enum)
}

func TestContractDeltaIssues(t *testing.T) {
	for _, tc := range []struct{ tpl, raw, code string }{
		{"missing", `{}`, "TEMPLATE_NOT_FOUND"},
		{"images.generate", `{"params":{"a-B":{"type":"number"}}}`, "PARAM_NAME_INVALID"},
		{"images.generate", `{"params":{"model":{}}}`, "PARAM_READONLY"},
		{"images.generate", `{"params":{"seed":{}}}`, "PARAM_TYPE_REQUIRED"},
		{"images.generate", `{"params":{"seed":{"type":"int"}}}`, "PARAM_TYPE_INVALID"},
		{"images.generate", `{"params":{"n":{"type":"number"}}}`, "PARAM_TYPE_MISMATCH"},
		{"images.generate", `{"params":{"response_format":{"enum":[]}}}`, "ENUM_NOT_SUBSET"},
		{"images.generate", `{"params":{"response_format":{"enum":["png"]}}}`, "ENUM_NOT_SUBSET"},
		{"images.generate", `{"params":{"seed":{"type":"integer","enum":[]}}}`, "ENUM_INVALID"},
		{"images.generate", `{"params":{"n":{"min":0}}}`, "RANGE_LOOSENS"},
		{"images.generate", `{"params":{"prompt":{"max_chars":4001}}}`, "RANGE_LOOSENS"},
		{"audio.speech", `{"params":{"speed":{"max":5}}}`, "RANGE_LOOSENS"},
		{"audio.speech", `{"params":{"speed":{"min":3,"max":1}}}`, "RANGE_INVALID"},
		{"images.generate", `{"params":{"size":{"min":1}}}`, "RANGE_INVALID"},
		{"images.generate", `{"params":{"image":{"max_items":0}}}`, "RANGE_INVALID"},
		{"images.generate", `{"params":{"n":{"max_chars":3}}}`, "RANGE_INVALID"},
		{"images.generate", `{"params":{"prompt":{"required":false}}}`, "REQUIRED_NOT_LOOSENABLE"},
		{"images.generate", `{"params":{"n":{"default":1.5}}}`, "DEFAULT_INVALID"},
		{"images.generate", `{"params":{"n":{"min":2}}}`, "DEFAULT_INVALID"},
		{"images.generate", `{"params":{"size":{"enum":["a"],"default":"b"}}}`, "DEFAULT_INVALID"},
		{"images.generate", `{"params":{"size":{"max_chars":1,"default":"你好"}}}`, "DEFAULT_INVALID"},
		{"images.generate", `{"params":{"image":{"max_items":1,"default":["1","2"]}}}`, "DEFAULT_INVALID"},
		{"images.generate", `{"params":{"image":{"note":"` + strings.Repeat("字", 281) + `"}}}`, "NOTE_TOO_LONG"},
		{"tools.search", `{"async":true}`, "ASYNC_NOT_OVERRIDABLE"},
		{"video.ark.create", `{"async":false}`, "ASYNC_NOT_OVERRIDABLE"},
		{"images.generate", `{"limits":{"max_prompt_chars":32001}}`, "LIMIT_INVALID"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			tpl, _ := GetTemplate(tc.tpl + "@1")
			d, issues := DecodeDelta([]byte(tc.raw))
			require.Empty(t, issues)
			eff, issues := Resolve(tpl, d)
			require.Nil(t, eff)
			require.NotEmpty(t, issues)
			assert.Equal(t, tc.code, issues[0].Code)
			assert.NotEmpty(t, issues[0].Field)
			assert.NotEmpty(t, issues[0].Hint)
		})
	}
}

func TestContractStrictDecode(t *testing.T) {
	for _, raw := range []string{`{"price":2}`, `{"Async":false}`, `{"limits":{"extra":1}}`, `{"params":{"n":{"example":4}}}`, `{"params":{"n":{"typo":4}}}`} {
		_, issues := DecodeDelta([]byte(raw))
		require.Len(t, issues, 1)
		assert.Equal(t, "DELTA_UNKNOWN_FIELD", issues[0].Code)
	}
	for _, raw := range []string{`[]`, `{}{}`, `{"async":"true"}`, `{"params":{"x":null}}`} {
		_, issues := DecodeDelta([]byte(raw))
		require.NotEmpty(t, issues)
		assert.Equal(t, "DELTA_INVALID_JSON", issues[0].Code)
	}
	for _, raw := range []string{"", "null", "{}"} {
		d, issues := DecodeDelta([]byte(raw))
		require.Empty(t, issues)
		data, err := d.CanonicalJSON()
		require.NoError(t, err)
		assert.Equal(t, "{}", string(data))
	}
	const explicit = `{"params":{"n":{"required":false,"note":""},"prompt":{"max_chars":1000}}}`
	d, issues := DecodeDelta([]byte(explicit))
	require.Empty(t, issues)
	raw, err := d.CanonicalJSON()
	require.NoError(t, err)
	assert.JSONEq(t, explicit, string(raw))
	tpl, _ := GetTemplate("images.generate@1")
	eff, issues := Resolve(tpl, d)
	require.Empty(t, issues)
	assert.Empty(t, eff.Params["n"].Note)
}

func TestContractProjections(t *testing.T) {
	tpl, _ := GetTemplate("images.generate@1")
	d, issues := DecodeDelta([]byte(`{"params":{"n":{"min":2,"max":4,"default":3,"note":"Count"},"prompt":{"note":"Describe it"},"image":{"max_items":2},"response_format":{"enum":["url"],"required":true},"seed":{"type":"integer","required":true},"flag":{"type":"boolean","default":false},"label":{"type":"string","required":true},"toggle":{"type":"boolean","required":true}},"limits":{"max_prompt_chars":2000},"async":true}`))
	require.Empty(t, issues)
	eff, issues := Resolve(tpl, d)
	require.Empty(t, issues)
	assert.True(t, eff.Async)
	assert.Equal(t, []string{"label", "model", "prompt", "response_format", "seed", "toggle"}, eff.Required)
	assert.Equal(t, "template", eff.Params["model"].Source)
	assert.Equal(t, "override", eff.Params["seed"].Source)
	assert.True(t, eff.Params["prompt"].Required)
	assert.Equal(t, []any{"url"}, eff.Params["response_format"].Enum)
	assert.Equal(t, 1.0, *tpl.Params["n"].Min)
	encoded, err := json.Marshal(eff)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"required":false`)
	assert.NotContains(t, string(encoded), `"example"`)
	schema := JSONSchema(*eff)
	assert.Equal(t, "https://json-schema.org/draft/2020-12/schema", schema["$schema"])
	props := schema["properties"].(map[string]any)
	assert.Equal(t, map[string]any{"minimum": 2.0, "maximum": 4.0, "description": "Count", "type": "integer", "default": 3.0}, props["n"])
	assert.Equal(t, 2000, props["prompt"].(map[string]any)["maxLength"])
	assert.Equal(t, 2, props["image"].(map[string]any)["maxItems"])
	assert.Equal(t, map[string]any{"type": "string"}, props["image"].(map[string]any)["items"])
	assert.Equal(t, map[string]any{"min": 2.0, "max": 4.0, "note": "Count", "default": 3.0, "required": false}, MCPParameters(*eff)["n"])
	summary := SummaryFor(*eff, "demo")
	assert.Equal(t, "image-generation", summary.EndpointType)
	assert.Equal(t, map[string]any{"model": "demo", "prompt": "A serene koi pond at sunset.", "n": 3.0, "response_format": "url", "seed": 0, "flag": false, "label": "...", "toggle": false}, summary.Example)
	tpl.Params = map[string]ParamSpec{"model": tpl.Params["model"], "prompt": tpl.Params["prompt"], "a": {Type: "integer", Enum: []any{1, 2}}, "b": {Type: "array", MaxItems: new(2)}}
	assert.Empty(t, ValidateDelta(tpl, Delta{Params: map[string]ParamSpec{"a": {Enum: []any{1.0}}}}))
	assert.Equal(t, "RANGE_LOOSENS", ValidateDelta(tpl, Delta{Params: map[string]ParamSpec{"b": {MaxItems: new(3)}}})[0].Code)
}
