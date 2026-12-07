package handler

import (
	"encoding/json"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/payment"

	"github.com/gin-gonic/gin"
)

// tappo: 二开支付服务商的 webhook 入口（路由见 server/routes/tappo_payment.go）。

// WaffoPancakeWebhook handles Waffo Pancake webhook events.
// POST /api/v1/payment/webhook/waffo-pancake
func (h *PaymentWebhookHandler) WaffoPancakeWebhook(c *gin.Context) {
	h.handleNotify(c, payment.TypeWaffoPancake)
}

// CreemWebhook handles Creem webhook events.
// POST /api/v1/payment/webhook/creem
func (h *PaymentWebhookHandler) CreemWebhook(c *gin.Context) {
	h.handleNotify(c, payment.TypeCreem)
}

// tappoExtractOutTradeNo 从 webhook 中取出下单时传给服务商的 out_trade_no，让多实例时也能定位到订单所属的
// 服务商实例再验签。ok 为 false 表示不是二开服务商。
func tappoExtractOutTradeNo(rawBody, providerKey string) (outTradeNo string, ok bool) {
	switch providerKey {
	case payment.TypeWaffoPancake:
		var payload struct {
			Data struct {
				OrderMerchantExternalID string `json:"orderMerchantExternalId"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(rawBody), &payload) == nil {
			outTradeNo = payload.Data.OrderMerchantExternalID
		}
	case payment.TypeCreem:
		var payload struct {
			Object struct {
				RequestID string `json:"request_id"`
			} `json:"object"`
		}
		if json.Unmarshal([]byte(rawBody), &payload) == nil {
			outTradeNo = payload.Object.RequestID
		}
	default:
		return "", false
	}
	return strings.TrimSpace(outTradeNo), true
}
