package service

import "github.com/QuantumNous/new-api/model"

// CredProviderName returns provider of non-nil credentials (helper for controller DTOs).
func CredProviderName(c *model.ResolvedSiteSMSCredentials) string {
	if c == nil {
		return ""
	}
	return c.Provider
}
