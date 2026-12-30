package model

import "github.com/QuantumNous/new-api/common"

func RedactLogSecrets(s string) string {
	return common.RedactSecretsText(s)
}

func RedactLogOtherSecrets(s string) string {
	return common.RedactSecretsJSON(s)
}
