package config

import "testing"

type sliceTarget struct {
	Name   string `json:"name"`
	Prefix string `json:"prefix"`
}

type sliceNested struct {
	Label string `json:"label"`
}

type testConfigWithSlice struct {
	Targets []sliceTarget `json:"targets"`
	Nested  sliceNested   `json:"nested"`
}

// 删除切片元素里被省略的字段必须生效：json.Unmarshal 复用既有元素、不清零，
// 旧实现里 targets[0].prefix 会保留旧值（产物转存前缀 API 热更新失效的根因）。
func TestUpdateConfigFromMap_SliceElementFieldsReplaced(t *testing.T) {
	cfg := &testConfigWithSlice{
		Targets: []sliceTarget{{Name: "oss", Prefix: "jieapi-com/"}},
		Nested:  sliceNested{Label: "old"},
	}

	err := UpdateConfigFromMap(cfg, map[string]string{
		"targets": `[{"name":"oss"}]`,
		"nested":  `{}`,
	})
	if err != nil {
		t.Fatalf("UpdateConfigFromMap failed: %v", err)
	}

	if len(cfg.Targets) != 1 || cfg.Targets[0].Name != "oss" {
		t.Fatalf("Targets = %+v, want one entry named oss", cfg.Targets)
	}
	if cfg.Targets[0].Prefix != "" {
		t.Errorf("Targets[0].Prefix = %q, want empty after it was omitted", cfg.Targets[0].Prefix)
	}
	if cfg.Nested.Label != "" {
		t.Errorf("Nested.Label = %q, want empty after update", cfg.Nested.Label)
	}
}
