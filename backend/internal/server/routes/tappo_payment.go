package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"

	"github.com/gin-gonic/gin"
)

// tappo: 二开支付服务商的 webhook 路由（/api/v1/payment/webhook/...）。路径需与前端
// frontend/src/components/payment/providerConfig.ts 的 WEBHOOK_PATHS 一致。
func registerTappoPaymentWebhooks(webhook *gin.RouterGroup, webhookHandler *handler.PaymentWebhookHandler) {
	webhook.POST("/waffo-pancake", webhookHandler.WaffoPancakeWebhook)
	webhook.POST("/creem", webhookHandler.CreemWebhook)
	webhook.POST("/waffo", webhookHandler.WaffoWebhook)
}
