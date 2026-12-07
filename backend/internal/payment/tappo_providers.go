package payment

import "strings"

// tappo: 二开新增的支付服务商（Merchant of Record 托管收银台）。实现见 provider/tappo_*.go，
// 服务层登记见 service/tappo_payment_providers.go。
const (
	TypeWaffoPancake PaymentType = "waffo_pancake"
	TypeCreem        PaymentType = "creem"
	TypeWaffo        PaymentType = "waffo"
)

// tappoProviderDefaultCurrency 是二开服务商在实例未配置币种时使用的默认币种。服务层计算订单金额
// 与服务商下单必须使用同一个默认值，否则会按 CNY 计价却以 USD 收款。
var tappoProviderDefaultCurrency = map[string]string{
	TypeWaffoPancake: "USD",
	TypeCreem:        "USD",
	TypeWaffo:        "USD",
}

// TappoProviderCurrency 返回二开服务商实例的币种（未配置时为该服务商的默认币种）。
// ok 为 false 表示 providerKey 不是二开服务商。
func TappoProviderCurrency(providerKey string, cfg map[string]string) (currency string, ok bool, err error) {
	def, ok := tappoProviderDefaultCurrency[strings.TrimSpace(providerKey)]
	if !ok {
		return "", false, nil
	}
	if strings.TrimSpace(cfg["currency"]) == "" {
		return def, true, nil
	}
	currency, err = NormalizePaymentCurrency(cfg["currency"])
	return currency, true, err
}

// WaffoPancakeCurrency 返回 Waffo Pancake 实例的币种。
func WaffoPancakeCurrency(cfg map[string]string) (string, error) {
	currency, _, err := TappoProviderCurrency(TypeWaffoPancake, cfg)
	return currency, err
}

// CreemCurrency 返回 Creem 实例的币种（须与 Creem 商品的币种一致）。
func CreemCurrency(cfg map[string]string) (string, error) {
	currency, _, err := TappoProviderCurrency(TypeCreem, cfg)
	return currency, err
}

// WaffoCurrency 返回 Waffo 实例的币种。
func WaffoCurrency(cfg map[string]string) (string, error) {
	currency, _, err := TappoProviderCurrency(TypeWaffo, cfg)
	return currency, err
}

// TappoWebhookResponder 由要求对 webhook 成功应答签名的服务商实现（如 Waffo）。
type TappoWebhookResponder interface {
	TappoWebhookSuccessResponse() (body string, headers map[string]string, err error)
}
