package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/authz"
)

// 联系与客服资源（APIDUO:contact-support:scope）。
//
// 与公告 scope 同理：单独开 contact 资源而不复用 option:write，避免给运营 Agent
// 长期 PAT 时顺带交出支付配置、OAuth 密钥与价格同步权限。
// minRole 取 Root：联系信息直接出现在官网公开页与控制台顶栏，属于全站对外承诺。
func init() {
	accessTokenStaticResources = append(accessTokenStaticResources, AccessTokenResource{
		Resource: "contact",
		LabelKey: "Contact & support",
		group:    AccessTokenGroupSystem,
		minRole:  common.RoleRootUser,
		Actions: []authz.ActionDefinition{
			accessTokenView("View contact settings, release history and business inquiries."),
			accessTokenEdit("Edit drafts, publish or roll back contact settings, and manage business inquiries."),
		},
	})
}
