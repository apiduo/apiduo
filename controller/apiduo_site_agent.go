package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// AdminSiteMatrixGuide returns machine-readable workflow, rules, error codes and examples for Agents.
// GET /api/apiduo/admin/site-matrix/guide (PAT scope: site:read)
func AdminSiteMatrixGuide(c *gin.Context) {
	common.ApiSuccess(c, gin.H{
		"description": "Independent site matrix configuration center. Sites share the user database with the host instance but isolate plans, model catalogs, pricing (credits or CNY) and branding by Host.",
		"auth": gin.H{
			"session": "RootAdmin browser session",
			"pat":     "Authorization: Bearer nap_* with scope site:read (GET/preflight) or site:write (create/draft/publish/rollback/plans). PAT owner role must be RootUser (minRole=100).",
		},
		"workflow": []string{
			"1. Read GET /api/apiduo/admin/site-matrix/guide and GET /api/apiduo/admin/site-matrix/schema before mutating.",
			"2. POST /api/apiduo/admin/sites {site_key, ecosystem, host} (or clone_from an existing site_key) to create a draft.",
			"3. Create site-dedicated plans via POST /api/apiduo/admin/sites/:site_key/plans (never pass main-site plan_id unless it already belongs to this site_key).",
			"4. PUT /api/apiduo/admin/sites/:site_key/draft with doc and expected_lock_revision. Draft changes do NOT affect live traffic until publish.",
			"5. POST /api/apiduo/admin/sites/:site_key/preflight {doc, for_publish:true} (dry-run preview; check data.ok and items where level==fail).",
			"6. POST /api/apiduo/admin/sites/:site_key/publish {expected_lock_revision, note} to publish a new immutable revision.",
			"7. Read back GET /api/apiduo/admin/sites/:site_key and GET https://<host>/api/status with Host header to verify site_context.",
		},
		"endpoints": gin.H{
			"guide":             "GET /api/apiduo/admin/site-matrix/guide",
			"pool_summary":      "GET /api/apiduo/admin/site-pools/:id/summary",
			"pool_adjust":       "POST /api/apiduo/admin/site-pools/:id/adjust",
			"pool_ledger":       "GET /api/apiduo/admin/site-pools/:id/adjustments",
			"get_notify_config": "GET /api/apiduo/admin/sites/:site_key/notify-config (PAT site:read)",
			"put_notify_config": "PUT /api/apiduo/admin/sites/:site_key/notify-config (PAT site:write; expected_revision optimistic lock)",
			"test_notify_sms":   "POST /api/apiduo/admin/sites/:site_key/notify-config/test-sms (PAT site:write; supports dry_run:true)",
			"preview_remind":    "GET /api/apiduo/admin/site-pools/remind/preview?site_key=... (PAT site:read; dry-run, matches engine rules)",
			"run_remind":        "POST /api/apiduo/admin/site-pools/remind?site_key=... (PAT site:write; supports dry_run=true)",
			"schema":            "GET /api/apiduo/admin/site-matrix/schema",
			"health":            "GET /api/apiduo/admin/site-matrix/health",
			"list":              "GET /api/apiduo/admin/sites",
			"create":            "POST /api/apiduo/admin/sites",
			"get":               "GET /api/apiduo/admin/sites/:site_key",
			"save_draft":        "PUT /api/apiduo/admin/sites/:site_key/draft",
			"preflight":         "POST /api/apiduo/admin/sites/:site_key/preflight",
			"publish":           "POST /api/apiduo/admin/sites/:site_key/publish",
			"rollback":          "POST /api/apiduo/admin/sites/:site_key/rollback",
			"enabled":           "POST /api/apiduo/admin/sites/:site_key/enabled",
			"upsert_plan":       "POST /api/apiduo/admin/sites/:site_key/plans",
		},
		"rules": []string{
			"Merged credit pool protection & safe quota deduction: upstream admin routes POST /api/subscription/admin/user_subscriptions/:id/invalidate and DELETE /api/subscription/admin/user_subscriptions/:id (and /api/apiduo/admin/coding/subscriptions/:id/cancel) are intercepted for site pools (site_key != ''): DELETE returns 409 SITE_POOL_DELETE_PROTECTED; invalidate/cancel returns 409 SITE_POOL_CANCEL_PROTECTED unless body includes {scope: \"entire_pool\", reason: \"...\"}. To deduct specific credits (e.g. one purchased pack after refund) WITHOUT wiping merged balances, call GET /api/apiduo/admin/site-pools/:id/summary (site:read) to see max_deductible_quota / recent_orders, then POST /api/apiduo/admin/site-pools/:id/adjust (site:write) with {deduct_credits (or deduct_quota), expected_total (optimistic lock), idempotency_key (recommended, 128 chars max), order_id, reason}. Deduction never lowers amount_total below max(amount_used, 1); audit trail: GET /api/apiduo/admin/site-pools/:id/adjustments (site:read).",
			"Optimistic locking: draft/publish/rollback/enabled accept expected_lock_revision (use the value returned by the previous write or GET). Mismatch returns HTTP 409 with code SITE_REVISION_CONFLICT and data.current_lock_revision.",
			"Plans are site-owned by site_key. Main/default plans (site_key='') and APIDUO_CODING_HOSTS static hosts (e.g. tokenplan.apiduo.cn) can NEVER be claimed or modified by a site profile.",
			"Gateway surface notification scope: site_key='tokenplan' is a notification-only entry in GET /api/apiduo/admin/sites (kind='gateway_surface', notify_only=true). It manages reminder rules for static Token Plan facade subscriptions (user_subscriptions.site_key='' AND coding_enabled=true) via GET/PUT /api/apiduo/admin/sites/tokenplan/notify-config and preview/run at /api/apiduo/admin/site-pools/remind[/preview]?site_key=tokenplan. Its scheduled reminders are DISABLED by default (enabled=false) until explicitly enabled. It never claims plans, never sets plan site_key. GET /api/apiduo/admin/sites/tokenplan returns HTTP 200 with a read-only detail payload ({site_key:'tokenplan', kind:'gateway_surface', notify_only:true, lock_revision:0, live_version:0, live:null, revisions:[], draft:<read-only summary doc>}). Creating a site profile with site_key='tokenplan' (case-insensitive) or calling draft/preflight/publish/rollback/enabled/plans endpoints on 'tokenplan' returns HTTP 400 code=TOKENPLAN_NOTIFY_ONLY. Users on coding facade hosts can GET/PUT /api/apiduo/coding-plan/remind-pref without site_key (defaults to tokenplan).",
			"pool_kind has THREE independent pool types per user per site_key: 'subscription' (monthly pool, month/1), 'yearly' (annual pool, year/1, 10 months price for 12 months credits), and 'topup' (credit pack pool, day/validity_days default 365, independent type that coexists with both subscription pools).",
			"Deduction priority on the same sk-coding key: pool-type priority FIRST (subscription -> yearly -> topup), then earliest end_time within the same pool_kind. Top-up packs merge ONLY into the topup pool; monthly subscriptions merge ONLY into the monthly pool; yearly plans merge ONLY into the yearly pool. Renewals carry over unused credits and extend validity from max(now, end_time). Never mixes unit prices across pools: each pool bills with its own frozen model credit rates.",
			"pool_kind must be one of 'subscription' | 'yearly' | 'topup' (or omitted to infer from duration_unit). Invalid pool_kind values return HTTP 400 code=SITE_POOL_KIND_INVALID; mismatched duration_unit (e.g. pool_kind=subscription with duration_unit=day) is also rejected. Each pool_kind has its own unit-price monotonic ladder (never compares subscription unit price against topup unit price).",
			"Optimistic locking on upsert_plan: optional expected_lock_revision; mismatch returns HTTP 409 code=SITE_REVISION_CONFLICT with data.current_lock_revision. Response returns {plan, plan_id, pool_kind, duration_unit, duration_value, site_key, lock_revision, draft_plan_ids}.",
			"Per-site notification config (general for ALL independent sites, each configures its own): GET/PUT /api/apiduo/admin/sites/:site_key/notify-config (GET scope site:read, PUT scope site:write, optional expected_revision -> 409 SITE_REVISION_CONFLICT). Fields: enabled, expiry_days (int array e.g. [7,3,1]), low_balance_percent (0-90), daily_sms_limit_per_phone (default 5), allow_sms/allow_email/allow_webhook, sms_provider (inherit | volc | aliyun), site SMS credentials (volc_sms_account, volc_sign_name, volc_access_key_id, volc_access_key_secret, aliyun_sign_name, aliyun_access_key_id, aliyun_access_key_secret — SK encrypted at rest and never returned), expiry_template_id / low_balance_template_id (normal notification SMS SendSms templates), expiry_template_param_map / low_balance_template_param_map mapping semantic keys (days, credits, expire_date, pool_name, site_name) to your own SMS template variable names, and custom_expiry_title / custom_expiry_body / custom_low_title / custom_low_body supporting {{pool_name}}/{{days}}/{{credits}}/{{expire_date}}/{{site_name}}.",
			"SMS templates must be ordinary notification SMS templates (NOT verification-code templates with fixed code variable), using the standard Volc SendSms or Aliyun SendSms API. Per-site delivery: SMS to user bound mobile first (when scene template_id configured and daily budget allows), fallback to user NotifyUser channel (email/webhook/bark/gotify). Users can opt out per site via GET/PUT /api/apiduo/coding-plan/remind-pref.",
			"Test site SMS config: POST /api/apiduo/admin/sites/:site_key/notify-config/test-sms with {phone: \"13800138000\" or user_id: 123, scene: \"expiry|low_balance\", dry_run: true} to preview exact TemplateParam without sending, or dry_run: false to send a real test SMS.",
			"Remind preview & manual run: GET /api/apiduo/admin/site-pools/remind/preview?site_key=... (PAT site:read) evaluates the exact engine rules per site (enabled, expiry_days, low_balance_percent, stage masks and user remind-pref opt-out) without mutating latches; stage is expiry_<days>d or low_balance. POST /api/apiduo/admin/site-pools/remind?site_key=... (PAT site:write) runs immediately (add &dry_run=true for preview; omit site_key for all sites).",
			"unit.quota_per_unit (Q) is locked once the site has subscriptions (preflight code quota_per_credit_locked); default credits unit is 500000 quota per 1 credit.",
			"Billing freezes per-model credit prices into each subscription at purchase time; later rate changes only affect future purchases. Model requests use a request-scoped BillingSnapshot with GroupRatio=1, never catalog ModelRatio.",
			"Preflight returns HTTP 200 with data.ok=true/false and structured items[{level,code,text}]; publish returns HTTP 422 code=SITE_PREFLIGHT_FAILED when preflight has fail items.",
			"Preflight requires https://<host> to be listed in SESSION_COOKIE_TRUSTED_URL when SESSION_COOKIE_SECURE=true (origin_not_trusted); DNS + nginx server_name + TLS certificate must exist before users visit.",
			"Infra: each new host must also have an nginx vhost pointing to this instance (Host header preserved), otherwise unmatched vhost serves a default site.",
		},
		"error_codes": []gin.H{
			{"http": 400, "code": "SITE_INVALID_REQUEST", "meaning": "Invalid JSON body, site_key format, host format or plan parameters."},
			{"http": 400, "code": "SITE_POOL_KIND_INVALID", "meaning": "pool_kind is not subscription|yearly|topup, or duration_unit conflicts with pool_kind (e.g. topup with month/year)."},
			{"http": 403, "code": "ACCESS_TOKEN_SCOPE_DENIED", "meaning": "PAT lacks site:read or site:write scope (or owner role is not RootUser)."},
			{"http": 403, "code": "SITE_PLAN_OWNERSHIP_FORBIDDEN", "meaning": "Attempted to bind/modify a main-site or another-site plan."},
			{"http": 404, "code": "SITE_NOT_FOUND", "meaning": "site_key does not exist."},
			{"http": 409, "code": "SITE_REVISION_CONFLICT", "meaning": "expected_lock_revision mismatch; re-read and retry with data.current_lock_revision."},
			{"http": 409, "code": "SITE_ALREADY_EXISTS", "meaning": "site_key or host is already claimed."},
			{"http": 422, "code": "SITE_PREFLIGHT_FAILED", "meaning": "Publish blocked by preflight fail items; see data.items."},
		},
		"examples": []gin.H{
			{"why": "create a WorkBuddy credits site on apiduo.cn subdomain", "method": "POST", "path": "/api/apiduo/admin/sites", "body": gin.H{"site_key": "workbuddy", "ecosystem": "workbuddy", "host": "workbuddy.apiduo.cn"}},
			{"why": "create a monthly subscription plan (pool_kind=subscription, duration month/1)", "method": "POST", "path": "/api/apiduo/admin/sites/workbuddy/plans", "body": gin.H{"title": "标准月付", "sale_price_cny": 69, "credits": 52000, "pool_kind": "subscription", "enabled": true}},
			{"why": "create an independent top-up credit pack pool (pool_kind=topup, 365-day validity, coexists with subscription pool)", "method": "POST", "path": "/api/apiduo/admin/sites/workbuddy/plans", "body": gin.H{"title": "小额加量包", "sale_price_cny": 19.9, "credits": 6000, "pool_kind": "topup", "validity_days": 365, "enabled": true}},
		},
	})
}

// AdminSiteMatrixSchema returns field definitions and constraints for SiteProfileDoc and requests.
func AdminSiteMatrixSchema(c *gin.Context) {
	common.ApiSuccess(c, gin.H{
		"site_profile_doc": gin.H{
			"site_key":      gin.H{"type": "string", "rule": "2-64 lowercase [a-z0-9-], immutable after creation, set by path parameter on update"},
			"ecosystem":     gin.H{"type": "string", "enum": []string{model.EcosystemWorkBuddy, model.EcosystemDoubaoWork, model.EcosystemQwenWork, model.EcosystemGenericOpenAI}},
			"template_key":  gin.H{"type": "string", "enum": []string{model.SiteTemplateCreditsV1, model.SiteTemplateCodingClassic}, "note": "credits-v1 uses the mint credits landing page"},
			"surface":       gin.H{"type": "string", "const": "coding"},
			"hosts":         gin.H{"type": "array", "items": "string (lowercase host without port)", "rule": "globally unique across drafts and published sites; cannot overlap APIDUO_CODING_HOSTS"},
			"public_origin": gin.H{"type": "string", "rule": "https://<primary-host> (http only allowed for localhost)"},
			"brand": gin.H{
				"site_name": "string (<=40 chars, no < >)", "logo": "https URL or /relative path", "primary_color": "#RRGGBB",
				"icp_number": "optional, matches 苏ICP备2026109671号 format", "brand_short": "string <= 3 chars (CJK or ASCII)",
			},
			"auth": gin.H{
				"auth_methods": "non-empty subset of [mobile, wechat, password]", "mobile_register_enabled": "bool",
				"password_login_enabled": "bool", "wechat_login_enabled": "bool",
			},
			"unit": gin.H{
				"kind": "'credits' | 'currency'", "unit_label": "string <=8 chars (e.g. 积分)",
				"quota_per_unit": "integer Q, quota per 1 unit (default 500000), locked after first subscription",
			},
			"settlement": gin.H{
				"methods":           "array of payment method strings (e.g. alipay, wechat, epay, stripe); filter against available payment methods",
				"allow_balance_pay": "bool (credits sites default false: wallet cannot buy site plans and requests never fall back to wallet)",
			},
			"plan_ids": gin.H{"type": "array[int]", "rule": "SubscriptionPlan IDs owned exclusively by this site_key and coding_enabled=true"},
			"pool_kinds": gin.H{
				"subscription": "Monthly subscription pool: duration_unit=month, duration_value=1, renews merge & carry over, deducted FIRST.",
				"yearly":       "Annual subscription pool: duration_unit=year, duration_value=1, 12 months credits upfront, renews merge & carry over, deducted AFTER monthly subscription.",
				"topup":        "Top-up credit pack pool (independent pool type, coexists with subscription pools): duration_unit=day (validity_days, default 365), recharge merges into topup pool, deducted AFTER all subscription pools.",
				"ordering":     "Charge order on one sk-coding key: subscription -> yearly -> topup; within the same pool_kind earliest end_time (FEFO). Pool charge always uses that pool's own frozen model credit rates.",
			},
			"models": gin.H{
				"public_id": "string, client-facing model name (or alias)", "target_id": "string, upstream channel model name present in group 'coding'",
				"enabled": "bool", "pin_credits": "float >0 per 1M input tokens", "pout_credits": "float >0 per 1M output tokens",
				"pcr_credits": "float >=0 per 1M cache-read tokens", "pcc_credits": "float >=0 per 1M cache-write tokens", "pcc1h_credits": "float >=0 per 1M 1h cache-write tokens",
			},
		},
		"requests": gin.H{
			"notify_config": gin.H{
				"enabled":                        "bool",
				"expiry_days":                    "int[] (1..365, sorted desc, e.g. [7,3,1] or [5,1])",
				"low_balance_percent":            "float in (0, 90], default 10",
				"daily_sms_limit_per_phone":      "int in [1, 50], default 5",
				"allow_sms":                      "bool (SMS channel enabled; requires scene template_id)",
				"allow_email":                    "bool (fallback to user email channel)",
				"allow_webhook":                  "bool (fallback to user webhook channel)",
				"sms_access_mode_note":           "sms_provider=inherit|volc|aliyun; site keys for volc: volc_sms_account, volc_sign_name, volc_access_key_id, volc_access_key_secret; for aliyun: aliyun_sign_name, aliyun_access_key_id, aliyun_access_key_secret. Secret fields: omit to keep, empty string clears, encrypted at rest.",
				"volc_sms_account":               "string",
				"volc_sign_name":                 "string",
				"volc_access_key_id":             "string",
				"volc_access_key_secret":         "string (write-only secret)",
				"aliyun_sign_name":               "string",
				"aliyun_access_key_id":           "string",
				"aliyun_access_key_secret":       "string (write-only secret)",
				"expiry_template_id":             "string (notification SMS template ID for expiry)",
				"expiry_template_param_map":      "object map[string]string: semantic key (days|credits|expire_date|pool_name|site_name) -> your template variable name",
				"low_balance_template_id":        "string (notification SMS template ID for low balance)",
				"low_balance_template_param_map": "object map[string]string",
				"custom_expiry_title":            "string with {{pool_name}}/{{days}}/{{credits}}/{{expire_date}}/{{site_name}}",
				"custom_expiry_body":             "string",
				"custom_low_title":               "string",
				"custom_low_body":                "string",
				"expected_revision":              "int64 optional optimistic lock (409 SITE_REVISION_CONFLICT with current_revision on mismatch)",
			},
			"create":      gin.H{"site_key": "string required", "ecosystem": "string", "host": "string required", "clone_from": "string optional site_key"},
			"save_draft":  gin.H{"doc": "SiteProfileDoc", "expected_lock_revision": "int64"},
			"preflight":   gin.H{"doc": "SiteProfileDoc optional (defaults to stored draft)", "for_publish": "bool"},
			"publish":     gin.H{"expected_lock_revision": "int64", "note": "string release note", "doc": "SiteProfileDoc optional"},
			"rollback":    gin.H{"version": "int published version to restore as a new revision", "expected_lock_revision": "int64"},
			"upsert_plan": gin.H{"plan_id": "int optional (must belong to this site_key)", "title": "string", "sale_price_cny": "number >0", "credits": "int64 >0", "window_short_credits": "int64", "window_long_credits": "int64", "concurrency": "int", "token_limit": "int", "pool_kind": "subscription|yearly|topup (optional, inferred from duration_unit if omitted; invalid -> 400 SITE_POOL_KIND_INVALID)", "duration_unit": "month|day|year (pinned by pool_kind: subscription->month, yearly->year, topup->day)", "duration_value": "int (subscription/yearly pinned to 1; topup from validity_days)", "validity_days": "int (topup only, default 365)", "expected_lock_revision": "int64 optional optimistic lock", "enabled": "bool"},
		},
	})
}

// AdminSiteMatrixHealth returns readiness/gap items for each site profile so Agents can self-verify.
func AdminSiteMatrixHealth(c *gin.Context) {
	items, err := model.ListSiteProfilesAdmin(c.Request.Context())
	if err != nil {
		siteAdminError(c, err)
		return
	}
	codingSet := map[string]bool{}
	for _, m := range model.GetGroupEnabledModels("coding") {
		codingSet[m] = true
	}
	out := make([]gin.H, 0, len(items))
	for _, item := range items {
		doc, ok := item["draft"].(model.SiteProfileDoc)
		if !ok {
			continue
		}
		siteKey, _ := item["site_key"].(string)
		liveVersion, _ := item["live_version"].(int)
		var liveDoc *model.SiteProfileDoc
		if v, ok := item["published_doc"].(model.SiteProfileDoc); ok && v.SiteKey != "" {
			liveDoc = &v
		} else if v, ok := item["published_doc"].(*model.SiteProfileDoc); ok && v != nil {
			liveDoc = v
		}
		var reasons []gin.H
		bucket := "ready"

		addGap := func(level string, code string, text string) {
			if level == "fail" {
				bucket = "needs_review"
			} else if bucket == "ready" {
				bucket = "needs_facts"
			}
			reasons = append(reasons, gin.H{"level": level, "code": code, "text": text})
		}

		if doc.SiteKey == "" {
			addGap("fail", "site_key_missing", "draft doc missing site_key")
		}
		if len(doc.Hosts) == 0 {
			addGap("fail", "no_hosts", "no hosts configured")
		}
		if liveVersion == 0 || liveDoc == nil {
			addGap("warn", "never_published", "draft has not been published yet")
		}
		if liveDoc != nil {
			pfItems, _, pfErr := model.PreflightSiteDoc(c.Request.Context(), *liveDoc, true)
			if pfErr != nil {
				addGap("fail", "preflight_error", pfErr.Error())
			} else {
				for _, pi := range pfItems {
					if pi.Level == "fail" {
						addGap("fail", pi.Code, pi.Text)
					}
				}
			}
			// Check live targets against current coding group channels
			missingTargets := []string{}
			for _, m := range liveDoc.Models {
				if m.Enabled && len(codingSet) > 0 && !codingSet[m.TargetID] {
					missingTargets = append(missingTargets, m.TargetID)
				}
			}
			if len(missingTargets) > 0 {
				addGap("fail", "target_unrouted", "published target_id not currently enabled in coding group: "+joinStrings(missingTargets))
			}
			// Pool_kind / duration consistency check (subscription, yearly, topup are independent pool types)
			poolItems := model.CheckSitePoolConsistency(siteKey, liveDoc.PlanIDs)
			for _, pi := range poolItems {
				if pi.Level == "fail" || pi.Level == "warn" {
					addGap(pi.Level, pi.Code, pi.Text)
				}
			}
			for _, h := range liveDoc.Hosts {
				if common.ApiduoSurfaceForHost(h) != common.SurfaceCoding {
					addGap("fail", "surface_not_coding", "host "+h+" is not resolving coding surface")
				}
			}
		}
		// Site-specific notify config summary & reminder task liveness
		if siteKey != "" {
			notifyCfg := model.GetSiteNotifyConfigPublic(siteKey)
			if notifyCfg.Enabled {
				hasReachChannel := notifyCfg.AllowEmail || notifyCfg.AllowWebhook || (notifyCfg.AllowSMS && (notifyCfg.ExpiryTemplateID != "" || notifyCfg.LowTemplateID != ""))
				if !hasReachChannel {
					addGap("warn", "notify_no_channel", "site notification is enabled but SMS template, email and webhook are all disabled/unconfigured")
				}
			}
		}
		if len(reasons) == 0 {
			reasons = append(reasons, gin.H{"level": "pass", "code": "all_checks_pass", "text": "published configuration healthy"})
		}
		out = append(out, gin.H{
			"site_key":      item["site_key"],
			"bucket":        bucket, // ready | needs_facts | needs_review
			"enabled":       item["enabled"],
			"live_version":  liveVersion,
			"lock_revision": item["lock_revision"],
			"hosts":         doc.Hosts,
			"reasons":       reasons,
			"notify_config": model.GetSiteNotifyConfigPublic(siteKey),
		})
	}
	// Global liveness check on scheduled reminder task (attached per item to keep array response backward-compatible)
	var lastOK model.SystemTask
	taskAlive := true
	ageSec := int64(-1)
	if err := model.DB.Where("type = ? AND status = ?", "site_pool_remind", model.SystemTaskStatusSucceeded).Order("updated_at desc").First(&lastOK).Error; err == nil {
		ageSec = common.GetTimestamp() - lastOK.UpdatedAt
		if ageSec > 900 { // 15 min without a succeeded run (normal interval is 5 min)
			taskAlive = false
		}
	} else {
		taskAlive = false
	}
	for i := range out {
		out[i]["notify_task"] = gin.H{"alive": taskAlive, "last_success_age_seconds": ageSec}
		if !taskAlive {
			reasons, _ := out[i]["reasons"].([]gin.H)
			out[i]["reasons"] = append(reasons, gin.H{"level": "warn", "code": "notify_task_stale", "text": "site_pool_remind task has not succeeded in >15 min or never ran"})
		}
	}
	common.ApiSuccess(c, out)
}

func joinStrings(s []string) string {
	out := ""
	for i, v := range s {
		if i > 0 {
			out += ", "
		}
		out += v
	}
	return out
}
