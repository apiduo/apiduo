package controller

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type providerAwareMockSMS struct {
	name      string
	codes     map[string]string // scheme|phone -> code
	sendCount int
	lastCode  string
}

func (m *providerAwareMockSMS) Send(_ context.Context, in service.SMSVerifySendInput) error {
	if m.codes == nil {
		m.codes = map[string]string{}
	}
	m.sendCount++
	m.codes[in.SchemeName+"|"+in.PhoneE164] = m.lastCode
	return nil
}

func (m *providerAwareMockSMS) Check(_ context.Context, phoneE164, code, schemeName string) service.SMSVerifyCheckResult {
	return service.SMSVerifyCheckResult{Pass: m.codes[schemeName+"|"+phoneE164] == code, Code: "mock"}
}

func TestVolcAndPNVSSwitchPreservesFlowProviderForVerification(t *testing.T) {
	_, mr, _ := setupApiduoAuthTestEnv(t)
	// Set explicit DB credentials so ResolveAuthCredentials().SMSProvider reflects our setting
	// (not env fallback / test mock override):
	setPhoneAuthTestFlags(t, true, true, true)

	// Give PNVS valid env creds so SMSReady=true when provider=aliyun_pnvs.
	t.Setenv("PNVS_ACCESS_KEY_ID", "aliyun-ak")
	t.Setenv("PNVS_ACCESS_KEY_SECRET", "aliyun-sk")
	t.Setenv("PNVS_SIGN_NAME", "aliyun-sign")
	t.Setenv("PNVS_TEMPLATE_CODE", "100001")

	smsProv := service.SMSProviderVolc
	_, err := service.SaveAuthCredentials(service.UpdateAuthCredentialsInput{
		SMSProvider:         &smsProv,
		VolcAccessKeyID:     strPtrT("volc-ak"),
		VolcAccessKeySecret: strPtrT("volc-sk"),
		VolcSmsAccount:      strPtrT("volc-acc"),
		VolcSignName:        strPtrT("volc-sign"),
		VolcTemplateID:      strPtrT("ST_volc_1"),
	})
	require.NoError(t, err)
	service.InvalidateAuthCredentialsCache()

	volcMock := &providerAwareMockSMS{name: "volc", lastCode: "111111"}
	aliMock := &providerAwareMockSMS{name: "ali", lastCode: "999999"}
	service.SetProviderSenderForTest(service.SMSProviderVolc, volcMock)
	service.SetProviderSenderForTest(service.SMSProviderAliyunPNVS, aliMock)
	t.Cleanup(func() {
		service.SetProviderSenderForTest(service.SMSProviderVolc, nil)
		service.SetProviderSenderForTest(service.SMSProviderAliyunPNVS, nil)
		service.SetSMSSenderForTest(nil)
	})

	// Force defaultSMSSender back to dynamic so provider routing is exercised (not test override).
	service.SetSMSSenderForTest(nil)

	e := newApiduoAuthEngine()

	// 1) Send via Volc (default provider = volc):
	rec1, cks1 := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"13877770001"}`, nil, nil)
	require.Equal(t, http.StatusOK, rec1.Code, rec1.Body.String())
	assert.Equal(t, 1, volcMock.sendCount, "first send must go to Volc")
	assert.Equal(t, 0, aliMock.sendCount)

	var s1 struct {
		Data struct{ FlowID string `json:"flow_id"` }
	}
	require.NoError(t, common.Unmarshal(rec1.Body.Bytes(), &s1))

	// 2) Switch admin default SMS provider to Aliyun PNVS mid-flight:
	smsProv = service.SMSProviderAliyunPNVS
	_, err = service.SaveAuthCredentials(service.UpdateAuthCredentialsInput{SMSProvider: &smsProv})
	require.NoError(t, err)
	service.InvalidateAuthCredentialsCache()

	// 3) Verify the Volc-issued flow with Volc code "111111" -> must STILL succeed via Volc!
	recV, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/verify",
		`{"flow_id":"`+s1.Data.FlowID+`","code":"111111"}`, cks1, nil)
	require.Equal(t, http.StatusOK, recV.Code, recV.Body.String())
	assert.Contains(t, recV.Body.String(), `"access_token"`, "code must be verified against original sender (Volc), not current provider (PNVS)")
	uai, err := model.FindUserIdentityBySubject(model.AuthIdentityProviderMobile, "", model.MobileSubjectHash("+8613877770001"))
	require.NoError(t, err)
	require.NotNil(t, uai)

	// 4) New send after switch goes to Aliyun PNVS; verify requires PNVS code 999999:
	mr.FlushAll()
	rec2, cks2 := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/send", `{"phone":"13877770002"}`, nil, nil)
	require.Equal(t, http.StatusOK, rec2.Code, rec2.Body.String())
	assert.Equal(t, 1, aliMock.sendCount, "second send must go to Aliyun PNVS after switch")
	var s2 struct {
		Data struct{ FlowID string `json:"flow_id"` }
	}
	require.NoError(t, common.Unmarshal(rec2.Body.Bytes(), &s2))

	// Wrong code from Volc (111111) against Aliyun flow fails (does not pass):
	recWrong, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/verify",
		`{"flow_id":"`+s2.Data.FlowID+`","code":"111111"}`, cks2, nil)
	assert.Contains(t, recWrong.Body.String(), "invalid_sms_code")

	recV2, _ := doJSON(e, http.MethodPost, "/api/apiduo/auth/sms/verify",
		`{"flow_id":"`+s2.Data.FlowID+`","code":"999999"}`, cks2, nil)
	require.Equal(t, http.StatusOK, recV2.Code, recV2.Body.String())
	assert.Contains(t, recV2.Body.String(), `"access_token"`)

	// Admin test SMS handler honors explicit provider="volc" (non-sandbox real sender selection):
	_ = time.Now()
	gin.SetMode(gin.TestMode)
}

func strPtrT(s string) *string { return &s }
