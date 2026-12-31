package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/authz"
)

// site profile scopes: site:read / site:write (minRole=RootUser)
func init() {
	accessTokenStaticResources = append(accessTokenStaticResources, AccessTokenResource{
		Resource: "site",
		LabelKey: "Site matrix",
		group:    AccessTokenGroupSystem,
		minRole:  common.RoleRootUser,
		Actions: []authz.ActionDefinition{
			accessTokenView("View independent site profiles, revisions, preflight reports and site health gaps."),
			accessTokenEdit("Create, edit, preflight, publish, rollback and manage plans of independent sites."),
		},
	})
}
