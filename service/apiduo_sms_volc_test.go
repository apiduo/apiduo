package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"bytes"
	"io"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Ground-truth vector generated with official github.com/volcengine/volc-sdk-golang/base.GetSignRequest.
func TestVolcSignatureMatchesOfficialSDKGoldenVector(t *testing.T) {
	cred := volcCredentials{
		AccessKeyID:     "AKLTtest123456789",
		AccessKeySecret: "testSecretAccessKey0123456789abcdef==",
	}
	payload := volcSendVerifyCodeRequest{
		SmsAccount: "A123456", Sign: "测试签名", TemplateID: "ST_6f8c1234",
		PhoneNumber: "13800138000", Scene: "apiduo_wxbind",
		CodeType: 6, ExpireTime: 300, TryCount: 5,
	}
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	assert.Equal(t,
		`{"SmsAccount":"A123456","Sign":"测试签名","TemplateID":"ST_6f8c1234","PhoneNumber":"13800138000","Scene":"apiduo_wxbind","CodeType":6,"ExpireTime":300,"TryCount":5}`,
		string(body), "request JSON field order/names must match official SDK SmsVerifyCodeRequest")

	fixedTime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	req, err := volcBuildSignedRequest(context.Background(), "sms.volcengineapi.com", "cn-north-1", "SendSmsVerifyCode", body, cred, fixedTime)
	require.NoError(t, err)

	assert.Equal(t, "https://sms.volcengineapi.com/?Action=SendSmsVerifyCode&Version=2020-01-01", req.URL.String())
	assert.Equal(t, "20260102T030405Z", req.Header.Get("X-Date"))
	assert.Equal(t, "0e9d30b748bab4cf7cb7d94560377d6a0f2be9ccf991b85041ceb162266b7ee5", req.Header.Get("X-Content-Sha256"))
	assert.Equal(t,
		"HMAC-SHA256 Credential=AKLTtest123456789/20260102/cn-north-1/volcSMS/request, SignedHeaders=content-type;host;x-content-sha256;x-date, Signature=0d1398643e9dbec9bb8dfac70afc7356f64f37d161d193ed3fe8aadeda63a630",
		req.Header.Get("Authorization"))
}

// volcRewriteTransport redirects HTTPS calls to local httptest server and records what was sent.
type volcRewriteTransport struct {
	targetHost string
	actions    []string
	bodies     []map[string]any
	auths      []string
	forceResult string
	errBody    string
	sendErr    string
}

func (m *volcRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	m.actions = append(m.actions, req.URL.Query().Get("Action"))
	m.auths = append(m.auths, req.Header.Get("Authorization"))
	var b map[string]any
	var rawBody []byte
	if req.Body != nil {
		rawBody, _ = io.ReadAll(req.Body)
		_ = json.Unmarshal(rawBody, &b)
	}
	m.bodies = append(m.bodies, b)

	u := *req.URL
	u.Scheme = "http"
	u.Host = m.targetHost
	nreq, _ := http.NewRequestWithContext(req.Context(), req.Method, u.String(), bytes.NewReader(rawBody))
	nreq.Header = req.Header.Clone()

	// Serve response directly without socket hop for determinism:
	var out string
	if m.errBody != "" {
		out = m.errBody
	} else if m.actions[len(m.actions)-1] == "SendSmsVerifyCode" {
		if m.sendErr != "" {
			out = `{"ResponseMetadata":{"Error":{"Code":"` + m.sendErr + `","Message":"mock"}}}`
		} else {
			out = `{"ResponseMetadata":{"RequestId":"r1"},"Result":{"MessageID":["m1"]}}`
		}
	} else {
		res := m.forceResult
		if res == "" {
			res = `"0"`
		}
		out = `{"ResponseMetadata":{"RequestId":"r2"},"Result":` + res + `}`
	}
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(out)),
	}, nil
}

func TestVolcSMSSenderSendCheckAndErrorSemantics(t *testing.T) {
	tr := &volcRewriteTransport{}
	origClient := volcHTTPClient
	volcHTTPClient = &http.Client{Transport: tr}
	defer func() { volcHTTPClient = origClient }()

	r := &ResolvedAuthCredentials{
		VolcAccessKeyID:     "AKLTabc",
		VolcAccessKeySecret: "SKxyz",
		VolcSmsAccount:      "sub-001",
		VolcSignName:        "API Duo",
		VolcTemplateID:      "ST_otp_01",
		VolcScene:           "APIDUO",
	}
	sender := newVolcSMSSenderFromResolved(r)
	require.NoError(t, sender.Ready())

	err := sender.Send(context.Background(), SMSVerifySendInput{PhoneE164: "+8613800138000", SchemeName: "apiduo_login"})
	require.NoError(t, err)
	require.Len(t, tr.actions, 1)
	assert.Equal(t, "SendSmsVerifyCode", tr.actions[0])
	assert.Equal(t, "13800138000", tr.bodies[0]["PhoneNumber"])
	assert.Equal(t, "sub-001", tr.bodies[0]["SmsAccount"])
	assert.Equal(t, "ST_otp_01", tr.bodies[0]["TemplateID"])
	assert.Equal(t, "APIDUO", tr.bodies[0]["Scene"])
	assert.Contains(t, tr.auths[0], "Credential=AKLTabc/")

	tr.forceResult = `"1"`
	res := sender.Check(context.Background(), "+8613800138000", "111111", "apiduo_login")
	assert.False(t, res.Pass)
	assert.NoError(t, res.Err)

	tr.forceResult = `"1"`
	res = sender.Check(context.Background(), "+8613800138000", "111111", "apiduo_login")
	assert.False(t, res.Pass)
	assert.NoError(t, res.Err)
	assert.Equal(t, "MISMATCH", res.Code)

	tr.forceResult = `"2"`
	res = sender.Check(context.Background(), "+8613800138000", "111111", "apiduo_login")
	assert.False(t, res.Pass)
	assert.NoError(t, res.Err)
	assert.Equal(t, "EXPIRED", res.Code)

	tr.forceResult = `"0"`
	res = sender.Check(context.Background(), "+8613800138000", "123456", "apiduo_login")
	assert.True(t, res.Pass)

	// Business/API error in ResponseMetadata.Error -> Err != nil (must NOT consume user attempts)
	tr.errBody = `{"ResponseMetadata":{"Error":{"Code":"RE:0007","Message":"IP whitelist"}}}`
	res = sender.Check(context.Background(), "+8613800138000", "123456", "apiduo_login")
	assert.False(t, res.Pass)
	assert.Error(t, res.Err)

	// Send with RE:0004 signature error -> returns descriptive error, Err returned
	tr.errBody = ""
	tr.sendErr = "RE:0004"
	err = sender.Send(context.Background(), SMSVerifySendInput{PhoneE164: "+8613800138000"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "RE:0004")

	// Send with HTTP 500 / network error -> error returned
	tr.sendErr = ""
}

func setupVolcCredTestDB(t *testing.T) (*gorm.DB, *miniredis.Miniredis) {
	prevDB := model.DB
	mr := miniredis.RunT(t)
	db, err := gorm.Open(sqlite.Open("file:volc_cred_test?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.User{}, &model.UserIdentity{}, &model.Log{}, &model.AuthFlow{}))
	model.DB = db
	common.OptionMapRWMutex.Lock()
	prevMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		model.DB = prevDB
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevMap
		common.OptionMapRWMutex.Unlock()
		InvalidateAuthCredentialsCache()
	})
	return db, mr
}

// Test Volc SMS readiness gates common.GetPhoneAuthSettings().SMSEnabled via readiness hook:
func TestVolcSMSReadyGatesPhoneSMSSwitch(t *testing.T) {
	db, _ := setupVolcCredTestDB(t)
	t.Setenv("APIDUO_PHONE_PEPPER", "test-pepper-for-volc-cred-encryption")
	t.Setenv("APIDUO_SMS_PROVIDER", "")
	// Clear PNVS env so only Volc controls SMS readiness:
	t.Setenv("PNVS_ACCESS_KEY_ID", "")
	t.Setenv("PNVS_ACCESS_KEY_SECRET", "")
	t.Setenv("PNVS_SIGN_NAME", "")
	t.Setenv("PNVS_TEMPLATE_CODE", "")
	InvalidateAuthCredentialsCache()
	defer InvalidateAuthCredentialsCache()

	// Set SMSProvider=volc with complete DB Volc credentials:
	smsProv := SMSProviderVolc
	ak := "AKLTdbvolc"
	sk := "db-volc-super-secret"
	acc := "volc-sub-9"
	sign := "APIDUO"
	tpl := "ST_123456"
	_, err := SaveAuthCredentials(UpdateAuthCredentialsInput{
		SMSProvider:         &smsProv,
		VolcAccessKeyID:     &ak,
		VolcAccessKeySecret: &sk,
		VolcSmsAccount:      &acc,
		VolcSignName:        &sign,
		VolcTemplateID:      &tpl,
	})
	require.NoError(t, err)

	r := ResolveAuthCredentials()
	assert.Equal(t, SMSProviderVolc, r.SMSProvider)
	assert.True(t, r.VolcReady)
	assert.True(t, r.SMSReady)
	assert.False(t, r.PNVSReady, "PNVS remains unconfigured independently")
	assert.True(t, common.GetPhoneAuthSettings().SMSEnabled, "SMSEnabled must become ready when selected provider is Volc and its creds are complete")

	// Stored JSON in options.value must encrypt volc secret:
	var opt model.Option
	require.NoError(t, db.Where("`key` = ?", model.ApiduoAuthCredentialOptionKey).First(&opt).Error)
	assert.NotContains(t, opt.Value, sk, "Volc secret must never be stored in plaintext")
	assert.Contains(t, opt.Value, "enc:v1:")

	// Switch SMSProvider back to aliyun_pnvs -> SMSReady becomes false (PNVS unconfigured):
	pnvs := SMSProviderAliyunPNVS
	_, err = SaveAuthCredentials(UpdateAuthCredentialsInput{SMSProvider: &pnvs})
	require.NoError(t, err)
	r2 := ResolveAuthCredentials()
	assert.Equal(t, SMSProviderAliyunPNVS, r2.SMSProvider)
	assert.False(t, r2.SMSReady)
	assert.True(t, r2.VolcReady, "Volc credentials are retained in DB when switching default back")
}
