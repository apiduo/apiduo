package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"gorm.io/gorm"
)

// Coding Plan 专用令牌的 key 形状与长度（设计稿 §7.2.3：sk-coding-<random>）。
//
// 明文 `sk-coding-` 前缀必须区别于普通 API Key（`sk-` + 首段为 key 本身），
// 普通令牌认证路径按 `-` 切首段，会在到达本表之前就把 `sk-coding-xxx` 切错，
// 因此入口识别由 middleware 的编码令牌分支负责（后续切片）。
const (
	CodingPlanTokenKeyPrefix           = "sk-coding-"
	codingPlanTokenRandomLength        = 40
	codingPlanTokenPrefixVisibleLength = 6
	CodingPlanTokenNameMaxLength       = 64
)

// 令牌相关业务错误。控制器按这些错误给用户稳定的英文源串消息。
var (
	ErrCodingPlanTokenNotFound       = errors.New("Coding Plan token not found")
	ErrCodingPlanTokenInvalidRequest = errors.New("Invalid coding plan token request")
)

// HashCodingPlanToken 计算令牌摘要。库里只存该摘要，不存明文。
func HashCodingPlanToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// GenerateCodingPlanTokenKey 生成新令牌的明文、摘要与掩码前缀。
//
// 随机段用密码学安全随机源（common.GenerateRandomCharsKey），40 位字母数字约 238 bit 熵。
func GenerateCodingPlanTokenKey() (plaintext, hash, prefix string, err error) {
	body, err := common.GenerateRandomCharsKey(codingPlanTokenRandomLength)
	if err != nil {
		return "", "", "", err
	}
	plaintext = CodingPlanTokenKeyPrefix + body
	hash = HashCodingPlanToken(plaintext)
	prefix = plaintext[:len(CodingPlanTokenKeyPrefix)+codingPlanTokenPrefixVisibleLength]
	return plaintext, hash, prefix, nil
}

// IsCodingPlanTokenKey 判断一个明文 key 是否是 Coding Plan 专用令牌。
func IsCodingPlanTokenKey(key string) bool {
	return strings.HasPrefix(key, CodingPlanTokenKeyPrefix)
}

// EffectiveCodingPlanTokenStatus 在存储状态之外叠加过期判定（不写库）。
func EffectiveCodingPlanTokenStatus(token *CodingPlanToken, now int64) string {
	if token == nil {
		return ""
	}
	if token.Status == CodingPlanTokenStatusActive && token.ExpiresAt > 0 && token.ExpiresAt <= now {
		return CodingPlanTokenStatusExpired
	}
	return token.Status
}

// ListCodingPlanTokensByUser 返回用户名下的全部 Coding Plan 令牌（新的在前）。
func ListCodingPlanTokensByUser(userId int) ([]CodingPlanToken, error) {
	if userId <= 0 {
		return nil, errors.New("invalid userId")
	}
	tokens := make([]CodingPlanToken, 0)
	if err := DB.Where("user_id = ?", userId).Order("id desc").Find(&tokens).Error; err != nil {
		return nil, err
	}
	return tokens, nil
}

// GetCodingPlanTokenByHash 按摘要查令牌（请求鉴权入口用；撤销/过期判定在调用方）。
func GetCodingPlanTokenByHash(hash string) (*CodingPlanToken, error) {
	if strings.TrimSpace(hash) == "" {
		return nil, ErrCodingPlanTokenNotFound
	}
	var token CodingPlanToken
	if err := DB.Where("token_hash = ?", hash).First(&token).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCodingPlanTokenNotFound
		}
		return nil, err
	}
	return &token, nil
}

// normalizeCodingPlanTokenProtocols 校验令牌协议范围并返回规范结果。
//
// 空列表表示跟随订阅快照（继承订阅的全部协议）；非空时必须是 AllProtocols 的子集，
// 同时也要落在订阅快照的协议白名单里 —— 令牌不得超出订阅权益，可在白名单内收窄或恢复。
func normalizeCodingPlanTokenProtocols(sub *UserSubscription, protocols []string) ([]string, error) {
	allowed := DecodeCodingStringList(sub.CodingProtocols)
	if len(protocols) == 0 {
		return allowed, nil
	}
	normalized := codingplan.NormalizeProtocols(protocols)
	if err := codingplan.ValidateProtocols(normalized); err != nil {
		return nil, err
	}
	for _, protocol := range normalized {
		if !slices.Contains(allowed, protocol) {
			return nil, fmt.Errorf("coding protocol %q is not allowed for this subscription", protocol)
		}
	}
	return normalized, nil
}

func validateCodingPlanTokenName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("Coding Plan token name cannot be empty")
	}
	if len([]rune(name)) > CodingPlanTokenNameMaxLength {
		return "", errors.New("Coding Plan token name must be 64 characters or fewer")
	}
	return name, nil
}

func validateCodingPlanTokenExpiry(expiresAt int64, now int64) error {
	if expiresAt < 0 {
		return errors.New("Coding Plan token expiration cannot be negative")
	}
	if expiresAt > 0 && expiresAt <= now {
		return errors.New("Coding Plan token expiration must be in the future")
	}
	return nil
}

// CreateCodingPlanToken 为用户的生效中 Coding Plan 订阅创建专用令牌。
//
// subscriptionId 为 0 时绑定最早到期的生效 Coding 订阅（与预扣顺序一致）。
// 返回的记录不含明文；明文只通过第二个返回值交付一次。
func CreateCodingPlanToken(userId int, subscriptionId int, name string, expiresAt int64, protocols []string) (*CodingPlanToken, string, error) {
	if userId <= 0 {
		return nil, "", errors.New("invalid userId")
	}
	name, err := validateCodingPlanTokenName(name)
	if err != nil {
		return nil, "", err
	}
	now := common.GetTimestamp()
	if err := validateCodingPlanTokenExpiry(expiresAt, now); err != nil {
		return nil, "", err
	}
	plaintext, hash, prefix, err := GenerateCodingPlanTokenKey()
	if err != nil {
		return nil, "", err
	}

	var created *CodingPlanToken
	err = DB.Transaction(func(tx *gorm.DB) error {
		var subs []UserSubscription
		query := lockForUpdate(tx).Where("user_id = ? AND coding_enabled = ?", userId, true)
		if subscriptionId > 0 {
			query = query.Where("id = ?", subscriptionId)
		} else {
			query = query.Where("status = ? AND end_time > ?", "active", now)
		}
		if err := query.Order("end_time asc, id asc").Limit(1).Find(&subs).Error; err != nil {
			return err
		}
		if len(subs) == 0 {
			return errors.New("Coding Plan subscription not found")
		}
		sub := &subs[0]
		if sub.Status != "active" || sub.EndTime <= now {
			return errors.New("Coding Plan subscription is not active")
		}

		if sub.CodingTokenLimit > 0 {
			var count int64
			if err := tx.Model(&CodingPlanToken{}).
				Where("user_subscription_id = ? AND status IN ?", sub.Id, []string{CodingPlanTokenStatusActive, CodingPlanTokenStatusSuspended}).
				Count(&count).Error; err != nil {
				return err
			}
			if count >= int64(sub.CodingTokenLimit) {
				return errors.New("Coding Plan token limit reached")
			}
		}

		grantedProtocols, err := normalizeCodingPlanTokenProtocols(sub, protocols)
		if err != nil {
			return err
		}

		token := &CodingPlanToken{
			UserId:             userId,
			UserSubscriptionId: sub.Id,
			Name:               name,
			TokenHash:          hash,
			TokenPrefix:        prefix,
			Protocols:          EncodeCodingStringList(grantedProtocols),
			Status:             CodingPlanTokenStatusActive,
			ExpiresAt:          expiresAt,
			Version:            1,
			CreatedAt:          now,
			UpdatedAt:          now,
		}
		if err := tx.Create(token).Error; err != nil {
			return err
		}
		created = token
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return created, plaintext, nil
}

// CodingPlanTokenPatch 是 PATCH 令牌时允许改动的字段；nil 表示不改。
type CodingPlanTokenPatch struct {
	Name      *string
	ExpiresAt *int64
	Protocols *[]string
	Status    *string
}

// UpdateCodingPlanToken 修改令牌名称、过期时间、协议范围（不得超出订阅协议白名单）或暂停/恢复。
//
// 令牌不能改绑用户或订阅，也不能把已吊销令牌恢复。
func UpdateCodingPlanToken(userId int, tokenId int, patch CodingPlanTokenPatch) (*CodingPlanToken, error) {
	if userId <= 0 || tokenId <= 0 {
		return nil, ErrCodingPlanTokenInvalidRequest
	}
	now := common.GetTimestamp()

	var updated *CodingPlanToken
	err := DB.Transaction(func(tx *gorm.DB) error {
		var token CodingPlanToken
		if err := tx.Where("id = ? AND user_id = ?", tokenId, userId).First(&token).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCodingPlanTokenNotFound
			}
			return err
		}
		if token.Status == CodingPlanTokenStatusRevoked {
			return errors.New("Coding Plan token has been revoked")
		}

		changes := map[string]any{}
		if patch.Name != nil {
			name, err := validateCodingPlanTokenName(*patch.Name)
			if err != nil {
				return err
			}
			changes["name"] = name
		}
		if patch.ExpiresAt != nil {
			if err := validateCodingPlanTokenExpiry(*patch.ExpiresAt, now); err != nil {
				return err
			}
			changes["expires_at"] = *patch.ExpiresAt
		}
		if patch.Protocols != nil || patch.Status != nil {
			var sub UserSubscription
			if err := tx.Where("id = ?", token.UserSubscriptionId).First(&sub).Error; err != nil {
				return err
			}
			if patch.Protocols != nil {
				protocols, err := normalizeCodingPlanTokenProtocols(&sub, *patch.Protocols)
				if err != nil {
					return err
				}
				changes["protocols"] = EncodeCodingStringList(protocols)
			}
		}
		if patch.Status != nil {
			switch *patch.Status {
			case CodingPlanTokenStatusActive, CodingPlanTokenStatusSuspended:
				changes["status"] = *patch.Status
			default:
				return errors.New("Unsupported Coding Plan token status")
			}
		}
		if len(changes) == 0 {
			updated = &token
			return nil
		}
		changes["version"] = gorm.Expr("version + 1")
		changes["updated_at"] = now
		if err := tx.Model(&CodingPlanToken{}).Where("id = ?", token.Id).Updates(changes).Error; err != nil {
			return err
		}
		var reloaded CodingPlanToken
		if err := tx.First(&reloaded, token.Id).Error; err != nil {
			return err
		}
		updated = &reloaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// RevokeCodingPlanToken 吊销令牌。重复吊销幂等（保留首次吊销时间）。
func RevokeCodingPlanToken(userId int, tokenId int) (*CodingPlanToken, error) {
	if userId <= 0 || tokenId <= 0 {
		return nil, ErrCodingPlanTokenInvalidRequest
	}
	now := common.GetTimestamp()

	var updated *CodingPlanToken
	err := DB.Transaction(func(tx *gorm.DB) error {
		var token CodingPlanToken
		if err := tx.Where("id = ? AND user_id = ?", tokenId, userId).First(&token).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCodingPlanTokenNotFound
			}
			return err
		}
		if token.Status == CodingPlanTokenStatusRevoked {
			updated = &token
			return nil
		}
		if err := tx.Model(&CodingPlanToken{}).Where("id = ?", token.Id).Updates(map[string]any{
			"status":     CodingPlanTokenStatusRevoked,
			"revoked_at": now,
			"version":    gorm.Expr("version + 1"),
			"updated_at": now,
		}).Error; err != nil {
			return err
		}
		var reloaded CodingPlanToken
		if err := tx.First(&reloaded, token.Id).Error; err != nil {
			return err
		}
		updated = &reloaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}
