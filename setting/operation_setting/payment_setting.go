package operation_setting

import (
	"strings"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

type PaymentSetting struct {
	AmountOptions  []int           `json:"amount_options"`
	AmountDiscount map[int]float64 `json:"amount_discount"` // 充值金额对应的折扣，例如 100 元 0.9 表示 100 元充值享受 9 折优惠

	ComplianceConfirmed    bool   `json:"compliance_confirmed"`
	ComplianceTermsVersion string `json:"compliance_terms_version"`
	ComplianceConfirmedAt  int64  `json:"compliance_confirmed_at"`
	ComplianceConfirmedBy  int    `json:"compliance_confirmed_by"`
	ComplianceConfirmedIP  string `json:"compliance_confirmed_ip"`

	// 易支付签名方式：MD5 使用 EpayKey；RSA 使用商户私钥签名请求、平台公钥验证回调。
	EpaySignType           string `json:"epay_sign_type"`
	EpayMerchantPrivateKey string `json:"epay_merchant_private_key"`
	EpayPlatformPublicKey  string `json:"epay_platform_public_key"`

	/* APIDUO:official-payment:BEGIN */
	// 支付宝官方（开放平台，RSA2）。三项齐全时 alipay 按钮走官方渠道。
	AlipayAppId      string `json:"alipay_app_id"`
	AlipayPrivateKey string `json:"alipay_private_key"`
	AlipayPublicKey  string `json:"alipay_public_key"`

	// 微信支付官方（APIv3）。证书齐全时 wxpay 按钮走官方渠道。
	// 密钥字段名以 secret / private_key 结尾，GetOptions 会隐藏。
	WechatPayAppId       string `json:"wechatpay_app_id"`
	WechatPayMchId       string `json:"wechatpay_mch_id"`
	WechatPayApiV3Key    string `json:"wechatpay_api_v3_secret"`
	WechatPayPrivateKey  string `json:"wechatpay_private_key"`
	WechatPaySerialNo    string `json:"wechatpay_serial_no"`
	WechatPayPublicKey   string `json:"wechatpay_public_key"`
	WechatPayPublicKeyId string `json:"wechatpay_public_key_id"`
	/* APIDUO:official-payment:END */
}

const CurrentComplianceTermsVersion = "v1"

const (
	EpaySignTypeMD5 = "MD5"
	EpaySignTypeRSA = "RSA"

	EpaySignTypeOptionKey           = "payment_setting.epay_sign_type"
	EpayMerchantPrivateKeyOptionKey = "payment_setting.epay_merchant_private_key"
	EpayPlatformPublicKeyOptionKey  = "payment_setting.epay_platform_public_key"
)

// 默认配置
var paymentSetting = PaymentSetting{
	AmountOptions:  []int{10, 20, 50, 100, 200, 500},
	AmountDiscount: map[int]float64{},
	// 没有保存过签名方式的站点按 MD5 运行，升级后行为不变。
	EpaySignType: EpaySignTypeMD5,
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("payment_setting", &paymentSetting)
}

func GetPaymentSetting() *PaymentSetting {
	return &paymentSetting
}

func IsPaymentComplianceConfirmed() bool {
	return paymentSetting.ComplianceConfirmed &&
		paymentSetting.ComplianceTermsVersion == CurrentComplianceTermsVersion
}

// ValidateEpaySignOption checks a change to the Epay signing settings against
// the saved ones. While RSA is active, both keys must parse; under MD5 only a
// newly entered key is checked.
func ValidateEpaySignOption(key, value string) error {
	if key != EpaySignTypeOptionKey && key != EpayMerchantPrivateKeyOptionKey && key != EpayPlatformPublicKeyOptionKey {
		return nil
	}
	// Saved values are written under OptionMapRWMutex by the option update path.
	common.OptionMapRWMutex.RLock()
	signType := paymentSetting.EpaySignType
	privateKey := paymentSetting.EpayMerchantPrivateKey
	publicKey := paymentSetting.EpayPlatformPublicKey
	common.OptionMapRWMutex.RUnlock()
	switch key {
	case EpaySignTypeOptionKey:
		if value != EpaySignTypeMD5 && value != EpaySignTypeRSA {
			return common.NewMessage("Epay signature type must be MD5 or RSA")
		}
		signType = value
	case EpayMerchantPrivateKeyOptionKey:
		privateKey = value
	case EpayPlatformPublicKeyOptionKey:
		publicKey = value
	}
	rsaActive := signType == EpaySignTypeRSA
	if rsaActive || (key == EpayMerchantPrivateKeyOptionKey && strings.TrimSpace(value) != "") {
		if _, err := epay.ParseRSAPrivateKey(privateKey); err != nil {
			return common.NewMessage("The Epay merchant private key is missing or invalid")
		}
	}
	if rsaActive || (key == EpayPlatformPublicKeyOptionKey && strings.TrimSpace(value) != "") {
		if _, err := epay.ParseRSAPublicKey(publicKey); err != nil {
			return common.NewMessage("The Epay platform public key is missing or invalid")
		}
	}
	return nil
}

/* APIDUO:epay-sign-merged:BEGIN */
// ValidateEpaySignOptionSet 校验一批易支付签名设置的「合并后」状态（批量保存用）。
//
// 逐键校验看不到同一批里其它键的新值：一次提交「两个密钥 + 切到 RSA」时，
// 单键校验按内存里尚未更新的旧密钥会误判缺失。这里以 merged（旧值叠加本批新值）
// 判断最终状态：RSA 生效时两个密钥都必须可解析；MD5 生效时只校验本批新填的非空密钥。
func ValidateEpaySignOptionSet(merged map[string]string, updates map[string]string) error {
	signType := merged[EpaySignTypeOptionKey]
	if signType != EpaySignTypeMD5 && signType != EpaySignTypeRSA {
		if _, ok := updates[EpaySignTypeOptionKey]; ok {
			return common.NewMessage("Epay signature type must be MD5 or RSA")
		}
		signType = EpaySignTypeMD5
	}
	if signType == EpaySignTypeRSA {
		if _, err := epay.ParseRSAPrivateKey(merged[EpayMerchantPrivateKeyOptionKey]); err != nil {
			return common.NewMessage("The Epay merchant private key is missing or invalid")
		}
		if _, err := epay.ParseRSAPublicKey(merged[EpayPlatformPublicKeyOptionKey]); err != nil {
			return common.NewMessage("The Epay platform public key is missing or invalid")
		}
		return nil
	}
	if value := strings.TrimSpace(updates[EpayMerchantPrivateKeyOptionKey]); value != "" {
		if _, err := epay.ParseRSAPrivateKey(value); err != nil {
			return common.NewMessage("The Epay merchant private key is missing or invalid")
		}
	}
	if value := strings.TrimSpace(updates[EpayPlatformPublicKeyOptionKey]); value != "" {
		if _, err := epay.ParseRSAPublicKey(value); err != nil {
			return common.NewMessage("The Epay platform public key is missing or invalid")
		}
	}
	return nil
}

/* APIDUO:epay-sign-merged:END */
