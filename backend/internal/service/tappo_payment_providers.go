package service

import (
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/payment"
)

// tappo: 二开支付服务商在服务层的登记（敏感字段、进行中订单保护字段、允许的服务商）、币种、
// 订单快照写入与 webhook / 查单元数据校验。provider 实现见 payment/provider/tappo_*.go。
// 字段名需与前端 frontend/src/components/payment/providerConfig.ts 中对应服务商的配置一致。

type tappoProviderSpec struct {
	// sensitive 管理端 GET 时隐藏、留空更新时保留原值的配置项（小写）。
	sensitive []string
	// protected 存在进行中订单时不允许修改的配置项（小写）。
	protected []string
	// identityConfigKey 写入订单快照 merchant_id 的配置项；identityMetadataKey 为服务商在
	// webhook / 查单元数据中回报同一标识所用的键，两者必须一致。
	identityConfigKey   string
	identityMetadataKey string
}

var tappoPaymentProviders = map[string]tappoProviderSpec{
	payment.TypeWaffoPancake: {
		sensitive:           []string{"privatekey"},
		protected:           []string{"merchantid", "privatekey", "storeid", "productid", "currency", "environment", "apibase"},
		identityConfigKey:   "storeId",
		identityMetadataKey: "store_id",
	},
	payment.TypeCreem: {
		sensitive:           []string{"apikey", "webhooksecret"},
		protected:           []string{"apikey", "webhooksecret", "productid", "currency", "environment", "apibase"},
		identityConfigKey:   "productId",
		identityMetadataKey: "product_id",
	},
	payment.TypeWaffo: {
		sensitive:           []string{"apikey", "privatekey"},
		protected:           []string{"apikey", "privatekey", "waffopublickey", "merchantid", "currency", "environment", "apibase"},
		identityConfigKey:   "merchantId",
		identityMetadataKey: "merchant_id",
	},
}

func init() {
	for key, spec := range tappoPaymentProviders {
		providerSensitiveConfigFields[key] = tappoFieldSet(spec.sensitive)
		providerPendingOrderProtectedConfigFields[key] = tappoFieldSet(spec.protected)
		validProviderKeys[key] = true
	}
}

func tappoFieldSet(fields []string) map[string]struct{} {
	set := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		set[f] = struct{}{}
	}
	return set
}

// tappoProviderConfigCurrency 返回二开服务商实例的币种；ok 为 false 表示不是二开服务商。
func tappoProviderConfigCurrency(providerKey string, cfg map[string]string) (string, bool) {
	currency, ok, err := payment.TappoProviderCurrency(providerKey, cfg)
	if !ok {
		return "", false
	}
	if err != nil {
		return payment.DefaultPaymentCurrency, true
	}
	return currency, true
}

// tappoProviderOrderSnapshot 在订单快照中记录服务商标识（merchant_id）与币种。
func tappoProviderOrderSnapshot(snapshot map[string]any, sel *payment.InstanceSelection) {
	spec, ok := tappoPaymentProviders[strings.TrimSpace(sel.ProviderKey)]
	if !ok {
		return
	}
	if id := strings.TrimSpace(sel.Config[spec.identityConfigKey]); id != "" {
		snapshot["merchant_id"] = id
	}
	snapshot["currency"] = paymentProviderConfigCurrency(sel.ProviderKey, sel.Config)
}

// tappoValidateProviderSnapshot 校验服务商回报的标识与币种和下单快照一致；
// handled 为 false 表示不是二开服务商。
func tappoValidateProviderSnapshot(providerKey string, snapshot *paymentOrderProviderSnapshot, metadata map[string]string) (handled bool, err error) {
	spec, ok := tappoPaymentProviders[strings.TrimSpace(providerKey)]
	if !ok {
		return false, nil
	}
	if expected := strings.TrimSpace(snapshot.MerchantID); expected != "" {
		actual := strings.TrimSpace(metadata[spec.identityMetadataKey])
		if actual == "" {
			return true, fmt.Errorf("%s %s missing", providerKey, spec.identityMetadataKey)
		}
		if expected != actual {
			return true, fmt.Errorf("%s %s mismatch: expected %s, got %s", providerKey, spec.identityMetadataKey, expected, actual)
		}
	}
	if expected := strings.TrimSpace(snapshot.Currency); expected != "" {
		actual := strings.ToUpper(strings.TrimSpace(metadata["currency"]))
		if actual == "" {
			return true, fmt.Errorf("%s notification missing currency", providerKey)
		}
		if !strings.EqualFold(expected, actual) {
			return true, fmt.Errorf("%s currency mismatch: expected %s, got %s", providerKey, expected, actual)
		}
	}
	return true, nil
}
