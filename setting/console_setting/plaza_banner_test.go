package console_setting

import (
	"strings"
	"testing"
)

func TestNormalizePlazaBannerURL(t *testing.T) {
	ok := []string{
		"",
		"   ",
		"https://cdn.example.com/plaza/light.webp",
		"http://127.0.0.1:8080/hero.png",
	}
	for _, raw := range ok {
		want := strings.TrimSpace(raw)
		if got := NormalizePlazaBannerURL(raw); got != want {
			t.Errorf("NormalizePlazaBannerURL(%q) = %q, want %q", raw, got, want)
		}
	}

	bad := []string{
		"javascript:alert(1)",
		"data:image/png;base64,AAAA",
		"ftp://cdn.example.com/hero.png",
		"//cdn.example.com/hero.png",
		"cdn.example.com/hero.png",
		"https://cdn.example.com/a b.png",
		"https://",
		"https://cdn.example.com/" + strings.Repeat("a", MaxPlazaBannerURLLength),
	}
	for _, raw := range bad {
		if got := NormalizePlazaBannerURL(raw); got != "" {
			t.Errorf("NormalizePlazaBannerURL(%q) = %q, want empty", raw, got)
		}
	}
}

func TestValidatePlazaBannerURL(t *testing.T) {
	if err := ValidatePlazaBannerURL(""); err != nil {
		t.Fatalf("empty URL should be allowed, got %v", err)
	}
	if err := ValidatePlazaBannerURL("https://cdn.example.com/light.webp"); err != nil {
		t.Fatalf("valid URL rejected: %v", err)
	}
	if err := ValidatePlazaBannerURL("https://cdn.example.com/" + strings.Repeat("a", MaxPlazaBannerURLLength)); err == nil || !strings.Contains(err.Error(), "2048") {
		t.Fatalf("oversized URL should mention the limit, got %v", err)
	}
	if err := ValidatePlazaBannerURL("javascript:alert(1)"); err == nil || !strings.Contains(err.Error(), "http(s)") {
		t.Fatalf("javascript URL should be rejected, got %v", err)
	}
}

func TestGetPlazaBannerSanitizesStoredValues(t *testing.T) {
	previousLight := GetConsoleSetting().PlazaBannerLight
	previousDark := GetConsoleSetting().PlazaBannerDark
	t.Cleanup(func() {
		GetConsoleSetting().PlazaBannerLight = previousLight
		GetConsoleSetting().PlazaBannerDark = previousDark
	})

	GetConsoleSetting().PlazaBannerLight = "  https://cdn.example.com/light.webp  "
	GetConsoleSetting().PlazaBannerDark = "javascript:alert(1)"

	got := GetPlazaBanner()
	if got.Light != "https://cdn.example.com/light.webp" {
		t.Errorf("Light = %q", got.Light)
	}
	if got.Dark != "" {
		t.Errorf("Dark = %q, want empty for unsafe URL", got.Dark)
	}
}
