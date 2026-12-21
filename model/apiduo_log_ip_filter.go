package model

import (
	"net"
	"net/netip"
	"slices"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func normalizeLogIP(value string) string {
	if ip := net.ParseIP(value); ip != nil {
		return ip.String()
	}
	return value
}

func (w *logWhere) matchIPs(column string, candidates []string) {
	slices.Sort(candidates)
	candidates = slices.Compact(candidates)
	if len(candidates) == 1 {
		w.eq(column, candidates[0])
	} else if len(candidates) > 1 {
		w.raw(column+" IN ?", candidates)
	}
}

func applyLogIPFilter(tx *gorm.DB, value string) (*gorm.DB, error) {
	const maxBytes, maxValues = 1024, 64
	if len(value) > maxBytes {
		return nil, common.NewMessage("The IP filter cannot exceed {{max}} bytes", map[string]any{"max": maxBytes})
	}
	tokens := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
	if len(tokens) == 0 {
		return tx, nil
	}
	if len(tokens) > maxValues {
		return nil, common.NewMessage("The IP filter accepts at most {{max}} values", map[string]any{"max": maxValues})
	}

	var exact, foldedIPv6, patterns []string
	for _, token := range tokens {
		if strings.ContainsFunc(token, unicode.IsControl) {
			return nil, common.NewMessage("The IP filter cannot contain control characters")
		}
		if ip := net.ParseIP(token); ip != nil {
			exact = append(exact, ip.String())
			if strings.Contains(token, ":") {
				// 历史代理头可能混用大小写，并以压缩或补齐八组的形式写入。
				addr := netip.AddrFrom16([16]byte(ip))
				lower, expanded := strings.ToLower(token), addr.StringExpanded()
				exact = append(exact, token, lower, expanded, strings.ToUpper(expanded))
				foldedIPv6 = append(foldedIPv6, lower, addr.String(), expanded)
			}
			continue
		}
		pattern := strings.ReplaceAll(strings.ToLower(token), "*", "%")
		if !strings.Contains(pattern, "%") {
			pattern += "%"
		}
		if !slices.Contains(patterns, pattern) {
			patterns = append(patterns, pattern)
		}
	}

	var matches logWhere
	matches.matchIPs("logs.ip", exact)
	matches.matchIPs("LOWER(logs.ip)", foldedIPv6)
	for _, pattern := range patterns {
		column := "logs.ip"
		if strings.ContainsAny(pattern, ":abcdef") {
			column = "LOWER(logs.ip)"
		}
		if err := matches.text(column, pattern); err != nil {
			return nil, err
		}
	}
	return tx.Where("("+strings.Join(matches.conditions, " OR ")+")", matches.args...), nil
}
