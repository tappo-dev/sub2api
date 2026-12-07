package handler

import (
	"encoding/json"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/payment"

	"github.com/gin-gonic/gin"
)

// tappo: Waffo Pancake 支付 webhook。

// WaffoPancakeWebhook handles Waffo Pancake webhook events.
// POST /api/v1/payment/webhook/waffo-pancake
func (h *PaymentWebhookHandler) WaffoPancakeWebhook(c *gin.Context) {
	h.handleNotify(c, payment.TypeWaffoPancake)
}

// tappoWaffoPancakeOutTradeNo 从 webhook 中取出下单时写入的 orderMerchantExternalId（即 out_trade_no），
// 让多实例时也能定位到订单所属的服务商实例再验签。
func tappoWaffoPancakeOutTradeNo(rawBody string) string {
	var payload struct {
		Data struct {
			OrderMerchantExternalID string `json:"orderMerchantExternalId"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(rawBody), &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.Data.OrderMerchantExternalID)
}
