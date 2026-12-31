package controller

import (
	"strings"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
)

func epayPaidMoneyDecimal(raw string) (decimal.Decimal, error) {
	return decimal.NewFromString(strings.TrimSpace(raw))
}

func rechargeEpayFromCallback(verifyInfo *epay.VerifyRes, callerIP string) (bool, error) {
	paid, err := epayPaidMoneyDecimal(verifyInfo.Money)
	if err != nil {
		return false, err
	}
	return model.RechargeEpay(verifyInfo.ServiceTradeNo, verifyInfo.Type, callerIP, paid)
}
