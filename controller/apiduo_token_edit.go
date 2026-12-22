package controller

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// 编辑时区分字段缺省与显式零值，避免局部改名重置额度或权限。
type tokenEditRequest struct {
	tokenRequest
	supplied        map[string]json.RawMessage
	expectedVersion string
}

func (r *tokenEditRequest) UnmarshalJSON(data []byte) error {
	if err := common.Unmarshal(data, &r.tokenRequest); err != nil {
		return err
	}
	if err := common.Unmarshal(data, &r.supplied); err != nil {
		return err
	}
	if raw, ok := r.supplied["expected_version"]; ok {
		if err := common.Unmarshal(raw, &r.expectedVersion); err != nil || r.expectedVersion == "" {
			return common.NewMessage("Invalid parameters")
		}
	}
	return nil
}

func (r *tokenEditRequest) preserveOmitted(token *model.Token, old model.Token) {
	if r.supplied["name"] == nil {
		token.Name = old.Name
	}
	if r.supplied["expired_time"] == nil {
		token.ExpiredTime = old.ExpiredTime
	}
	if r.supplied["remain_quota"] == nil {
		token.RemainQuota = old.RemainQuota
	}
	if r.supplied["unlimited_quota"] == nil {
		token.UnlimitedQuota = old.UnlimitedQuota
	}
	if r.supplied["model_limits_enabled"] == nil {
		token.ModelLimitsEnabled = old.ModelLimitsEnabled
	}
	if r.supplied["model_limits"] == nil {
		token.ModelLimits = old.ModelLimits
	}
	if r.supplied["allow_ips"] == nil {
		token.AllowIps = old.AllowIps
	}
	if r.supplied["group"] == nil {
		token.Group = old.Group
	}
	if r.supplied["cross_group_retry"] == nil {
		token.CrossGroupRetry = old.CrossGroupRetry
	}
	if r.supplied["model_mapping"] == nil {
		token.ModelMapping = old.ModelMapping
	}
	if r.supplied["model_mapping_passthrough"] == nil {
		token.ModelMappingPassthrough = old.ModelMappingPassthrough
	}
}
