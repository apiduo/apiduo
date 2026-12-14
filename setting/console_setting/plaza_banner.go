package console_setting

import (
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

// MaxPlazaBannerURLLength caps the stored address; long enough for a signed
// image URL, short enough that a garbage paste cannot bloat every catalog
// response.
const MaxPlazaBannerURLLength = 2048

// PlazaBanner is the public projection of the optional hero background images.
// Empty strings mean "use the theme's built-in background".
type PlazaBanner struct {
	Light string `json:"light"`
	Dark  string `json:"dark"`
}

// NormalizePlazaBannerURL trims and checks a configured banner URL. Anything
// that is not an absolute http(s) URL is dropped: the value ends up in an
// <img src> on the public page, so javascript:/data: must never survive.
func NormalizePlazaBannerURL(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || utf8.RuneCountInString(v) > MaxPlazaBannerURLLength {
		return ""
	}
	if strings.ContainsAny(v, " \t\r\n") {
		return ""
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return v
}

// ValidatePlazaBannerURL is the write-time check used by the option API.
func ValidatePlazaBannerURL(raw string) error {
	v := strings.TrimSpace(raw)
	if v == "" {
		return nil
	}
	if utf8.RuneCountInString(v) > MaxPlazaBannerURLLength {
		return fmt.Errorf("图片地址最长 %d 个字符", MaxPlazaBannerURLLength)
	}
	if NormalizePlazaBannerURL(v) == "" {
		return fmt.Errorf("只接受 http(s) 图片地址")
	}
	return nil
}

// GetPlazaBanner returns the sanitized banner URLs for the public catalog.
func GetPlazaBanner() PlazaBanner {
	cs := GetConsoleSetting()
	return PlazaBanner{
		Light: NormalizePlazaBannerURL(cs.PlazaBannerLight),
		Dark:  NormalizePlazaBannerURL(cs.PlazaBannerDark),
	}
}
