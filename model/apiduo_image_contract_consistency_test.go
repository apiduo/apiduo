package model

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"github.com/stretchr/testify/require"
)

func TestImageContractNeverRejectsPluginAcceptedRequests(t *testing.T) {
	tpl, ok := modelregistry.GetTemplate("images.generate@1")
	require.True(t, ok)
	aliEngine := compileCapabilityProbe(t, "alibaba", `
export function __probeFull(model, req) {
  try {
    const op = (req.image && (Array.isArray(req.image) ? req.image.length : 1) > 0) ? "edit" : "generate";
    const dec = protocols.openai_image.decodeRequest({ model: model, operation: op, body: { kind: "json", value: req } });
    buildSubmitRequest({ model: model, upstreamModel: model, action: dec.action, requestBody: dec.requestBody });
    return { ok: true };
  } catch (e) { return { ok: false, error: String(e.message || e) }; }
}
`)
	doubaoEngine := compileCapabilityProbe(t, "doubao", `
export function __probeFull(model, req) {
  try {
    const op = (req.image && (Array.isArray(req.image) ? req.image.length : 1) > 0) ? "edit" : "generate";
    const dec = protocols.openai_image.decodeRequest({ model: model, operation: op, body: { kind: "json", value: req } });
    convertImage({ model: model, upstreamModel: model, requestBody: dec.requestBody });
    return { ok: true };
  } catch (e) { return { ok: false, error: String(e.message || e) }; }
}
`)

	overTotal := 0
	underTotal := 0
	for _, p := range pluginCapabilityProfiles {
		if (p.PluginKey != "alibaba" && p.PluginKey != "doubao") || !isImageProfile(p) {
			continue
		}
		var engine = aliEngine
		if p.PluginKey == "doubao" {
			engine = doubaoEngine
		}

		facts := modelregistry.ModelFacts{}
		mergeImageProfilesIntoFacts(&facts, []ModelCapabilityProfile{p})
		eff, issues, _ := modelregistry.ResolveForModel(tpl, modelregistry.Delta{}, facts)
		require.Empty(t, issues, "model %s resolve failed", p.Model)

		sizes := []any{nil, "1K", "2K", "4K", "512x512", "800x800", "1024x1024", "1280x720", "1024x1280", "1440x720", "2000x720", "1280x320", "400x400", "2400x1000"}
		refCounts := []int{0}
		if p.MaxRefImages != nil {
			if *p.MaxRefImages > 0 {
				refCounts = append(refCounts, 1, *p.MaxRefImages, *p.MaxRefImages+1)
			}
		}
		ns := []any{nil, float64(1), float64(2)}
		overCount, underCount := 0, 0
		var overSamples, underSamples []string
		for _, sz := range sizes {
			for _, rc := range refCounts {
				for _, n := range ns {
					body := map[string]any{"model": p.Model, "prompt": "test"}
					if sz != nil {
						body["size"] = sz
					}
					if n != nil {
						body["n"] = n
					}
					if rc > 0 {
						imgs := make([]string, rc)
						for i := range imgs {
							imgs[i] = "https://example.com/ref.png"
						}
						body["image"] = imgs
					}
					probeRes, err := engine.Call(t.Context(), "__probeFull", p.Model, body)
					require.NoError(t, err)
					m := probeRes.(map[string]any)
					pluginOK, _ := m["ok"].(bool)
					pluginErr, _ := m["error"].(string)

					issuesV := modelregistry.ValidateParams(*eff, body, modelregistry.ValidateOpts{AllowSingleStringImage: true})
					contractOK := len(issuesV) == 0

					if !contractOK && pluginOK {
						overCount++
						if len(overSamples) < 3 {
							overSamples = append(overSamples, fmt.Sprintf("body=%v err=%v", body, issuesV))
						}
					}
					if contractOK && !pluginOK {
						underCount++
						if len(underSamples) < 3 {
							underSamples = append(underSamples, fmt.Sprintf("size=%v n=%v refs=%d (%s)", sz, n, rc, pluginErr))
						}
					}
				}
			}
		}
		overTotal += overCount
		underTotal += underCount
		if overCount > 0 || underCount > 0 {
			t.Logf("%s/%s: over=%d under=%d", p.PluginKey, p.Model, overCount, underCount)
			for _, s := range overSamples {
				t.Logf("  OVER: %s", s)
			}
			for _, s := range underSamples {
				t.Logf("  UNDER: %s", s)
			}
		}
	}
	t.Logf("TOTAL over=%d under=%d", overTotal, underTotal)
	if overTotal != 0 {
		t.Fatalf("contract over-restricts plugin-accepted requests in %d cases", overTotal)
	}
}
