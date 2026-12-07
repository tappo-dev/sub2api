package payment

import "strings"

// tappo: Waffo Pancake（Merchant of Record 托管收银台），实现见 provider/tappo_waffo_pancake.go。
const TypeWaffoPancake PaymentType = "waffo_pancake"

// WaffoPancakeDefaultCurrency 是实例未配置币种时的默认币种。服务层计算订单金额与
// 服务商下单必须使用同一个默认值，否则会按 CNY 计价却以 USD 收款。
const WaffoPancakeDefaultCurrency = "USD"

// WaffoPancakeCurrency 返回实例配置的币种，未配置时为 WaffoPancakeDefaultCurrency。
func WaffoPancakeCurrency(cfg map[string]string) (string, error) {
	if strings.TrimSpace(cfg["currency"]) == "" {
		return WaffoPancakeDefaultCurrency, nil
	}
	return NormalizePaymentCurrency(cfg["currency"])
}
