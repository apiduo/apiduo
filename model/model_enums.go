package model

import "sort"

// Enum lists published to agent-facing schema endpoints.
//
// The values themselves live next to their validators (allowedModelCapabilities
// and friends). These helpers only expose them so a schema response and the
// validator cannot disagree: a value an agent reads is a value the writer
// accepts.

func AllowedModelKinds() []string {
	return sortedEnum(allowedModelKinds)
}

func AllowedModelLicenses() []string {
	return sortedEnum(allowedModelLicenses)
}

func AllowedModelCapabilities() []string {
	return sortedEnum(allowedModelCapabilities)
}

func AllowedModelModalities() []string {
	return sortedEnum(allowedModelModalities)
}

func sortedEnum(values map[string]struct{}) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
