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
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

// tappo: Waffo 服务商单元测试。伪造 Waffo API 校验商户签名并用"Waffo"私钥签名应答，
// webhook 用"Waffo"私钥签名，成功应答用商户公钥验证。

type tappoWaffoKeys struct {
	merchant, waffo *rsa.PrivateKey
}

func newTappoWaffoKeys(t *testing.T) tappoWaffoKeys {
	t.Helper()
	merchant, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	waffoKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return tappoWaffoKeys{merchant: merchant, waffo: waffoKey}
}

func tappoB64PKCS8(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(der)
}

func tappoB64PKIX(t *testing.T, key *rsa.PublicKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(key)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(der)
}

func tappoRSASign(t *testing.T, key *rsa.PrivateKey, data string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(data))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(sig)
}

func tappoRSAVerify(key *rsa.PublicKey, data, sigB64 string) error {
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(data))
	return rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig)
}

func tappoWaffoConfig(t *testing.T, keys tappoWaffoKeys, apiBase string) map[string]string {
	return map[string]string{
		"apiKey":         "waffo_api_key",
		"privateKey":     tappoB64PKCS8(t, keys.merchant),
		"waffoPublicKey": tappoB64PKIX(t, &keys.waffo.PublicKey),
		"merchantId":     "M_TAPPO",
		"apiBase":        apiBase,
	}
}

// tappoFakeWaffo records requests by path and replies with handlers keyed by path.
type tappoFakeWaffo struct {
	t        *testing.T
	keys     tappoWaffoKeys
	mu       sync.Mutex
	requests map[string][]map[string]any
	reply    map[string]func(req map[string]any) map[string]any
}

func (f *tappoFakeWaffo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	require.Equal(f.t, "waffo_api_key", r.Header.Get("X-API-KEY"))
	require.NoError(f.t, tappoRSAVerify(&f.keys.merchant.PublicKey, string(body), r.Header.Get("X-SIGNATURE")), "merchant request signature")
	var req map[string]any
	require.NoError(f.t, json.Unmarshal(body, &req))
	f.mu.Lock()
	f.requests[r.URL.Path] = append(f.requests[r.URL.Path], req)
	handler := f.reply[r.URL.Path]
	f.mu.Unlock()
	resp := map[string]any{"code": "A0001", "msg": "not found"}
	if handler != nil {
		resp = handler(req)
	}
	raw, _ := json.Marshal(resp)
	w.Header().Set("X-SIGNATURE", tappoRSASign(f.t, f.keys.waffo, string(raw)))
	_, _ = w.Write(raw)
}

func newTappoFakeWaffo(t *testing.T, keys tappoWaffoKeys) (*tappoFakeWaffo, *httptest.Server) {
	fake := &tappoFakeWaffo{t: t, keys: keys, requests: map[string][]map[string]any{}, reply: map[string]func(map[string]any) map[string]any{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return fake, server
}

func TestNewWaffoValidatesConfigAndNormalizesKeys(t *testing.T) {
	t.Parallel()
	keys := newTappoWaffoKeys(t)
	for _, missing := range []string{"apiKey", "privateKey", "waffoPublicKey", "merchantId"} {
		cfg := tappoWaffoConfig(t, keys, "")
		delete(cfg, missing)
		_, err := NewWaffo("1", cfg)
		require.ErrorContains(t, err, missing)
	}
	cfg := tappoWaffoConfig(t, keys, "")
	cfg["privateKey"] = "not-a-key"
	_, err := NewWaffo("1", cfg)
	require.ErrorContains(t, err, "privateKey")

	// PEM 格式（PKCS#1 私钥、PKIX 公钥）会被转换为 SDK 需要的 base64 DER。
	cfg = tappoWaffoConfig(t, keys, "")
	cfg["privateKey"] = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(keys.merchant)}))
	pubDER, _ := x509.MarshalPKIXPublicKey(&keys.waffo.PublicKey)
	cfg["waffoPublicKey"] = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	prov, err := NewWaffo("1", cfg)
	require.NoError(t, err)
	require.Equal(t, tappoB64PKCS8(t, keys.merchant), prov.config["privateKey"])
	require.Equal(t, tappoB64PKIX(t, &keys.waffo.PublicKey), prov.config["waffoPublicKey"])
	require.Equal(t, "USD", prov.config["currency"])

	// 单行输入框粘贴 PEM 会丢失换行；PKCS#1 公钥也接受。
	cfg = tappoWaffoConfig(t, keys, "")
	cfg["waffoPublicKey"] = strings.ReplaceAll(string(pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&keys.waffo.PublicKey)})), "\n", " ")
	prov, err = NewWaffo("1", cfg)
	require.NoError(t, err)
	require.Equal(t, tappoB64PKIX(t, &keys.waffo.PublicKey), prov.config["waffoPublicKey"])
	require.Equal(t, payment.TypeWaffo, prov.ProviderKey())
	require.Equal(t, map[string]string{"currency": "USD", "merchant_id": "M_TAPPO"}, prov.MerchantIdentityMetadata())
}

func TestWaffoCreatePayment(t *testing.T) {
	t.Parallel()
	keys := newTappoWaffoKeys(t)
	fake, server := newTappoFakeWaffo(t, keys)
	fake.reply["/api/v1/order/create"] = func(req map[string]any) map[string]any {
		return map[string]any{"code": "0", "data": map[string]any{
			"paymentRequestId": req["paymentRequestId"], "merchantOrderId": req["merchantOrderId"], "acquiringOrderId": "A2026001",
			"orderStatus": "AUTHORIZATION_REQUIRED", "orderAction": `{"actionType":"WEB","webUrl":"https://cashier.waffo.com/pay/A2026001"}`,
		}}
	}
	prov, err := NewWaffo("1", tappoWaffoConfig(t, keys, server.URL+"/api/v1"))
	require.NoError(t, err)

	resp, err := prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{
		OrderID: "sub2_20261208abcd1234", Amount: "12.3", Subject: "Sub2API 12.30 USD",
		ReturnURL: "https://sub2api.example.com/payment/result?order_id=1",
	})
	require.NoError(t, err)
	require.Equal(t, "A2026001", resp.TradeNo)
	require.Equal(t, "https://cashier.waffo.com/pay/A2026001", resp.PayURL)
	require.Equal(t, "USD", resp.Currency)

	req := fake.requests["/api/v1/order/create"][0]
	require.Equal(t, "sub2_20261208abcd1234", req["paymentRequestId"])
	require.Equal(t, "sub2_20261208abcd1234", req["merchantOrderId"])
	require.Equal(t, "12.30", req["orderAmount"])
	require.Equal(t, "USD", req["orderCurrency"])
	require.Equal(t, "Sub2API 12.30 USD", req["orderDescription"])
	require.Equal(t, "https://sub2api.example.com/api/v1/payment/webhook/waffo", req["notifyUrl"], "derived from the return URL origin")
	require.Equal(t, "https://sub2api.example.com/payment/result?order_id=1", req["successRedirectUrl"])
	require.Equal(t, map[string]any{"merchantId": "M_TAPPO"}, req["merchantInfo"])
	require.Equal(t, "ONE_TIME_PAYMENT", req["paymentInfo"].(map[string]any)["productName"])

	// 配置了回调地址时优先使用配置。
	cfg := tappoWaffoConfig(t, keys, server.URL+"/api/v1")
	cfg["notifyUrl"] = "https://api.example.com/api/v1/payment/webhook/waffo"
	prov, err = NewWaffo("1", cfg)
	require.NoError(t, err)
	_, err = prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{OrderID: "sub2_x", Amount: "5", ReturnURL: "https://other.example.com/r"})
	require.NoError(t, err)
	require.Equal(t, "https://api.example.com/api/v1/payment/webhook/waffo", fake.requests["/api/v1/order/create"][1]["notifyUrl"])

	// 网关拒绝时返回错误码。
	fake.reply["/api/v1/order/create"] = func(map[string]any) map[string]any { return map[string]any{"code": "B0002", "msg": "amount too small"} }
	_, err = prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{OrderID: "sub2_y", Amount: "5", ReturnURL: "https://a.example.com/r"})
	require.ErrorContains(t, err, "B0002")
}

func TestWaffoQueryOrderAndCancel(t *testing.T) {
	t.Parallel()
	keys := newTappoWaffoKeys(t)
	fake, server := newTappoFakeWaffo(t, keys)
	fake.reply["/api/v1/order/inquiry"] = func(req map[string]any) map[string]any {
		switch {
		case req["acquiringOrderId"] == "A_PAID":
			return map[string]any{"code": "0", "data": map[string]any{"acquiringOrderId": "A_PAID", "orderStatus": "PAY_SUCCESS",
				"orderAmount": "12.30", "orderCurrency": "usd", "merchantInfo": map[string]any{"merchantId": "M_TAPPO"}}}
		case req["acquiringOrderId"] == "A_CLOSED":
			return map[string]any{"code": "0", "data": map[string]any{"acquiringOrderId": "A_CLOSED", "orderStatus": "ORDER_CLOSE"}}
		case req["paymentRequestId"] == "sub2_pending":
			return map[string]any{"code": "0", "data": map[string]any{"acquiringOrderId": "A_P", "orderStatus": "PAY_IN_PROGRESS"}}
		default:
			return map[string]any{"code": "A0003", "msg": "order not found"}
		}
	}
	fake.reply["/api/v1/order/cancel"] = func(req map[string]any) map[string]any {
		return map[string]any{"code": "0", "data": map[string]any{"acquiringOrderId": req["acquiringOrderId"], "orderStatus": "ORDER_CLOSE"}}
	}
	prov, err := NewWaffo("1", tappoWaffoConfig(t, keys, server.URL+"/api/v1"))
	require.NoError(t, err)

	paid, err := prov.QueryOrder(context.Background(), "A_PAID")
	require.NoError(t, err)
	require.Equal(t, payment.ProviderStatusPaid, paid.Status)
	require.InDelta(t, 12.30, paid.Amount, 1e-9)
	require.Equal(t, map[string]string{"currency": "USD", "merchant_id": "M_TAPPO", "status": "PAY_SUCCESS"}, paid.Metadata)

	closed, err := prov.QueryOrder(context.Background(), "A_CLOSED")
	require.NoError(t, err)
	require.Equal(t, payment.ProviderStatusFailed, closed.Status)

	// 没有收单单号时按 paymentRequestId（out_trade_no）查。
	pending, err := prov.QueryOrder(context.Background(), "sub2_pending")
	require.NoError(t, err)
	require.Equal(t, payment.ProviderStatusPending, pending.Status)

	_, err = prov.QueryOrder(context.Background(), "A_MISSING")
	require.ErrorContains(t, err, "A0003")

	require.NoError(t, prov.CancelPayment(context.Background(), "A_P"))
	require.Equal(t, "A_P", fake.requests["/api/v1/order/cancel"][0]["acquiringOrderId"])
}

func TestWaffoVerifyNotificationAndSignedResponse(t *testing.T) {
	t.Parallel()
	keys := newTappoWaffoKeys(t)
	prov, err := NewWaffo("1", tappoWaffoConfig(t, keys, ""))
	require.NoError(t, err)
	event := func(eventType, status string) string {
		raw, _ := json.Marshal(map[string]any{"eventType": eventType, "result": map[string]any{
			"paymentRequestId": "sub2_20261208abcd1234", "merchantOrderId": "sub2_20261208abcd1234", "acquiringOrderId": "A2026001",
			"orderStatus": status, "orderAmount": "12.30", "orderCurrency": "USD", "merchantInfo": map[string]any{"merchantId": "M_TAPPO"},
		}})
		return string(raw)
	}
	verify := func(body string, signer *rsa.PrivateKey, header string) (*payment.PaymentNotification, error) {
		return prov.VerifyNotification(context.Background(), body, map[string]string{header: tappoRSASign(t, signer, body)})
	}

	body := event("PAYMENT_NOTIFICATION", "PAY_SUCCESS")
	n, err := verify(body, keys.waffo, "x-signature")
	require.NoError(t, err)
	require.Equal(t, "A2026001", n.TradeNo)
	require.Equal(t, "sub2_20261208abcd1234", n.OrderID)
	require.InDelta(t, 12.30, n.Amount, 1e-9)
	require.Equal(t, payment.NotificationStatusSuccess, n.Status)
	require.Equal(t, "M_TAPPO", n.Metadata["merchant_id"])
	require.Equal(t, "USD", n.Metadata["currency"])

	n, err = verify(body, keys.waffo, "x-waffo-signature")
	require.NoError(t, err)
	require.NotNil(t, n, "README header name is accepted too")

	for _, b := range []string{event("PAYMENT_NOTIFICATION", "ORDER_CLOSE"), event("REFUND_NOTIFICATION", "PAY_SUCCESS")} {
		n, err = verify(b, keys.waffo, "x-signature")
		require.NoError(t, err)
		require.Nil(t, n)
	}

	_, err = verify(body, keys.merchant, "x-signature")
	require.ErrorContains(t, err, "signature mismatch")
	_, err = prov.VerifyNotification(context.Background(), body, map[string]string{})
	require.ErrorContains(t, err, "X-SIGNATURE")

	// 成功应答用商户私钥签名，Waffo 用商户公钥验证。
	respBody, headers, err := prov.TappoWebhookSuccessResponse()
	require.NoError(t, err)
	require.NotEmpty(t, respBody)
	require.NoError(t, tappoRSAVerify(&keys.merchant.PublicKey, respBody, headers["X-SIGNATURE"]))
	var _ payment.TappoWebhookResponder = prov
}

func TestWaffoRefundAndQueryRefund(t *testing.T) {
	t.Parallel()
	keys := newTappoWaffoKeys(t)
	fake, server := newTappoFakeWaffo(t, keys)
	status := "REFUND_IN_PROGRESS"
	fake.reply["/api/v1/order/refund"] = func(req map[string]any) map[string]any {
		return map[string]any{"code": "0", "data": map[string]any{"refundRequestId": req["refundRequestId"], "acquiringOrderId": req["acquiringOrderId"], "refundStatus": status}}
	}
	fake.reply["/api/v1/refund/inquiry"] = func(req map[string]any) map[string]any {
		return map[string]any{"code": "0", "data": map[string]any{"refundRequestId": req["refundRequestId"], "refundStatus": "ORDER_FULLY_REFUNDED"}}
	}
	prov, err := NewWaffo("1", tappoWaffoConfig(t, keys, server.URL+"/api/v1"))
	require.NoError(t, err)

	resp, err := prov.Refund(context.Background(), payment.RefundRequest{TradeNo: "A2026001", OrderID: "sub2_x", Amount: "5.00", Reason: "user request"})
	require.NoError(t, err)
	require.Equal(t, payment.ProviderStatusPending, resp.Status)
	require.Len(t, resp.RefundID, 32)
	req := fake.requests["/api/v1/order/refund"][0]
	require.Equal(t, "A2026001", req["acquiringOrderId"])
	require.Equal(t, "5.00", req["refundAmount"])
	require.Equal(t, "user request", req["refundReason"])
	require.Equal(t, resp.RefundID, req["refundRequestId"])

	// 同一订单同一金额的重试使用同一个退款请求号（Waffo 端幂等）。
	again, err := prov.Refund(context.Background(), payment.RefundRequest{TradeNo: "A2026001", Amount: "5.00"})
	require.NoError(t, err)
	require.Equal(t, resp.RefundID, again.RefundID)

	queried, err := prov.QueryRefund(context.Background(), payment.RefundQueryRequest{RefundID: resp.RefundID})
	require.NoError(t, err)
	require.Equal(t, payment.ProviderStatusSuccess, queried.Status)

	status = "ORDER_REFUND_FAILED"
	failed, err := prov.Refund(context.Background(), payment.RefundRequest{TradeNo: "A2026001", Amount: "1.00"})
	require.Error(t, err)
	require.Equal(t, payment.ProviderStatusFailed, failed.Status)
	require.True(t, strings.Contains(err.Error(), "ORDER_REFUND_FAILED"))
}

func TestCreateProviderBuildsWaffo(t *testing.T) {
	t.Parallel()
	prov, err := CreateProvider(payment.TypeWaffo, "9", tappoWaffoConfig(t, newTappoWaffoKeys(t), ""))
	require.NoError(t, err)
	require.IsType(t, &Waffo{}, prov)
	_, isQuery := prov.(payment.RefundQueryProvider)
	_, isCancel := prov.(payment.CancelableProvider)
	require.True(t, isQuery && isCancel)
}
