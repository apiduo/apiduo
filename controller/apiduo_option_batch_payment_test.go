package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupPaymentBatchOptionTest(t *testing.T) {
	t.Helper()
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.AuditLog{}))
	common.OptionMap = map[string]string{
		"payment_setting.alipay_app_id":             "",
		"payment_setting.alipay_private_key":        "",
		"payment_setting.alipay_public_key":         "",
		"payment_setting.epay_sign_type":            "MD5",
		"payment_setting.epay_merchant_private_key": "",
		"payment_setting.epay_platform_public_key":  "",
	}
}

func callBatchOptionUpdate(t *testing.T, options map[string]any) map[string]any {
	t.Helper()
	body, err := json.Marshal(map[string]any{"options": options})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/batch", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 1)
	c.Set("role", common.RoleRootUser)
	c.Set("username", "root")
	UpdateOptionsBatch(c)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp), recorder.Body.String())
	return resp
}

// 官方支付密钥批量保存：任一字段非法时整批拒绝且不落任何字段（不留下半套凭据）。
func TestUpdateOptionsBatchOfficialPaymentIsAtomic(t *testing.T) {
	setupPaymentBatchOptionTest(t)
	privateKey, publicKey := generateOfficialPaymentTestKeys(t)

	// 同一批里 AppID 合法、私钥非法：必须整批拒绝，AppID 也不得写入。
	resp := callBatchOptionUpdate(t, map[string]any{
		"payment_setting.alipay_app_id":      "2026000000000099",
		"payment_setting.alipay_private_key": "not-a-private-key",
	})
	assert.Equal(t, false, resp["success"], "非法官方私钥必须拒绝整批保存")
	assert.Contains(t, resp["message"], "Alipay application private key is invalid")
	var saved model.Option
	err := model.DB.Where("`key` = ?", "payment_setting.alipay_app_id").First(&saved).Error
	assert.Error(t, err, "整批被拒时不得留下已写入的 AppID")

	// 全部字段合法时一次事务写入。
	resp = callBatchOptionUpdate(t, map[string]any{
		"payment_setting.alipay_app_id":      "2026000000000099",
		"payment_setting.alipay_private_key": privateKey,
		"payment_setting.alipay_public_key":  publicKey,
	})
	assert.Equal(t, true, resp["success"], resp)
	for _, key := range []string{
		"payment_setting.alipay_app_id",
		"payment_setting.alipay_private_key",
		"payment_setting.alipay_public_key",
	} {
		var row model.Option
		require.NoError(t, model.DB.Where("`key` = ?", key).First(&row).Error, key)
		assert.NotEmpty(t, row.Value, key)
	}
}

// 易支付签名设置批量保存按合并后的最终状态校验：同一批同时提交密钥与切 RSA 能通过。
func TestUpdateOptionsBatchEpaySignMergedValidation(t *testing.T) {
	setupPaymentBatchOptionTest(t)
	privateKey, publicKey := generateOfficialPaymentTestKeys(t)

	resp := callBatchOptionUpdate(t, map[string]any{
		"payment_setting.epay_sign_type":            "RSA",
		"payment_setting.epay_merchant_private_key": privateKey,
		"payment_setting.epay_platform_public_key":  publicKey,
	})
	assert.Equal(t, true, resp["success"], "同一批同时提交密钥并切 RSA 必须通过（按合并后状态校验）")
	var signType model.Option
	require.NoError(t, model.DB.Where("`key` = ?", "payment_setting.epay_sign_type").First(&signType).Error)
	assert.Equal(t, "RSA", signType.Value)

	// RSA 生效后把签名方式改成非法值必须拒绝，已保存的密钥保持不变。
	resp = callBatchOptionUpdate(t, map[string]any{
		"payment_setting.epay_sign_type": "BAD",
	})
	assert.Equal(t, false, resp["success"])
	assert.Contains(t, resp["message"], "Epay signature type must be MD5 or RSA")
	require.NoError(t, model.DB.Where("`key` = ?", "payment_setting.epay_sign_type").First(&signType).Error)
	assert.Equal(t, "RSA", signType.Value)

	// 切回 MD5 时允许清空密钥；若同批新填了非法私钥仍拒绝。
	resp = callBatchOptionUpdate(t, map[string]any{
		"payment_setting.epay_sign_type":            "MD5",
		"payment_setting.epay_merchant_private_key": "broken",
	})
	assert.Equal(t, false, resp["success"])
	require.NoError(t, model.DB.Where("`key` = ?", "payment_setting.epay_sign_type").First(&signType).Error)
	assert.Equal(t, "RSA", signType.Value, "被拒的批次不得改动签名方式")

	resp = callBatchOptionUpdate(t, map[string]any{
		"payment_setting.epay_sign_type":            "MD5",
		"payment_setting.epay_merchant_private_key": "",
		"payment_setting.epay_platform_public_key":  "",
	})
	assert.Equal(t, true, resp["success"], resp)
	require.NoError(t, model.DB.Where("`key` = ?", "payment_setting.epay_sign_type").First(&signType).Error)
	assert.Equal(t, "MD5", signType.Value)
}
