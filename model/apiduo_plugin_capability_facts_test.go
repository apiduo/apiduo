package model

import (
	"slices"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"github.com/QuantumNous/new-api/pluginkit"
	builtinplugins "github.com/QuantumNous/new-api/plugins"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func compileCapabilityProbe(t *testing.T, key, extraJS string) *pluginkit.Engine {
	t.Helper()
	src, err := builtinplugins.Source(key)
	require.NoError(t, err)
	engine, err := pluginkit.Compile(src+"\n"+extraJS, pluginkit.Options{Key: key})
	require.NoError(t, err)
	return engine
}

// TestPluginCapabilityFactsMatchPluginEngine runs the embedded plugin JavaScript
// tables and boundary validators to guarantee our supplement profiles never drift
// from what the executing plugins actually accept or reject.
func TestPluginCapabilityFactsMatchPluginEngine(t *testing.T) {
	// 1. Doubao: verify every supplement image/video entry matches IMAGE_MODELS / VIDEO_MODELS
	// and pass real boundary inputs through imageSize() and videoResolution().
	doubaoEngine := compileCapabilityProbe(t, "doubao", `
export function __tables() {
  const images = {}, videos = {};
  for (const [k, v] of Object.entries(IMAGE_MODELS)) images[k] = { presets: v.presets, minPixels: v.minPixels, maxPixels: v.maxPixels, maxReferenceImages: v.maxReferenceImages, layers: v.layers, outputFormat: v.outputFormat };
  for (const [k, v] of Object.entries(VIDEO_MODELS)) videos[k] = { resolutions: v.resolutions, maxDuration: v.maxDuration };
  return { images, videos };
}
export function __probeImage(model, body) {
  try { convertImage({ model, upstreamModel: model, requestBody: body }); return { ok: true }; } catch (e) { return { ok: false, error: String(e.message || e) }; }
}
export function __probeVideo(model, body) {
  try { videoResolution({ model, upstreamModel: model, requestBody: body }); return { ok: true }; } catch (e) { return { ok: false, error: String(e.message || e) }; }
}
`)
	var tables struct {
		Images map[string]struct {
			Presets            []string `json:"presets"`
			MinPixels          int64    `json:"minPixels"`
			MaxPixels          int64    `json:"maxPixels"`
			MaxReferenceImages int      `json:"maxReferenceImages"`
			Layers             bool     `json:"layers"`
			OutputFormat       bool     `json:"outputFormat"`
		} `json:"images"`
		Videos map[string]struct {
			Resolutions []string `json:"resolutions"`
			MaxDuration int      `json:"maxDuration"`
		} `json:"videos"`
	}
	res, err := doubaoEngine.Call(t.Context(), "__tables")
	require.NoError(t, err)
	require.NoError(t, remarshalCommon(res, &tables))

	byModel := map[string]ModelCapabilityProfile{}
	for _, p := range pluginCapabilityProfiles {
		if p.PluginKey == "doubao" {
			byModel[p.Model] = p
		}
	}
	for model, want := range tables.Images {
		p, ok := byModel[model]
		require.True(t, ok, "missing supplement image profile for %s", model)
		assert.Equal(t, want.Presets, p.SizeTiers, model)
		assert.Equal(t, want.MinPixels, p.MinPixels, model)
		assert.Equal(t, want.MaxPixels, p.MaxPixels, model)
		require.NotNil(t, p.MaxRefImages)
		assert.Equal(t, want.MaxReferenceImages, *p.MaxRefImages, model)
		assert.Equal(t, want.Layers, p.SupportsLayerDecomposition, model)
		assert.Equal(t, want.OutputFormat, p.SupportsOutputFormat, model)

		// Execute plugin validator at boundaries.
		validURL := "https://example.com/a.png"
		makeBody := func(refCount int, size any) map[string]any {
			imgs := make([]string, refCount)
			for i := range imgs {
				imgs[i] = validURL
			}
			b := map[string]any{"model": model, "prompt": "test", "image": imgs}
			if size != nil {
				b["size"] = size
			}
			return b
		}
		okRes, _ := callProbe(t, doubaoEngine, "__probeImage", model, makeBody(*p.MaxRefImages, nil))
		assert.True(t, okRes, "%s must accept %d ref images", model, *p.MaxRefImages)
		failRes, _ := callProbe(t, doubaoEngine, "__probeImage", model, makeBody(*p.MaxRefImages+1, nil))
		assert.False(t, failRes, "%s must reject %d ref images", model, *p.MaxRefImages+1)

		// Size tiers all accepted.
		for _, tier := range p.SizeTiers {
			okSize, _ := callProbe(t, doubaoEngine, "__probeImage", model, makeBody(0, tier))
			assert.True(t, okSize, "%s must accept tier %s", model, tier)
		}
		// Pixel min and max accepted (1:1 square within pixel bounds? If minPx is square boundary, ratio=1 valid).
		okMin, _ := callProbe(t, doubaoEngine, "__probeImage", model, makeBody(0, squareSizeForArea(p.MinPixels)))
		assert.True(t, okMin, "%s must accept minPixels %d", model, p.MinPixels)
		// Unsupported preset outside SizeTiers (e.g. 4K when not allowed, or 3K) must fail.
		for _, tier := range []string{"1K", "1.5K", "2K", "3K", "4K"} {
			if !containsStr(p.SizeTiers, tier) {
				okNo, _ := callProbe(t, doubaoEngine, "__probeImage", model, makeBody(0, tier))
				assert.False(t, okNo, "%s must reject unsupported tier %s", model, tier)
			}
		}
		// Verify contract projection exposes max_items and size hints consistent with plugin boundaries.
		tpl, found := modelregistry.GetTemplate("images.generate@1")
		require.True(t, found)
		facts := modelregistry.ModelFacts{}
		mergeImageProfilesIntoFacts(&facts, []ModelCapabilityProfile{p})
		eff, issues, _ := modelregistry.ResolveForModel(tpl, modelregistry.Delta{}, facts)
		require.Empty(t, issues)
		require.NotNil(t, eff.Params["image"].MaxItems)
		assert.Equal(t, *p.MaxRefImages, *eff.Params["image"].MaxItems)
		assert.Equal(t, "facts", eff.Params["image"].Source)
		assert.Contains(t, eff.Params["size"].Enum, p.SizeTiers[0])
		assert.True(t, eff.Params["size"].EnumOpen)
	}

	for model, want := range tables.Videos {
		// Find video profile — doubao video profiles are sourced dynamically from UsageForModel for resolution
		// and from VIDEO_MODELS maxDuration via doubaoVideoDurationProfiles(). Ensure helper matches.
		prof, ok := builtinPluginProfileForModel("doubao", model)
		require.True(t, ok, model)
		durMax := prof.DurationMax
		require.NotNil(t, durMax, model)
		assert.Equal(t, want.MaxDuration, *durMax, model)
		for _, res := range want.Resolutions {
			okV, _ := callProbe(t, doubaoEngine, "__probeVideo", model, map[string]any{"model": model, "prompt": "x", "metadata": map[string]any{"resolution": res}})
			assert.True(t, okV, "%s must accept resolution %s", model, res)
		}
		rejectedTier := ""
		for _, cand := range []string{"480p", "720p", "1080p", "4k"} {
			if !slices.Contains(want.Resolutions, cand) {
				rejectedTier = cand
				break
			}
		}
		if rejectedTier != "" {
			okBad, _ := callProbe(t, doubaoEngine, "__probeVideo", model, map[string]any{"model": model, "prompt": "x", "metadata": map[string]any{"resolution": rejectedTier}})
			assert.False(t, okBad, "model=%s must reject %s", model, rejectedTier)
		}
	}

	// 2. Alibaba: verify image limits and video WAN_MODELS via plugin buildSubmitRequest / tables.
	aliEngine := compileCapabilityProbe(t, "alibaba", `
export function __tables() {
  const qwen = {};
  for (const [k, v] of Object.entries(QWEN_IMAGE_LIMITS)) qwen[k] = v;
  const wan = {};
  for (const [k, v] of Object.entries(WAN_MODELS)) wan[k] = { resolutions: v.resolutions, maxDuration: v.maxDuration, durations: v.durations || null };
  return { qwen, wan };
}
export function __probeImage(model, body) {
  try {
    buildSubmitRequest({ model, upstreamModel: model, action: body.image ? "image_to_image" : "text_to_image", requestBody: body });
    return { ok: true };
  } catch (e) { return { ok: false, error: String(e.message || e) }; }
}
`)
	var aliTables struct {
		Qwen map[string]struct {
			MaxN  int `json:"maxN"`
			MaxIn int `json:"maxInput"`
			MinIn int `json:"minInput"`
		} `json:"qwen"`
		Wan map[string]struct {
			Resolutions []string `json:"resolutions"`
			MaxDuration *int     `json:"maxDuration"`
			Durations   []int    `json:"durations"`
		} `json:"wan"`
	}
	aliRes, err := aliEngine.Call(t.Context(), "__tables")
	require.NoError(t, err)
	require.NoError(t, remarshalCommon(aliRes, &aliTables))

	aliProfiles := map[string]ModelCapabilityProfile{}
	for _, p := range pluginCapabilityProfiles {
		if p.PluginKey == "alibaba" {
			aliProfiles[p.Model] = p
		}
	}
	for model, want := range aliTables.Qwen {
		p, ok := aliProfiles[model]
		require.True(t, ok, "missing alibaba profile %s", model)
		require.NotNil(t, p.NMax)
		assert.Equal(t, want.MaxN, *p.NMax, model)
		require.NotNil(t, p.MaxRefImages)
		assert.Equal(t, want.MaxIn, *p.MaxRefImages, model)
		if want.MinIn > 0 {
			require.NotNil(t, p.MinRefImages)
			assert.Equal(t, want.MinIn, *p.MinRefImages, model)
		}
	}
	for model, want := range aliTables.Wan {
		p, ok := aliProfiles[model]
		require.True(t, ok, "missing wan profile %s", model)
		assert.Equal(t, want.Resolutions, p.Resolutions, model)
		if want.MaxDuration != nil {
			require.NotNil(t, p.DurationMax, model)
			assert.Equal(t, *want.MaxDuration, *p.DurationMax, model)
		} else if len(want.Durations) > 0 {
			assert.Equal(t, want.Durations, p.Durations, model)
			require.NotNil(t, p.DurationMax, model)
			assert.Equal(t, maxOfInt(want.Durations), *p.DurationMax, model)
		}
	}

	// 3. Hailuo: verify duration boundaries and resolutions with plugin validators.
	hailuoEngine := compileCapabilityProbe(t, "hailuo", `
export function __probeVideo(model, body) {
  try {
    const merged = Object.assign({ model: model }, body);
    const duration = body.duration === undefined ? undefined : Number(body.duration);
    const resolution = body.resolution === undefined ? undefined : String(body.resolution);
    // Exercise h3Duration for H3 family and validateHailuoCombo for V1 family.
    if (model === "MiniMax-H3" || model === "MiniMax-H3-Max") {
      h3Duration(duration, model);
      h3Resolution(merged, model);
    } else {
      validateHailuoCombo(model, duration, resolution, model === "MiniMax-Hailuo-2.3-Fast");
    }
    return { ok: true };
  } catch (e) { return { ok: false, error: String(e.message || e) }; }
}
`)
	for _, p := range pluginCapabilityProfiles {
		if p.PluginKey != "hailuo" {
			continue
		}
		probe := func(duration int, withRes bool, res string) bool {
			body := map[string]any{"duration": duration}
			if withRes {
				body["resolution"] = res
			}
			okH, eMsg := callProbe(t, hailuoEngine, "__probeVideo", p.Model, body)
			if !okH {
				t.Logf("probe %s dur=%d res=%q rejected: %s", p.Model, duration, res, eMsg)
			}
			return okH
		}
		// Duration bounds without resolution constraint apply for every model.
		if len(p.Durations) > 0 {
			for _, d := range p.Durations {
				assert.True(t, probe(d, false, ""), "hailuo %s must accept duration %d", p.Model, d)
			}
			// DurationMax+1 rejected:
			assert.False(t, probe(*p.DurationMax+1, false, ""), "hailuo %s must reject duration %d", p.Model, *p.DurationMax+1)
		} else if p.DurationMin != nil {
			assert.True(t, probe(*p.DurationMin, false, ""))
			assert.False(t, probe(*p.DurationMin-1, false, ""), "hailuo %s must reject below min", p.Model)
		}
		if p.DurationMax != nil {
			if p.DurationMin == nil {
				assert.False(t, probe(*p.DurationMax+1, false, ""), "hailuo %s must reject above max", p.Model)
			} else {
				assert.False(t, probe(*p.DurationMax+1, false, ""))
			}
		}
		// Resolution checks: use duration 6 for fixed 6/10 models, DurationMin for H3.
		resDur := 0
		if len(p.Durations) > 0 {
			resDur = 6
		} else if p.DurationMin != nil {
			resDur = *p.DurationMin
		}
		for _, res := range p.Resolutions {
			if resDur > 0 {
				assert.True(t, probe(resDur, true, res), "hailuo %s must accept res=%s at dur=%d", p.Model, res, resDur)
			}
		}
	}

}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func maxOfInt(ns []int) int {
	m := ns[0]
	for _, n := range ns[1:] {
		if n > m {
			m = n
		}
	}
	return m
}

func squareSizeForArea(px int64) string {
	// Compute a WxH string with exact integer area px (factorable) inside aspect ratio <= 16.
	for i := int64(1); i <= 4096; i++ {
		if px%i == 0 {
			w, h := px/i, i
			if w/h <= 16 && h/w <= 16 {
				return intToStr(w) + "x" + intToStr(h)
			}
		}
	}
	return "1024x1024"
}

func intToStr(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [24]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func callProbe(t *testing.T, engine *pluginkit.Engine, fn string, model string, body map[string]any) (bool, string) {
	t.Helper()
	res, err := engine.Call(t.Context(), fn, model, body)
	require.NoError(t, err)
	m, ok := res.(map[string]any)
	require.True(t, ok, "%T", res)
	allowed, _ := m["ok"].(bool)
	msg, _ := m["error"].(string)
	return allowed, msg
}

func remarshalCommon(v any, target any) error {
	raw, err := common.Marshal(v)
	if err != nil {
		return err
	}
	return common.Unmarshal(raw, target)
}
