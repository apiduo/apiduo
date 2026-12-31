package modelregistry

import (
	"math"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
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
	require.Len(t, templates, 11)
	for i, id := range []string{"images.generate@1", "video.ark.create@1", "audio.speech@1", "tools.search@1", "tools.fetch@1", "embeddings.create@1", "rerank@1", "messages.create@1", "gemini.generate@1", "responses.create@1", "chat.completions@1"} {
		tpl, ok := GetTemplate(id)
		require.True(t, ok)
		assert.Equal(t, tpl, templates[i])
		raw, err := files.ReadFile("templates/" + id + ".json")
		require.NoError(t, err)
		encoded, err := common.Marshal(tpl)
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
	chat, ok := DeriveTemplate([]string{"audio", "openai"})
	require.True(t, ok)
	assert.Equal(t, "chat.completions@1", chat.ID)
	_, ok = DeriveTemplate([]string{"audio"})
	assert.False(t, ok)
	video, ok := DeriveTemplate([]string{"openai-video"})
	require.True(t, ok)
	eff, issues := Resolve(video, Delta{})
	require.Empty(t, issues)
	assert.True(t, eff.Async)
	assert.Equal(t, "/v1/contents/generations/tasks/{id}", eff.AsyncOperation.Poll.Path)
	assert.Equal(t, []any{map[string]any{"type": "text", "text": "A small boat drifting across a quiet lake at sunrise."}}, Example(*eff, "a")["content"])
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
		{"tools.search", `{"params":{"model":{"type":"integer","required":true}}}`, "PARAM_READONLY"},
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
		{"images.generate", `{"params":{"image":{"default":[1,false]}}}`, "DEFAULT_INVALID"},
		{"images.generate", `{"params":{"image":{"enum":[["ok"],["ok",false]]}}}`, "ENUM_INVALID"},
		{"images.generate", `{"params":{"tags":{"type":"array","default":[1]}}}`, "DEFAULT_INVALID"},
		{"video.ark.create", `{"params":{"content":{"default":["plain text"]}}}`, "DEFAULT_INVALID"},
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
			if tc.code == "PARAM_READONLY" {
				assert.Equal(t, "params.model", issues[0].Field)
			}
			assert.NotEmpty(t, issues[0].Hint)
		})
	}
}

func TestContractStrictDecode(t *testing.T) {
	for _, tc := range []struct{ raw, field string }{
		{`{"price":2}`, "price"},
		{`{"Async":false}`, "Async"},
		{`{"limits":{"extra":1}}`, "limits.extra"},
		{`{"params":{"n":{"typo2":4}}}`, "params.n.typo2"},
		{`{"params":{"n":{"pattern":"^\\d+$"}}}`, "params.n.pattern"},
		{`{"params":{"image":{"item_type":"number"}}}`, "params.image.item_type"},
		{`{"params":{"tags":{"type":"array","item_type":null}}}`, "params.tags.item_type"},
	} {
		_, issues := DecodeDelta([]byte(tc.raw))
		require.Len(t, issues, 1)
		assert.Equal(t, "DELTA_UNKNOWN_FIELD", issues[0].Code)
		assert.Equal(t, tc.field, issues[0].Field)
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

func TestContractDeltaLimits(t *testing.T) {
	tpl, ok := GetTemplate("tools.search@1")
	require.True(t, ok)
	const empty = `{"params":{"query":{"default":""}}}`
	value := strings.Repeat("x", 32768-len(empty))
	d := Delta{Params: map[string]ParamSpec{"query": {Default: value}}}
	raw, err := d.CanonicalJSON()
	require.NoError(t, err)
	require.Len(t, raw, 32768)
	assert.Empty(t, ValidateDelta(tpl, d))
	d.Params["query"] = ParamSpec{Default: value + "x"}
	issues := ValidateDelta(tpl, d)
	require.Len(t, issues, 1)
	assert.Equal(t, "DELTA_TOO_LARGE", issues[0].Code)
	assert.Equal(t, "delta", issues[0].Field)

	d.Params["query"] = ParamSpec{Required: true}
	for i := range 64 - len(tpl.Params) {
		d.Params["extra"+strconv.Itoa(i)] = ParamSpec{Type: "string"}
	}
	eff, issues := Resolve(tpl, d)
	require.Empty(t, issues)
	assert.Len(t, eff.Params, 64)
	d.Params["overflow"] = ParamSpec{Type: "string"}
	issues = ValidateDelta(tpl, d)
	require.Len(t, issues, 1)
	assert.Equal(t, "PARAM_LIMIT_EXCEEDED", issues[0].Code)
	assert.Equal(t, "params", issues[0].Field)

	values := make([]any, 257)
	for i := range values {
		values[i] = i + 1
	}
	d = Delta{Params: map[string]ParamSpec{"count": {Enum: values[:256]}}}
	assert.Empty(t, ValidateDelta(tpl, d))
	d.Params["count"] = ParamSpec{Enum: values}
	issues = ValidateDelta(tpl, d)
	require.Len(t, issues, 1)
	assert.Equal(t, "ENUM_TOO_LARGE", issues[0].Code)
	assert.Equal(t, "params.count.enum", issues[0].Field)
}

func TestContractSummaryRoutes(t *testing.T) {
	for _, tc := range []struct {
		template   string
		delta      Delta
		path, poll string
	}{
		{"images.generate@1", Delta{Async: new(true)}, "/async/v1/images/generations", "/async/v1/images/generations/{id}"},
		{"images.generate@1", Delta{Async: new(false)}, "/v1/images/generations", "/async/v1/images/generations/{id}"},
		{"video.ark.create@1", Delta{}, "/v1/contents/generations/tasks", "/v1/contents/generations/tasks/{id}"},
		{"tools.search@1", Delta{}, "/v1/tools/search", ""},
		{"audio.speech@1", Delta{}, "/v1/audio/speech", ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			tpl, ok := GetTemplate(tc.template)
			require.True(t, ok)
			eff, issues := Resolve(tpl, tc.delta)
			require.Empty(t, issues)
			summary := SummaryFor(*eff, "demo")
			assert.Equal(t, "POST", summary.Method)
			assert.Equal(t, tc.path, summary.Path)
			if tc.poll == "" {
				raw, err := common.Marshal(summary)
				require.NoError(t, err)
				assert.NotContains(t, string(raw), `"async_operation"`)
				return
			}
			require.NotNil(t, summary.AsyncOperation)
			assert.Equal(t, "POST", summary.AsyncOperation.Method)
			assert.Equal(t, strings.TrimSuffix(tc.poll, "/{id}"), summary.AsyncOperation.Path)
			assert.Equal(t, Route{Method: "GET", Path: tc.poll}, summary.AsyncOperation.Poll)
		})
	}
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
	encoded, err := common.Marshal(eff)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"required":false`)
	assert.Contains(t, string(encoded), `"example"`)
	assert.Equal(t, "A serene koi pond at sunset.", eff.Params["prompt"].Example)
	schema := JSONSchema(*eff)
	assert.Equal(t, "https://json-schema.org/draft/2020-12/schema", schema["$schema"])
	props := schema["properties"].(map[string]any)
	assert.Equal(t, map[string]any{"minimum": 1.0, "maximum": 1.0, "description": "Count", "type": "integer", "default": float64(1), "semantic": "n"}, props["n"])
	assert.Equal(t, 2000, props["prompt"].(map[string]any)["maxLength"])
	assert.Equal(t, 2, props["image"].(map[string]any)["maxItems"])
	assert.Equal(t, map[string]any{"type": "string"}, props["image"].(map[string]any)["items"])
	assert.Equal(t, map[string]any{"type": "integer", "semantic": "n", "min": 1.0, "max": 1.0, "note": "Count", "default": float64(1), "required": false}, MCPParameters(*eff)["n"])
	summary := SummaryFor(*eff, "demo")
	assert.Equal(t, "image-generation", summary.EndpointType)
	assert.Equal(t, map[string]any{"model": "demo", "prompt": "A serene koi pond at sunset.", "n": float64(1), "response_format": "url", "seed": int64(0), "flag": false, "label": "example", "toggle": false}, summary.Example)
	tpl.Params = map[string]ParamSpec{"model": tpl.Params["model"], "prompt": tpl.Params["prompt"], "a": {Type: "integer", Enum: []any{1, 2}}, "b": {Type: "array", MaxItems: new(2)}}
	assert.Empty(t, ValidateDelta(tpl, Delta{Params: map[string]ParamSpec{"a": {Enum: []any{1.0}}}}))
	assert.Equal(t, "RANGE_LOOSENS", ValidateDelta(tpl, Delta{Params: map[string]ParamSpec{"b": {MaxItems: new(3)}}})[0].Code)
}

func checkContractExample(t *testing.T, eff *Effective) map[string]any {
	t.Helper()
	example := Example(*eff, "demo")
	for name, value := range example {
		p, ok := eff.Params[name]
		require.True(t, ok, name)
		assert.True(t, p.accepts(value), "%s = %v", name, value)
		if p.Enum != nil {
			assert.True(t, inEnum(p.Enum, value), name)
		}
	}
	for name, p := range eff.Params {
		_, present := example[name]
		assert.Equal(t, p.Required || p.Default != nil, present, name)
	}
	return example
}

func TestContractExampleConstraints(t *testing.T) {
	for _, tc := range []struct {
		template, name, spec string
		want                 any
	}{
		{"images.generate", "prompt", `{"max_chars":5}`, "Descr"},
		{"audio.speech", "voice", `{"enum":["nova"]}`, "nova"},
		{"audio.speech", "voice", `{"enum":["nova","alloy"]}`, "alloy"},
		{"tools.search", "count", `{"required":true}`, int64(1)},
		{"tools.search", "seed", `{"type":"integer","required":true,"min":1}`, int64(1)},
		{"tools.search", "seed", `{"type":"integer","required":true,"max":-1}`, int64(-1)},
		{"tools.search", "weight", `{"type":"number","required":true,"min":0.5,"max":0.9}`, 0.5},
		{"tools.search", "weight", `{"type":"number","required":true,"max":-0.5}`, -0.5},
		{"tools.search", "label", `{"type":"string","required":true,"max_chars":1}`, "e"},
		{"tools.search", "toggle", `{"type":"boolean","required":true}`, false},
		{"video.ark.create", "content", `{}`, []any{map[string]any{"type": "text", "text": "A small boat drifting across a quiet lake at sunrise."}}},
		{"video.ark.create", "content", `{"default":[{"type":"text","text":"demo"}]}`, []any{map[string]any{"type": "text", "text": "demo"}}},
	} {
		t.Run(tc.template+"/"+tc.name, func(t *testing.T) {
			tpl, ok := GetTemplate(tc.template + "@1")
			require.True(t, ok)
			d, issues := DecodeDelta([]byte(`{"params":{"` + tc.name + `":` + tc.spec + `}}`))
			require.Empty(t, issues)
			eff, issues := Resolve(tpl, d)
			require.Empty(t, issues)
			example := checkContractExample(t, eff)
			assert.Equal(t, tc.want, example[tc.name])
			if tpl.ModelSelector == "none" {
				assert.NotContains(t, example, "model")
			} else {
				assert.Equal(t, "demo", example["model"])
			}
		})
	}
}

func TestContractArrayItems(t *testing.T) {
	tpl := Template{ID: "test@1", Execution: "sync"}
	for _, tc := range []struct {
		itemType       string
		valid, invalid any
	}{
		{"string", "ok", true},
		{"boolean", false, "false"},
		{"integer", 2.0, 2.5},
		{"number", 2.5, nil},
		{"object", map[string]any{"key": true}, "text"},
	} {
		t.Run(tc.itemType, func(t *testing.T) {
			tpl.Params = map[string]ParamSpec{"items": {Type: "array", ItemType: tc.itemType}}
			d := Delta{Params: map[string]ParamSpec{
				"items": {Default: []any{tc.valid}},
				"extra": {Type: "array", Default: []any{"ok"}},
			}}
			eff, issues := Resolve(tpl, d)
			require.Empty(t, issues)
			checkContractExample(t, eff)
			props := JSONSchema(*eff)["properties"].(map[string]any)
			for name, want := range map[string]string{"items": tc.itemType, "extra": "string"} {
				assert.Equal(t, want, eff.Params[name].ItemType)
				assert.Equal(t, map[string]any{"type": want}, props[name].(map[string]any)["items"])
			}
			d.Params["items"] = ParamSpec{Default: []any{tc.valid, tc.invalid}}
			issues = ValidateDelta(tpl, d)
			require.Len(t, issues, 1)
			assert.Equal(t, "DEFAULT_INVALID", issues[0].Code)
		})
	}
	for _, spec := range []ParamSpec{{Type: "array", ItemType: "array"}, {Type: "array", ItemType: "unknown"}, {Type: "string", ItemType: "object"}} {
		tpl.Params = map[string]ParamSpec{"items": spec}
		issues := ValidateDelta(tpl, Delta{})
		require.Len(t, issues, 1)
		assert.Equal(t, "PARAM_TYPE_INVALID", issues[0].Code)
		assert.Equal(t, "params.items.item_type", issues[0].Field)
	}
}

func TestContractNumericLimits(t *testing.T) {
	tpl, ok := GetTemplate("video.ark.create@1")
	require.True(t, ok)
	for _, tc := range []struct{ raw, code, field string }{
		{`{"duration":{"required":true,"min":1.1,"max":1.9}}`, "RANGE_INVALID", "duration.min"},
		{`{"seed":{"type":"integer","min":1.5}}`, "RANGE_INVALID", "seed.min"},
		{`{"seed":{"type":"integer","max":9007199254740992}}`, "RANGE_INVALID", "seed.max"},
		{`{"seed":{"type":"integer","min":-9007199254740992}}`, "RANGE_INVALID", "seed.min"},
		{`{"seed":{"type":"integer","default":9007199254740993}}`, "DEFAULT_INVALID", "seed.default"},
		{`{"seed":{"type":"integer","enum":[9007199254740993]}}`, "ENUM_INVALID", "seed.enum"},
	} {
		d, issues := DecodeDelta([]byte(`{"params":` + tc.raw + `}`))
		require.Empty(t, issues)
		issues = ValidateDelta(tpl, d)
		require.NotEmpty(t, issues, tc.raw)
		assert.Equal(t, tc.code, issues[0].Code)
		assert.Equal(t, "params."+tc.field, issues[0].Field)
	}
	d, issues := DecodeDelta([]byte(`{"params":{"seed":{"type":"integer","min":-9007199254740991,"max":9007199254740991,"enum":[-9007199254740991,9007199254740991],"default":9007199254740991}}}`))
	require.Empty(t, issues)
	eff, issues := Resolve(tpl, d)
	require.Empty(t, issues)
	assert.Equal(t, 9007199254740991.0, checkContractExample(t, eff)["seed"])
	for _, typ := range []string{"number", "integer"} {
		for _, n := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
			d := Delta{Params: map[string]ParamSpec{
				"a": {Type: typ, Min: &n}, "b": {Type: typ, Max: &n},
				"c": {Type: typ, Default: n}, "d": {Type: typ, Enum: []any{n}},
			}}
			issues := ValidateDelta(tpl, d)
			require.Len(t, issues, 4)
			assert.Equal(t, "RANGE_INVALID", issues[0].Code)
			assert.Equal(t, "RANGE_INVALID", issues[1].Code)
			assert.Equal(t, "DEFAULT_INVALID", issues[2].Code)
			assert.Equal(t, "ENUM_INVALID", issues[3].Code)
		}
	}
}

func TestContractNewRoutes(t *testing.T) {
	endpoints := []string{"openai", "anthropic", "openai-response", "gemini", "embeddings", "jina-rerank", "deepseek-tools-fetch"}
	templates := DeriveTemplates(endpoints)
	require.Len(t, templates, len(endpoints))
	for i, tpl := range templates {
		ep := tpl.MatchingEndpoint(endpoints)
		assert.Equal(t, []string{"deepseek-tools-fetch", "embeddings", "jina-rerank", "anthropic", "gemini", "openai-response", "openai"}[i], ep)
		info, ok := common.GetDefaultEndpointInfo(constant.EndpointType(ep))
		require.True(t, ok)
		assert.Equal(t, info.Method, tpl.Method)
		assert.Equal(t, info.Path, tpl.Path)
		eff, issues := Resolve(tpl, Delta{})
		require.Empty(t, issues)
		summary, issues := BuildSummary(*eff, "demo")
		require.Empty(t, issues)
		assert.Equal(t, tpl.ModelSelector, summary.ModelSelector)
		assert.Equal(t, tpl.ResponseKind, summary.ResponseKind)
		assert.Equal(t, ep, summary.EndpointType)
		assert.False(t, summary.Async)
		assert.Nil(t, summary.AsyncOperation)
		assert.Equal(t, checkContractExample(t, eff), summary.Example)
		_, hasModel := summary.Example["model"]
		assert.Equal(t, tpl.ModelSelector == "body", hasModel)
		if tpl.ModelSelector == "body" && IsConversation(tpl.Operation) {
			req, problems := RequestExampleFor(*eff, "demo", true)
			require.Empty(t, problems)
			assert.Equal(t, true, req.Body["stream"])
			assert.NotContains(t, summary.Example, "stream")
		}
	}
	tpl := templates[0]
	_, issues := RequestExampleFor(Effective{Operation: tpl.Operation}, "demo", true)
	require.NotEmpty(t, issues)
	assert.Equal(t, "STREAM_NOT_SUPPORTED", issues[0].Code)
	tpl.Operation = "not.registered"
	assert.Panics(t, func() { WithExtraTemplatesForTest(tpl) })
}

func TestContractGeminiPath(t *testing.T) {
	tpl, _ := GetTemplate("gemini.generate@1")
	eff, issues := Resolve(tpl, Delta{})
	require.Empty(t, issues)
	for _, name := range []string{"gemini-demo", "A 字?#%2F", "x+%=y"} {
		s, issues := BuildSummary(*eff, name)
		require.Empty(t, issues)
		require.NotNil(t, s.StreamOperation)
		assert.Equal(t, "/v1beta/models/"+url.PathEscape(name)+":generateContent", s.Path)
		req, issues := RequestExampleFor(*eff, name, true)
		require.Empty(t, issues)
		assert.Equal(t, "POST", req.Method)
		assert.Equal(t, s.StreamOperation.Path, req.Path)
		assert.Equal(t, "/v1beta/models/"+url.PathEscape(name)+":streamGenerateContent?alt=sse", req.Path)
		u, err := url.Parse(req.Path)
		require.NoError(t, err)
		assert.Equal(t, "/v1beta/models/"+name+":streamGenerateContent", u.Path)
		assert.Equal(t, "sse", u.Query().Get("alt"))
		assert.Equal(t, s.Example, req.Body)
		assert.NotContains(t, req.Body, "model")
		assert.NotContains(t, req.Body, "stream")
		assert.Contains(t, eff.StreamOperation.Path, "{model}")
	}
	for _, name := range []string{"", ".", "..", "a..b", "a:b", "a/b", `a\b`, "x\n", "x\u0085"} {
		s, issues := BuildSummary(*eff, name)
		require.Len(t, issues, 1, name)
		assert.Equal(t, "MODEL_PATH_INVALID", issues[0].Code)
		assert.Equal(t, tpl.Path, s.Path)
		assert.Equal(t, tpl.StreamOperation.Path, s.StreamOperation.Path)
		req, issues := RequestExampleFor(*eff, name, false)
		assert.NotEmpty(t, issues)
		assert.Empty(t, req.Path)
	}
	for _, path := range []string{"/missing", "/{model}/{model}", "/{other}/{model}", "/prefix{model}"} {
		bad := tpl
		bad.Path = path
		assert.Equal(t, "MODEL_SELECTOR_INVALID", ValidateDelta(bad, Delta{})[0].Code)
	}
	bad := tpl
	bad.Params = map[string]ParamSpec{"model": {Type: "string"}}
	assert.Equal(t, "MODEL_SELECTOR_INVALID", ValidateDelta(bad, Delta{})[0].Code)
	for _, id := range []string{"chat.completions@1", "tools.fetch@1", "gemini.generate@1"} {
		tpl, _ := GetTemplate(id)
		assert.Equal(t, "PARAM_READONLY", ValidateDelta(tpl, Delta{Params: map[string]ParamSpec{"model": {Type: "string"}}})[0].Code)
	}
}

func TestContractObjectAndLengths(t *testing.T) {
	tpl, _ := GetTemplate("chat.completions@1")
	eff, issues := Resolve(tpl, Delta{Params: map[string]ParamSpec{"response_format": {Required: true}, "tools": {Required: true}}})
	require.Empty(t, issues)
	example := checkContractExample(t, eff)
	assert.Equal(t, map[string]any{"type": "json_object"}, example["response_format"])
	assert.Equal(t, []any{map[string]any{}}, example["tools"])
	props := JSONSchema(*eff)["properties"].(map[string]any)
	assert.Equal(t, 1, props["messages"].(map[string]any)["minItems"])
	obj := props["response_format"].(map[string]any)
	assert.Equal(t, []string{"type"}, obj["required"])
	assert.Equal(t, []any{"json_object"}, obj["properties"].(map[string]any)["type"].(map[string]any)["enum"])
	mcp := MCPParameters(*eff)
	assert.Equal(t, 1, mcp["messages"].(map[string]any)["min_items"])
	assert.Contains(t, mcp["response_format"].(map[string]any)["properties"], "type")
	gemini, _ := GetTemplate("gemini.generate@1")
	d := Delta{Params: map[string]ParamSpec{"generationConfig": {Required: true}}}
	eff, issues = Resolve(gemini, d)
	require.Empty(t, issues)
	assert.Equal(t, "template", eff.Params["generationConfig"].Properties["topP"].Source)
	assert.Equal(t, map[string]any{}, checkContractExample(t, eff)["generationConfig"])
	for _, key := range []string{"properties", "omit", "item_type"} {
		_, issues := DecodeDelta([]byte(`{"params":{"generationConfig":{"` + key + `":1}}}`))
		require.NotEmpty(t, issues)
		assert.Equal(t, "DELTA_UNKNOWN_FIELD", issues[0].Code)
	}
	for _, tc := range []struct {
		id, key string
		spec    ParamSpec
		code    string
	}{
		{"chat.completions", "messages", ParamSpec{Default: []any{}}, "DEFAULT_INVALID"},
		{"chat.completions", "messages", ParamSpec{Enum: []any{[]any{"a"}}}, "ENUM_INVALID"},
		{"chat.completions", "response_format", ParamSpec{Default: map[string]any{}}, "DEFAULT_INVALID"},
		{"gemini.generate", "generationConfig.topP", ParamSpec{Type: "number"}, "PARAM_NAME_INVALID"},
		{"gemini.generate", "newObject", ParamSpec{Type: "string"}, "PARAM_NAME_INVALID"},
		{"gemini.generate", "other", ParamSpec{Type: "object"}, "PARAM_TYPE_INVALID"},
		{"rerank", "documents", ParamSpec{Enum: []any{[]any{}}}, "ENUM_INVALID"},
		{"rerank", "query", ParamSpec{Default: ""}, "DEFAULT_INVALID"},
	} {
		tpl, _ := GetTemplate(tc.id + "@1")
		issues := ValidateDelta(tpl, Delta{Params: map[string]ParamSpec{tc.key: tc.spec}})
		require.NotEmpty(t, issues, tc.key)
		assert.Equal(t, tc.code, issues[0].Code)
	}
	for _, spec := range []ParamSpec{
		{Type: "number", MinChars: new(1)}, {Type: "string", MinChars: new(0)}, {Type: "string", MinChars: new(3), MaxChars: new(2)},
		{Type: "string", MinItems: new(1)}, {Type: "array", MinItems: new(0)}, {Type: "array", MinItems: new(3), MaxItems: new(2)},
		{Type: "string", Properties: map[string]ParamSpec{}},
		{Type: "object", Properties: map[string]ParamSpec{"x": {Type: "object"}}},
		{Type: "object", Properties: map[string]ParamSpec{"x": {Type: "array"}}},
		{Type: "object", Properties: map[string]ParamSpec{"x": {Type: "string", Default: "a"}}},
	} {
		bad := Template{ID: "test@1", Execution: "sync", ModelSelector: "none", Params: map[string]ParamSpec{"value": spec}}
		assert.NotEmpty(t, ValidateDelta(bad, Delta{}), spec)
	}
	fetch, _ := GetTemplate("tools.fetch@1")
	eff, issues = Resolve(fetch, Delta{})
	require.Empty(t, issues)
	assert.Equal(t, 1, JSONSchema(*eff)["properties"].(map[string]any)["url"].(map[string]any)["minLength"])
	assert.Equal(t, 1, MCPParameters(*eff)["url"].(map[string]any)["min_chars"])
}

func TestContractNarrowHiddenOverride(t *testing.T) {
	chat, _ := GetTemplate("chat.completions@1")
	d, issues := DecodeDelta([]byte(`{"params":{"tools":{"max_items":2}}}`))
	require.Empty(t, issues)
	_, issues, _ = ResolveForModel(chat, d, ModelFacts{})
	require.NotEmpty(t, issues)
	assert.Equal(t, "PARAM_UNAVAILABLE", issues[0].Code)
	eff, issues, _ := ResolveForModel(chat, d, ModelFacts{Capabilities: []string{"function_calling"}})
	require.Empty(t, issues)
	assert.Equal(t, 2, *eff.Params["tools"].MaxItems)
}

func TestContractNarrowFacts(t *testing.T) {
	chat, _ := GetTemplate("chat.completions@1")
	eff, issues, diagnostics := ResolveForModel(chat, Delta{}, ModelFacts{ContextLength: 4096})
	require.Empty(t, issues)
	require.NotEmpty(t, diagnostics)
	assert.Equal(t, "CAPABILITY_UNKNOWN", diagnostics[0].Code)
	assert.Equal(t, []string{"max_tokens", "stream", "temperature", "top_p"}, eff.Conditional)
	assert.Nil(t, eff.Params["messages"].MaxItems)
	for _, name := range []string{"tools", "tool_choice", "parallel_tool_calls", "response_format", "reasoning_effort", "max_completion_tokens"} {
		assert.NotContains(t, eff.Params, name)
	}
	assert.Contains(t, eff.Params, "stream")
	streamReq, streamIssues := RequestExampleFor(*eff, "demo", true)
	assert.Empty(t, streamIssues)
	assert.Equal(t, true, streamReq.Body["stream"])
	streaming, issues, _ := ResolveForModel(chat, Delta{Params: map[string]ParamSpec{"stream": {Default: true}}}, ModelFacts{Capabilities: []string{"streaming"}})
	require.Empty(t, issues)
	normal, issues := RequestExampleFor(*streaming, "demo", false)
	require.Empty(t, issues)
	assert.Equal(t, false, normal.Body["stream"])
	facts := ModelFacts{Capabilities: []string{"function_calling", "reasoning", "streaming", "structured_output"}, MaxOutputTokens: 512,
		ParameterSupport: map[string]Availability{"top_p": AvailabilityUnsupported},
		AllowedEnums:     map[string][]any{"reasoning_effort": {"low", "medium"}}}
	delta := Delta{Params: map[string]ParamSpec{"reasoning_effort": {Enum: []any{"medium", "high"}}}}
	eff, issues, _ = ResolveForModel(chat, delta, facts)
	require.Empty(t, issues)
	for _, name := range []string{"tools", "tool_choice", "parallel_tool_calls", "response_format", "reasoning_effort", "stream"} {
		assert.Contains(t, eff.Params, name)
	}
	assert.Equal(t, []any{"medium"}, eff.Params["reasoning_effort"].Enum)
	assert.NotContains(t, eff.Params, "top_p")
	assert.NotContains(t, eff.Params, "max_completion_tokens")
	assert.Equal(t, 512.0, *eff.Params["max_tokens"].Max)
	assert.NotContains(t, checkContractExample(t, eff), "max_tokens")
	req, issues := RequestExampleFor(*eff, "demo", true)
	require.Empty(t, issues)
	assert.Equal(t, true, req.Body["stream"])
	for _, tc := range []struct{ raw, code string }{
		{`{"max_tokens":{"default":1024}}`, "MODEL_LIMIT_CONFLICT"},
		{`{"max_completion_tokens":{"min":513}}`, "MODEL_LIMIT_CONFLICT"},
		{`{"max_tokens":{"required":true},"max_completion_tokens":{"required":true}}`, "PARAM_CONFLICT"},
		{`{"max_tokens":{"default":1},"max_completion_tokens":{"default":1}}`, "PARAM_CONFLICT"},
		{`{"max_tokens":{"default":1},"max_completion_tokens":{"required":true}}`, "PARAM_CONFLICT"},
		{`{"reasoning_effort":{"enum":["high"]}}`, "MODEL_LIMIT_CONFLICT"},
		{`{"top_p":{"default":0.4}}`, "PARAM_UNAVAILABLE"},
	} {
		d, issues := DecodeDelta([]byte(`{"params":` + tc.raw + `}`))
		require.Empty(t, issues)
		_, issues, _ = ResolveForModel(chat, d, facts)
		require.NotEmpty(t, issues, tc.raw)
		assert.Equal(t, tc.code, issues[0].Code)
	}
	for _, tc := range []struct {
		shape string
		max   float64
		want  float64
	}{
		{"", 1024, 512}, {"completion", 256, 256},
	} {
		facts.TokenShape = tc.shape
		eff, issues, _ = ResolveForModel(chat, Delta{Params: map[string]ParamSpec{"max_completion_tokens": {Max: &tc.max}}}, facts)
		require.Empty(t, issues)
		assert.Equal(t, tc.want, *eff.Params["max_completion_tokens"].Max)
		assert.NotContains(t, eff.Params, "max_tokens")
	}
	messages, _ := GetTemplate("messages.create@1")
	eff, issues, _ = ResolveForModel(messages, Delta{}, facts)
	require.Empty(t, issues)
	assert.EqualValues(t, 512, checkContractExample(t, eff)["max_tokens"])
	responses, _ := GetTemplate("responses.create@1")
	eff, issues, _ = ResolveForModel(responses, Delta{}, facts)
	require.Empty(t, issues)
	assert.Equal(t, 512.0, *eff.Params["max_output_tokens"].Max)
	gemini, _ := GetTemplate("gemini.generate@1")
	eff, issues, _ = ResolveForModel(gemini, Delta{}, ModelFacts{})
	require.Empty(t, issues)
	assert.Nil(t, eff.StreamOperation)
	for _, maxTokens := range []int{256, 8192} {
		t.Run(strconv.Itoa(maxTokens), func(t *testing.T) {
			t.Parallel()
			eff, issues, _ := ResolveForModel(gemini, Delta{}, ModelFacts{MaxOutputTokens: maxTokens, Capabilities: []string{"streaming"}})
			require.Empty(t, issues)
			require.NotNil(t, eff.StreamOperation)
			p := eff.Params["generationConfig"].Properties["maxOutputTokens"]
			assert.EqualValues(t, maxTokens, *p.Max)
			*p.Max = 1
			assert.EqualValues(t, 1073741823, *gemini.Params["generationConfig"].Properties["maxOutputTokens"].Max)
			req := Example(*eff, "demo")
			req["contents"].([]any)[0].(map[string]any)["role"] = "mutated"
			assert.Equal(t, "user", gemini.Params["contents"].Example.([]any)[0].(map[string]any)["role"])
		})
	}
}
