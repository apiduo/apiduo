package trace

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMapObservationWhitelist(t *testing.T) {
	lat, ttft := 2.4, 0.38
	row := rawObservation{
		ID:               "abc",
		TraceID:          "6c65e85975171df231e8bcc957efae7d",
		Type:             "GENERATION",
		Name:             "chat gpt-4o",
		Level:            "ERROR",
		StatusMessage:    "upstream 500",
		StartTime:        "2026-11-10T07:00:00.000Z",
		EndTime:          "2026-11-10T07:00:02.400Z",
		Latency:          &lat,
		TimeToFirstToken: &ttft,
		Model:            "gpt-4o",
		Input:            json.RawMessage(`{"messages":[]}`),
		Output:           json.RawMessage(`"hello"`),
		InputUsage:       31,
		OutputUsage:      16,
		Environment:      "production",
		Release:          "v0.0.30",
		Metadata: map[string]any{
			"request_id":                           "req-1",
			"channel_id":                           "16",
			"group":                                "default",
			"token_name":                           "模型测试",
			"format":                               "openai.chat",
			"attributes.apiduo.content_sampled":    true,
			"attributes.gen_ai.usage.input_tokens": float64(31),
		},
	}

	obs := mapObservation(row)
	assert.Equal(t, "sampled", obs.ContentFlag)
	if obs.TraceID != row.TraceID || obs.Level != "ERROR" || obs.StatusMessage != "upstream 500" {
		t.Fatalf("identity fields lost: %+v", obs)
	}
	if obs.LatencySec != 2.4 || obs.TtftSec != 0.38 {
		t.Fatalf("timing = %v/%v", obs.LatencySec, obs.TtftSec)
	}
	if obs.PromptTokens != 31 || obs.OutputTokens != 16 {
		t.Fatalf("usage = %d/%d", obs.PromptTokens, obs.OutputTokens)
	}
	if obs.RequestID != "req-1" || obs.ChannelID != "16" || obs.Group != "default" ||
		obs.TokenName != "模型测试" || obs.Format != "openai.chat" {
		t.Fatalf("metadata dimensions lost: %+v", obs)
	}
	if !obs.ContentSampled {
		t.Fatal("content_sampled attribute must win over heuristics")
	}
}

// A span written before the flag existed has no attributes.apiduo.content_sampled;
// the fallback must not claim "not sampled" when text is present.
func TestContentSampledFallback(t *testing.T) {
	withText := mapObservation(rawObservation{Input: json.RawMessage(`"hi"`), Output: json.RawMessage(`"there"`)})
	assert.Equal(t, "unknown", withText.ContentFlag)
	if !withText.ContentSampled {
		t.Fatal("text present but reported as unsampled")
	}
	empty := mapObservation(rawObservation{Metadata: map[string]any{}})
	if empty.ContentSampled {
		t.Fatal("no text and no flag must report unsampled")
	}
	// An explicit false outranks the presence of text: the exporter wrote the
	// flag, so the flag is the source of truth.
	flagged := mapObservation(rawObservation{
		Input:    json.RawMessage(`"hi"`),
		Output:   json.RawMessage(`"answer"`),
		Metadata: map[string]any{"attributes.apiduo.content_sampled": false},
	})
	assert.Equal(t, "stripped", flagged.ContentFlag)
	assert.Empty(t, flagged.Input)
	assert.Empty(t, flagged.Output)
	if flagged.ContentSampled {
		t.Fatal("explicit false ignored")
	}
}

func TestDecodeRootPrefersFlaggedRoot(t *testing.T) {
	// Real page order: startTime DESC, root somewhere in the middle.
	body := `{"data":[
		{"id":"later","startTime":"2026-11-08T12:15:43.185Z"},
		{"id":"root","startTime":"2026-11-08T11:31:07.011Z","isRootObservation":true},
		{"id":"earliest","startTime":"2026-11-08T11:00:00.000Z"}
	],"meta":{}}`
	got, err := decodeRootObservation(strings.NewReader(body))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ID != "root" {
		t.Fatalf("picked %q, want root", got.ID)
	}
}

// The page arrives in startTime DESC order, so the earliest span is the *last*
// row. Picking rows[0] here would return the newest child span instead of the
// request itself.
func TestDecodeRootFallsBackToEarliestNotFirst(t *testing.T) {
	body := `{"data":[
		{"id":"latest","startTime":"2026-11-08T12:15:43.185Z"},
		{"id":"earliest","startTime":"2026-11-08T11:00:00.000Z"},
		{"id":"middle","startTime":"2026-11-08T11:30:00.000Z"}
	]}`
	got, err := decodeRootObservation(strings.NewReader(body))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ID != "earliest" {
		t.Fatalf("picked %q, want earliest", got.ID)
	}
}

// Order of keys is not part of the API contract.
func TestDecodeRootToleratesMetaBeforeData(t *testing.T) {
	body := `{"meta":{"page":1},"data":[{"id":"root","isRootObservation":true}]}`
	got, err := decodeRootObservation(strings.NewReader(body))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ID != "root" {
		t.Fatalf("picked %q, want root", got.ID)
	}
}

func TestDecodeRootEmptyPage(t *testing.T) {
	if _, err := decodeRootObservation(strings.NewReader(`{"data":[],"meta":{}}`)); err != ErrObservationNotFound {
		t.Fatalf("err = %v, want ErrObservationNotFound", err)
	}
	if _, err := decodeRootObservation(strings.NewReader(`{"meta":{}}`)); err != ErrObservationNotFound {
		t.Fatalf("missing data key: err = %v, want ErrObservationNotFound", err)
	}
}

// The whole point of streaming: a page far larger than the old 4 MB ceiling
// must still resolve, and must not be read to the end to do it.
func TestDecodeRootStopsAtTheRoot(t *testing.T) {
	const tail = 8 << 20
	blob := strings.Repeat("A", tail) // the b64 of a large image
	body := `{"data":[{"id":"root","isRootObservation":true,"output":"` + blob[:1024] + `"},` +
		`{"id":"child","output":"` + blob + `"}]}`

	cr := &countingReader{r: strings.NewReader(body)}
	got, err := decodeRootObservation(cr)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ID != "root" {
		t.Fatalf("picked %q, want root", got.ID)
	}
	if cr.n > 1<<20 {
		t.Fatalf("read %d bytes of a %d-byte page; the tail was buffered", cr.n, len(body))
	}
}

// End to end through the HTTP path: the old code failed this as
// "langfuse response: unexpected end of JSON input".
func TestFetchHandlesPagesLargerThanTheOldCap(t *testing.T) {
	blob := strings.Repeat("B", 6<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"root","isRootObservation":true,"input":"hi","output":"`+blob+`"}]}`)
	}))
	defer srv.Close()

	prev := current()
	setConfig(&Config{Enabled: true, Host: srv.URL, PublicKey: "pk", SecretKey: "sk"})
	defer setConfig(prev)

	obs, err := FetchObservation("6c65e85975171df231e8bcc957efae7d")
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if obs.ObservationID != "root" || len(obs.Output) != 6<<20 {
		t.Fatalf("body lost: id=%q output=%d", obs.ObservationID, len(obs.Output))
	}
}

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestRawToText(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"", ""}, {"null", ""}, {`"hi\nthere"`, "hi\nthere"},
		{`"unfinished`, ""},
		{`{"z":1,"a":true}`, `{"z":1,"a":true}`},
		{"[1,2]", "[1,2]"}, {"9007199254740993", "9007199254740993"}, {"false", "false"},
	} {
		assert.Equal(t, tc.want, rawToText(json.RawMessage(tc.raw)), tc.raw)
	}
}

func TestFetchRejectsWhenDisabled(t *testing.T) {
	prev := current()
	setConfig(&Config{Enabled: false})
	defer setConfig(prev)

	if _, err := FetchObservation("6c65e85975171df231e8bcc957efae7d"); err != ErrTraceDisabled {
		t.Fatalf("err = %v, want ErrTraceDisabled", err)
	}
}

// A conversation trace holds one span per request; the request_id filter must
// reach Langfuse so the gateway reads one row instead of the newest twenty
// full payloads.
func TestFetchForRequestPushesRequestIDFilter(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"row-1","input":"hi","output":"yo","metadata":{"request_id":"req-1"}}],"meta":{}}`)
	}))
	defer srv.Close()

	prev := current()
	setConfig(&Config{Enabled: true, Host: srv.URL, PublicKey: "pk", SecretKey: "sk"})
	defer setConfig(prev)

	obs, err := FetchObservationForRequest("6c65e85975171df231e8bcc957efae7d", "req-1")
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if obs.ObservationID != "row-1" {
		t.Fatalf("picked %q", obs.ObservationID)
	}
	if gotQuery.Get("traceId") != "6c65e85975171df231e8bcc957efae7d" {
		t.Fatalf("traceId = %q", gotQuery.Get("traceId"))
	}
	if gotQuery.Get("fields") != observationFields {
		t.Fatalf("fields = %q", gotQuery.Get("fields"))
	}
	if gotQuery.Get("limit") != "5" {
		t.Fatalf("limit = %q, want 5 when filtering by request id", gotQuery.Get("limit"))
	}
	var filter []map[string]string
	if err := json.Unmarshal([]byte(gotQuery.Get("filter")), &filter); err != nil {
		t.Fatalf("filter is not JSON: %v (%q)", err, gotQuery.Get("filter"))
	}
	if len(filter) != 1 {
		t.Fatalf("filter = %v, want one clause", filter)
	}
	clause := filter[0]
	if clause["column"] != "metadata" || clause["key"] != "request_id" ||
		clause["type"] != "stringObject" || clause["operator"] != "=" || clause["value"] != "req-1" {
		t.Fatalf("filter clause = %v", clause)
	}
}

func TestFetchWithoutRequestIDKeepsTraceOnlyQuery(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"root","isRootObservation":true,"input":"hi"}],"meta":{}}`)
	}))
	defer srv.Close()

	prev := current()
	setConfig(&Config{Enabled: true, Host: srv.URL, PublicKey: "pk", SecretKey: "sk"})
	defer setConfig(prev)

	if _, err := FetchObservation("6c65e85975171df231e8bcc957efae7d"); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if gotQuery.Get("filter") != "" {
		t.Fatalf("unexpected filter = %q", gotQuery.Get("filter"))
	}
	if gotQuery.Get("limit") != "20" {
		t.Fatalf("limit = %q, want 20 without request id", gotQuery.Get("limit"))
	}
}

func TestFetchTimeoutReadsConfig(t *testing.T) {
	if got := (Config{}).FetchTimeout(); got != 12*time.Second {
		t.Fatalf("zero config timeout = %v, want 12s default", got)
	}
	if got := (Config{FetchTimeoutSeconds: 25}).FetchTimeout(); got != 25*time.Second {
		t.Fatalf("configured timeout = %v, want 25s", got)
	}
}

func TestObservationReadSettings(t *testing.T) {
	t.Setenv("LANGFUSE_IO_FETCH_TIMEOUT_SECONDS", "")
	t.Setenv("LANGFUSE_LOCAL_CACHE_BYTES", "")
	conf := loadFromEnv()
	assert.Equal(t, 30*time.Second, conf.IOTimeout())
	assert.Equal(t, 64<<20, conf.LocalCacheLimit())
	assert.Equal(t, 30*time.Second, Config{}.IOTimeout())
	assert.Zero(t, Config{}.LocalCacheLimit())
	t.Setenv("LANGFUSE_IO_FETCH_TIMEOUT_SECONDS", "48")
	t.Setenv("LANGFUSE_LOCAL_CACHE_BYTES", "0")
	conf = loadFromEnv()
	assert.Equal(t, 48*time.Second, conf.IOTimeout())
	assert.Zero(t, conf.LocalCacheLimit())
}

func TestObservationReadFieldsAndFilter(t *testing.T) {
	prev := current()
	defer setConfig(prev)
	for _, tc := range []struct {
		name, fields string
		fetch        func(string, string) (*Observation, error)
	}{
		{"full", "basic,io,usage,metadata,model,time,trace_context", FetchObservationForRequest},
		{"meta", "basic,usage,metadata,model,time,trace_context", FetchObservationMeta},
		{"io", "basic,io,metadata", FetchObservationIO},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count := calls.Add(1)
				q := r.URL.Query()
				assert.Equal(t, tc.fields, q.Get("fields"))
				assert.Equal(t, "trace", q.Get("traceId"))
				if count == 1 {
					assert.Equal(t, "5", q.Get("limit"))
					assert.JSONEq(t, `[{"key":"request_id","column":"metadata","value":"req-1","operator":"=","type":"stringObject"}]`, q.Get("filter"))
				} else {
					assert.Equal(t, "20", q.Get("limit"))
					assert.False(t, q.Has("filter"))
				}
				_, _ = io.WriteString(w, `{"data":[{"id":"span","input":{"z":2,"a":1},"output":"answer"}]}`)
			}))
			defer srv.Close()
			conf := testConfig(srv.URL)
			conf.LocalCacheBytes = 4096
			setConfig(conf)
			for _, id := range []string{"req-1", "req-1", "", ""} {
				obs, err := tc.fetch("trace", id)
				require.NoError(t, err)
				if tc.name == "meta" {
					assert.Empty(t, obs.Input)
					assert.Empty(t, obs.Output)
					assert.False(t, obs.ContentSampled)
				} else {
					assert.Equal(t, `{"z":2,"a":1}`, obs.Input)
					assert.Equal(t, "answer", obs.Output)
				}
			}
			assert.EqualValues(t, 3, calls.Load())
		})
	}
}

func TestFetchObservationMergesPartialReads(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Query().Get("fields") {
		case observationMetaFields:
			_, _ = io.WriteString(w, `{"data":[{"id":"span","model":"test","metadata":{"request_id":"req"}}]}`)
		case observationIOFields:
			_, _ = io.WriteString(w, `{"data":[{"id":"span","input":"hi","output":"answer"}]}`)
		default:
			http.Error(w, "unexpected full fetch", 500)
		}
	}))
	defer srv.Close()
	prev := current()
	defer setConfig(prev)
	conf := testConfig(srv.URL)
	conf.LocalCacheBytes = 4096
	setConfig(conf)
	for i, fetch := range []func(string, string) (*Observation, error){FetchObservationMeta, FetchObservationIO} {
		for range 2 {
			_, err := fetch("trace", "req")
			require.NoError(t, err)
		}
		assert.EqualValues(t, i+1, calls.Load())
	}
	full, err := FetchObservationForRequest("trace", "req")
	require.NoError(t, err)
	assert.Equal(t, "test", full.Model)
	assert.Equal(t, "hi", full.Input)
	assert.Equal(t, "answer", full.Output)
	assert.True(t, full.ContentSampled)
	assert.Equal(t, "unknown", full.ContentFlag)
	meta, err := FetchObservationMeta("trace", "req")
	require.NoError(t, err)
	assert.Empty(t, meta.Input)
	assert.Empty(t, meta.Output)
	assert.True(t, meta.ContentSampled)
	assert.EqualValues(t, 2, calls.Load())

	setConfig(conf)
	_, err = FetchObservationIO("trace", "req")
	require.NoError(t, err)
	meta, err = FetchObservationMeta("trace", "req")
	require.NoError(t, err)
	assert.Empty(t, meta.Input)
	assert.Empty(t, meta.Output)
	assert.True(t, meta.ContentSampled)
	assert.EqualValues(t, 4, calls.Load())

	setConfig(testConfig(srv.URL))
	for range 2 {
		_, err = FetchObservationMeta("trace", "req")
		require.NoError(t, err)
	}
	assert.EqualValues(t, 6, calls.Load())
}

// /io must request metadata so the explicit content_sampled=false flag wins
// even when the body query is the only read (cache off, no request_id, or io
// answering before meta): otherwise a contradictory row leaks stripped text.
func TestFetchObservationIORespectedStrippedFlag(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cache     int
		requestID string
	}{
		{"cache+request", 4096, "req-1"},
		{"cache-off", 0, "req-1"},
		{"no-request-id", 4096, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := current()
			defer setConfig(prev)
			var query url.Values
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query = r.URL.Query()
				_, _ = io.WriteString(w, `{"data":[{"id":"span","input":"secret prompt","output":"secret answer","metadata":{"attributes.apiduo.content_sampled":false}}]}`)
			}))
			defer srv.Close()
			conf := testConfig(srv.URL)
			conf.LocalCacheBytes = tc.cache
			setConfig(conf)

			obs, err := FetchObservationIO("trace", tc.requestID)
			require.NoError(t, err)
			assert.Contains(t, query.Get("fields"), "metadata")
			assert.Empty(t, obs.Input)
			assert.Empty(t, obs.Output)
			assert.Equal(t, "stripped", obs.ContentFlag)
			assert.False(t, obs.ContentSampled)
		})
	}
}
