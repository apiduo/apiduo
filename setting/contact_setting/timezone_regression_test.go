// APIDUO:contact-support: regression tests for timezone-correct window normalization.
package contact_setting

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSanitizeTimeWindowConvertsRFC3339OffsetToLocal(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load Asia/Shanghai: %v", err)
	}
	prevLocal := time.Local
	time.Local = loc
	defer func() { time.Local = prevLocal }()

	cases := map[string]string{
		"2027-01-01T12:01:20Z":        "2027-01-01T20:01:20", // UTC 12:01 == CST 20:01
		"2027-01-01T12:01:20+00:00":   "2027-01-01T20:01:20",
		"2027-01-02T03:30:00+09:00":   "2027-01-02T02:30:00", // JST -> CST (-1h)
		"2099-12-31T23:59":            "2099-12-31T23:59:00", // naive stays local & idempotent
		"2099-12-31T23:59:00":         "2099-12-31T23:59:00",
	}
	for input, want := range cases {
		got, err := sanitizeTimeWindow(input)
		if err != nil || got != want {
			t.Fatalf("sanitizeTimeWindow(%q) = (%q, %v), want (%q, nil)", input, got, err, want)
		}
	}

	// End-to-end BuildPublic window check: starts_at 1h from now expressed in UTC RFC3339 must NOT be visible yet.
	now := time.Now().In(loc)
	futureUTC := now.Add(1 * time.Hour).UTC().Format(time.RFC3339)
	pastEndUTC := now.Add(-1 * time.Hour).UTC().Format(time.RFC3339)

	tree := DefaultTree()
	tree.Global.Fields["enabled"] = true
	p := tree.Profiles["dev-api"]
	sec := p.Sections["sec_biz"]
	sec.Items = append(sec.Items,
		Item{ID: "ban_future_z", Type: "status_banner", Enabled: true, Fields: map[string]any{
			"title": "FUTURE_SHOULD_HIDE", "starts_at": futureUTC, "ends_at": "2099-12-31T23:59",
		}},
		Item{ID: "ban_expired_z", Type: "status_banner", Enabled: true, Fields: map[string]any{
			"title": "EXPIRED_SHOULD_HIDE", "ends_at": pastEndUTC,
		}},
	)
	raw, _ := json.Marshal(tree)
	norm, err := ParseTree(string(raw))
	if err != nil {
		t.Fatalf("ParseTree: %v", err)
	}
	pub := norm.BuildPublic(MainSiteKey, "", now)
	blob, _ := json.Marshal(pub)
	s := string(blob)
	if strings.Contains(s, "FUTURE_SHOULD_HIDE") || strings.Contains(s, "EXPIRED_SHOULD_HIDE") {
		t.Fatalf("timezone-offset banners leaked into public payload: %s", s)
	}
}
