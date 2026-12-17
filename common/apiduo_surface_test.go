package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseApiduoSurface(t *testing.T) {
	cases := map[string]string{
		"":       SurfaceFull,
		"full":   SurfaceFull,
		" FULL ": SurfaceFull,
		"coding": SurfaceCoding,
		"Coding": SurfaceCoding,
	}
	for raw, want := range cases {
		got, err := ParseApiduoSurface(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, got, raw)
	}
	for _, invalid := range []string{"standalone", "full,coding", "123"} {
		_, err := ParseApiduoSurface(invalid)
		assert.Error(t, err, invalid)
	}
}

func TestApiduoSurfaceForHost(t *testing.T) {
	t.Setenv(ApiduoSurfaceEnv, "")
	t.Setenv(ApiduoCodingHostsEnv, "coding.example.com, Plan.Example.com:8443 ,,")
	assert.Equal(t, SurfaceFull, ApiduoSurfaceForHost("www.example.com"))
	assert.Equal(t, SurfaceCoding, ApiduoSurfaceForHost("coding.example.com"))
	assert.Equal(t, SurfaceCoding, ApiduoSurfaceForHost("CODING.EXAMPLE.COM:443"))
	assert.Equal(t, SurfaceCoding, ApiduoSurfaceForHost("plan.example.com:8443"))
	// Host 匹配按主机名，不区分端口。
	assert.Equal(t, SurfaceCoding, ApiduoSurfaceForHost("plan.example.com"))
	assert.Equal(t, SurfaceFull, ApiduoSurfaceForHost("other.example.com"))
	assert.Equal(t, SurfaceFull, ApiduoSurfaceForHost(""))

	t.Setenv(ApiduoCodingHostsEnv, "")
	t.Setenv(ApiduoSurfaceEnv, SurfaceCoding)
	assert.Equal(t, SurfaceCoding, ApiduoSurfaceForHost("any.example.com"))
	assert.Equal(t, SurfaceCoding, ApiduoSurfaceForHost(""))
}

func TestApiduoCodingHostsRejectsInvalidEntries(t *testing.T) {
	for _, raw := range []string{"https://coding.example.com", "coding.example.com/path", "user@host"} {
		t.Setenv(ApiduoCodingHostsEnv, raw)
		_, err := ApiduoCodingHosts()
		assert.Error(t, err, raw)
	}
}

func TestParseApiduoCodingPublicOrigin(t *testing.T) {
	cases := map[string]string{
		"":                              "",
		"https://coding.example.com":    "https://coding.example.com",
		" https://coding.example.com/ ": "https://coding.example.com",
		"http://127.0.0.1:39047//":      "http://127.0.0.1:39047",
	}
	for raw, want := range cases {
		got, err := ParseApiduoCodingPublicOrigin(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, got, raw)
	}
	for _, invalid := range []string{
		"coding.example.com",
		"ftp://coding.example.com",
		"https://coding.example.com/console",
		"https://coding.example.com/?a=1",
		"https://coding.example.com/#frag",
	} {
		_, err := ParseApiduoCodingPublicOrigin(invalid)
		assert.Error(t, err, invalid)
	}
}

func TestInitApiduoSurfaceFailsFastOnInvalidConfig(t *testing.T) {
	t.Setenv(ApiduoSurfaceEnv, "nope")
	t.Setenv(ApiduoCodingHostsEnv, "")
	t.Setenv(ApiduoCodingPublicOriginEnv, "")
	assert.Error(t, InitApiduoSurface())

	t.Setenv(ApiduoSurfaceEnv, "full")
	t.Setenv(ApiduoCodingHostsEnv, "coding.example.com")
	t.Setenv(ApiduoCodingPublicOriginEnv, "")
	assert.Error(t, InitApiduoSurface(), "coding hosts require an explicit public origin")

	t.Setenv(ApiduoCodingPublicOriginEnv, "https://coding.example.com/")
	assert.NoError(t, InitApiduoSurface())

	t.Setenv(ApiduoCodingPublicOriginEnv, "https://coding.example.com/path")
	assert.Error(t, InitApiduoSurface())
}
