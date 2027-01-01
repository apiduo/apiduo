package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestP0fTrustStepUpPATIdentityForbiddenAndContentHashStable(t *testing.T) {
	prevDB := model.DB
	prevPw := common.PasswordLoginEnabled
	prevEnc := common.PasswordLoginEncryptionEnabled
	prevSess := common.SessionSecret
	db, err := gorm.Open(sqlite.Open("file:p0f_pat_"+common.GetUUID()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TwoFA{}, &model.PasskeyCredential{}, &model.UserSession{}))
	model.DB = db
	common.PasswordLoginEnabled = true
	common.PasswordLoginEncryptionEnabled = false
	common.SessionSecret = strings.Repeat("s", 32)
	t.Cleanup(func() {
		model.DB = prevDB
		common.PasswordLoginEnabled = prevPw
		common.PasswordLoginEncryptionEnabled = prevEnc
		common.SessionSecret = prevSess
	})

	pwHash, err := common.Password2Hash("PatTestPass12345!")
	require.NoError(t, err)
	u := &model.User{Username: "patowner", Password: pwHash, Role: common.RoleRootUser, Status: common.UserStatusEnabled, AffCode: "pt1", AuthVersion: 1}
	require.NoError(t, db.Create(u).Error)
	require.NoError(t, db.Create(&model.UserSession{
		SID: "normal_browser_session_1234", UserID: u.Id, Version: 1, UserAuthVersion: 1, Status: "active",
		RefreshHash: strings.Repeat("b", 64), LoginMethod: "password", LastActiveAt: 1, ExpiresAt: 9999999999,
	}).Error)

	patIdentity := AuthIdentity{UserID: u.Id, SessionID: model.AccessTokenSessionID(123), UserAuthVersion: 1, SessionVersion: 1}
	ctx := &TrustStepUpContext{Kind: "options", PayloadHash: "abcd1234"}
	_, _, errMint := VerifyAndIssueTrustStepUp(patIdentity, ctx, "password", "PatTestPass12345!", "", "", "")
	require.ErrorIs(t, errMint, ErrTrustStepUpPATForbidden)

	errConsume := ValidateTrustStepUpToken("dummy", patIdentity, ctx)
	require.ErrorIs(t, errConsume, ErrTrustStepUpPATForbidden)

	// Methods list and Summary order do NOT change ContextHash; PayloadHash change DOES.
	c1 := &TrustStepUpContext{Kind: "options", PayloadHash: "abc", Summary: []string{"A"}, Methods: []string{"2fa"}}
	c2 := &TrustStepUpContext{Kind: "options", PayloadHash: "abc", Summary: []string{"B"}, Methods: []string{"password"}}
	c3 := &TrustStepUpContext{Kind: "options", PayloadHash: "abd"}
	assert.Equal(t, contextHashOfStepUpContext(c1), contextHashOfStepUpContext(c2))
	assert.NotEqual(t, contextHashOfStepUpContext(c1), contextHashOfStepUpContext(c3))
}
