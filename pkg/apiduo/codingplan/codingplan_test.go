package codingplan

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeModelName(t *testing.T) {
	cases := map[string]string{
		"  Claude-Sonnet-4-5  ": "claude-sonnet-4-5",
		"GPT-5.1-Codex":         "gpt-5.1-codex",
		"":                      "",
		"   ":                   "",
		"kimi-k2":               "kimi-k2",
	}
	for input, want := range cases {
		assert.Equal(t, want, NormalizeModelName(input), "input=%q", input)
	}
}

func TestMatchModelPrefixTable(t *testing.T) {
	prefixes := []string{
		"claude-sonnet-*",
		"codex*",
		"gpt-5-mini*",
		"kimi-k2",
		"deepseek-*",
	}

	cases := []struct {
		name  string
		model string
		want  bool
	}{
		{"prefix wildcard hit", "claude-sonnet-4-5", true},
		{"prefix wildcard case insensitive model", "Claude-Sonnet-4-5", true},
		{"prefix wildcard case insensitive prefix", "CLAUDE-SONNET-4-5", true},
		{"prefix wildcard trims spaces", "  claude-sonnet-4-5  ", true},
		{"prefix wildcard misses different family", "claude-opus-4-5", false},
		{"wildcard matches the prefix itself", "claude-sonnet-", true},
		{"wildcard matches exact base name", "codex", true},
		{"wildcard without asterisk is exact", "kimi-k2", true},
		{"exact prefix rejects longer name", "kimi-k2.5", false},
		{"exact prefix rejects case variant of longer name", "Kimi-K2-Pro", false},
		{"empty model never matches", "", false},
		{"whitespace model never matches", "   ", false},
		{"unknown model does not match", "qwen-max", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, MatchModel(prefixes, tc.model))
		})
	}
}

func TestMatchPrefixRejectsBareWildcard(t *testing.T) {
	assert.False(t, MatchPrefix("*", "claude-sonnet-4-5"))
	assert.False(t, MatchPrefix("", "claude-sonnet-4-5"))
	assert.False(t, MatchPrefix("claude-sonnet-*", ""))
}

func TestNormalizeDedupesAndLowercases(t *testing.T) {
	cfg := Normalize(Config{
		Protocols:     []string{"/v1/messages", " /v1/messages ", "/v1/responses", ""},
		ModelPrefixes: []string{"Claude-Sonnet-*", "claude-sonnet-*", " codex* ", "  "},
	})
	assert.Equal(t, []string{"/v1/messages", "/v1/responses"}, cfg.Protocols)
	assert.Equal(t, []string{"claude-sonnet-*", "codex*"}, cfg.ModelPrefixes)
}

func validConfig() Config {
	return Config{
		Enabled:         true,
		Protocols:       AllProtocols,
		ModelPrefixes:   []string{"claude-sonnet-*", "codex*"},
		Window5hQuota:   12,
		WindowWeekQuota: 45,
		Concurrency:     4,
		TokenLimit:      4,
	}
}

func TestCodingPlanSeatConcurrencyConfig(t *testing.T) {
	cfg := validConfig()
	cfg.SeatConcurrencyLimit = 1
	assert.EqualError(t, Validate(cfg), "Coding Plan seat concurrency limit requires team seats")
	cfg.Enabled = false
	assert.EqualError(t, Validate(cfg), "Team limits require a Coding Plan")
	cfg.Enabled = true
	cfg.TeamSeats = 2
	for _, limit := range []int{-1, 1001} {
		cfg.SeatConcurrencyLimit = limit
		assert.EqualError(t, Validate(cfg), "Coding Plan seat concurrency limit must be between 0 and 1000")
	}
	cfg.SeatConcurrencyLimit = 5
	assert.EqualError(t, Validate(cfg), "Coding Plan seat concurrency limit cannot exceed the subscription concurrency limit")
	cfg.SeatConcurrencyLimit = 4
	require.NoError(t, Validate(cfg))
}

func TestValidateConfig(t *testing.T) {
	require.NoError(t, Validate(validConfig()))

	t.Run("validates after normalizing raw input", func(t *testing.T) {
		cfg := validConfig()
		cfg.Protocols = []string{" /v1/messages ", "/v1/responses"}
		cfg.ModelPrefixes = []string{" Claude-Sonnet-* ", "codex*"}
		require.NoError(t, Validate(cfg))

		cfg.ModelPrefixes = []string{"", "  "}
		require.ErrorContains(t, Validate(cfg), "at least one model prefix")
	})

	t.Run("disabled plan is not validated", func(t *testing.T) {
		assert.NoError(t, Validate(Config{Enabled: false}))
	})

	cases := []struct {
		name   string
		mutate func(cfg *Config)
		errSub string
	}{
		{"protocols empty", func(c *Config) { c.Protocols = nil }, "at least one coding protocol"},
		{"unknown protocol", func(c *Config) { c.Protocols = []string{"/v1/messages", "/v1/embeddings"} }, "unsupported coding protocol"},
		{"prefixes empty", func(c *Config) { c.ModelPrefixes = nil }, "at least one model prefix"},
		{"bare wildcard", func(c *Config) { c.ModelPrefixes = []string{"*"} }, `model prefix "*"`},
		{"short quota zero", func(c *Config) { c.Window5hQuota = 0 }, "short window quota"},
		{"long quota zero", func(c *Config) { c.WindowWeekQuota = 0 }, "long window quota"},
		{"short quota wider than long", func(c *Config) { c.Window5hQuota = 50; c.WindowWeekQuota = 45 }, "cannot exceed long window quota"},
		{"concurrency zero", func(c *Config) { c.Concurrency = 0 }, "concurrency limit"},
		{"token limit zero", func(c *Config) { c.TokenLimit = 0 }, "token limit"},
		{"short window too small", func(c *Config) { c.WindowShortSeconds = 59 }, "short window duration must be at least"},
		{"long window too large", func(c *Config) { c.WindowLongSeconds = MaxWindowSeconds + 1 }, "long window duration cannot exceed"},
		{"windows inverted", func(c *Config) { c.WindowShortSeconds = 86400; c.WindowLongSeconds = 3600 }, "shorter than long window"},
		{"windows equal", func(c *Config) { c.WindowShortSeconds = 3600; c.WindowLongSeconds = 3600 }, "shorter than long window"},
		{"reset limit negative", func(c *Config) { c.ResetLimit = -1 }, "reset limit cannot be negative"},
		{"reset limit too high", func(c *Config) { c.ResetLimit = MaxResetLimit + 1 }, "reset limit cannot exceed"},
		{"rpm limit negative", func(c *Config) { c.RPMLimit = -1 }, "requests per minute limit"},
		{"rpm limit too high", func(c *Config) { c.RPMLimit = MaxRPMLimit + 1 }, "requests per minute limit"},
		{"model prefix too long", func(c *Config) { c.ModelPrefixes = []string{strings.Repeat("a", MaxModelPrefixLength+1)} }, "model prefix must be 128 characters or fewer"},
		{"too many model prefixes", func(c *Config) {
			prefixes := make([]string, MaxModelPrefixes+1)
			for i := range prefixes {
				prefixes[i] = fmt.Sprintf("model-%d", i)
			}
			c.ModelPrefixes = prefixes
		}, "at most 200 model prefixes are allowed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.mutate(&cfg)
			err := Validate(cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.errSub)
		})
	}

	t.Run("zero window durations default to 5h and 7d", func(t *testing.T) {
		normalized := Normalize(validConfig())
		assert.Equal(t, DefaultWindowShortSeconds, normalized.WindowShortSeconds)
		assert.Equal(t, DefaultWindowLongSeconds, normalized.WindowLongSeconds)
	})

	t.Run("custom window durations and reset limit are accepted", func(t *testing.T) {
		cfg := validConfig()
		cfg.WindowShortSeconds = 3600
		cfg.WindowLongSeconds = 86400
		cfg.ResetLimit = 2
		require.NoError(t, Validate(cfg))
	})

	t.Run("requests per minute limit accepts zero and upper bound", func(t *testing.T) {
		cfg := validConfig()
		cfg.RPMLimit = 0
		require.NoError(t, Validate(cfg), "0 表示不限制，必须合法")
		cfg.RPMLimit = 60
		require.NoError(t, Validate(cfg))
		cfg.RPMLimit = MaxRPMLimit
		require.NoError(t, Validate(cfg))
	})

	t.Run("model prefix count and length bounds are accepted at the limit", func(t *testing.T) {
		cfg := validConfig()
		prefixes := make([]string, MaxModelPrefixes)
		for i := range prefixes {
			prefixes[i] = fmt.Sprintf("m%d", i)
		}
		cfg.ModelPrefixes = prefixes
		require.NoError(t, Validate(cfg))
		cfg.ModelPrefixes = []string{strings.Repeat("a", MaxModelPrefixLength)}
		require.NoError(t, Validate(cfg))
	})
}

func TestCodingTeamErrorSemantics(t *testing.T) {
	for code, status := range map[string]int{
		"coding_team_not_enabled": 403, "coding_team_seat_required": 400,
		"coding_team_seat_invalid": 403, "coding_team_seat_not_active": 403,
		"coding_team_seat_limit_reached": 409, "coding_team_seat_token_limit_reached": 409,
		"coding_team_seat_name_taken": 409, "coding_team_seat_budget_invalid": 400,
		"coding_team_seat_kind_invalid": 400, "coding_team_version_conflict": 409,
		"coding_team_seat_archived": 403, "coding_team_seat_invalid_request": 400,
		"coding_seat_disabled": 403,
	} {
		got, ok := ErrorSemanticsOf(code)
		require.True(t, ok, code)
		assert.Equal(t, ErrorSemantics{Status: status}, got, code)
	}
}

func TestErrorSemantics(t *testing.T) {
	notRetryable := []string{
		CodeTokenInvalid,
		CodeTokenRequired,
		CodeTokenRevoked,
		CodeTokenExpired,
		CodePlanDisabled,
		CodeSubscriptionMissing,
		CodeSubscriptionExpired,
		CodeProtocolNotAllowed,
		CodeModelNotAllowed,
		CodeMonthlyQuotaExhausted,
		CodeInvalidQuota,
		CodeResetUnavailable,
	}
	for _, code := range notRetryable {
		semantics, ok := ErrorSemanticsOf(code)
		require.True(t, ok, code)
		assert.False(t, semantics.Retryable, code)
		assert.Less(t, semantics.Status, 500, "客户端业务错误不能返回 5xx: %s", code)
	}
	for code, wantRetryAfter := range map[string]int{
		Code5hWindowExhausted:    60,
		CodeWeekWindowExhausted:  300,
		CodeConcurrencyExhausted: 5, CodeSeatConcurrencyExhausted: 5,
		CodeRateLimited: 10,
		CodeGateBusy:    1,
	} {
		semantics, ok := ErrorSemanticsOf(code)
		require.True(t, ok, code)
		assert.Equal(t, 429, semantics.Status, code)
		assert.True(t, semantics.Retryable, code)
		assert.Equal(t, wantRetryAfter, semantics.RetryAfterSeconds, code)
	}
	semantics, ok := ErrorSemanticsOf(CodeGateUnavailable)
	require.True(t, ok)
	assert.Equal(t, 503, semantics.Status, "Redis 不可用是 503，不伪装成 429")
	assert.Zero(t, semantics.RetryAfterSeconds, "503 不下发 Retry-After 退避提示")

	for code, want := range map[string]int{
		CodeTokenInvalid: 401,
		CodeTokenRevoked: 403,
		CodeTokenExpired: 403,
		CodePlanDisabled: 403,
	} {
		got, ok := ErrorSemanticsOf(code)
		require.True(t, ok, code)
		assert.Equal(t, want, got.Status, code)
		assert.False(t, got.Retryable, code)
	}

	_, ok = ErrorSemanticsOf("coding_unknown")
	assert.False(t, ok)
}
