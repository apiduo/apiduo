package contact_setting

// DefaultTree 预置主站业务模板与全局防诈骗底座，开箱即用，管理员上线前可改。
// 文案使用英文源串作为默认 key（前端经 t() 翻译；管理员自定义的文案原样展示）。
func DefaultTree() Tree {
	return Tree{
		Global:   DefaultGlobal(),
		Profiles: DefaultProfiles(),
		Sites: map[string]Layer{
			// 主站默认无独立覆盖，直接完整继承 dev-api 模板；管理员可单独覆盖某分组或某字段。
			MainSiteKey: {Fields: map[string]any{}, Sections: map[string]*Section{}},
		},
	}
}

func DefaultGlobal() Layer {
	return Layer{
		Fields: map[string]any{
			"enabled":        false, // 默认关闭，配置好真实群码/邮箱并发布后再开启，防止默认占位群码上线
			"title":          "Contact & community, all in one place",
			"subtitle":       "Ask the AI assistant or join an official community for technical questions. Use dedicated channels for enterprise purchasing, invoices and partnerships.",
			"fallback_email": "support@example.com",
			"reply_hours":    "Weekdays 09:30–21:00 (GMT+8)",
			"biz_sla":        "Within 2 business hours",
			"placements": map[string]any{
				"home": true, "contact_page": true, "header_link": true, "footer_icons": true, "console_help": true,
			},
			"inquiries": map[string]any{
				"form_enabled": true, "wecom_webhook": "", "ip_rate_limit_per_hr": 3,
			},
		},
		Order: []string{"sec_anti_fraud"},
		Sections: map[string]*Section{
			"sec_anti_fraud": {
				ID: "sec_anti_fraud", Title: "Anti-fraud reminder", Desc: "Stay safe when talking to official staff", Icon: "shield",
				Layout: "cards", Cols: 1, Accent: "brand", Enabled: true,
				Items: []Item{{
					ID: "info_anti_fraud", Type: "info_card", Enabled: true,
					Fields: map[string]any{
						"title": "Official staff will never ask for your password or personal transfer",
						"desc":  "Our team will never ask for passwords, SMS codes, or full API keys via private message. Never send payments to personal accounts claiming to be internal customer service.",
						"tone":  "warn",
					},
				}},
			},
		},
	}
}

func DefaultProfiles() map[string]Layer {
	return map[string]Layer{
		"dev-api": DefaultDevAPIProfile(),
		"client-plan": {
			Fields: map[string]any{
				"title":       "Community & subscription support",
				"reply_hours": "Daily 10:00–23:00 (GMT+8)",
				"biz_sla":     "Within 4 business hours",
			},
			Order: []string{"sec_plan_groups"},
			Sections: map[string]*Section{
				"sec_plan_groups": {
					ID: "sec_plan_groups", Title: "Subscriber communities", Desc: "Separate groups for each subscription engine", Icon: "users",
					Layout: "hero-qr", Cols: 1, Accent: "wecom", Enabled: true,
					Items: []Item{
						{
							ID: "ai_plan", Type: "ai_entry", Enabled: true,
							Fields: map[string]any{"title": "Subscription AI Assistant", "desc": "Answers questions about windows, quotas and client setup.", "button_text": "Ask AI assistant", "prompts": "How do windows work?|How to apply for an invoice?"},
						},
					},
				},
			},
		},
		"studio-workbench": {
			Fields: map[string]any{
				"title":       "Creator community & support",
				"reply_hours": "Daily 09:00–22:00 (GMT+8)",
				"biz_sla":     "Within 1 business day",
			},
			Order: []string{"sec_studio_comm"},
			Sections: map[string]*Section{
				"sec_studio_comm": {
					ID: "sec_studio_comm", Title: "Creator communities", Desc: "Share prompts, styles and inspiration", Icon: "users",
					Layout: "cards", Cols: 2, Accent: "wecom", Enabled: true, Items: []Item{},
				},
			},
		},
	}
}

func DefaultDevAPIProfile() Layer {
	return Layer{
		Fields: map[string]any{},
		Order:  []string{"sec_support_main", "sec_biz", "sec_official_media"},
		Sections: map[string]*Section{
			"sec_support_main": {
				ID: "sec_support_main", Title: "AI support & developer groups", Desc: "Instant answers and peer help from engineers", Icon: "zap",
				Layout: "hero-qr", Cols: 1, Accent: "wecom", Enabled: true,
				Items: []Item{
					{
						ID: "ai_main", Type: "ai_entry", Enabled: true,
						Fields: map[string]any{
							"title":       "AI Assistant",
							"desc":        "Instant answers for API integration, error codes and billing rules, with references to official docs. For invoices and refunds, get connected to human channels right away.",
							"button_text": "Ask AI assistant",
							"prompts":     "How do I integrate OpenAI SDK? base_url?|Why do I get 403 / 429?|How to apply for an invoice?|Where to check real-time model pricing?",
						},
					},
				},
			},
			"sec_biz": {
				ID: "sec_biz", Title: "Business & dedicated contacts", Desc: "Separate channels for purchasing, billing, partnerships and security", Icon: "briefcase",
				Layout: "cards", Cols: 2, Accent: "brand", Enabled: true, Scope: "biz",
				Items: []Item{
					{
						ID: "biz_ent", Type: "contact_card", Enabled: true,
						Fields: map[string]any{
							"title": "Enterprise purchasing & partnerships", "sub": "Volume discounts · dedicated concurrency · custom groups",
							"email": "biz@example.com", "icon": "briefcase", "sla": "Within 2 business hours",
							"scope": "Enterprise contracts, monthly spend commitments, channel partnerships and resource partnerships.",
						},
					},
					{
						ID: "biz_fin", Type: "contact_card", Enabled: true,
						Fields: map[string]any{
							"title": "Invoices · corporate transfer · contracts", "sub": "VAT invoices and payment reconciliation",
							"email": "finance@example.com", "icon": "fileText", "sla": "Within 1 business day",
							"scope": "Include your invoice title, tax ID and order ID so finance can process it in one pass.",
						},
					},
					{
						ID: "biz_sec", Type: "contact_card", Enabled: true,
						Fields: map[string]any{
							"title": "Security reports & abuse", "sub": "Vulnerability disclosure · leaked key incidents",
							"email": "security@example.com", "icon": "shieldAlert", "sla": "Within 1 hour for security issues",
							"scope": "Report vulnerabilities or abuse. Never email a full API key — revoke leaked keys in your console first.",
						},
					},
					{
						ID: "biz_form", Type: "form_card", Enabled: true,
						Fields: map[string]any{
							"title": "Submit a partnership inquiry", "sub": "Online form · routed to business team",
							"button_text": "Fill out inquiry form", "desc": "Leave your contact and requirements and our business team will get back to you. Not a live-chat queue.",
						},
					},
				},
			},
			"sec_official_media": {
				ID: "sec_official_media", Title: "Official media channels", Desc: "Product announcements, model benchmarks and tutorials", Icon: "globe",
				Layout: "social-grid", Cols: 3, Accent: "ink", Enabled: true, Items: []Item{},
			},
		},
	}
}
