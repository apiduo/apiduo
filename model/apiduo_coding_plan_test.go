package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCodingPlanSnapshotIsCopiedAndFrozenOnPurchase(t *testing.T) {
	truncateTables(t)

	allowOverflow := true
	plan := &SubscriptionPlan{
		Title:                  "Pro",
		PriceAmount:            99,
		DurationUnit:           SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		AllowWalletOverflow:    &allowOverflow,
		CodingEnabled:          true,
		CodingProtocols:        EncodeCodingStringList([]string{"/v1/messages", "/v1/responses"}),
		CodingModelPrefixes:    EncodeCodingStringList([]string{"claude-sonnet-*", "codex*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingTeamSeats:        3, CodingSeatTokenLimit: 2, CodingSeatConcurrencyLimit: 1,
		CodingRPMLimit: 60,
		CodingVersion:  "v1700000000",
	}
	require.NoError(t, DB.Create(plan).Error)

	sub, err := CreateUserSubscriptionFromPlanTx(DB, 501, plan, "order")
	require.NoError(t, err)

	// Coding Plan 实例必须钉死 AllowWalletOverflow=false，不跟随计划行的历史值。
	assert.False(t, sub.AllowWalletOverflow)
	assert.True(t, sub.CodingEnabled)
	assert.Equal(t, plan.CodingProtocols, sub.CodingProtocols)
	assert.Equal(t, plan.CodingModelPrefixes, sub.CodingModelPrefixes)
	assert.EqualValues(t, 12, sub.CodingWindow5hQuota)
	assert.EqualValues(t, 45, sub.CodingWindowWeekQuota)
	assert.EqualValues(t, 4, sub.CodingConcurrencyLimit)
	assert.EqualValues(t, 4, sub.CodingTokenLimit)
	assert.Equal(t, 3, sub.CodingTeamSeats)
	assert.Equal(t, 2, sub.CodingSeatTokenLimit)
	assert.Equal(t, 1, sub.CodingSeatConcurrencyLimit)
	assert.EqualValues(t, 60, sub.CodingRPMLimit)
	assert.Equal(t, "v1700000000", sub.CodingVersion)

	// 改计划不得改变已购订阅快照。
	require.NoError(t, DB.Model(&SubscriptionPlan{}).Where("id = ?", plan.Id).Updates(map[string]any{
		"coding_model_prefixes":    EncodeCodingStringList([]string{"deepseek-*"}),
		"coding_window_5h_quota":   99,
		"coding_window_week_quota": 199,
		"coding_concurrency_limit": 8,
		"coding_rpm_limit":         120,
		"coding_team_seats":        0, "coding_seat_token_limit": 0, "coding_seat_concurrency_limit": 0,
		"coding_version": "v1700000100",
	}).Error)

	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, sub.Id).Error)
	assert.Equal(t, EncodeCodingStringList([]string{"claude-sonnet-*", "codex*"}), reloaded.CodingModelPrefixes)
	assert.EqualValues(t, 12, reloaded.CodingWindow5hQuota)
	assert.EqualValues(t, 45, reloaded.CodingWindowWeekQuota)
	assert.EqualValues(t, 4, reloaded.CodingConcurrencyLimit)
	assert.EqualValues(t, 60, reloaded.CodingRPMLimit)
	assert.Equal(t, 3, reloaded.CodingTeamSeats)
	assert.Equal(t, 2, reloaded.CodingSeatTokenLimit)
	assert.Equal(t, 1, reloaded.CodingSeatConcurrencyLimit)
	assert.Equal(t, "v1700000000", reloaded.CodingVersion)
}

func TestStandardSubscriptionDoesNotGetCodingPlanForcedWalletFlag(t *testing.T) {
	truncateTables(t)

	allowOverflow := true
	plan := &SubscriptionPlan{
		Title:               "Standard",
		PriceAmount:         10,
		DurationUnit:        SubscriptionDurationMonth,
		DurationValue:       1,
		TotalAmount:         100,
		Enabled:             true,
		AllowWalletOverflow: &allowOverflow,
	}
	require.NoError(t, DB.Create(plan).Error)

	sub, err := CreateUserSubscriptionFromPlanTx(DB, 502, plan, "order")
	require.NoError(t, err)
	assert.False(t, sub.CodingEnabled)
	assert.True(t, sub.AllowWalletOverflow, "关闭态不得改变普通订阅的钱包回退语义")
	assert.Empty(t, sub.CodingVersion)
}

func TestCodingPlanEnabledSwitchDefaultsToOff(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	t.Cleanup(func() { DB.Exec("DELETE FROM options") })

	assert.False(t, IsCodingPlanEnabled(), "从未写入过开关时应按关闭处理")

	require.NoError(t, SetCodingPlanEnabled(true))
	assert.True(t, IsCodingPlanEnabled())

	require.NoError(t, SetCodingPlanEnabled(false))
	assert.False(t, IsCodingPlanEnabled())
}

func TestCodingPlanCurrencySettingNormalizeAndPersist(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	t.Cleanup(func() { DB.Exec("DELETE FROM options") })

	assert.Equal(t, CodingPlanCurrencyInherit, GetCodingPlanCurrencySetting().Mode, "未配置默认跟随站点币种")

	// 脏数据回落默认，不 panic 不阻断状态接口。
	require.NoError(t, SetOptionRaw(CodingPlanCurrencyOptionKey, "{not-json"))
	assert.Equal(t, CodingPlanCurrencyInherit, GetCodingPlanCurrencySetting().Mode)

	cases := []struct {
		name    string
		input   CodingPlanCurrencySetting
		want    CodingPlanCurrencySetting
		wantErr string
	}{
		{name: "empty mode follows site", input: CodingPlanCurrencySetting{}, want: CodingPlanCurrencySetting{Mode: "inherit"}},
		{name: "usd", input: CodingPlanCurrencySetting{Mode: " usd ", Symbol: "x", Rate: 9}, want: CodingPlanCurrencySetting{Mode: "USD"}},
		{name: "cny follows site rate", input: CodingPlanCurrencySetting{Mode: "CNY"}, want: CodingPlanCurrencySetting{Mode: "CNY"}},
		{name: "cny explicit rate", input: CodingPlanCurrencySetting{Mode: "cny", Rate: 7.3}, want: CodingPlanCurrencySetting{Mode: "CNY", Rate: 7.3}},
		{name: "custom", input: CodingPlanCurrencySetting{Mode: "custom", Symbol: " HK$ ", Rate: 8}, want: CodingPlanCurrencySetting{Mode: "CUSTOM", Symbol: "HK$", Rate: 8}},
		{name: "unsupported mode", input: CodingPlanCurrencySetting{Mode: "EUR"}, wantErr: "Unsupported display currency"},
		{name: "custom missing symbol", input: CodingPlanCurrencySetting{Mode: "CUSTOM", Rate: 8}, wantErr: "Custom currency symbol cannot be empty"},
		{name: "custom symbol too long", input: CodingPlanCurrencySetting{Mode: "CUSTOM", Symbol: "123456789", Rate: 8}, wantErr: "Custom currency symbol must be 8 characters or fewer"},
		{name: "custom zero rate", input: CodingPlanCurrencySetting{Mode: "CUSTOM", Symbol: "HK$"}, wantErr: "Custom currency exchange rate must be greater than 0"},
		{name: "cny negative rate", input: CodingPlanCurrencySetting{Mode: "CNY", Rate: -1}, wantErr: "Display currency exchange rate must be between 0 and 1000000"},
		{name: "rate too large", input: CodingPlanCurrencySetting{Mode: "CNY", Rate: CodingPlanCurrencyMaxRate + 1}, wantErr: "Display currency exchange rate must be between 0 and 1000000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeCodingPlanCurrencySetting(tc.input)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Equal(t, tc.wantErr, err.Error())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	saved, err := SetCodingPlanCurrencySetting(CodingPlanCurrencySetting{Mode: "CNY", Rate: 7.3})
	require.NoError(t, err)
	assert.Equal(t, CodingPlanCurrencySetting{Mode: "CNY", Rate: 7.3}, saved)
	assert.Equal(t, saved, GetCodingPlanCurrencySetting())

	saved, err = SetCodingPlanCurrencySetting(CodingPlanCurrencySetting{Mode: "inherit"})
	require.NoError(t, err)
	assert.Equal(t, CodingPlanCurrencySetting{Mode: "inherit"}, saved)
	assert.Equal(t, saved, GetCodingPlanCurrencySetting())
}

func TestCodingStringListEncodeDecode(t *testing.T) {
	assert.Equal(t, "[]", EncodeCodingStringList(nil))
	assert.Equal(t, "[]", EncodeCodingStringList([]string{}))
	assert.Equal(t, []string{}, DecodeCodingStringList(""))
	assert.Equal(t, []string{}, DecodeCodingStringList("not-json"))
	assert.Equal(t, []string{"a", "b"}, DecodeCodingStringList(EncodeCodingStringList([]string{"a", "b"})))
}

func TestEnsureCodingPlanSchemaAddsMissingColumnsOnSQLite(t *testing.T) {
	previousDB := DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	dbSql, err := db.DB()
	require.NoError(t, err)
	dbSql.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = dbSql.Close() })
	require.NoError(t, err)
	DB = db
	t.Cleanup(func() { DB = previousDB })

	// 旧表：没有任何 coding_* 列，模拟升级前的库。
	require.NoError(t, db.Exec("CREATE TABLE subscription_plans (id integer, title varchar(128) NOT NULL, PRIMARY KEY (id))").Error)
	require.NoError(t, db.Exec("CREATE TABLE user_subscriptions (id integer, user_id integer, PRIMARY KEY (id))").Error)

	require.NoError(t, db.Exec("INSERT INTO user_subscriptions (id, user_id) VALUES (1, 42)").Error)
	require.NoError(t, EnsureCodingPlanSchema())
	var sub UserSubscription
	require.NoError(t, db.Select("user_id", "coding_gate_recovery").First(&sub, 1).Error)
	assert.Equal(t, 42, sub.UserId)
	assert.False(t, sub.CodingGateRecovery)

	columns := []string{
		"coding_enabled", "coding_protocols", "coding_model_prefixes",
		"coding_window_5h_quota", "coding_window_week_quota",
		"coding_concurrency_limit", "coding_token_limit", "coding_team_seats", "coding_seat_token_limit", "coding_seat_concurrency_limit",
		"coding_allow_closing_buffer", "coding_closing_buffer_quota", "coding_version",
	}
	for _, table := range []string{"subscription_plans", "user_subscriptions"} {
		for _, column := range columns {
			assert.True(t, db.Migrator().HasColumn(table, column), "%s 缺列 %s", table, column)
		}
	}

	// 重复执行必须幂等（新库每次启动都会走到这里）。
	require.NoError(t, EnsureCodingPlanSchema())
}

func TestEnsureCodingPlanSchemaSkipsMissingTables(t *testing.T) {
	previousDB := DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	dbSql, err := db.DB()
	require.NoError(t, err)
	dbSql.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = dbSql.Close() })
	require.NoError(t, err)
	DB = db
	t.Cleanup(func() { DB = previousDB })

	require.NoError(t, EnsureCodingPlanSchema())
	assert.False(t, db.Migrator().HasTable("subscription_plans"))
}

func TestCodingPlanSiteBrandingNormalizeAndPersist(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	t.Cleanup(func() { DB.Exec("DELETE FROM options") })

	assert.Equal(t, CodingPlanSiteBranding{}, GetCodingPlanSiteBranding(), "未配置默认继承全局品牌")

	require.NoError(t, SetOptionRaw(CodingPlanSiteBrandingOptionKey, "{not-json"))
	assert.Equal(t, CodingPlanSiteBranding{}, GetCodingPlanSiteBranding(), "脏数据回落空配置")

	cases := []struct {
		name    string
		input   CodingPlanSiteBranding
		want    CodingPlanSiteBranding
		wantErr string
	}{
		{name: "empty inherits", input: CodingPlanSiteBranding{}, want: CodingPlanSiteBranding{}},
		{name: "trims fields", input: CodingPlanSiteBranding{SiteName: " Code Site ", Logo: " /logo.png "}, want: CodingPlanSiteBranding{SiteName: "Code Site", Logo: "/logo.png"}},
		{name: "absolute https logo", input: CodingPlanSiteBranding{SiteName: "Code", Logo: "https://cdn.example.com/logo.png"}, want: CodingPlanSiteBranding{SiteName: "Code", Logo: "https://cdn.example.com/logo.png"}},
		{name: "name too long", input: CodingPlanSiteBranding{SiteName: strings.Repeat("字", CodingPlanSiteNameMaxLength+1)}, wantErr: "Site name must be 40 characters or fewer"},
		{name: "logo unsupported scheme", input: CodingPlanSiteBranding{Logo: "ftp://example.com/logo.png"}, wantErr: "Logo URL must be an http(s) URL or start with /"},
		{name: "logo protocol relative", input: CodingPlanSiteBranding{Logo: "//evil.example.com/x.png"}, wantErr: "Logo URL must be an http(s) URL or start with /"},
		{name: "logo too long", input: CodingPlanSiteBranding{Logo: "/" + strings.Repeat("a", CodingPlanSiteLogoMaxLength)}, wantErr: "Logo URL must be an http(s) URL or start with /"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeCodingPlanSiteBranding(tc.input)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Equal(t, tc.wantErr, err.Error())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	saved, err := SetCodingPlanSiteBranding(CodingPlanSiteBranding{SiteName: "Code Site", Logo: "/logo.png"})
	require.NoError(t, err)
	assert.Equal(t, CodingPlanSiteBranding{SiteName: "Code Site", Logo: "/logo.png"}, saved)
	assert.Equal(t, saved, GetCodingPlanSiteBranding())

	// Backend rejects an invalid update and keeps the stored value.
	_, err = SetCodingPlanSiteBranding(CodingPlanSiteBranding{SiteName: "x", Logo: "javascript:alert(1)"})
	require.Error(t, err)
	assert.Equal(t, saved, GetCodingPlanSiteBranding())

	// Clearing both fields returns to inheriting the global branding.
	cleared, err := SetCodingPlanSiteBranding(CodingPlanSiteBranding{})
	require.NoError(t, err)
	assert.Equal(t, CodingPlanSiteBranding{}, cleared)
	assert.Equal(t, CodingPlanSiteBranding{}, GetCodingPlanSiteBranding())
}

func TestCodingPlanWorkBuddyLinkNormalizeAndPersist(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	t.Cleanup(func() { DB.Exec("DELETE FROM options") })

	assert.Equal(t, CodingPlanWorkBuddyLink{}, GetCodingPlanWorkBuddyLink(), "未配置默认使用前端内置模板")

	require.NoError(t, SetOptionRaw(CodingPlanWorkBuddyLinkOptionKey, "{not-json"))
	assert.Equal(t, CodingPlanWorkBuddyLink{}, GetCodingPlanWorkBuddyLink(), "脏数据回落默认")
	for _, prompt := range []string{
		strings.Repeat("🔥", CodingPlanWorkBuddyPromptMaxLength+1),
		strings.Repeat("🔥", 1500), // 8000 码点内但编码后展开 URL 超过 16384
		CodingPlanTokenKeyPrefix + strings.Repeat("x", codingPlanTokenRandomLength),
	} {
		encoded, err := common.Marshal(CodingPlanWorkBuddyLink{PromptTemplate: prompt})
		require.NoError(t, err)
		require.NoError(t, SetOptionRaw(CodingPlanWorkBuddyLinkOptionKey, string(encoded)))
		assert.Empty(t, GetCodingPlanWorkBuddyLink(), "拒绝下发超长/展开超限/含明文令牌的旧配置")
	}

	defaultURL := "workbuddy://task?action=start&skills=wb-models&model=default&prompt={prompt}"
	defaultPrompt := "网关：{base_url}\nAPI Key：{key}"
	maxURL := defaultURL + strings.Repeat("🔥", CodingPlanWorkBuddyURLMaxLength-len(defaultURL))
	// 8000 个 ASCII 码点：编码后长度 8000，加 2048 码点的 URL 模板约 10040，未触发展开后的 16384 上限。
	maxPrompt := strings.Repeat("a", CodingPlanWorkBuddyPromptMaxLength)
	normalized, err := NormalizeCodingPlanWorkBuddyLink(CodingPlanWorkBuddyLink{
		URLTemplate: "\ufeff" + maxURL + "\u0085", PromptTemplate: "\u0085" + maxPrompt + "\ufeff",
	})
	require.NoError(t, err)
	assert.Equal(t, CodingPlanWorkBuddyLink{URLTemplate: maxURL, PromptTemplate: maxPrompt}, normalized)
	// 同样的 8000 码点换成 4 字节字符：编码后 96000，超过展开 URL 上限，必须拒绝。
	_, err = NormalizeCodingPlanWorkBuddyLink(CodingPlanWorkBuddyLink{
		URLTemplate: maxURL, PromptTemplate: strings.Repeat("🔥", CodingPlanWorkBuddyPromptMaxLength),
	})
	assert.ErrorContains(t, err, "The deep link exceeds the 16384 character limit.")
	for _, space := range []string{"\u0085", "\u3000", "\u00a0", "\ufeff", "\v", "\f"} {
		_, err := NormalizeCodingPlanWorkBuddyLink(CodingPlanWorkBuddyLink{URLTemplate: defaultURL + "&x=a" + space + "b"})
		assert.ErrorContains(t, err, "whitespace")
	}

	cases := []struct {
		name    string
		input   CodingPlanWorkBuddyLink
		want    CodingPlanWorkBuddyLink
		wantErr string
	}{
		{name: "empty uses defaults", input: CodingPlanWorkBuddyLink{}, want: CodingPlanWorkBuddyLink{}},
		{
			name:    "reject literal token in url",
			input:   CodingPlanWorkBuddyLink{URLTemplate: defaultURL + "&key=" + CodingPlanTokenKeyPrefix + strings.Repeat("x", codingPlanTokenRandomLength)},
			wantErr: "Templates are public. Use {key} instead of pasting a token.",
		},
		{
			name:    "scheme is case sensitive",
			input:   CodingPlanWorkBuddyLink{URLTemplate: "WorkBuddy://task?prompt={prompt}"},
			wantErr: "Deep link URL template must start with workbuddy://",
		},
		{
			name:  "trims both templates",
			input: CodingPlanWorkBuddyLink{URLTemplate: "  " + defaultURL + " ", PromptTemplate: "\n" + defaultPrompt + "\n"},
			want:  CodingPlanWorkBuddyLink{URLTemplate: defaultURL, PromptTemplate: defaultPrompt},
		},
		{
			name:  "prompt override only keeps default url",
			input: CodingPlanWorkBuddyLink{PromptTemplate: defaultPrompt},
			want:  CodingPlanWorkBuddyLink{PromptTemplate: defaultPrompt},
		},
		{
			name:    "url scheme must be workbuddy",
			input:   CodingPlanWorkBuddyLink{URLTemplate: "https://example.com/?q={prompt}"},
			wantErr: "Deep link URL template must start with workbuddy://",
		},
		{
			name:    "url must carry the prompt placeholder",
			input:   CodingPlanWorkBuddyLink{URLTemplate: "workbuddy://task?action=start"},
			wantErr: "Deep link URL template must contain {prompt}",
		},
		{
			name:    "url must not contain whitespace",
			input:   CodingPlanWorkBuddyLink{URLTemplate: "workbuddy://task?action=start&x=a b&prompt={prompt}"},
			wantErr: "Deep link URL template must not contain whitespace",
		},
		{
			name:    "url too long",
			input:   CodingPlanWorkBuddyLink{URLTemplate: "workbuddy://task?prompt={prompt}&pad=" + strings.Repeat("a", CodingPlanWorkBuddyURLMaxLength)},
			wantErr: "Deep link URL template must be 2048 characters or fewer",
		},
		{
			name:    "expanded url too long with heavy prompt",
			input:   CodingPlanWorkBuddyLink{PromptTemplate: strings.Repeat("🔥", 1500)},
			wantErr: "The deep link exceeds the 16384 character limit.",
		},
		{
			name:    "expanded url too long with repeated prompt placeholder",
			input:   CodingPlanWorkBuddyLink{URLTemplate: "workbuddy://task?p={prompt}&q={prompt}"},
			wantErr: "The deep link exceeds the 16384 character limit.",
		},
		{
			name:    "prompt too long",
			input:   CodingPlanWorkBuddyLink{PromptTemplate: strings.Repeat("字", CodingPlanWorkBuddyPromptMaxLength+1)},
			wantErr: "Deep link prompt template must be 8000 characters or fewer",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeCodingPlanWorkBuddyLink(tc.input)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Equal(t, tc.wantErr, err.Error())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	saved, err := SetCodingPlanWorkBuddyLink(CodingPlanWorkBuddyLink{URLTemplate: defaultURL, PromptTemplate: defaultPrompt})
	require.NoError(t, err)
	assert.Equal(t, CodingPlanWorkBuddyLink{URLTemplate: defaultURL, PromptTemplate: defaultPrompt}, saved)
	assert.Equal(t, saved, GetCodingPlanWorkBuddyLink())

	// 非法更新被拒且不覆盖已保存值。
	_, err = SetCodingPlanWorkBuddyLink(CodingPlanWorkBuddyLink{URLTemplate: "javascript:alert({prompt})"})
	require.Error(t, err)
	assert.Equal(t, saved, GetCodingPlanWorkBuddyLink())

	// 清空两段回到内置默认。
	cleared, err := SetCodingPlanWorkBuddyLink(CodingPlanWorkBuddyLink{})
	require.NoError(t, err)
	assert.Equal(t, CodingPlanWorkBuddyLink{}, cleared)
	assert.Equal(t, CodingPlanWorkBuddyLink{}, GetCodingPlanWorkBuddyLink())
}

func TestCodingPlanCommonModelPrefixesAndSnapshot(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	t.Cleanup(func() { DB.Exec("DELETE FROM options") })

	assert.Empty(t, GetCodingPlanCommonModelPrefixes(), "未配置通用模型时为空列表")

	saved, err := SetCodingPlanCommonModelPrefixes([]string{" GLM-5* ", "qwen4*", "glm-5*"})
	require.NoError(t, err)
	assert.Equal(t, []string{"glm-5*", "qwen4*"}, saved, "规范化去空白、转小写并去重")
	assert.Equal(t, []string{"glm-5*", "qwen4*"}, GetCodingPlanCommonModelPrefixes())

	if _, err := SetCodingPlanCommonModelPrefixes([]string{"*"}); err == nil {
		t.Fatal("裸 * 必须被拒绝")
	}
	assert.Equal(t, []string{"glm-5*", "qwen4*"}, GetCodingPlanCommonModelPrefixes(), "非法值不得覆盖已保存值")

	assert.Equal(t, []string{"glm-5*", "qwen4*", "gpt-5-codex"}, MergeCodingModelPrefixes(saved, []string{"qwen4*", "gpt-5-codex"}))
	assert.Equal(t, []string{"glm-5*", "qwen4*", "gpt-5-codex"}, EffectiveCodingModelPrefixes([]string{"gpt-5-codex"}))
	assert.Equal(t, []string{"glm-5*", "qwen4*", "legacy*"}, EffectiveSubscriptionModelPrefixes([]string{"legacy*", "qwen4*"}),
		"订阅生效前缀 = 后台通用前缀 ∪ 订阅快照，存量快照不含的新通用前缀自动生效")

	// 通用模型非空时，计划只配额外前缀（甚至为空）也能通过校验；清空通用后必须至少留一个前缀。
	allowOverflow := true
	plan := &SubscriptionPlan{
		Title:                  "Lite",
		PriceAmount:            9.9,
		TotalAmount:            1000,
		Enabled:                true,
		AllowWalletOverflow:    &allowOverflow,
		CodingEnabled:          true,
		CodingProtocols:        EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    EncodeCodingStringList([]string{"gpt-5-codex"}),
		CodingWindow5hQuota:    100,
		CodingWindowWeekQuota:  200,
		CodingConcurrencyLimit: 1,
		CodingTokenLimit:       1,
		CodingVersion:          "v1",
	}
	require.NoError(t, ValidateCodingPlanConfig(plan))

	require.NoError(t, DB.Create(plan).Error)
	sub, err := CreateUserSubscriptionFromPlanTx(DB, 601, plan, "order")
	require.NoError(t, err)
	assert.Equal(t, EncodeCodingStringList([]string{"glm-5*", "qwen4*", "gpt-5-codex"}), sub.CodingModelPrefixes, "购买快照合并通用模型与额外模型")

	require.NoError(t, DB.Model(&SubscriptionPlan{}).Where("id = ?", plan.Id).Update("coding_model_prefixes", EncodeCodingStringList(nil)).Error)
	require.NoError(t, DB.Where("id = ?", plan.Id).First(plan).Error)
	require.NoError(t, ValidateCodingPlanConfig(plan), "通用模型存在时空额外前缀仍可用")

	_, err = SetCodingPlanCommonModelPrefixes([]string{})
	require.NoError(t, err)
	assert.Empty(t, GetCodingPlanCommonModelPrefixes())
	require.NoError(t, DB.Where("id = ?", plan.Id).First(plan).Error)
	err = ValidateCodingPlanConfig(plan)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one model prefix is required")
}
