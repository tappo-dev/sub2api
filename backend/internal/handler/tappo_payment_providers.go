package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"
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

// WaffoWebhook handles Waffo webhook events.
// POST /api/v1/payment/webhook/waffo
func (h *PaymentWebhookHandler) WaffoWebhook(c *gin.Context) {
	h.handleNotify(c, payment.TypeWaffo)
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
	case payment.TypeWaffo:
		var payload struct {
			Result struct {
				MerchantOrderID string `json:"merchantOrderId"`
			} `json:"result"`
		}
		if json.Unmarshal([]byte(rawBody), &payload) == nil {
			outTradeNo = payload.Result.MerchantOrderID
		}
	default:
		return "", false
	}
	return strings.TrimSpace(outTradeNo), true
}

const tappoVerifiedProviderContextKey = "tappo.payment.verified_provider"

// tappoRememberVerifiedProvider 记下验签通过的服务商实例，供成功应答时签名使用。
func tappoRememberVerifiedProvider(c *gin.Context, prov payment.Provider) {
	if _, ok := prov.(payment.TappoWebhookResponder); ok {
		c.Set(tappoVerifiedProviderContextKey, prov)
	}
}

// tappoWriteSignedSuccessResponse 为要求签名应答的服务商（Waffo）写出签名后的成功应答；
// 返回 false 时由上游的默认应答处理。
func tappoWriteSignedSuccessResponse(c *gin.Context) bool {
	value, ok := c.Get(tappoVerifiedProviderContextKey)
	if !ok {
		return false
	}
	responder, ok := value.(payment.TappoWebhookResponder)
	if !ok {
		return false
	}
	body, headers, err := responder.TappoWebhookSuccessResponse()
	if err != nil {
		slog.Error("[Payment Webhook] sign success response failed", "error", err)
		return false
	}
	for k, v := range headers {
		c.Header(k, v)
	}
	c.Data(http.StatusOK, "application/json", []byte(body))
	return true
}
