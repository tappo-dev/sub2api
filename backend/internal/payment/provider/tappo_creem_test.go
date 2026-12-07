//go:build unit

package provider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

// tappo: Creem 服务商单元测试（本地伪造 Creem API 与 webhook 签名）。

func tappoCreemConfig(apiBase string) map[string]string {
	return map[string]string{
		"apiKey":        "creem_test_key",
		"webhookSecret": "whsec_test",
		"productId":     "prod_tappo",
		"apiBase":       apiBase,
	}
}

func signTappoCreem(body, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

func tappoCreemEvent(t *testing.T, eventType string, object map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"id": "evt_1", "eventType": eventType, "created_at": 1728734327412, "object": object})
	require.NoError(t, err)
	return string(raw)
}

func tappoCreemPaidCheckout(order map[string]any) map[string]any {
	return map[string]any{
		"id": "ch_1", "object": "checkout", "request_id": "sub2_20261208abcd1234", "status": "completed", "mode": "test",
		"product": map[string]any{"id": "prod_tappo", "object": "product"},
		"order":   order,
	}
}

func TestNewCreemValidatesConfig(t *testing.T) {
	t.Parallel()
	for _, missing := range []string{"apiKey", "webhookSecret", "productId"} {
		cfg := tappoCreemConfig("")
		delete(cfg, missing)
		_, err := NewCreem("1", cfg)
		require.ErrorContains(t, err, missing)
	}
	cfg := tappoCreemConfig("")
	cfg["environment"] = "sandbox"
	_, err := NewCreem("1", cfg)
	require.ErrorContains(t, err, "environment")

	prov, err := NewCreem("1", tappoCreemConfig(""))
	require.NoError(t, err)
	require.Equal(t, "https://api.creem.io", prov.config["apiBase"])
	require.Equal(t, "USD", prov.config["currency"])
	require.Equal(t, payment.TypeCreem, prov.ProviderKey())
	require.Equal(t, map[string]string{"currency": "USD", "product_id": "prod_tappo"}, prov.MerchantIdentityMetadata())

	cfg = tappoCreemConfig("")
	cfg["environment"] = "test"
	prov, err = NewCreem("1", cfg)
	require.NoError(t, err)
	require.Equal(t, "https://test-api.creem.io", prov.config["apiBase"])
}

func TestCreemCreatePayment(t *testing.T) {
	t.Parallel()
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/v1/checkouts", r.URL.Path)
		require.Equal(t, "creem_test_key", r.Header.Get("x-api-key"))
		body, _ := io.ReadAll(r.Body)
		require.NoError(t, json.Unmarshal(body, &got))
		_, _ = w.Write([]byte(`{"id":"ch_1","object":"checkout","status":"pending","mode":"test","product":"prod_tappo","checkout_url":"https://creem.io/checkout/ch_1"}`))
	}))
	defer server.Close()

	prov, err := NewCreem("1", tappoCreemConfig(server.URL))
	require.NoError(t, err)
	resp, err := prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{
		OrderID: "sub2_20261208abcd1234", Amount: "12.34", ReturnURL: "https://sub2api.example.com/payment/result",
	})
	require.NoError(t, err)
	require.Equal(t, "ch_1", resp.TradeNo)
	require.Equal(t, "https://creem.io/checkout/ch_1", resp.PayURL)
	require.Equal(t, "USD", resp.Currency)

	require.Equal(t, "prod_tappo", got["product_id"])
	require.Equal(t, "sub2_20261208abcd1234", got["request_id"])
	require.EqualValues(t, 1, got["units"])
	require.EqualValues(t, 1234, got["custom_price"])
	require.Equal(t, "https://sub2api.example.com/payment/result", got["success_url"])

	// Creem 的 custom_price 下限为 100（1.00）。
	_, err = prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{OrderID: "sub2_x", Amount: "0.99"})
	require.ErrorContains(t, err, "outside the range")
}

func TestCreemCreatePaymentSurfacesAPIError(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"custom_price not allowed"}`))
	}))
	defer server.Close()
	prov, err := NewCreem("1", tappoCreemConfig(server.URL))
	require.NoError(t, err)
	_, err = prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{OrderID: "sub2_x", Amount: "5"})
	require.ErrorContains(t, err, "http 400")
	require.ErrorContains(t, err, "custom_price not allowed")
}

func TestCreemQueryOrder(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/checkouts", r.URL.Path)
		switch r.URL.Query().Get("checkout_id") {
		case "ch_paid":
			_, _ = w.Write([]byte(`{"id":"ch_paid","status":"completed","mode":"test","product":"prod_tappo",
				"order":{"id":"ord_1","amount":1234,"discount_amount":0,"amount_paid":1357,"tax_amount":123,"currency":"USD","status":"paid","type":"onetime"}}`))
		case "ch_pending":
			_, _ = w.Write([]byte(`{"id":"ch_pending","status":"pending","mode":"test","product":"prod_tappo"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	prov, err := NewCreem("1", tappoCreemConfig(server.URL))
	require.NoError(t, err)

	paid, err := prov.QueryOrder(context.Background(), "ch_paid")
	require.NoError(t, err)
	require.Equal(t, payment.ProviderStatusPaid, paid.Status)
	require.Equal(t, "ch_paid", paid.TradeNo)
	require.InDelta(t, 12.34, paid.Amount, 1e-9, "pre-tax amount, matching custom_price")
	require.Equal(t, map[string]string{"currency": "USD", "product_id": "prod_tappo", "order_id": "ord_1", "mode": "test"}, paid.Metadata)

	pending, err := prov.QueryOrder(context.Background(), "ch_pending")
	require.NoError(t, err)
	require.Equal(t, payment.ProviderStatusPending, pending.Status)

	_, err = prov.QueryOrder(context.Background(), "sub2_no_checkout")
	require.ErrorContains(t, err, "not a checkout id")
	_, err = prov.QueryOrder(context.Background(), "ch_missing")
	require.ErrorContains(t, err, "http 404")
}

func TestCreemVerifyNotification(t *testing.T) {
	t.Parallel()
	prov, err := NewCreem("1", tappoCreemConfig(""))
	require.NoError(t, err)
	verify := func(body string) (*payment.PaymentNotification, error) {
		return prov.VerifyNotification(context.Background(), body, map[string]string{"creem-signature": signTappoCreem(body, "whsec_test")})
	}

	paidOrder := map[string]any{"id": "ord_1", "amount": 1234, "sub_total": 1234, "tax_amount": 123, "amount_due": 1357, "amount_paid": 1357, "currency": "usd", "status": "paid", "type": "onetime"}
	body := tappoCreemEvent(t, "checkout.completed", tappoCreemPaidCheckout(paidOrder))
	n, err := verify(body)
	require.NoError(t, err)
	require.NotNil(t, n)
	require.Equal(t, "ch_1", n.TradeNo)
	require.Equal(t, "sub2_20261208abcd1234", n.OrderID)
	require.Equal(t, payment.NotificationStatusSuccess, n.Status)
	require.InDelta(t, 12.34, n.Amount, 1e-9)
	require.Equal(t, "USD", n.Metadata["currency"])
	require.Equal(t, "prod_tappo", n.Metadata["product_id"])
	require.Equal(t, "ord_1", n.Metadata["order_id"])
	require.Equal(t, "evt_1", n.Metadata["event_id"])

	// 折扣会让应付金额低于订单金额，交给金额校验拒绝。
	discounted := map[string]any{"id": "ord_2", "amount": 1234, "discount_amount": 234, "amount_paid": 1000, "currency": "USD", "status": "paid", "type": "onetime"}
	n, err = verify(tappoCreemEvent(t, "checkout.completed", tappoCreemPaidCheckout(discounted)))
	require.NoError(t, err)
	require.InDelta(t, 10.00, n.Amount, 1e-9)

	// 商品可能只返回 ID 字符串。
	stringProduct := tappoCreemPaidCheckout(paidOrder)
	stringProduct["product"] = "prod_tappo"
	n, err = verify(tappoCreemEvent(t, "checkout.completed", stringProduct))
	require.NoError(t, err)
	require.Equal(t, "prod_tappo", n.Metadata["product_id"])

	// 忽略：其他事件、未付款、周期订阅订单、没有 request_id。
	for name, b := range map[string]string{
		"other event": tappoCreemEvent(t, "refund.created", tappoCreemPaidCheckout(paidOrder)),
		"unpaid":      tappoCreemEvent(t, "checkout.completed", tappoCreemPaidCheckout(map[string]any{"id": "ord_3", "status": "pending", "type": "onetime", "amount": 1234, "currency": "USD"})),
		"recurring":   tappoCreemEvent(t, "checkout.completed", tappoCreemPaidCheckout(map[string]any{"id": "ord_4", "status": "paid", "type": "recurring", "amount": 1234, "currency": "USD"})),
		"no request":  tappoCreemEvent(t, "checkout.completed", map[string]any{"id": "ch_2", "status": "completed", "product": "prod_tappo", "order": paidOrder}),
	} {
		n, err := verify(b)
		require.NoError(t, err, name)
		require.Nil(t, n, name)
	}

	// 签名错误、缺少签名头：拒绝。
	_, err = prov.VerifyNotification(context.Background(), body, map[string]string{"creem-signature": signTappoCreem(body, "other")})
	require.ErrorContains(t, err, "signature mismatch")
	_, err = prov.VerifyNotification(context.Background(), body, map[string]string{})
	require.ErrorContains(t, err, "creem-signature")
}

func TestCreemRefundUnsupportedAndFactory(t *testing.T) {
	t.Parallel()
	prov, err := CreateProvider(payment.TypeCreem, "5", tappoCreemConfig(""))
	require.NoError(t, err)
	require.IsType(t, &Creem{}, prov)
	_, err = prov.Refund(context.Background(), payment.RefundRequest{TradeNo: "ch_1", Amount: "1.00"})
	require.ErrorContains(t, err, "refund")

	// 构造失败时返回 nil 接口而不是带类型的 nil。
	prov, err = CreateProvider(payment.TypeCreem, "5", map[string]string{})
	require.Error(t, err)
	require.Nil(t, prov)
	_, err = CreateProvider("unknown", "5", nil)
	require.ErrorContains(t, err, "unknown provider key")
}
