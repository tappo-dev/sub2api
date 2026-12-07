package service

import (
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/payment"
)

// tappo: Waffo Pancake 支付服务商在服务层的登记（敏感字段、进行中订单保护字段、允许的服务商），
// 以及订单快照的写入与 webhook 元数据校验。provider 实现见 payment/provider/tappo_waffo_pancake.go。
// 字段名需与前端 frontend/src/components/payment/providerConfig.ts 的 waffo_pancake 配置一致。
func init() {
	providerSensitiveConfigFields[payment.TypeWaffoPancake] = map[string]struct{}{"privatekey": {}}
	providerPendingOrderProtectedConfigFields[payment.TypeWaffoPancake] = map[string]struct{}{
		"merchantid": {}, "privatekey": {}, "storeid": {}, "productid": {}, "currency": {}, "environment": {}, "apibase": {},
	}
	validProviderKeys[payment.TypeWaffoPancake] = true
}

// tappoWaffoPancakeOrderSnapshot 在订单快照里记录店铺（merchant_id）与币种，供 webhook 校验。
func tappoWaffoPancakeOrderSnapshot(snapshot map[string]any, sel *payment.InstanceSelection) {
	if storeID := strings.TrimSpace(sel.Config["storeId"]); storeID != "" {
		snapshot["merchant_id"] = storeID
	}
	snapshot["currency"] = paymentProviderConfigCurrency(payment.TypeWaffoPancake, sel.Config)
}

// tappoValidateWaffoPancakeSnapshot 校验 webhook / 服务商元数据中的店铺与币种和下单快照一致。
func tappoValidateWaffoPancakeSnapshot(snapshot *paymentOrderProviderSnapshot, metadata map[string]string) error {
	if expected := strings.TrimSpace(snapshot.MerchantID); expected != "" {
		actual := strings.TrimSpace(metadata["store_id"])
		if actual == "" {
			return fmt.Errorf("waffo pancake store_id missing")
		}
		if expected != actual {
			return fmt.Errorf("waffo pancake store_id mismatch: expected %s, got %s", expected, actual)
		}
	}
	if expected := strings.TrimSpace(snapshot.Currency); expected != "" {
		actual := strings.ToUpper(strings.TrimSpace(metadata["currency"]))
		if actual == "" {
			return fmt.Errorf("waffo pancake notification missing currency")
		}
		if !strings.EqualFold(expected, actual) {
			return fmt.Errorf("waffo pancake currency mismatch: expected %s, got %s", expected, actual)
		}
	}
	return nil
}
