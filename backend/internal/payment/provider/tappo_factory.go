package provider

import "github.com/Wei-Shaw/sub2api/internal/payment"

// tappo: 二开支付服务商的构造入口，由 CreateProvider 的 default 分支调用。
// ok 为 false 表示不是二开服务商。
func tappoCreateProvider(providerKey, instanceID string, config map[string]string) (prov payment.Provider, ok bool, err error) {
	switch providerKey {
	case payment.TypeWaffoPancake:
		p, err := NewWaffoPancake(instanceID, config)
		if err != nil {
			return nil, true, err
		}
		return p, true, nil
	case payment.TypeCreem:
		p, err := NewCreem(instanceID, config)
		if err != nil {
			return nil, true, err
		}
		return p, true, nil
	case payment.TypeWaffo:
		p, err := NewWaffo(instanceID, config)
		if err != nil {
			return nil, true, err
		}
		return p, true, nil
	default:
		return nil, false, nil
	}
}
