// Package cos signs Tencent Cloud COS (XML API) requests.
//
// 与 MPS 的 TC3 是两套完全不同的签名：COS 用 HMAC-SHA1 的 q-sign-algorithm，
// 把签名放进 Authorization 头或查询串；TC3 用 SHA256 的四步派生密钥。两者
// 不可互相替代，也不要试图抽成"通用签名器"——协议形状不同，硬合并会让两边
// 都读不懂。
//
// 一期只签 path 与 query，不签 header：q-header-list 留空时，Content-Type 等
// 头仍可随请求发出，只是不参与校验。这样 PUT 上传与 GET 下载共用同一段实现，
// 也复用了 bfl 已在生产跑通的报文形状。
package cos

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/hex"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Credentials 是一对腾讯云 API 密钥。COS 与 MPS 共用同一组账号密钥。
type Credentials struct {
	SecretID  string
	SecretKey string
}

// Request 描述一次 COS 签名。
type Request struct {
	// Method 是 GET、PUT、HEAD 等，签名时小写化。
	Method string
	// Path 是对象路径，以 / 开头，不含 bucket 与域名。
	Path string
	// Query 参与签名的查询参数；为空表示不签任何参数。
	Query url.Values
	// TTL 是签名有效期。
	TTL time.Duration
	// Now 是签名时间，由调用方给，测试才能钉住结果。
	Now time.Time
}

// Authorization 返回可直接放进 Authorization 头的值。
//
// 上传（PUT）用它；下载（GET）也可以用它，但更常见的是用 PresignedURL
// 把同一串放进查询参数，这样客户端不需要带任何头。
func (c Credentials) Authorization(r Request) string {
	keyTime := strconv.FormatInt(r.Now.Unix(), 10) + ";" +
		strconv.FormatInt(r.Now.Unix()+int64(r.TTL/time.Second), 10)

	// signKey 是把 SecretKey 用有效期"再派生"一次，期限本身也进签名：
	// 改 q-sign-time 而不重签，校验必失败。
	signKey := hmacSHA1Hex([]byte(c.SecretKey), keyTime)

	params := r.Query
	if params == nil {
		params = url.Values{}
	}
	// Encode 已按键排序并完成转义；签名与发送必须用同一份结果，否则
	// "签过的参数"与"发出去的参数"不是同一串，校验必失败。
	encodedQuery := params.Encode()
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, strings.ToLower(key))
	}
	sort.Strings(keys)

	// 格式：method\npath\nquery\nheaders\n。header 段一期恒空。
	httpString := strings.ToLower(r.Method) + "\n" + r.objectPath() + "\n" +
		encodedQuery + "\n\n"
	stringToSign := "sha1\n" + keyTime + "\n" + sha1Hex([]byte(httpString)) + "\n"
	signature := hmacSHA1Hex([]byte(signKey), stringToSign)

	return "q-sign-algorithm=sha1" +
		"&q-ak=" + c.SecretID +
		"&q-sign-time=" + keyTime +
		"&q-key-time=" + keyTime +
		"&q-header-list=" +
		"&q-url-param-list=" + strings.Join(keys, ";") +
		"&q-signature=" + signature
}

// objectPath 把对象键补成以 / 开头的路径。
//
// 签名与 URL 必须用同一个值：少一个斜杠，URL 会拼成
// "<host>apiduo/..."（404），而签名本身签的是不带斜杠的串——两处不一致时
// 报的是 403，排查方向还完全相反。调用方给裸键（如 Stage 产出的 object key）
// 也应该得到可用链接，所以在这里统一，而不是要求每个调用点自己记得加。
func (r Request) objectPath() string {
	if strings.HasPrefix(r.Path, "/") {
		return r.Path
	}
	return "/" + r.Path
}

// PresignedURL 返回带签名的下载地址。
//
// authority 形如 "<bucket>-<appid>.cos.<region>.myqcloud.com"；region 不参与
// 签名字符串但构成 host，所以换区域即换 URL——这不是缺陷，COS 就是这么定义的。
func (c Credentials) PresignedURL(authority string, r Request) string {
	target := "https://" + authority + r.objectPath()
	if r.Query == nil || len(r.Query) == 0 {
		return target + "?" + c.Authorization(r)
	}
	return target + "?" + r.Query.Encode() + "&" + c.Authorization(r)
}

func sha1Hex(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

func hmacSHA1Hex(key []byte, message string) string {
	mac := hmac.New(sha1.New, key)
	mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil))
}
