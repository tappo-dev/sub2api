//go:build unit

package service

import (
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

// tappo: Waffo Pancake 服务层登记、币种、订单快照与 webhook 元数据校验。

func TestTappoWaffoPancakeRegistration(t *testing.T) {
	require.True(t, validProviderKeys[payment.TypeWaffoPancake])
	require.True(t, isSensitiveProviderConfigField(payment.TypeWaffoPancake, "privateKey"))
	require.False(t, isSensitiveProviderConfigField(payment.TypeWaffoPancake, "merchantId"))

	current := map[string]string{"merchantId": "MER_a", "privateKey": "k", "storeId": "STO_a", "productId": "PROD_a", "currency": "USD"}
	for _, field := range []string{"merchantId", "privateKey", "storeId", "productId", "currency", "environment", "apiBase"} {
		next := map[string]string{}
		for k, v := range current {
			next[k] = v
		}
		next[field] = "changed"
		require.True(t, hasPendingOrderProtectedConfigChange(payment.TypeWaffoPancake, current, next), field)
	}
}

func TestTappoWaffoPancakeCurrencyDefaultsToUSD(t *testing.T) {
	require.Equal(t, "USD", paymentProviderConfigCurrency(payment.TypeWaffoPancake, map[string]string{}))
	require.Equal(t, "USD", paymentProviderConfigCurrency(payment.TypeWaffoPancake, map[string]string{"currency": "  "}))
	require.Equal(t, "EUR", paymentProviderConfigCurrency(payment.TypeWaffoPancake, map[string]string{"currency": "eur"}))
	// 其他服务商的默认币种不受影响。
	require.Equal(t, payment.DefaultPaymentCurrency, paymentProviderConfigCurrency(payment.TypeStripe, map[string]string{}))
}

func TestTappoWaffoPancakeOrderSnapshotAndValidation(t *testing.T) {
	sel := &payment.InstanceSelection{
		InstanceID:  "9",
		ProviderKey: payment.TypeWaffoPancake,
		Config:      map[string]string{"merchantId": "MER_a", "privateKey": "secret", "storeId": "STO_a", "productId": "PROD_a"},
	}
	snapshot := buildPaymentOrderProviderSnapshot(sel, CreateOrderRequest{})
	require.Equal(t, "STO_a", snapshot["merchant_id"])
	require.Equal(t, "USD", snapshot["currency"])
	require.NotContains(t, snapshot, "private_key")

	order := &dbent.PaymentOrder{ProviderSnapshot: snapshot}
	require.NoError(t, validateProviderSnapshotMetadata(order, payment.TypeWaffoPancake, map[string]string{"store_id": "STO_a", "currency": "usd"}))
	require.ErrorContains(t, validateProviderSnapshotMetadata(order, payment.TypeWaffoPancake, map[string]string{"store_id": "STO_b", "currency": "USD"}), "store_id mismatch")
	require.ErrorContains(t, validateProviderSnapshotMetadata(order, payment.TypeWaffoPancake, map[string]string{"store_id": "STO_a", "currency": "EUR"}), "currency mismatch")
	require.ErrorContains(t, validateProviderSnapshotMetadata(order, payment.TypeWaffoPancake, map[string]string{"currency": "USD"}), "store_id missing")
}

func TestTappoCreemRegistrationAndSnapshot(t *testing.T) {
	require.True(t, validProviderKeys[payment.TypeCreem])
	require.True(t, isSensitiveProviderConfigField(payment.TypeCreem, "apiKey"))
	require.True(t, isSensitiveProviderConfigField(payment.TypeCreem, "webhookSecret"))
	require.False(t, isSensitiveProviderConfigField(payment.TypeCreem, "productId"))
	current := map[string]string{"apiKey": "k", "webhookSecret": "s", "productId": "prod_a"}
	for _, field := range []string{"apiKey", "webhookSecret", "productId", "currency", "environment", "apiBase"} {
		next := map[string]string{}
		for k, v := range current {
			next[k] = v
		}
		next[field] = "changed"
		require.True(t, hasPendingOrderProtectedConfigChange(payment.TypeCreem, current, next), field)
	}

	require.Equal(t, "USD", paymentProviderConfigCurrency(payment.TypeCreem, map[string]string{}))
	require.Equal(t, "EUR", paymentProviderConfigCurrency(payment.TypeCreem, map[string]string{"currency": "eur"}))

	sel := &payment.InstanceSelection{InstanceID: "3", ProviderKey: payment.TypeCreem, Config: map[string]string{"apiKey": "k", "webhookSecret": "s", "productId": "prod_a", "currency": "EUR"}}
	snapshot := buildPaymentOrderProviderSnapshot(sel, CreateOrderRequest{})
	require.Equal(t, "prod_a", snapshot["merchant_id"])
	require.Equal(t, "EUR", snapshot["currency"])
	require.NotContains(t, snapshot, "api_key")

	order := &dbent.PaymentOrder{ProviderSnapshot: snapshot}
	require.NoError(t, validateProviderSnapshotMetadata(order, payment.TypeCreem, map[string]string{"product_id": "prod_a", "currency": "eur"}))
	require.ErrorContains(t, validateProviderSnapshotMetadata(order, payment.TypeCreem, map[string]string{"product_id": "prod_b", "currency": "EUR"}), "product_id mismatch")
	require.ErrorContains(t, validateProviderSnapshotMetadata(order, payment.TypeCreem, map[string]string{"product_id": "prod_a", "currency": "USD"}), "currency mismatch")
}

func TestTappoWaffoRegistrationAndSnapshot(t *testing.T) {
	require.True(t, validProviderKeys[payment.TypeWaffo])
	require.True(t, isSensitiveProviderConfigField(payment.TypeWaffo, "apiKey"))
	require.True(t, isSensitiveProviderConfigField(payment.TypeWaffo, "privateKey"))
	require.False(t, isSensitiveProviderConfigField(payment.TypeWaffo, "waffoPublicKey"))
	current := map[string]string{"apiKey": "k", "privateKey": "p", "waffoPublicKey": "w", "merchantId": "M1"}
	for _, field := range []string{"apiKey", "privateKey", "waffoPublicKey", "merchantId", "currency", "environment", "apiBase"} {
		next := map[string]string{}
		for k, v := range current {
			next[k] = v
		}
		next[field] = "changed"
		require.True(t, hasPendingOrderProtectedConfigChange(payment.TypeWaffo, current, next), field)
	}
	require.Equal(t, "USD", paymentProviderConfigCurrency(payment.TypeWaffo, map[string]string{}))

	sel := &payment.InstanceSelection{InstanceID: "4", ProviderKey: payment.TypeWaffo, Config: map[string]string{"merchantId": "M1", "privateKey": "secret"}}
	snapshot := buildPaymentOrderProviderSnapshot(sel, CreateOrderRequest{})
	require.Equal(t, "M1", snapshot["merchant_id"])
	require.Equal(t, "USD", snapshot["currency"])
	order := &dbent.PaymentOrder{ProviderSnapshot: snapshot}
	require.NoError(t, validateProviderSnapshotMetadata(order, payment.TypeWaffo, map[string]string{"merchant_id": "M1", "currency": "USD"}))
	require.ErrorContains(t, validateProviderSnapshotMetadata(order, payment.TypeWaffo, map[string]string{"merchant_id": "M2", "currency": "USD"}), "merchant_id mismatch")
}
