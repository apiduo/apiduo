package model

import (
	"errors"
	"strings"
	"testing"
)

func TestParseModelMapping(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    int
		wantErr string
	}{
		{name: "空串等于未启用", raw: "", want: 0},
		{name: "空白等于未启用", raw: "   ", want: 0},
		{name: "单条", raw: `{"my-chat":"deepseek-chat"}`, want: 1},
		{name: "多条", raw: `{"my-chat":"deepseek-chat","my-reason":"deepseek-reasoner"}`, want: 2},
		{name: "非法 JSON", raw: `{`, wantErr: "invalid model mapping"},
		{name: "键带空格", raw: `{"my chat":"deepseek-chat"}`, wantErr: "invalid model alias"},
		{name: "键以 @ 开头", raw: `{"@files":"deepseek-chat"}`, wantErr: "invalid model alias"},
		{name: "自指", raw: `{"deepseek-chat":"deepseek-chat"}`, wantErr: "maps to itself"},
		{name: "空目标", raw: `{"my-chat":""}`, wantErr: "empty target"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mapping, err := ParseModelMapping(tc.raw)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if len(mapping) != tc.want {
					t.Fatalf("got %d entries, want %d", len(mapping), tc.want)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestResolveRequestModel(t *testing.T) {
	t.Run("未启用映射时原样返回", func(t *testing.T) {
		token := &Token{}
		got, hit, err := token.ResolveRequestModel("anything")
		if err != nil || hit || got != "anything" {
			t.Fatalf("got (%q,%v,%v)", got, hit, err)
		}
	})

	t.Run("命中时返回目录名并标记命中", func(t *testing.T) {
		token := &Token{ModelMapping: `{"my-chat":"deepseek-chat"}`}
		got, hit, err := token.ResolveRequestModel("my-chat")
		if err != nil || !hit || got != "deepseek-chat" {
			t.Fatalf("got (%q,%v,%v)", got, hit, err)
		}
	})

	t.Run("未命中且严格时拒绝", func(t *testing.T) {
		token := &Token{ModelMapping: `{"my-chat":"deepseek-chat"}`}
		if _, _, err := token.ResolveRequestModel("typo"); !errors.Is(err, ErrModelNotMapped) {
			t.Fatalf("got %v, want ErrModelNotMapped", err)
		}
	})

	t.Run("未命中但透传时原样放行", func(t *testing.T) {
		token := &Token{ModelMapping: `{"my-chat":"deepseek-chat"}`, ModelMappingPassthrough: true}
		got, hit, err := token.ResolveRequestModel("typo")
		if err != nil || hit || got != "typo" {
			t.Fatalf("got (%q,%v,%v)", got, hit, err)
		}
	})
}

func TestValidateModelMappingAgainstCatalog(t *testing.T) {
	catalog := map[string]bool{"deepseek-chat": true, "gpt-4": true}
	allowed := map[string]bool{"deepseek-chat": true}

	cases := []struct {
		name    string
		mapping map[string]string
		allowed map[string]bool
		wantErr string
	}{
		{name: "全部合法", mapping: map[string]string{"a": "deepseek-chat"}, allowed: allowed},
		{name: "目标不存在", mapping: map[string]string{"a": "nope"}, allowed: nil, wantErr: "not an available model"},
		{name: "目标不在白名单", mapping: map[string]string{"a": "gpt-4"}, allowed: allowed, wantErr: "outside this key's allowed models"},
		{name: "多跳", mapping: map[string]string{"a": "b", "b": "deepseek-chat"}, allowed: nil, wantErr: "chained mappings"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateModelMappingAgainstCatalog(tc.mapping, catalog, tc.allowed)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got %v, want %q", err, tc.wantErr)
			}
		})
	}
}
