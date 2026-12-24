package controller

import (
	"sort"

	"github.com/gin-gonic/gin"
)

// tokenModelMapping returns the alias -> target table configured on the calling
// token, if any.
func tokenModelMapping(c *gin.Context) map[string]string {
	if c == nil {
		return nil
	}
	raw, ok := c.Get("token_model_mapping")
	if !ok {
		return nil
	}
	mapping, _ := raw.(map[string]string)
	return mapping
}

// tokenModelMappingStrict reports whether the token rejects unmapped model
// names: a mapping is configured and passthrough is off.
func tokenModelMappingStrict(c *gin.Context) bool {
	return len(tokenModelMapping(c)) > 0 && !c.GetBool("token_model_mapping_passthrough")
}

// projectTokenModelNames projects a visible catalog name list to the names the
// calling token can actually use. Without a mapping the list is unchanged.
// Strict mapping keeps only aliases whose target is visible; passthrough puts
// the aliases first and then the remaining catalog names, deduplicated. The
// returned aliasTarget maps each emitted alias to its target so callers can
// inherit per-model attributes (owner, capabilities) from the target.
func projectTokenModelNames(c *gin.Context, names []string) (projected []string, aliasTarget map[string]string) {
	mapping := tokenModelMapping(c)
	if len(mapping) == 0 {
		return names, nil
	}
	available := make(map[string]bool, len(names))
	for _, name := range names {
		available[name] = true
	}
	aliases := make([]string, 0, len(mapping))
	aliasTarget = make(map[string]string, len(mapping))
	for alias, target := range mapping {
		// 目标不在本组或白名单里时不露出别名：列出来也用不了
		if target != "" && available[target] {
			aliases = append(aliases, alias)
			aliasTarget[alias] = target
		}
	}
	sort.Strings(aliases)
	if !c.GetBool("token_model_mapping_passthrough") {
		return aliases, aliasTarget
	}
	merged := append([]string{}, aliases...)
	for _, name := range names {
		if _, isAlias := mapping[name]; !isAlias {
			merged = append(merged, name)
		}
	}
	return merged, aliasTarget
}
