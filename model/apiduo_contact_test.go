package model

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/contact_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupContactModelTestDB(t *testing.T) {
	t.Helper()
	prevDB := DB
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "contact.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Option{}, &ContactRelease{}, &BizInquiry{}, &SystemTask{}, &SystemTaskLock{}))
	DB = db
	prevMaster := common.IsMasterNode
	common.IsMasterNode = true
	common.OptionMapRWMutex.Lock()
	prevOpt := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	ResetContactCacheForTest()

	t.Cleanup(func() {
		DB = prevDB
		common.IsMasterNode = prevMaster
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevOpt
		common.OptionMapRWMutex.Unlock()
		ResetContactCacheForTest()
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
}

func TestContactDraftPublishOptimisticLockAndRollback(t *testing.T) {
	setupContactModelTestDB(t)

	// 未发布时前台公开接口返回 Enabled=false
	pub0 := GetPublishedPublicForSite(contact_setting.MainSiteKey)
	assert.False(t, pub0.Enabled)

	// 写草稿：开启主站开关
	tree := contact_setting.DefaultTree()
	tree.Global.Fields["enabled"] = true
	tree.Global.Fields["fallback_email"] = "hello@main.example.com"
	_, err := SaveContactDraft(tree)
	require.NoError(t, err)

	// 线上仍未变（草稿不影响线上）
	assert.False(t, GetPublishedPublicForSite(contact_setting.MainSiteKey).Enabled)

	// 带错误 expected_revision 发布 → 409 冲突
	_, err = PublishContactDraft(5, "bad rev", "tester", nil)
	var conflict *ContactRevisionConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, int64(0), conflict.Current)
	assert.False(t, GetPublishedPublicForSite(contact_setting.MainSiteKey).Enabled)

	// 正确 expected_revision=0 发布 → v1
	env1, err := PublishContactDraft(0, "first release", "tester", nil)
	require.NoError(t, err)
	assert.Equal(t, int64(1), env1.Revision)
	pub1 := GetPublishedPublicForSite(contact_setting.MainSiteKey)
	assert.True(t, pub1.Enabled)
	assert.Equal(t, "hello@main.example.com", pub1.FallbackEmail)

	// 改草稿并发布 v2
	tree.Global.Fields["fallback_email"] = "v2@main.example.com"
	_, err = SaveContactDraft(tree)
	require.NoError(t, err)
	env2, err := PublishContactDraft(1, "second release", "tester", nil)
	require.NoError(t, err)
	assert.Equal(t, int64(2), env2.Revision)
	assert.Equal(t, "v2@main.example.com", GetPublishedPublicForSite(contact_setting.MainSiteKey).FallbackEmail)

	// 用旧 expected_revision=1 回滚 v1 → 409（不能覆盖并发发布）
	_, err = RollbackContactToRevision(1, 1, "tester")
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, int64(2), conflict.Current)

	// 正确回滚 → 生成新版本 v3，内容与 v1 相同，历史 v1、v2 行仍在且不可变
	env3, err := RollbackContactToRevision(1, 2, "tester")
	require.NoError(t, err)
	assert.Equal(t, int64(3), env3.Revision)
	assert.Equal(t, "hello@main.example.com", GetPublishedPublicForSite(contact_setting.MainSiteKey).FallbackEmail)

	rel1, err := GetContactRelease(1)
	require.NoError(t, err)
	assert.Contains(t, rel1.TreeJSON, "hello@main.example.com")
	assert.Equal(t, "first release", rel1.Note)

	list, total, err := ListContactReleases(1, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	assert.Len(t, list, 3)
	assert.Equal(t, int64(3), list[0].Revision)

	// 非主站即使启用也绝不在第一期公开下发
	tree2 := GetDraftContactTree()
	sk := "tokenduo.cn"
	ov := tree2.Sites[sk]
	if ov.Fields == nil {
		ov.Fields = map[string]any{}
	}
	ov.Fields["enabled"] = true
	ov.Sections = map[string]*contact_setting.Section{}
	tree2.Sites[sk] = ov
	_, err = PublishContactDraft(3, "enable other site override in storage", "tester", &tree2)
	require.NoError(t, err)
	otherPub := GetPublishedPublicForSite(sk)
	assert.False(t, otherPub.Enabled)
	assert.False(t, otherPub.RolledOut)
	assert.Empty(t, otherPub.Sections)
}

func TestBusinessInquiryIdempotencyAndNotesAppend(t *testing.T) {
	setupContactModelTestDB(t)

	in := &BizInquiry{
		TicketNo: "BIZ-TEST-0001", ClientToken: "client-token-abc-123", SiteKey: "main",
		InquiryType: "business", ContactName: "Wang", ContactWay: "wang@example.com",
		Description: "enterprise inquiry", Status: "new", IPHash: "hash1",
	}
	s1, created1, err := CreateInquiryIdempotent(in)
	require.NoError(t, err)
	assert.True(t, created1)
	assert.NotZero(t, s1.ID)

	in2 := *in
	in2.TicketNo = "BIZ-TEST-0002"
	s2, created2, err := CreateInquiryIdempotent(&in2)
	require.NoError(t, err)
	assert.False(t, created2)
	assert.Equal(t, s1.ID, s2.ID, "same client_token must return existing row without creating duplicate")

	var count int64
	require.NoError(t, DB.Model(&BizInquiry{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)

	u1, err := UpdateBizInquiry(s1.ID, "contacted", "Alice", "first note", "root")
	require.NoError(t, err)
	assert.Equal(t, "contacted", u1.Status)
	assert.Len(t, u1.Notes, 1)

	u2, err := UpdateBizInquiry(s1.ID, "", "", "second note", "root")
	require.NoError(t, err)
	assert.Len(t, u2.Notes, 2, "notes must append, not overwrite")

	// 非法状态拒绝
	_, err = UpdateBizInquiry(s1.ID, "invalid_state", "", "", "root")
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrInquiryNotFound))
}
