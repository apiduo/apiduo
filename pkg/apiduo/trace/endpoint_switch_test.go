package trace

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The export endpoint used to be environment-only, on the theory that a
// settings row must never be able to redirect spans. The console now edits it,
// so two things have to hold: the running config follows the save, and the
// NEXT batch goes to the new host — not to the one the old worker captured.
func TestEndpointSwitchMovesExports(t *testing.T) {
	oldSink := newSink(t)
	nextSink := newSink(t)

	conf := testConfig(oldSink.server.URL)
	conf.FlushIntervalMS = 20
	setConfig(conf)

	emit := func(requestID string) {
		now := time.Now()
		exporterFor(current()).enqueue(&Snapshot{
			TraceID:        TraceID(requestID),
			SpanID:         SpanID(requestID),
			RequestID:      requestID,
			Name:           "chat gpt-4o-mini",
			Model:          "gpt-4o-mini",
			Success:        true,
			ContentSampled: true,
			Input:          []byte(`{"messages":[]}`),
			StartUnixNano:  now.Add(-time.Second).UnixNano(),
			EndUnixNano:    now.UnixNano(),
			LatencyMs:      1000,
		})
	}

	emit("before-switch")
	oldSink.waitSpans(t, 1, 3*time.Second)
	before := oldSink.requestCount()

	ApplySettings(Settings{
		Defaults:    Rates{Metadata: 100, Content: 100},
		ParentBased: true,
		Endpoint:    &EndpointSettings{Host: nextSink.server.URL},
	})

	cfg := CurrentConfig()
	if cfg.Host != nextSink.server.URL {
		t.Fatalf("running export host: %q", cfg.Host)
	}
	// Empty ConsoleURL means "same as Host", exactly as it does in the
	// environment — the jump link must not keep pointing at the old instance.
	if got := cfg.ConsoleBase(); got != nextSink.server.URL {
		t.Fatalf("console base must fall back to the new host: %q", got)
	}

	emit("after-switch")
	nextSink.waitSpans(t, 1, 3*time.Second)

	// Give the old worker a beat to flush anything it still held. It must not
	// receive the post-switch span: a stale worker re-aimed mid-flight is how
	// a canary batch ends up in production.
	time.Sleep(120 * time.Millisecond)
	if got := oldSink.requestCount(); got != before {
		t.Fatalf("old sink received %d more request(s) after the switch", got-before)
	}
}

// An unrelated save must not reset the exporter: every reset leaks an idle
// worker goroutine, and the rates are saved far more often than the endpoint.
func TestUnrelatedSaveKeepsTheExporter(t *testing.T) {
	s := newSink(t)
	conf := testConfig(s.server.URL)
	conf.FlushIntervalMS = 20
	setConfig(conf)

	first := exporterFor(current())

	ApplySettings(Settings{
		Defaults:    Rates{Metadata: 50, Content: 10},
		ParentBased: true,
		Quality:     &QualitySettings{ErrorSampleRate: 100, Redact: true, Environment: "staging"},
	})

	if again := exporterFor(current()); again != first {
		t.Fatal("a sampling-only save must not rebuild the exporter")
	}
	if got := CurrentConfig().Environment; got != "staging" {
		t.Fatalf("quality settings must still apply: %q", got)
	}
}

// A request that captured the old config just before a switch must not
// resurrect the old endpoint as the global exporter (and must not make every
// interleaved request rebuild a worker). The live route always wins.
func TestStaleConfigCannotResurrectOldExporter(t *testing.T) {
	prev := current()
	defer setConfig(prev)
	oldSink, nextSink := newSink(t), newSink(t)
	oldConf, nextConf := testConfig(oldSink.server.URL), testConfig(nextSink.server.URL)
	oldConf.FlushIntervalMS, nextConf.FlushIntervalMS = 20, 20

	setConfig(oldConf)
	oldExp := exporterFor(oldConf)
	// Flush nothing; the switch retires the old exporter.

	setConfig(nextConf)
	liveExp := exporterFor(nextConf)

	// Simulate a request that still holds oldConf and finalizes after the
	// switch. It must get the live exporter, not an old-route exporter.
	staleExp := exporterFor(oldConf)
	require.Same(t, liveExp, staleExp)
	require.True(t, oldExp.retired.Load())

	staleExp.enqueue(&Snapshot{
		TraceID: TraceID("after"), SpanID: SpanID("after"), RequestID: "after",
		Name: "after", Success: true,
	})
	spans := nextSink.waitSpans(t, 1, 3*time.Second)
	assert.Equal(t, "after", spans[0]["name"])
	assert.Zero(t, oldSink.requestCount(), "stale config must not send to the old endpoint")

	// Interleaving old-config calls must keep the live exporter identity stable.
	require.Same(t, liveExp, exporterFor(oldConf))
	require.Same(t, liveExp, exporterFor(nextConf))
}

// A retired worker flushes what was already queued, then exits instead of
// idling forever on its ticker. New requests only reach the new endpoint.
func TestRetiredWorkerDrainsAndExits(t *testing.T) {
	prev := current()
	defer setConfig(prev)
	oldSink, nextSink := newSink(t), newSink(t)
	oldConf, nextConf := testConfig(oldSink.server.URL), testConfig(nextSink.server.URL)
	oldConf.FlushIntervalMS = 60
	nextConf.FlushIntervalMS = 20

	setConfig(oldConf)
	oldExp := exporterFor(oldConf)
	oldExp.enqueue(&Snapshot{
		TraceID: TraceID("pending"), SpanID: SpanID("pending"), RequestID: "pending",
		Name: "pending", Success: true,
	})
	// Switch before the old worker's first tick: its queued span must still
	// be drained to the old sink, then the worker exits.
	setConfig(nextConf)

	oldSpans := oldSink.waitSpans(t, 1, 3*time.Second)
	assert.Equal(t, "pending", oldSpans[0]["name"])

	exporterFor(nextConf).enqueue(&Snapshot{
		TraceID: TraceID("new"), SpanID: SpanID("new"), RequestID: "new",
		Name: "new", Success: true,
	})
	nextSink.waitSpans(t, 1, 3*time.Second)

	before := oldSink.requestCount()
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, before, oldSink.requestCount(), "retired worker must not keep polling the old endpoint")
}

// exporterFor trusts the live config. Changing any routing field on the live
// config (even without resetExporter) must rebuild the exporter and retire
// the previous one.
func TestExporterRouteIdentity(t *testing.T) {
	prev := current()
	defer setConfig(prev)
	conf := testConfig("http://unused")
	setConfig(conf)
	before := exporterFor(conf)
	for _, change := range []func(*Config){
		func(c *Config) { c.PublicKey = "new-public" },
		func(c *Config) { c.SecretKey = "sk-change-me" },
		func(c *Config) { c.ProjectID = "new-project" },
		func(c *Config) { c.Host = "http://other-unused" },
	} {
		next := *conf
		change(&next)
		// Publish without resetExporter to exercise exporterFor's own route check.
		currentConf.Store(&next)
		after := exporterFor(&next)
		assert.NotSame(t, before, after)
		assert.True(t, before.retired.Load(), "replaced exporter must be retired")
		conf, before = &next, after
	}
}
