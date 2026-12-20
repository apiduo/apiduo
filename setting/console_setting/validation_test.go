/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package console_setting

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// announcementsJSON wraps a phases expression (a raw JSON fragment) into one
// announcement. An empty phases argument omits the field entirely, which is how
// every announcement stored before the timeline existed looks.
func announcementsJSON(phases string) string {
	const head = `[{"content":"测试公告","publishDate":"2026-11-16T10:00:00+08:00"`
	if phases == "" {
		return head + `}]`
	}
	return head + `,"phases":` + phases + `}]`
}

func TestValidateAnnouncementsPhases(t *testing.T) {
	eight := `[` + strings.Repeat(`{"at":"2026-11-10T00:00:00+08:00","title":"阶段"},`, 7) +
		`{"at":"2026-11-10T00:00:00+08:00","title":"阶段"}]`
	nine := `[` + strings.Repeat(`{"at":"2026-11-10T00:00:00+08:00","title":"阶段"},`, 8) +
		`{"at":"2026-11-10T00:00:00+08:00","title":"阶段"}]`

	cases := []struct {
		name    string
		phases  string
		wantErr string
	}{
		{name: "字段不存在（存量数据）", phases: ""},
		{name: "空数组", phases: `[]`},
		{name: "单个阶段", phases: `[{"at":"2026-11-10T00:00:00+08:00","title":"代码冻结"}]`},
		{name: "带描述", phases: `[{"at":"2026-11-10T00:00:00+08:00","title":"代码冻结","desc":"切出 rc.1 分支"}]`},
		{name: "八个阶段是上限", phases: eight},
		{name: "不是数组", phases: `"oops"`, wantErr: "phases must be an array"},
		{name: "元素不是对象", phases: `["2026-11-10"]`, wantErr: "must be an object"},
		{name: "超过八个", phases: nine, wantErr: "cannot have more than 8 phases"},
		{name: "缺少 at", phases: `[{"title":"a"}]`, wantErr: "missing the at field"},
		{name: "at 不是 RFC3339", phases: `[{"at":"11-10","title":"a"}]`, wantErr: "invalid at format"},
		{name: "缺少 title", phases: `[{"at":"2026-11-10T00:00:00+08:00"}]`, wantErr: "missing the title field"},
		{
			name:    "title 超长",
			phases:  `[{"at":"2026-11-10T00:00:00+08:00","title":"` + strings.Repeat("字", 61) + `"}]`,
			wantErr: "title cannot exceed 60",
		},
		{
			name:    "desc 超长",
			phases:  `[{"at":"2026-11-10T00:00:00+08:00","title":"a","desc":"` + strings.Repeat("字", 201) + `"}]`,
			wantErr: "description cannot exceed 200",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateConsoleSettings(announcementsJSON(tc.phases), "Announcements")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

// announcementsWithTitle wraps a raw JSON member (e.g. `"title":"x"`) into one
// announcement. An empty argument omits the field, which is how announcements
// created before the editor exposed titles look.
func announcementsWithTitle(member string) string {
	const head = `[{"content":"测试公告","publishDate":"2026-11-16T10:00:00+08:00"`
	if member == "" {
		return head + `}]`
	}
	return head + `,` + member + `}]`
}

func TestValidateAnnouncementsTitle(t *testing.T) {
	cases := []struct {
		name    string
		member  string
		wantErr string
	}{
		{name: "字段不存在（存量数据）", member: ""},
		{name: "空字符串", member: `"title":""`},
		{name: "正常标题", member: `"title":"计费单位调整"`},
		{name: "正好 60 字", member: `"title":"` + strings.Repeat("字", 60) + `"`},
		{
			name:    "超过 60 字",
			member:  `"title":"` + strings.Repeat("字", 61) + `"`,
			wantErr: "title cannot exceed 60",
		},
		{
			name:    "不是字符串",
			member:  `"title":123`,
			wantErr: "must be a string",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateConsoleSettings(announcementsWithTitle(tc.member), "Announcements")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

func TestValidateAnnouncementsExpiresAt(t *testing.T) {
	const published = "2026-11-16T10:00:00+08:00"
	wrap := func(member string) string {
		return `[{"content":"测试公告","publishDate":"` + published + `",` + member + `}]`
	}

	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{name: "字段不存在", body: `[{"content":"测试公告","publishDate":"` + published + `"}]`},
		{name: "空字符串视为不设置", body: wrap(`"expiresAt":""`)},
		{name: "晚于发布时间", body: wrap(`"expiresAt":"2026-11-20T00:00:00+08:00"`)},
		{
			name:    "早于发布时间",
			body:    wrap(`"expiresAt":"2026-11-10T00:00:00+08:00"`),
			wantErr: "expiry must be later than its publish date",
		},
		{
			name:    "与发布时间相同",
			body:    wrap(`"expiresAt":"` + published + `"`),
			wantErr: "expiry must be later than its publish date",
		},
		{
			name:    "格式非法",
			body:    wrap(`"expiresAt":"2026-11-20"`),
			wantErr: "invalid expiry time",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateConsoleSettings(tc.body, "Announcements")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

func TestGetAnnouncementsWindow(t *testing.T) {
	original := consoleSetting.Announcements
	t.Cleanup(func() { consoleSetting.Announcements = original })

	now := time.Now()
	ago := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339) }
	ahead := func(h int) string { return now.Add(time.Duration(h) * time.Hour).Format(time.RFC3339) }

	consoleSetting.Announcements = fmt.Sprintf(`[
		{"content":"expired","publishDate":%q,"expiresAt":%q},
		{"content":"active","publishDate":%q,"expiresAt":%q},
		{"content":"no-expiry","publishDate":%q},
		{"content":"scheduled","publishDate":%q},
		{"content":"broken-date","publishDate":"not-a-time"}
	]`, ago(48), ago(24), ago(3), ahead(24), ago(2), ahead(6))

	got := GetAnnouncements()
	titles := make([]string, 0, len(got))
	for _, item := range got {
		titles = append(titles, item["content"].(string))
	}

	// 已过期 → 隐藏；未来发布 → 隐藏；日期解析失败 → 保留（容错）
	want := []string{"no-expiry", "active", "broken-date"}
	if len(titles) != len(want) {
		t.Fatalf("expected %d announcements %v, got %d %v", len(want), want, len(titles), titles)
	}
	for i := range want {
		if titles[i] != want[i] {
			t.Fatalf("expected order %v, got %v", want, titles)
		}
	}
}

func TestGetAnnouncementsKeepsBrokenExpiry(t *testing.T) {
	original := consoleSetting.Announcements
	t.Cleanup(func() { consoleSetting.Announcements = original })

	consoleSetting.Announcements = `[{"content":"typo","publishDate":"2020-01-01T00:00:00Z","expiresAt":"tomorrow"}]`

	got := GetAnnouncements()
	if len(got) != 1 {
		t.Fatalf("a broken expiry must not hide the notice, got %d items", len(got))
	}
}

// announcementsWithCategory 与 announcementsWithTitle 同构：
// category 决定这条消息出现在公告面板还是功能更新横幅，写错就会串台。
func announcementsWithCategory(member string) string {
	const head = `[{"content":"测试公告","publishDate":"2026-11-16T10:00:00+08:00"`
	if member == "" {
		return head + `}]`
	}
	return head + `,` + member + `}]`
}

func TestValidateAnnouncementsCategory(t *testing.T) {
	cases := []struct {
		name    string
		member  string
		wantErr string
	}{
		{name: "字段不存在（存量数据）", member: ""},
		{name: "空字符串视为公告", member: `"category":""`},
		{name: "announcement", member: `"category":"announcement"`},
		{name: "changelog", member: `"category":"changelog"`},
		{
			name:    "未知取值",
			member:  `"category":"news"`,
			wantErr: "invalid category",
		},
		{
			name:    "大小写不匹配",
			member:  `"category":"Changelog"`,
			wantErr: "invalid category",
		},
		{
			name:    "不是字符串",
			member:  `"category":1`,
			wantErr: "invalid category",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateConsoleSettings(announcementsWithCategory(tc.member), "Announcements")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

func announcementsWithKind(member string) string {
	const head = `[{"content":"测试更新","category":"changelog","publishDate":"2026-11-16T10:00:00+08:00"`
	if member == "" {
		return head + `}]`
	}
	return head + `,` + member + `}]`
}

func TestValidateAnnouncementsKind(t *testing.T) {
	cases := []struct {
		name    string
		member  string
		wantErr string
	}{
		{name: "字段不存在", member: ""},
		{name: "空字符串", member: `"kind":""`},
		{name: "feature", member: `"kind":"feature"`},
		{name: "improvement", member: `"kind":"improvement"`},
		{name: "fix", member: `"kind":"fix"`},
		{
			name:    "未知取值",
			member:  `"kind":"breaking"`,
			wantErr: "invalid kind",
		},
		{
			name:    "不是字符串",
			member:  `"kind":2`,
			wantErr: "invalid kind",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateConsoleSettings(announcementsWithKind(tc.member), "Announcements")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

// announcementsWithPlacements 与 announcementsWithCategory 同构：placements
// 决定一条公告出现在哪几个出口，写错就等于发到了错误的地方。
func announcementsWithPlacements(placements string, extra string) string {
	const head = `[{"content":"维护公告","publishDate":"2026-11-16T10:00:00+08:00"`
	if extra == "" {
		return head + `,"placements":` + placements + `}]`
	}
	return head + `,"placements":` + placements + `,` + extra + `}]`
}

func TestValidateAnnouncementsPlacements(t *testing.T) {
	const expiry = `"expiresAt":"2026-11-20T00:00:00+08:00"`

	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{name: "字段不存在（存量数据）", body: announcementsJSON("")},
		{name: "空数组", body: announcementsWithPlacements(`[]`, "")},
		{name: "只进控制台面板", body: announcementsWithPlacements(`["dashboard"]`, "")},
		{name: "面板加铃铛", body: announcementsWithPlacements(`["dashboard","popover"]`, "")},
		{name: "登录页带失效时间", body: announcementsWithPlacements(`["login"]`, expiry)},
		{
			name:    "登录页缺失效时间",
			body:    announcementsWithPlacements(`["login"]`, ""),
			wantErr: "must have an expiry time",
		},
		{
			name:    "登录页放紧急公告",
			body:    announcementsWithPlacements(`["login"]`, expiry+`,"type":"error"`),
			wantErr: "critical announcement",
		},
		{
			name:    "登录页放功能更新",
			body:    announcementsWithPlacements(`["login"]`, expiry+`,"category":"changelog"`),
			wantErr: "changelog entry",
		},
		{
			name:    "未知展示位",
			body:    announcementsWithPlacements(`["sidebar"]`, ""),
			wantErr: "invalid placement",
		},
		{
			name:    "不是数组",
			body:    announcementsWithPlacements(`"dashboard"`, ""),
			wantErr: "must be an array",
		},
		{
			name:    "超过展示位总数",
			body:    announcementsWithPlacements(`["dashboard","dashboard","dashboard","dashboard","dashboard","dashboard"]`, ""),
			wantErr: "too many placements",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateConsoleSettings(tc.body, "Announcements")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

// TestGetConsoleAnnouncements 锁的是控制台三个出口的并集：
// 「存量公告不能因为加字段而消失」，以及 login 出口停用后不再有消费端。
func TestGetConsoleAnnouncements(t *testing.T) {
	original := consoleSetting.Announcements
	t.Cleanup(func() { consoleSetting.Announcements = original })

	now := time.Now()
	ago := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339) }
	consoleSetting.Announcements = fmt.Sprintf(`[
		{"content":"legacy","publishDate":%q},
		{"content":"panel","publishDate":%q,"placements":["dashboard","popover"]},
		{"content":"banner","publishDate":%q,"placements":["banner"]},
		{"content":"login-only","publishDate":%q,"placements":["login"]}
	]`, ago(4), ago(3), ago(2), ago(1))

	got := make([]string, 0, 4)
	for _, item := range GetConsoleAnnouncements() {
		got = append(got, item["content"].(string))
	}

	// 没有 placements 的存量公告按面板+铃铛兜底，banner 显式勾选也在并集里
	if len(got) != 3 || got[0] != "banner" || got[1] != "panel" || got[2] != "legacy" {
		t.Fatalf("console got %v, want [banner panel legacy]", got)
	}
	for _, content := range got {
		if content == "login-only" {
			t.Fatal("login 出口已停用，不该有控制台消费端")
		}
	}
}

// TestGetAnnouncementArchive 锁的是「归档不等于面板」：
// 面板要的是现在有效，归档要的是全部发生过。
func TestGetAnnouncementArchive(t *testing.T) {
	original := consoleSetting.Announcements
	t.Cleanup(func() { consoleSetting.Announcements = original })

	now := time.Now()
	at := func(h int) string {
		return now.Add(time.Duration(h) * time.Hour).Format(time.RFC3339)
	}
	consoleSetting.Announcements = fmt.Sprintf(`[
		{"content":"future","publishDate":%q},
		{"content":"expired","publishDate":%q,"expiresAt":%q},
		{"content":"active","publishDate":%q}
	]`, at(24), at(-48), at(-24), at(-2))

	items, hasMore := GetAnnouncementArchive(time.Time{}, 50)
	if len(items) != 2 {
		t.Fatalf("expected 2 archived items, got %d", len(items))
	}
	// 未发布的不进归档：那件事还没发生
	if items[0]["content"] != "active" || items[1]["content"] != "expired" {
		t.Fatalf("expected newest-first [active expired], got [%v %v]",
			items[0]["content"], items[1]["content"])
	}
	if hasMore {
		t.Fatal("two items fit in one page")
	}

	// 分页：一页一条，第一页还剩
	page1, more1 := GetAnnouncementArchive(time.Time{}, 1)
	if len(page1) != 1 || page1[0]["content"] != "active" || !more1 {
		t.Fatalf("page 1 got %v hasMore=%v", page1, more1)
	}

	// 游标必须用条目的原始 publishDate：重新构造一个「大致相同」的时间会因
	// 格式化截断丢掉亚秒精度，导致同一条在下一页再出现一次
	cursor, err := time.Parse(time.RFC3339, page1[0]["publishDate"].(string))
	if err != nil {
		t.Fatalf("cursor parse: %v", err)
	}
	page2, more2 := GetAnnouncementArchive(cursor, 50)
	if len(page2) != 1 || page2[0]["content"] != "expired" || more2 {
		t.Fatalf("page 2 got %v hasMore=%v", page2, more2)
	}
}

// TestGetPublicFeed 锁的是 RSS 的边界：只有功能更新进公网，运营公告一律不进。
// 未登录不显示公告是产品决定，订阅源不能成为它的旁路。
func TestGetPublicFeed(t *testing.T) {
	original := consoleSetting.Announcements
	t.Cleanup(func() { consoleSetting.Announcements = original })

	now := time.Now()
	ago := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339) }
	consoleSetting.Announcements = fmt.Sprintf(`[
		{"content":"ops-only","publishDate":%q,"placements":["dashboard"]},
		{"content":"maintenance","publishDate":%q,"placements":["dashboard","login"],"expiresAt":%q},
		{"content":"changelog","publishDate":%q,"category":"changelog","kind":"feature"}
	]`, ago(1), ago(2), ago(1), ago(3))

	feed := GetPublicFeed(50)
	if len(feed) != 1 {
		t.Fatalf("expected only the changelog entry, got %d items", len(feed))
	}
	if feed[0]["content"] != "changelog" {
		t.Fatalf("expected changelog, got %v", feed[0]["content"])
	}
	// 维护公告曾经靠 login 出口进订阅源，现在两个出口都不通
	for _, item := range feed {
		if item["content"] == "maintenance" || item["content"] == "ops-only" {
			t.Fatalf("%v must not reach the public feed", item["content"])
		}
	}
}

// announcementsWithExtra 拼一条带任意附加字段的公告。
func announcementsWithExtra(extra string) string {
	const head = `[{"content":"测试公告","publishDate":"2026-11-16T10:00:00+08:00"`
	if extra == "" {
		return head + `}]`
	}
	return head + `,` + extra + `}]`
}

// TestValidateAnnouncementsUpdatedAt 锁的是版本键的格式。
// updatedAt 是已读状态的版本，写坏了会让公告要么永远不重新提醒，要么每次
// 加载都被当成新版本。
func TestValidateAnnouncementsUpdatedAt(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{name: "字段不存在（存量数据）", body: announcementsJSON("")},
		{name: "合法时间", body: announcementsWithExtra(`"updatedAt":"2026-11-20T10:00:00+08:00"`)},
		{name: "空串当作未编辑", body: announcementsWithExtra(`"updatedAt":""`)},
		{name: "不是时间", body: announcementsWithExtra(`"updatedAt":"昨天"`), wantErr: "invalid updatedAt"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateConsoleSettings(tc.body, "Announcements")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

func TestAnnouncementValidationProtectsOldRowsButRejectsNewInvalidValues(t *testing.T) {
	original := consoleSetting.Announcements
	t.Cleanup(func() { consoleSetting.Announcements = original })
	const legacy = `{"id":1,"content":"  ","title":123,"type":false,"extra":[],"expiresAt":null,"updatedAt":{},"publishDate":"2020-01-01T00:00:00Z"}`
	const valid = `{"id":2,"content":"new","publishDate":"2020-01-01T00:00:00Z"}`
	consoleSetting.Announcements = "[" + legacy + "]"
	require.NoError(t, ValidateConsoleSettings("["+legacy+","+valid+"]", "Announcements"))
	for _, field := range []string{`"type":false`, `"extra":[]`, `"expiresAt":null`, `"updatedAt":{}`, `"title":123`} {
		assert.Error(t, ValidateConsoleSettings(announcementsWithExtra(field), "Announcements"), field)
	}
	assert.Error(t, ValidateConsoleSettings(`[{"content":" \t\n","publishDate":"2020-01-01T00:00:00Z"}]`, "Announcements"))
}

func TestAnnouncementFeedIncludesIndependentOutlets(t *testing.T) {
	original := consoleSetting.Announcements
	t.Cleanup(func() { consoleSetting.Announcements = original })
	consoleSetting.Announcements = `[
 {"content":"TV","placements":["screen"]},
 {"content":"critical","type":"error","placements":["screen"]},
 {"content":"release","category":"changelog","placements":["screen"]},
 {"content":"release2","category":"changelog","placements":[]}
 ]`
	feed := GetConsoleAnnouncements()
	require.Len(t, feed, 3)
	assert.Equal(t, "critical", feed[0]["content"])
	assert.Equal(t, "release", feed[1]["content"])
	assert.Equal(t, "release2", feed[2]["content"])
	assert.Len(t, GetScreenAnnouncements(), 2)
	items, more := GetAnnouncementArchive(time.Time{}, 1)
	assert.Empty(t, items)
	assert.False(t, more)
}

func TestAnnouncementLegacyDisplayIgnoresNonStringFields(t *testing.T) {
	original := consoleSetting.Announcements
	t.Cleanup(func() { consoleSetting.Announcements = original })
	consoleSetting.Announcements = `[{"content":"legacy","title":42,"type":{},"extra":true,"publishDate":"2020-01-01T00:00:00Z","phases":[{"at":"2020-01-01T00:00:00Z","title":"step","desc":{}}]}]`
	archive, _ := GetAnnouncementArchive(time.Time{}, 1)
	for _, items := range [][]map[string]any{GetConsoleAnnouncements(), archive} {
		require.Len(t, items, 1)
		assert.NotContains(t, items[0], "title")
		assert.NotContains(t, items[0], "type")
		assert.NotContains(t, items[0], "extra")
		assert.NotContains(t, items[0]["phases"].([]any)[0], "desc")
	}
}
