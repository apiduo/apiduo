package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	apilog "github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const (
	TokenAuditEntryKey    = "apiduo_token_audit_entry"
	TokenAuditEnqueuedKey = "apiduo_token_audit_enqueued"
)

func EnqueueAuditIntent(tx *gorm.DB, entry AuditLog) (bool, error) {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return false, nil
	}
	if entry.EventId == "" || entry.CreatedAt <= 0 {
		return false, errors.New("missing audit identity")
	}
	err := enqueueOperationAudit(tx, entry)
	return err == nil, err
}

// 只在提交回执丢失且主库暂时无法复核时保留同一身份的失败候选，禁止绕过主库直写 CH。
var unresolvedTokenAudits sync.Map // event_id -> AuditOutbox

// 同一唯一键的写入必须等待原事务结束。成功意图已提交时禁止用失败候选覆盖它。
func reconcileTokenAudit(ctx context.Context, candidate AuditOutbox) (bool, error) {
	db := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard, SkipDefaultTransaction: true})
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&candidate).Error; err != nil {
		return false, err
	}
	var saved AuditOutbox
	if err := db.Where("event_id = ?", candidate.EventId).Take(&saved).Error; err != nil {
		return false, err
	}
	var event AuditLog
	if err := common.UnmarshalJsonStr(saved.Payload, &event); err != nil || event.EventId != candidate.EventId || event.CreatedAt != candidate.CreatedAt {
		return false, errors.New("invalid token audit receipt")
	}
	tokenAuditFiles.Lock()
	unresolvedTokenAudits.Delete(candidate.EventId)
	if err := os.Remove(tokenAuditPath(candidate.EventId)); err != nil && !os.IsNotExist(err) {
		common.SysError(common.LogText("Failed to remove resolved token audit file (event_id=%q)", candidate.EventId))
	}
	tokenAuditFiles.Unlock()
	return event.Success, nil
}

var tokenAuditFiles sync.Mutex

func tokenAuditDir() string {
	base := common.GetEnvOrDefaultString("LOG_WRITER_SPOOL_DIR", "data/log_spool")
	return filepath.Join(base, "token-audit-pending")
}

func tokenAuditPath(id string) string {
	return filepath.Join(tokenAuditDir(), fmt.Sprintf("%x.json", sha256.Sum256([]byte(id))))
}

// 主库暂时不可用时，使用原有的脱敏审计 JSON。文件名不使用外部传入的标识。
func persistTokenAudit(candidate AuditOutbox) error {
	dir := tokenAuditDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".writing-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(candidate.Payload)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), tokenAuditPath(candidate.EventId)); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func retainTokenAudit(candidate AuditOutbox) {
	tokenAuditFiles.Lock()
	defer tokenAuditFiles.Unlock()
	unresolvedTokenAudits.Store(candidate.EventId, candidate)
	if err := persistTokenAudit(candidate); err != nil {
		common.SysError(common.LogText("Token audit could not be persisted (event_id=%q): %s", candidate.EventId, err.Error()))
	}
}

func restoreTokenAudits() {
	tokenAuditFiles.Lock()
	defer tokenAuditFiles.Unlock()
	files, err := os.ReadDir(tokenAuditDir())
	if err != nil && !os.IsNotExist(err) {
		common.SysError(common.LogText("Token audit directory unavailable: %s", err.Error()))
	}
	for _, file := range files {
		if !file.Type().IsRegular() || filepath.Ext(file.Name()) != ".json" {
			continue
		}
		path := filepath.Join(tokenAuditDir(), file.Name())
		payload, err := os.ReadFile(path)
		var entry AuditLog
		if err != nil || common.Unmarshal(payload, &entry) != nil || entry.EventId == "" || entry.CreatedAt <= 0 || entry.Success || entry.Category != AuditCategorySecurity || tokenAuditPath(entry.EventId) != path {
			common.SysError(common.LogText("Invalid pending token audit retained for review: %q", file.Name()))
			continue
		}
		unresolvedTokenAudits.Store(entry.EventId, AuditOutbox{EventId: entry.EventId, CreatedAt: entry.CreatedAt, Payload: string(payload)})
	}
}

func retryTokenAudits(ctx context.Context) {
	left := auditDeliveryBatch
	unresolvedTokenAudits.Range(func(_, value any) bool {
		_, err := reconcileTokenAudit(ctx, value.(AuditOutbox))
		left--
		return err == nil && left > 0 && ctx.Err() == nil
	})
}

// 回调内失败由中间件记录。提交回执丢失后只允许同一事件身份参与复核。
func commitTokenAudit(c *gin.Context, params AuditFields, mutate func(*gorm.DB, AuditFields) error) error {
	raw, _ := c.Get(TokenAuditEntryKey)
	entry, ok := raw.(AuditLog)
	if !ok || entry.UserId <= 0 || entry.UserId != c.GetInt("id") {
		return common.NewMessage("Operation failed")
	}
	entry.Success, entry.Status = true, http.StatusOK
	entry.Other.Op = &AuditOperation{Action: entry.Action, Params: maps.Clone(params)}
	entry = PrepareAuditLog(c, entry)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	db := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard})
	prepared := false
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := mutate(tx, entry.Other.Op.Params); err != nil {
			return err
		}
		enqueued, err := EnqueueAuditIntent(tx, entry)
		if err != nil || !enqueued {
			return errors.New("failed to persist token audit")
		}
		prepared = true
		return nil
	})
	if err != nil && prepared {
		c.Set(TokenAuditEnqueuedKey, true)
		failure := entry
		failure.Success = false
		failure.Other.Op = &AuditOperation{Action: entry.Action, Params: maps.Clone(params)}
		payload, encodeErr := common.Marshal(failure)
		if encodeErr != nil {
			return common.NewMessage("Operation failed")
		}
		candidate := AuditOutbox{EventId: entry.EventId, CreatedAt: entry.CreatedAt, Payload: string(payload)}
		verify, stop := context.WithTimeout(context.Background(), 2*time.Second)
		committed, checkErr := reconcileTokenAudit(verify, candidate)
		stop()
		if checkErr != nil {
			retainTokenAudit(candidate)
			common.SysError(common.LogText("Token audit awaiting commit reconciliation (request_id=%q event_id=%q)", entry.RequestId, entry.EventId))
		}
		if !committed {
			TriggerAuditDelivery(entry.EventId)
			return common.NewMessage("Operation failed")
		}
		err = nil
	}
	if err != nil {
		var message *common.Message
		if errors.As(err, &message) {
			return message
		}
		common.SysError(common.LogText("Token mutation transaction failed (request_id=%q event_id=%q)", entry.RequestId, entry.EventId))
		return common.NewMessage("Operation failed")
	}
	maps.Copy(params, entry.Other.Op.Params)
	c.Set(TokenAuditEnqueuedKey, true)
	TriggerAuditDelivery(entry.EventId)
	return nil
}

func (token *Token) InsertWithAudit(c *gin.Context, params AuditFields) error {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return token.Insert()
	}
	return commitTokenAudit(c, params, func(tx *gorm.DB, fields AuditFields) error {
		if err := tx.Create(token).Error; err != nil {
			return err
		}
		fields["id"] = token.Id
		return nil
	})
}

// 只绑定可编辑状态和额度计数，不包含密钥、最近访问时间或缓存字段。
func (token Token) EditVersion() string {
	token.Key = ""
	token.AccessedTime = 0
	data, err := common.Marshal(struct {
		Token
		Groups string `json:"groups"`
	}{token, token.AutoGroups})
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func tokenConfigurationChanges(before, after Token) []string {
	fields := []string{}
	for _, field := range []struct {
		name    string
		changed bool
	}{
		{"name", before.Name != after.Name},
		{"expired_time", before.ExpiredTime != after.ExpiredTime},
		{"remain_quota", before.RemainQuota != after.RemainQuota},
		{"unlimited_quota", before.UnlimitedQuota != after.UnlimitedQuota},
		{"model_limits_enabled", before.ModelLimitsEnabled != after.ModelLimitsEnabled},
		{"model_limits", before.ModelLimits != after.ModelLimits},
		{"allow_ips", (before.AllowIps == nil) != (after.AllowIps == nil) || before.AllowIps != nil && after.AllowIps != nil && *before.AllowIps != *after.AllowIps},
		{"allow_user_quota_query", before.AllowUserQuotaQuery != after.AllowUserQuotaQuery},
		{"group", before.Group != after.Group},
		{"cross_group_retry", before.CrossGroupRetry != after.CrossGroupRetry},
		{"auto_groups", before.AutoGroups != after.AutoGroups},
		{"model_mapping", before.ModelMapping != after.ModelMapping},
		{"model_mapping_passthrough", before.ModelMappingPassthrough != after.ModelMappingPassthrough},
	} {
		if field.changed {
			fields = append(fields, field.name)
		}
	}
	return fields
}

// 只写本次修改的字段。组、模型权限、额度各自成组校验，不能把两次编辑拼成未经验证的新权限。
func tokenEditColumns(previous, current, desired Token) ([]string, error) {
	requested := tokenConfigurationChanges(previous, desired)
	concurrent := tokenConfigurationChanges(previous, current)
	for _, set := range [][]string{
		{"group", "cross_group_retry", "auto_groups"},
		{"model_limits_enabled", "model_limits", "model_mapping", "model_mapping_passthrough"},
		{"remain_quota", "unlimited_quota"},
	} {
		overlaps := func(key string) bool { return slices.Contains(set, key) }
		if slices.ContainsFunc(requested, overlaps) && slices.ContainsFunc(concurrent, overlaps) {
			return nil, common.NewMessage("Conflict")
		}
	}
	for _, key := range requested {
		if slices.Contains(concurrent, key) {
			return nil, common.NewMessage("Conflict")
		}
	}
	return requested, nil
}

func (token *Token) UpdateWithAudit(c *gin.Context, params AuditFields, previous Token, statusOnly, enableRequested bool, expected string, maxQuota int) error {
	defer lockTokenMutations([]int{token.Id})()
	var saved Token
	mutate := func(tx *gorm.DB, fields AuditFields) error {
		var current Token
		owner := c.GetInt("id")
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", token.Id, owner).Take(&current).Error; err != nil {
			return err
		}
		if statusOnly && token.Status != common.TokenStatusEnabled && token.Status != common.TokenStatusDisabled {
			return common.NewMessage("Invalid parameters")
		}
		if statusOnly && token.Status == common.TokenStatusEnabled || !statusOnly && enableRequested {
			if (statusOnly || current.Status == common.TokenStatusExpired) && current.ExpiredTime != -1 && current.ExpiredTime <= common.GetTimestamp() {
				return common.NewMessage("Token has expired and cannot be enabled. Please modify the expiration time or set it to never expire")
			}
			if (statusOnly || current.Status == common.TokenStatusExhausted) && !current.UnlimitedQuota && current.RemainQuota+pendingTokenQuota(current.Id) <= 0 {
				return common.NewMessage("Token quota is exhausted and cannot be enabled. Please modify the remaining quota or set it to unlimited")
			}
		}
		columns := []string{"status"}
		if !statusOnly {
			var err error
			columns, err = tokenEditColumns(previous, current, *token)
			if err != nil {
				return err
			}
			unlimited, remaining := current.UnlimitedQuota, current.RemainQuota
			if slices.Contains(columns, "unlimited_quota") {
				unlimited = token.UnlimitedQuota
			}
			if slices.Contains(columns, "remain_quota") {
				remaining = token.RemainQuota
			}
			if current.UnlimitedQuota && !unlimited && pendingTokenQuota(current.Id) != 0 {
				return common.NewMessage("Conflict")
			}
			if !unlimited {
				if remaining < 0 {
					return common.NewMessage("Quota value cannot be negative")
				}
				if remaining > maxQuota {
					return common.NewMessage("Quota value exceeds valid range, maximum is {{max}}", map[string]any{"max": apilog.FormatQuota(maxQuota)})
				}
			}
			// 无版本的旧客户端只能改名；不能推断敏感字段的旧值是一次授权修改。
			if expected != "" {
				if expected != current.EditVersion() {
					return common.NewMessage("Conflict")
				}
			} else if len(columns) > 1 || len(columns) == 1 && columns[0] != "name" {
				return common.NewMessage("Conflict")
			}
		}
		if len(columns) > 0 {
			if err := prepareTokenCacheChange(current, slices.Contains(columns, "remain_quota")); err != nil {
				return err
			}
			if err := tx.Model(&Token{}).Where("id = ? AND user_id = ?", token.Id, owner).Select(columns).Updates(token).Error; err != nil {
				return err
			}
		}
		if err := tx.Where("id = ? AND user_id = ?", token.Id, owner).Take(&saved).Error; err != nil {
			return err
		}
		fields["name"] = saved.Name
		if statusOnly {
			fields["from"], fields["to"] = current.Status, saved.Status
		} else {
			fields["changed_fields"] = tokenConfigurationChanges(current, saved)
		}
		return nil
	}
	var err error
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		err = commitTokenAudit(c, params, mutate)
	} else {
		err = DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error { return mutate(tx, params) })
	}
	if err == nil {
		*token = saved
	}
	return err
}

func (token *Token) DeleteWithAudit(c *gin.Context, params AuditFields) error {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return token.Delete()
	}
	defer lockTokenMutations([]int{token.Id})()
	return token.commitMutation(c, params, token.deleteInDB)
}

func (token *Token) commitMutation(c *gin.Context, params AuditFields, write func(*gorm.DB) error) error {
	return commitTokenAudit(c, params, func(tx *gorm.DB, _ AuditFields) error {
		var current Token
		if err := lockForUpdate(tx).Select("id").Where("id = ? AND user_id = ?", token.Id, c.GetInt("id")).Take(&current).Error; err != nil {
			return err
		}
		return write(tx)
	})
}

func BatchDeleteTokensWithAudit(c *gin.Context, ids []int, userID int, params AuditFields) (int, error) {
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return BatchDeleteTokens(ids, userID)
	}
	defer lockTokenMutations(ids)()
	var count int
	err := commitTokenAudit(c, params, func(tx *gorm.DB, fields AuditFields) error {
		var err error
		count, err = deleteTokenBatch(tx, ids, userID)
		fields["count"] = count
		return err
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

func deleteTokenBatch(tx *gorm.DB, ids []int, userID int) (int, error) {
	var tokens []Token
	if err := lockForUpdate(tx).Where("user_id = ? AND id IN ?", userID, ids).Find(&tokens).Error; err != nil {
		return 0, err
	}
	if err := invalidateTokensCache(tokens); err != nil {
		return 0, common.NewMessage("Operation failed")
	}
	result := tx.Where("user_id = ? AND id IN ?", userID, ids).Delete(&Token{})
	return int(result.RowsAffected), result.Error
}
