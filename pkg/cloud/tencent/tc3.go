// Package tencent signs Tencent Cloud API 3.0 (TC3-HMAC-SHA256) requests.
//
// 只做签名，不做请求：签名的输入必须是**即将发出的那串字节**，所以调用方
// 必须先序列化、再签名、再原样发送。先签名再序列化会得到与 body 不匹配的
// 签名，上游只会回 AuthFailure，而错误信息不会告诉你是编码顺序的问题。
package tencent

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// Credentials 是一对腾讯云 API 密钥。
type Credentials struct {
	SecretID  string
	SecretKey string
}

// Request 是一次 TC3 签名所需的全部事实。
//
// 这里没有 QueryString 字段：腾讯云 API 3.0 的参数全在 JSON body 里，
// 路径恒为 "/"。如果将来要签带查询串的接口（COS 的 XML API 不是这套），
// 需要另开一个签名器，不要在这里加一个恒空的字段。
type Request struct {
	// Service 是签名作用域里的服务名，例如 mps、cvm、ocr。
	Service string
	// Host 是请求目标的 host，参与规范头。
	Host string
	// Action 是 X-TC-Action 的值，例如 ProcessImage。
	Action string
	// Body 是即将发出的请求体字节，参与 payload 哈希。
	Body []byte
	// Timestamp 是签名时间。由调用方给，测试才能钉住结果。
	Timestamp time.Time
}

// signedHeaders 是被签名的头列表。
//
// 只签三个：content-type、host、x-tc-action。X-TC-Version / X-TC-Region /
// X-TC-Timestamp 不参与签名（腾讯云允许未签名的头随请求发送），少签一个
// 就少一处"改了头却忘了重签"的失败面。
const signedHeaders = "content-type;host;x-tc-action"

// Authorization 返回 Authorization 头的值。
//
// 算法固定为 TC3-HMAC-SHA256，规范请求串恒为 POST + "/" + 空查询串：
// 腾讯云 API 3.0 的所有动作都是 POST 根路径，动作在 X-TC-Action 里。
func (c Credentials) Authorization(r Request) string {
	date := r.Timestamp.UTC().Format("2006-01-02")
	scope := date + "/" + r.Service + "/tc3_request"

	canonicalHeaders := "content-type:application/json\n" +
		"host:" + r.Host + "\n" +
		"x-tc-action:" + strings.ToLower(r.Action) + "\n"
	canonicalRequest := "POST\n/\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + sha256Hex(r.Body)

	stringToSign := "TC3-HMAC-SHA256\n" +
		strconv.FormatInt(r.Timestamp.Unix(), 10) + "\n" +
		scope + "\n" +
		sha256Hex([]byte(canonicalRequest))

	signingKey := hmacSHA256([]byte("TC3"+c.SecretKey), date)
	signingKey = hmacSHA256(signingKey, r.Service)
	signingKey = hmacSHA256(signingKey, "tc3_request")
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))

	return "TC3-HMAC-SHA256 Credential=" + c.SecretID + "/" + scope +
		", SignedHeaders=" + signedHeaders +
		", Signature=" + signature
}

// Headers 返回完整请求头：Authorization 与四个 X-TC-* 字段。
//
// Version 与 Region 是每个动作各自的事实，不参与签名，因此由这里一并填好，
// 避免调用方漏掉其中一个而在上游收到 "MissingParameter"。
func (c Credentials) Headers(r Request, version, region string) map[string]string {
	headers := map[string]string{
		"Authorization":  c.Authorization(r),
		"Content-Type":   "application/json",
		"X-TC-Action":    r.Action,
		"X-TC-Version":   version,
		"X-TC-Timestamp": strconv.FormatInt(r.Timestamp.Unix(), 10),
	}
	if region != "" {
		headers["X-TC-Region"] = region
	}
	return headers
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, message string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(message))
	return mac.Sum(nil)
}
