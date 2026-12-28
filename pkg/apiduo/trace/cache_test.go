package trace

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestObservationCacheLRU(t *testing.T) {
	a, b, d := observationKey("trace", "a"), observationKey("trace", "b"), observationKey("other", "a")
	c := newObservationCache(3*512 + len(a) + len(b) + len(d) + 10)
	c.putFull(a, &Observation{Input: "12345"})
	c.putFull(b, &Observation{Output: "12345"})
	require.NotNil(t, c.getMeta(a))
	c.putFull(d, &Observation{Name: "x"})
	assert.Nil(t, c.getFull(b))
	require.NotNil(t, c.getFull(a))
	require.NotNil(t, c.getFull(d))
	c.putFull(d, &Observation{Output: strings.Repeat("x", 512+len(b)+6)})
	assert.Nil(t, c.getFull(a))
	assert.NotNil(t, c.getFull(d))
}

func TestObservationCacheBounds(t *testing.T) {
	key := observationKey("trace", "req")
	obs := &Observation{Name: "chat", Input: "12345", ContentFlag: "sampled", ContentSampled: true}
	c := newObservationCache(512 + len(key) + len("chat") + len("sampled") + 4)
	c.putFull(key, obs)
	meta := c.getMeta(key)
	require.NotNil(t, meta)
	assert.Equal(t, "chat", meta.Name)
	assert.Empty(t, meta.Input)
	assert.Nil(t, c.getFull(key))
	c.putBody(key, &Observation{Output: "12345"})
	assert.Nil(t, c.getBody(key))
	assert.Equal(t, meta, c.getMeta(key))
	c.putBody(key, &Observation{Output: "1234"})
	require.NotNil(t, c.getFull(key))
	assert.Equal(t, "1234", c.getFull(key).Output)
	c.putBody(key, &Observation{Output: "too large"})
	assert.Equal(t, "1234", c.getBody(key).Output)
	c.putBody("large", &Observation{Input: strings.Repeat("a", 32)})
	assert.Nil(t, c.getBody("large"))
	for _, tc := range []struct {
		cache *observationCache
		key   string
	}{
		{newObservationCache(0), key}, {c, observationKey("trace", "")},
	} {
		tc.cache.putFull(tc.key, obs)
		tc.cache.putBody(tc.key, obs)
		tc.cache.putMeta(tc.key, obs)
		assert.Nil(t, tc.cache.getMeta(tc.key))
		assert.Nil(t, tc.cache.getBody(tc.key))
		assert.Nil(t, tc.cache.getFull(tc.key))
	}
}

func TestObservationCacheMergeAndCopies(t *testing.T) {
	key := observationKey("trace", "req")
	for _, tc := range []struct {
		flag          string
		sampled       bool
		input, output string
	}{
		{"unknown", true, "prompt", "answer"},
		{"stripped", false, "", ""},
		{"sampled", true, "prompt", "answer"},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			c := newObservationCache(4096)
			c.putBody(key, &Observation{ObservationID: "span", Input: "prompt", Output: "answer", ContentFlag: "unknown"})
			assert.Nil(t, c.getMeta(key))
			assert.Nil(t, c.getFull(key))
			require.NotNil(t, c.getBody(key))
			c.putMeta(key, &Observation{ObservationID: "span", Model: "m", ContentFlag: tc.flag})
			meta := c.getMeta(key)
			require.NotNil(t, meta)
			assert.Empty(t, meta.Input)
			assert.Empty(t, meta.Output)
			assert.Equal(t, tc.sampled, meta.ContentSampled)
			meta.Model = "modified"
			body := c.getBody(key)
			require.NotNil(t, body)
			assert.Equal(t, tc.input, body.Input)
			assert.Equal(t, tc.output, body.Output)
			assert.Equal(t, tc.sampled, body.ContentSampled)
			body.Input = "modified"
			full := c.getFull(key)
			require.NotNil(t, full)
			assert.Equal(t, tc.input, full.Input)
			assert.Equal(t, tc.output, full.Output)
			assert.Equal(t, "m", full.Model)
			assert.Equal(t, tc.flag, full.ContentFlag)
			assert.Equal(t, tc.sampled, full.ContentSampled)
		})
	}
}

func TestObservationCacheConfigSwap(t *testing.T) {
	prev := current()
	defer setConfig(prev)
	conf := &Config{LocalCacheBytes: 4096}
	setConfig(conf)
	key := observationKey("trace", "req")
	old := currentConf.Load().cache
	old.putFull(key, &Observation{Input: "before"})
	ApplySettings(Settings{Quality: &QualitySettings{Redact: true}})
	old.putFull(key, &Observation{Input: "in flight"})
	assert.Nil(t, currentConf.Load().cache.getFull(key))
	currentConf.Load().cache.putFull(key, &Observation{Input: "after"})
	setConfig(conf)
	assert.Nil(t, currentConf.Load().cache.getFull(key))
}

func TestObservationCacheSurvivesOptionSync(t *testing.T) {
	prev := current()
	defer setConfig(prev)
	conf := testConfig("http://original")
	conf.LocalCacheBytes = 4096
	setConfig(conf)
	settings := Settings{
		Defaults: Rates{Metadata: 100, Content: 50},
		Rules: []Rule{
			{Models: []string{"m"}, Days: []int{1}, HasWindow: true, StartMinute: 10, EndMinute: 20, Rates: Rates{Metadata: 80, Content: 25}},
			{Exclude: true},
		},
		Location:    time.FixedZone("office", 8*3600),
		ParentBased: true, ViewerUserIDs: []int{7, 9},
		Body:     &BodySettings{Mode: BodyFull, HeadBytes: 64, TailBytes: 32, FullBytes: 2 << 20},
		Quality:  &QualitySettings{ErrorSampleRate: 100, Redact: true, Environment: "staging"},
		Endpoint: &EndpointSettings{Host: "http://original", ConsoleURL: "https://console.example"},
	}
	ApplySettings(settings)
	state := currentConf.Load()
	worker := exporterFor(current())
	key := observationKey("trace", "req")
	obs := &Observation{Input: "cached", ContentFlag: "sampled", ContentSampled: true}
	state.cache.putFull(key, obs)
	for range 2 {
		settings.Location = time.FixedZone("office", 8*3600)
		settings.Quality.Environment = " staging "
		settings.Endpoint.Host = "http://original/"
		ApplySettings(settings)
		require.Same(t, state, currentConf.Load())
		assert.Same(t, state.cache, currentConf.Load().cache)
		assert.Same(t, worker, exporterFor(current()))
		assert.Equal(t, obs, currentConf.Load().cache.getFull(key))
	}

	for _, change := range []func(){
		func() { settings.Quality.Redact = false },
		func() { settings.Endpoint.Host = "http://next" },
		func() { settings.Rules[0], settings.Rules[1] = settings.Rules[1], settings.Rules[0] },
		func() { settings.Rules[1].Rates.Content++ },
		func() { settings.Rules[1].Days[0] = 2 },
		func() { settings.Location = time.UTC },
		func() { settings.ViewerUserIDs = []int{7} },
		func() { settings.Body.FullBytes = 4 << 20 },
	} {
		before := currentConf.Load().cache
		before.putFull(key, obs)
		change()
		ApplySettings(settings)
		assert.NotSame(t, before, currentConf.Load().cache)
		assert.Nil(t, currentConf.Load().cache.getFull(key))
	}
}

func TestObservationCacheStrippedStopsBody(t *testing.T) {
	key := observationKey("trace", "req")
	for _, tc := range []struct{ metaFlag, bodyFlag string }{
		{"stripped", "unknown"}, {"stripped", "sampled"}, {"stripped", "stripped"}, {"sampled", "stripped"},
	} {
		t.Run(tc.metaFlag+"-"+tc.bodyFlag, func(t *testing.T) {
			c := newObservationCache(1024)
			c.putMeta(key, &Observation{ObservationID: "span", ContentFlag: tc.metaFlag})
			result := c.putBody(key, &Observation{ObservationID: "span", ContentFlag: tc.bodyFlag, Input: strings.Repeat("x", 1024), Output: "answer"})
			for _, obs := range []*Observation{result, c.getBody(key), c.getFull(key)} {
				require.NotNil(t, obs)
				assert.Equal(t, "stripped", obs.ContentFlag)
				assert.False(t, obs.ContentSampled)
				assert.Empty(t, obs.Input)
				assert.Empty(t, obs.Output)
			}
			assert.Equal(t, 512+len(key)+len("span")+len("stripped"), c.bytes)
		})
	}
	c := newObservationCache(1024)
	c.putFull(key, &Observation{ObservationID: "span", ContentFlag: "sampled", Input: "before"})
	c.putMeta(key, &Observation{ObservationID: "span", ContentFlag: "stripped", Model: strings.Repeat("m", 1024)})
	assert.Nil(t, c.getBody(key))
}

func TestObservationCacheSpanIdentity(t *testing.T) {
	key := observationKey("trace", "req")
	meta := &Observation{ObservationID: "A", Model: "model"}
	body := &Observation{ObservationID: "B", Input: "prompt", ContentSampled: true}
	c := newObservationCache(4096)
	c.putMeta(key, meta)
	c.putBody(key, body)
	assert.Nil(t, c.getFull(key))
	assert.Nil(t, c.getMeta(key))
	assert.Equal(t, body, c.getBody(key))
	assert.Equal(t, 512+len(key)+len("B")+len("prompt"), c.bytes)
	c.putMeta(key, meta)
	assert.Nil(t, c.getFull(key))
	assert.Nil(t, c.getBody(key))
	assert.Equal(t, meta, c.getMeta(key))
	assert.Equal(t, 512+len(key)+len("A")+len("model"), c.bytes)
	c.putFull(key, &Observation{ObservationID: "C", Output: "new"})
	require.NotNil(t, c.getFull(key))
	assert.Equal(t, "C", c.getFull(key).ObservationID)
	assert.Empty(t, c.getFull(key).Model)
	for _, ids := range [][2]string{{"A", "A"}, {"A", ""}, {"", "A"}} {
		c := newObservationCache(4096)
		c.putMeta(key, &Observation{ObservationID: ids[0], Model: "model"})
		c.putBody(key, &Observation{ObservationID: ids[1], Input: "prompt"})
		full := c.getFull(key)
		require.NotNil(t, full)
		assert.Equal(t, "A", full.ObservationID)
		assert.Equal(t, "model", full.Model)
		assert.Equal(t, "prompt", full.Input)
	}
}

func TestObservationCacheVariableSizeAndReplacement(t *testing.T) {
	key := observationKey("trace", "req")
	c := newObservationCache(1024 + len(key))
	c.putFull(key, &Observation{Model: strings.Repeat("m", 510), Input: "abc"})
	assert.NotNil(t, c.getMeta(key))
	assert.Nil(t, c.getBody(key))
	assert.Equal(t, 512+len(key)+510, c.bytes)
	c.putFull(key, &Observation{Model: "m", Input: "x", Output: "y"})
	assert.Equal(t, 512+len(key)+3, c.bytes)
	other := observationKey("trace", "other")
	c.putFull(other, &Observation{Model: strings.Repeat("m", 513)})
	assert.Nil(t, c.getMeta(other))
	assert.NotNil(t, c.getFull(key))
	assert.Equal(t, 512+len(key)+3, c.bytes)
}

func TestObservationCacheTraceIDCase(t *testing.T) {
	c := newObservationCache(4096)
	upper, lower := observationKey("ABCDEF", "Req"), observationKey("abcdef", "Req")
	c.putFull(upper, &Observation{Model: "first"})
	require.NotNil(t, c.getFull(lower))
	assert.Equal(t, "first", c.getFull(lower).Model)
	c.putFull(lower, &Observation{Model: "second"})
	assert.Equal(t, "second", c.getFull(upper).Model)
	assert.Nil(t, c.getFull(observationKey("abcdef", "req")))
}
