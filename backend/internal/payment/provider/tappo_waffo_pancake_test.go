//go:build unit

package provider

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

// tappo: Waffo Pancake 服务商单元测试。用本地伪造的 Pancake API 校验请求签名与报文，
// webhook 用测试生成的 RSA 密钥签名。

const (
	tappoPancakeMerchantID = "MER_0123456789abcdefghijKL"
	tappoPancakeStoreID    = "STO_0123456789abcdefghijKL"
	tappoPancakeProductID  = "PROD_0123456789abcdefghijKL"
)

type tappoPancakeKeys struct {
	merchant     *rsa.PrivateKey
	merchantPEM  string
	webhook      *rsa.PrivateKey
	webhookPubPE string
}

func newTappoPancakeKeys(t *testing.T) tappoPancakeKeys {
	t.Helper()
	merchant, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	webhook, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pubDER, err := x509.MarshalPKIXPublicKey(&webhook.PublicKey)
	require.NoError(t, err)
	return tappoPancakeKeys{
		merchant:     merchant,
		merchantPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(merchant)})),
		webhook:      webhook,
		webhookPubPE: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})),
	}
}

func tappoPancakeConfig(keys tappoPancakeKeys, apiBase string) map[string]string {
	return map[string]string{
		"merchantId": tappoPancakeMerchantID,
		"privateKey": keys.merchantPEM,
		"storeId":    tappoPancakeStoreID,
		"productId":  tappoPancakeProductID,
		"apiBase":    apiBase,
	}
}

// verifyTappoPancakeRequestSignature checks X-Signature the way Pancake does:
// RSA-SHA256 over METHOD\nPATH\nTIMESTAMP\nbase64(sha256(body)).
func verifyTappoPancakeRequestSignature(t *testing.T, r *http.Request, body []byte, pub *rsa.PublicKey) {
	t.Helper()
	require.Equal(t, tappoPancakeMerchantID, r.Header.Get("X-Merchant-Id"))
	bodyHash := sha256.Sum256(body)
	canonical := r.Method + "\n" + r.URL.Path + "\n" + r.Header.Get("X-Timestamp") + "\n" + base64.StdEncoding.EncodeToString(bodyHash[:])
	digest := sha256.Sum256([]byte(canonical))
	sig, err := base64.StdEncoding.DecodeString(r.Header.Get("X-Signature"))
	require.NoError(t, err)
	require.NoError(t, rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig), "request signature")
}

func signTappoPancakeWebhook(t *testing.T, key *rsa.PrivateKey, payload string, at time.Time) string {
	t.Helper()
	ts := strconv.FormatInt(at.UnixMilli(), 10)
	digest := sha256.Sum256([]byte(ts + "." + payload))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	require.NoError(t, err)
	return "t=" + ts + ",v1=" + base64.StdEncoding.EncodeToString(sig)
}

func tappoPancakeWebhookPayload(t *testing.T, eventType, storeID, mode string, data map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"id": "evt-delivery-1", "timestamp": "2026-12-07T12:00:00Z", "eventType": eventType, "eventId": "evt-1",
		"storeId": storeID, "storeName": "tappo", "mode": mode, "data": data,
	})
	require.NoError(t, err)
	return string(raw)
}

func TestNewWaffoPancakeValidatesConfig(t *testing.T) {
	t.Parallel()
	keys := newTappoPancakeKeys(t)

	for _, missing := range []string{"merchantId", "privateKey", "storeId", "productId"} {
		cfg := tappoPancakeConfig(keys, "")
		delete(cfg, missing)
		_, err := NewWaffoPancake("1", cfg)
		require.ErrorContains(t, err, missing)
	}

	cfg := tappoPancakeConfig(keys, "")
	cfg["environment"] = "staging"
	_, err := NewWaffoPancake("1", cfg)
	require.ErrorContains(t, err, "environment")

	cfg = tappoPancakeConfig(keys, "ftp://example.com")
	_, err = NewWaffoPancake("1", cfg)
	require.ErrorContains(t, err, "apiBase")

	cfg = tappoPancakeConfig(keys, "")
	cfg["privateKey"] = "not a key"
	_, err = NewWaffoPancake("1", cfg)
	require.Error(t, err)

	prov, err := NewWaffoPancake("1", tappoPancakeConfig(keys, ""))
	require.NoError(t, err)
	require.Equal(t, "USD", prov.config["currency"], "currency defaults to USD")
	require.Equal(t, "prod", prov.config["environment"], "environment defaults to prod")
	require.Equal(t, "https://api.waffo.ai", prov.config["apiBase"])
	require.Equal(t, payment.TypeWaffoPancake, prov.ProviderKey())
	require.Equal(t, []payment.PaymentType{payment.TypeWaffoPancake}, prov.SupportedTypes())
	require.Equal(t, map[string]string{"currency": "USD", "store_id": tappoPancakeStoreID}, prov.MerchantIdentityMetadata())
}

func TestWaffoPancakeCreatePaymentSignsRequestAndReturnsCheckoutURL(t *testing.T) {
	t.Parallel()
	keys := newTappoPancakeKeys(t)
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		require.Equal(t, "/v1/actions/checkout/create-session", r.URL.Path)
		verifyTappoPancakeRequestSignature(t, r, body, &keys.merchant.PublicKey)
		require.NoError(t, json.Unmarshal(body, &got))
		_, _ = w.Write([]byte(`{"data":{"sessionId":"cs_1","checkoutUrl":"https://checkout.waffo.ai/cs_1","expiresAt":"2026-12-07T12:30:00Z"}}`))
	}))
	defer server.Close()

	cfg := tappoPancakeConfig(keys, server.URL)
	cfg["currency"] = "eur"
	prov, err := NewWaffoPancake("1", cfg)
	require.NoError(t, err)

	resp, err := prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{
		OrderID: "sub2_20261207abcd1234", Amount: "12.3", ReturnURL: "https://sub2api.example.com/payment/result?order_id=1",
	})
	require.NoError(t, err)
	require.Equal(t, "https://checkout.waffo.ai/cs_1", resp.PayURL)
	require.Equal(t, "EUR", resp.Currency)
	require.Empty(t, resp.TradeNo, "Pancake order id only exists after payment")

	require.Equal(t, tappoPancakeProductID, got["productId"])
	require.Equal(t, "EUR", got["currency"])
	require.Equal(t, map[string]any{"amount": "12.30", "taxCategory": "saas"}, got["priceSnapshot"])
	require.Equal(t, "sub2_20261207abcd1234", got["orderMerchantExternalId"])
	require.Equal(t, "https://sub2api.example.com/payment/result?order_id=1", got["successUrl"])
	require.EqualValues(t, 1800, got["expiresInSeconds"])
}

func TestWaffoPancakeCreatePaymentRejectsInvalidAmount(t *testing.T) {
	t.Parallel()
	prov, err := NewWaffoPancake("1", tappoPancakeConfig(newTappoPancakeKeys(t), ""))
	require.NoError(t, err)
	_, err = prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{OrderID: "sub2_x", Amount: "0"})
	require.ErrorContains(t, err, "invalid amount")
}

func TestWaffoPancakeQueryOrder(t *testing.T) {
	t.Parallel()
	keys := newTappoPancakeKeys(t)
	var queries []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		require.Equal(t, "/v1/graphql", r.URL.Path)
		verifyTappoPancakeRequestSignature(t, r, body, &keys.merchant.PublicKey)
		var q map[string]any
		require.NoError(t, json.Unmarshal(body, &q))
		queries = append(queries, q)
		vars, _ := q["variables"].(map[string]any)
		switch {
		case vars["ref"] == "sub2_paid":
			_, _ = w.Write([]byte(`{"data":{"payments":[
				{"id":"PAY_failed","status":"failed","onetimeOrder":{"id":"ORD_1","status":"pending"}},
				{"id":"PAY_ok","status":"succeeded","onetimeOrder":{"id":"ORD_1","status":"completed","store":{"id":"STO_fromQueryfromQueryAB"}},
				 "snapshotAmountDetails":{"currency":"usd","subtotal":"12.30","total":"13.53"}}]}}`))
		case vars["ref"] == "sub2_pending":
			_, _ = w.Write([]byte(`{"data":{"payments":[]}}`))
		case vars["id"] == "ORD_1":
			_, _ = w.Write([]byte(`{"data":{"onetimeOrder":{"payments":[{"id":"PAY_ok","status":"succeeded","onetimeOrder":{"id":"ORD_1","status":"completed"},"snapshotAmountDetails":{"currency":"USD","subtotal":"12.30","total":"13.53"}}]}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":null,"errors":[{"message":"boom"}]}`))
		}
	}))
	defer server.Close()

	prov, err := NewWaffoPancake("1", tappoPancakeConfig(keys, server.URL))
	require.NoError(t, err)

	paid, err := prov.QueryOrder(context.Background(), "sub2_paid")
	require.NoError(t, err)
	require.Equal(t, payment.ProviderStatusPaid, paid.Status)
	require.Equal(t, "ORD_1", paid.TradeNo)
	require.InDelta(t, 12.30, paid.Amount, 1e-9, "uses the pre-tax subtotal matching the price snapshot")
	require.Equal(t, "USD", paid.Metadata["currency"])
	require.Equal(t, "STO_fromQueryfromQueryAB", paid.Metadata["store_id"], "store reported by Pancake")

	pending, err := prov.QueryOrder(context.Background(), "sub2_pending")
	require.NoError(t, err)
	require.Equal(t, payment.ProviderStatusPending, pending.Status)

	byOrder, err := prov.QueryOrder(context.Background(), "ORD_1")
	require.NoError(t, err)
	require.Equal(t, payment.ProviderStatusPaid, byOrder.Status)
	require.Equal(t, tappoPancakeStoreID, byOrder.Metadata["store_id"], "falls back to the configured store when Pancake omits it")
	require.Contains(t, queries[len(queries)-1]["query"], "onetimeOrder(id: $id)")

	_, err = prov.QueryOrder(context.Background(), "sub2_error")
	require.ErrorContains(t, err, "boom")
}

func TestWaffoPancakeVerifyNotification(t *testing.T) {
	t.Parallel()
	keys := newTappoPancakeKeys(t)
	prov, err := NewWaffoPancake("1", tappoPancakeConfig(keys, ""))
	require.NoError(t, err)
	prov.webhookPublicKey = keys.webhookPubPE
	now := time.Now()
	completed := map[string]any{
		"orderId": "ORD_1", "orderStatus": "completed", "buyerEmail": "buyer@example.com",
		"orderMerchantExternalId": "sub2_20261207abcd1234", "currency": "usd",
		"amount": "12.30", "taxAmount": "1.23", "subtotal": "12.30", "total": "13.53",
		"productName": "Top-up", "paymentId": "PAY_1", "paymentStatus": "succeeded",
	}
	verify := func(payload string) (*payment.PaymentNotification, error) {
		return prov.VerifyNotification(context.Background(), payload, map[string]string{
			"x-waffo-signature": signTappoPancakeWebhook(t, keys.webhook, payload, now),
		})
	}

	payload := tappoPancakeWebhookPayload(t, "order.completed", tappoPancakeStoreID, "prod", completed)
	n, err := verify(payload)
	require.NoError(t, err)
	require.NotNil(t, n)
	require.Equal(t, "ORD_1", n.TradeNo)
	require.Equal(t, "sub2_20261207abcd1234", n.OrderID)
	require.Equal(t, payment.NotificationStatusSuccess, n.Status)
	require.InDelta(t, 12.30, n.Amount, 1e-9)
	require.Equal(t, "USD", n.Metadata["currency"])
	require.Equal(t, tappoPancakeStoreID, n.Metadata["store_id"])
	require.Equal(t, "PAY_1", n.Metadata["payment_id"])
	require.Equal(t, payload, n.RawData)

	// 其他店铺的事件：拒绝。
	_, err = verify(tappoPancakeWebhookPayload(t, "order.completed", "STO_otherotherotherotherAB", "prod", completed))
	require.ErrorContains(t, err, "store mismatch")

	// 与实例环境不同的事件、非 order.completed 事件、没有商户单号的事件：忽略（返回 nil 让网关回 200）。
	n, err = verify(tappoPancakeWebhookPayload(t, "order.completed", tappoPancakeStoreID, "test", completed))
	require.NoError(t, err)
	require.Nil(t, n)
	n, err = verify(tappoPancakeWebhookPayload(t, "refund.succeeded", tappoPancakeStoreID, "prod", completed))
	require.NoError(t, err)
	require.Nil(t, n)
	noRef := map[string]any{"orderId": "ORD_2", "currency": "USD", "amount": "1.00", "taxAmount": "0"}
	n, err = verify(tappoPancakeWebhookPayload(t, "order.completed", tappoPancakeStoreID, "prod", noRef))
	require.NoError(t, err)
	require.Nil(t, n)

	// 签名错误、缺少签名头、过期时间戳：拒绝。
	_, err = prov.VerifyNotification(context.Background(), payload, map[string]string{
		"x-waffo-signature": signTappoPancakeWebhook(t, keys.merchant, payload, now),
	})
	require.Error(t, err)
	_, err = prov.VerifyNotification(context.Background(), payload, map[string]string{})
	require.ErrorContains(t, err, "X-Waffo-Signature")
	_, err = prov.VerifyNotification(context.Background(), payload, map[string]string{
		"x-waffo-signature": signTappoPancakeWebhook(t, keys.webhook, payload, now.Add(-10*time.Minute)),
	})
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "tolerance"), err.Error())
}

func TestWaffoPancakeTestEnvironmentAcceptsOnlyTestEvents(t *testing.T) {
	t.Parallel()
	keys := newTappoPancakeKeys(t)
	cfg := tappoPancakeConfig(keys, "")
	cfg["environment"] = "TEST"
	prov, err := NewWaffoPancake("1", cfg)
	require.NoError(t, err)
	prov.webhookPublicKey = keys.webhookPubPE
	data := map[string]any{"orderId": "ORD_1", "orderMerchantExternalId": "sub2_x", "currency": "USD", "amount": "5.00", "taxAmount": "0"}

	payload := tappoPancakeWebhookPayload(t, "order.completed", tappoPancakeStoreID, "prod", data)
	n, err := prov.VerifyNotification(context.Background(), payload, map[string]string{"x-waffo-signature": signTappoPancakeWebhook(t, keys.webhook, payload, time.Now())})
	require.NoError(t, err)
	require.Nil(t, n, "a test-mode instance ignores prod events")

	payload = tappoPancakeWebhookPayload(t, "order.completed", tappoPancakeStoreID, "test", data)
	n, err = prov.VerifyNotification(context.Background(), payload, map[string]string{"x-waffo-signature": signTappoPancakeWebhook(t, keys.webhook, payload, time.Now())})
	require.NoError(t, err)
	require.NotNil(t, n)
}

func TestWaffoPancakeRefundUnsupported(t *testing.T) {
	t.Parallel()
	prov, err := NewWaffoPancake("1", tappoPancakeConfig(newTappoPancakeKeys(t), ""))
	require.NoError(t, err)
	_, err = prov.Refund(context.Background(), payment.RefundRequest{TradeNo: "ORD_1", Amount: "1.00"})
	require.ErrorContains(t, err, "refund")
}

func TestCreateProviderBuildsWaffoPancake(t *testing.T) {
	t.Parallel()
	prov, err := CreateProvider(payment.TypeWaffoPancake, "7", tappoPancakeConfig(newTappoPancakeKeys(t), ""))
	require.NoError(t, err)
	require.IsType(t, &WaffoPancake{}, prov)
}
