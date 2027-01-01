package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"strconv"
)

// P0-f: Trust-anchor step-up protection.
//
// 12-29 incident proved a stolen Root browser session (or a leaked option:write
// PAT) can persistently hijack the deployment without reading a single channel
// key: change ServerAddress, swap OAuth/OIDC client secrets or endpoints, point
// SMTP to an attacker mail server, swap payment receiving keys, or register a
// custom OAuth provider pointing to an attacker IdP.
//
// Rules:
//  - Ordinary business options still accept option:write PATs (Agent-friendly).
//  - Trust-anchor changes (only when the value ACTUALLY differs from DB) require
//    a single-use, 5-minute step-up token bound to the exact change context hash.
//  - PATs (SessionID has PAT prefix) can NEVER mint or spend trust-stepup tokens.

const (
	TrustStepUpScope        = "security.trust_anchor"
	TrustStepUpTokenUse     = "trust_step_up"
	TrustStepUpRequiredCode = "TRUST_STEPUP_REQUIRED"
	TrustStepUpDeniedCode   = "TRUST_STEPUP_DENIED"
	TrustStepUpPATForbidden = "TRUST_STEPUP_PAT_FORBIDDEN"
	trustStepUpTokenTTL     = 5 * time.Minute
)

var (
	ErrTrustStepUpPATForbidden = errors.New("trust-anchor step-up requires a browser session, not an access token")
	ErrTrustStepUpInvalid      = errors.New("trust-anchor verification failed or token invalid")
	ErrTrustStepUpExpired      = errors.New("trust-anchor token expired")
	ErrTrustStepUpConsumed     = errors.New("trust-anchor token already used")
	ErrTrustStepUpContext      = errors.New("trust-anchor token does not match this change")
	ErrTrustStepUpMethod       = errors.New("unsupported verification method or factor not enrolled")
)

// TrustStepUpContext is embedded in the token and echoed by the server when a
// request is rejected with TRUST_STEPUP_REQUIRED. The client passes Context back
// verbatim to POST /api/apiduo/security/trust-stepup.
type TrustStepUpContext struct {
	Kind        string `json:"kind"`
	PayloadHash string `json:"payload_hash"`
	// Summary lists non-secret option keys / fields being changed for UI display.
	Summary []string `json:"summary,omitempty"`
	Methods []string `json:"methods,omitempty"`
}

type trustStepUpClaims struct {
	TokenUse        string   `json:"token_use"`
	Scopes          []string `json:"scopes"`
	ContextID       string   `json:"context_id"`
	SessionID       string   `json:"sid"`
	UserAuthVersion int64    `json:"uv"`
	SessionVersion  int64    `json:"sv"`
	jwt.RegisteredClaims
}

var trustStepUpMemoryUsed sync.Map // jti -> expiry unix nano

func init() {
	go func() {
		for {
			time.Sleep(time.Minute)
			now := time.Now().UnixNano()
			trustStepUpMemoryUsed.Range(func(k, v any) bool {
				if exp, ok := v.(int64); ok && exp < now {
					trustStepUpMemoryUsed.Delete(k)
				}
				return true
			})
		}
	}()
}

func isBrowserSessionIdentity(identity AuthIdentity) bool {
	if identity.UserID <= 0 || strings.TrimSpace(identity.SessionID) == "" {
		return false
	}
	if _, ok := model.ParseAccessTokenSessionID(identity.SessionID); ok {
		return false
	}
	return true
}

// TrustAnchorOptionKeys: changing these can redirect credentials, sessions,
// password-reset emails, payments, or OAuth callbacks to attacker infrastructure.
var trustAnchorOptionKeys = map[string]bool{
	// Domain / callback anchors
	"ServerAddress": true, "WeChatServerAddress": true,
	// OAuth client credentials & login methods
	"GitHubClientId": true, "GitHubClientSecret": true, "GitHubOAuthEnabled": true,
	"LinuxDOClientId": true, "LinuxDOClientSecret": true, "LinuxDOOAuthEnabled": true,
	"WeChatAuthEnabled": true, "WeChatServerToken": true,
	"TelegramOAuthEnabled": true, "TelegramBotToken": true,
	// Master auth & anti-automation switches
	"PasswordLoginEnabled": true, "PasswordRegisterEnabled": true,
	"RegisterEnabled": true, "TurnstileCheckEnabled": true, "TurnstileSecretKey": true,
	// SMTP (password reset / verification code interception)
	"SMTPServer": true, "SMTPPort": true, "SMTPAccount": true, "SMTPToken": true,
	"SMTPFrom": true, "SMTPInsecureSkipVerify": true,
	// Payments / receiving keys
	"PayAddress": true, "EpayId": true, "EpayKey": true,
	"StripeApiSecret": true, "StripeWebhookSecret": true,
	"CreemApiKey": true, "CreemWebhookSecret": true,
	"WaffoApiKey": true, "WaffoPrivateKey": true, "WaffoMerchantId": true,
	"WaffoPancakePrivateKey": true, "WaffoPancakeMerchantID": true,
}

func isMaskedSecretOptionKey(k string) bool {
	return strings.HasSuffix(k, "Token") || strings.HasSuffix(k, "Secret") || strings.HasSuffix(k, "Key") ||
		strings.HasSuffix(k, "secret") || strings.HasSuffix(k, "api_key") || strings.HasSuffix(k, "private_key")
}

func isTrustAnchorOptionKey(key string) bool {
	key = strings.TrimSpace(key)
	if trustAnchorOptionKeys[key] {
		return true
	}
	lower := strings.ToLower(key)
	return strings.HasPrefix(lower, "oidc.") ||
		strings.HasPrefix(key, "OfficialPayment")
}

func normalizeOptionValueString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case bool, float64, int, int64:
		return common.Interface2String(v)
	default:
		return ""
	}
}

func hashCanonicalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// BuildOptionTrustStepUpContext inspects single/batch option changes against
// current stored values. Returns nil when no trust-anchor value actually changes.
func BuildOptionTrustStepUpContext(changes map[string]any) (*TrustStepUpContext, error) {
	if len(changes) == 0 {
		return nil, nil
	}
	changed := make(map[string]string)
	keys := make([]string, 0, len(changes))
	for k := range changes {
		if isTrustAnchorOptionKey(k) {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	sort.Strings(keys)

	// Fetch stored options once.
	stored := make(map[string]string, len(keys))
	if model.DB != nil {
		var rows []struct {
			Key   string `gorm:"column:key"`
			Value string `gorm:"column:value"`
		}
		// Only select keys we care about; table column is `key`.
		_ = model.DB.Table("options").Where("`key` IN ?", keys).Find(&rows).Error
		for _, r := range rows {
			stored[r.Key] = r.Value
		}
	}

	for _, k := range keys {
		val := normalizeOptionValueString(changes[k])
		// Secret fields are never returned by GET /api/option; settings forms submit
		// "" to mean "keep existing secret unchanged". Only a non-empty value (or a
		// change on a non-secret field) counts as a real change, matching form semantics.
		if val == "" && isMaskedSecretOptionKey(k) && stored[k] != "" {
			continue
		}
		if stored[k] != val {
			changed[k] = val
		}
	}
	if len(changed) == 0 {
		return nil, nil
	}
	h, err := hashCanonicalJSON(changed)
	if err != nil {
		return nil, err
	}
	outKeys := make([]string, 0, len(changed))
	for k := range changed {
		outKeys = append(outKeys, k)
	}
	sort.Strings(outKeys)
	return &TrustStepUpContext{
		Kind:        "options",
		PayloadHash: h,
		Summary:     outKeys,
	}, nil
}

// BuildCustomOAuthTrustStepUpContext binds method + provider id + exact secret-relevant fields.
func BuildCustomOAuthTrustStepUpContext(method, path string, rawBody []byte) (*TrustStepUpContext, error) {
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "GET" || method == "HEAD" || method == "OPTIONS" {
		return nil, nil
	}
	// /api/custom-oauth-provider/discovery is a read-only probe (already SSRF-guarded).
	cleanPath := strings.TrimSuffix(strings.TrimSpace(path), "/")
	if cleanPath == "/api/custom-oauth-provider/discovery" {
		return nil, nil
	}
	sum := sha256.Sum256(rawBody)
	h, err := hashCanonicalJSON(map[string]string{
		"method":   method,
		"path":     cleanPath,
		"body_sha": hex.EncodeToString(sum[:]),
	})
	if err != nil {
		return nil, err
	}
	return &TrustStepUpContext{
		Kind:        "custom_oauth",
		PayloadHash: h,
		Summary:     []string{method + " " + cleanPath},
	}, nil
}

func contextHashOfStepUpContext(ctx *TrustStepUpContext) string {
	// Only Kind + PayloadHash participate in the cryptographic binding
	// (Summary is purely cosmetic for UI display).
	b, _ := json.Marshal(struct {
		Kind        string `json:"kind"`
		PayloadHash string `json:"payload_hash"`
	}{ctx.Kind, ctx.PayloadHash})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TrustStepUpMethods returns the verification factors available to this session's user.
func TrustStepUpMethods(identity AuthIdentity) ([]string, bool, error) {
	if !isBrowserSessionIdentity(identity) {
		return nil, false, ErrTrustStepUpPATForbidden
	}
	if err := ValidateStepUpIdentity(identity); err != nil {
		return nil, false, err
	}
	state, err := model.GetUserVerificationState(identity.UserID)
	if err != nil {
		return nil, false, err
	}
	methods := make([]string, 0, 2)
	if state.HasTwoFA && !state.TwoFALocked {
		methods = append(methods, "2fa")
	}
	if state.HasPassword && common.PasswordLoginEnabled {
		methods = append(methods, "password")
	}
	return methods, common.PasswordLoginEncryptionEnabled, nil
}

// VerifyAndIssueTrustStepUp validates password or 2FA from a browser session and
// issues a 5-minute, single-use token bound to ctx.
func VerifyAndIssueTrustStepUp(identity AuthIdentity, ctx *TrustStepUpContext, method, password, passwordEncrypted, encryptionKeyID, code string) (string, int64, error) {
	methods, _, err := TrustStepUpMethods(identity)
	if err != nil {
		return "", 0, err
	}
	allowed := false
	for _, m := range methods {
		if m == method {
			allowed = true
			break
		}
	}
	if !allowed || ctx == nil || ctx.Kind == "" || ctx.PayloadHash == "" {
		return "", 0, ErrTrustStepUpMethod
	}

	switch method {
	case "2fa":
		twoFA, err := model.GetTwoFAByUserId(identity.UserID)
		if err != nil || twoFA == nil || !twoFA.IsEnabled {
			return "", 0, ErrTrustStepUpMethod
		}
		if err := VerifyTwoFactorCode(twoFA, strings.TrimSpace(code)); err != nil {
			return "", 0, ErrTrustStepUpInvalid
		}
	case "password":
		pw := password
		if common.PasswordLoginEncryptionEnabled {
			var decErr error
			pw, decErr = common.DecryptPassword(passwordEncrypted, encryptionKeyID)
			if decErr != nil {
				return "", 0, ErrTrustStepUpInvalid
			}
		}
		if pw == "" {
			return "", 0, ErrTrustStepUpInvalid
		}
		user, err := model.GetUserById(identity.UserID, true)
		if err != nil || user.Password == "" || !common.ValidatePasswordAndHash(pw, user.Password) {
			return "", 0, ErrTrustStepUpInvalid
		}
	default:
		return "", 0, ErrTrustStepUpMethod
	}

	now := time.Now()
	expiresAt := now.Add(trustStepUpTokenTTL)
	jti := uuid.NewString()
	claims := trustStepUpClaims{
		TokenUse:        TrustStepUpTokenUse,
		Scopes:          []string{TrustStepUpScope},
		ContextID:       contextHashOfStepUpContext(ctx),
		SessionID:       identity.SessionID,
		UserAuthVersion: identity.UserAuthVersion,
		SessionVersion:  identity.SessionVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    authTokenIssuer,
			Subject:   strconv.Itoa(identity.UserID),
			Audience:  jwt.ClaimStrings{authTokenAudience},
			ExpiresAt: jwt.NewNumericDate(expiresAt),
			NotBefore: jwt.NewNumericDate(now.Add(-5 * time.Second)),
			IssuedAt:  jwt.NewNumericDate(now),
			ID:        jti,
		},
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(trustStepUpKey())
	if err != nil {
		return "", 0, err
	}
	return signed, expiresAt.Unix(), nil
}

func trustStepUpKey() []byte {
	return authSigningKey("trust-step-up-token")
}

// ValidateTrustStepUpToken checks signature, expiry, scope, session binding and context match
// WITHOUT consuming it yet.
func ValidateTrustStepUpToken(raw string, identity AuthIdentity, ctx *TrustStepUpContext) error {
	if !isBrowserSessionIdentity(identity) {
		return ErrTrustStepUpPATForbidden
	}
	if ctx == nil {
		return ErrTrustStepUpContext
	}
	claims := &trustStepUpClaims{}
	parsed, err := jwt.ParseWithClaims(strings.TrimSpace(raw), claims, func(t *jwt.Token) (any, error) {
		if t.Method.Alg() != jwt.SigningMethodHS256.Alg() {
			return nil, errors.New("unexpected signing method")
		}
		return trustStepUpKey(), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithIssuer(authTokenIssuer), jwt.WithAudience(authTokenAudience), jwt.WithExpirationRequired(), jwt.WithLeeway(5*time.Second))
	if err != nil || !parsed.Valid {
		return ErrTrustStepUpExpired
	}
	if claims.TokenUse != TrustStepUpTokenUse || len(claims.Scopes) != 1 || claims.Scopes[0] != TrustStepUpScope {
		return ErrTrustStepUpInvalid
	}
	uid, err := strconv.Atoi(claims.Subject)
	if err != nil || uid != identity.UserID || claims.SessionID != identity.SessionID ||
		claims.UserAuthVersion != identity.UserAuthVersion || claims.SessionVersion != identity.SessionVersion {
		return ErrTrustStepUpInvalid
	}
	if err := ValidateStepUpIdentity(identity); err != nil {
		return ErrTrustStepUpInvalid
	}
	if !equalConstantTime(claims.ContextID, contextHashOfStepUpContext(ctx)) {
		return ErrTrustStepUpContext
	}
	// Check if JTI was already permanently consumed.
	if isTokenConsumed(claims.ID) {
		return ErrTrustStepUpConsumed
	}
	return nil
}

// AcquireTrustStepUpReservation places a 60-second pending reservation on JTI.
// Rejects concurrent replays or already-consumed tokens.
func AcquireTrustStepUpReservation(ctx context.Context, raw string) (string, error) {
	claims := &trustStepUpClaims{}
	_, err := jwt.ParseWithClaims(strings.TrimSpace(raw), claims, func(t *jwt.Token) (any, error) {
		return trustStepUpKey(), nil
	}, jwt.WithoutClaimsValidation())
	if err != nil || claims.ID == "" {
		return "", ErrTrustStepUpInvalid
	}
	if isTokenConsumed(claims.ID) {
		return "", ErrTrustStepUpConsumed
	}
	resID := uuid.NewString()
	if common.RedisEnabled && common.RDB != nil {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		ok, rerr := common.RDB.SetNX(cctx, "trust_stepup_pending:"+claims.ID, resID, 60*time.Second).Result()
		if rerr == nil {
			if !ok {
				return "", ErrTrustStepUpConsumed
			}
			return claims.ID + ":" + resID, nil
		}
	}
	// Fallback memory reservation
	key := "pending:" + claims.ID
	now := time.Now()
	existing, loaded := trustStepUpMemoryUsed.Load(key)
	if loaded {
		if exp, ok := existing.(int64); ok && exp > now.UnixNano() {
			return "", ErrTrustStepUpConsumed
		}
	}
	trustStepUpMemoryUsed.Store(key, now.Add(60*time.Second).UnixNano())
	return claims.ID + ":mem:" + resID, nil
}

// FinalizeTrustStepUpReservation commits (consume permanently) on success, or releases on failure.
func FinalizeTrustStepUpReservation(ctx context.Context, reservation string, succeeded bool) {
	parts := strings.SplitN(reservation, ":", 3)
	if len(parts) < 2 || parts[0] == "" {
		return
	}
	jti := parts[0]
	if common.RedisEnabled && common.RDB != nil {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if succeeded {
			pipe := common.RDB.Pipeline()
			pipe.Set(cctx, "trust_stepup_used:"+jti, 1, trustStepUpTokenTTL)
			pipe.Del(cctx, "trust_stepup_pending:"+jti)
			_, _ = pipe.Exec(cctx)
		} else {
			common.RDB.Del(cctx, "trust_stepup_pending:"+jti)
		}
	}
	if succeeded {
		trustStepUpMemoryUsed.Store(jti, time.Now().Add(trustStepUpTokenTTL).UnixNano())
	}
	trustStepUpMemoryUsed.Delete("pending:" + jti)
}

func isTokenConsumed(jti string) bool {
	if jti == "" {
		return true
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		n, err := common.RDB.Exists(ctx, "trust_stepup_used:"+jti).Result()
		if err == nil && n > 0 {
			return true
		}
	}
	now := time.Now().UnixNano()
	if v, ok := trustStepUpMemoryUsed.Load(jti); ok {
		if exp, ok := v.(int64); ok && exp > now {
			return true
		}
	}
	return false
}

func equalConstantTime(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}
