package provider

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/shopspring/decimal"
	waffo "github.com/waffo-com/waffo-go"
	waffoconfig "github.com/waffo-com/waffo-go/config"
	waffocore "github.com/waffo-com/waffo-go/core"
	waffonet "github.com/waffo-com/waffo-go/net"
	waffoorder "github.com/waffo-com/waffo-go/types/order"
	wafforefund "github.com/waffo-com/waffo-go/types/refund"
	waffoutils "github.com/waffo-com/waffo-go/utils"
)

// tappo: Waffo（收单网关，官方 SDK waffo-go）。
//
// 下单时 paymentRequestId 与 merchantOrderId 都用 sub2api 的 out_trade_no，按订单金额与实例币种下单，
// 返回收银台跳转地址；支付结果以 PAYMENT_NOTIFICATION webhook 为准（X-SIGNATURE 用 Waffo 公钥验签，
// 成功应答需用商户私钥签名，见 TappoWebhookSuccessResponse），查单 / 关单 / 退款 / 退款查询走 SDK。

const (
	waffoSignatureHeader     = "x-signature"
	waffoAltSignatureHeader  = "x-waffo-signature"
	waffoProductOneTime      = "ONE_TIME_PAYMENT"
	waffoUserTerminalWeb     = "WEB"
	waffoPlaceholderEmailDom = "examples.com"
	waffoMaxRequestIDLength  = 32
	waffoWebhookPath         = "/api/v1/payment/webhook/waffo"
)

// Waffo implements payment.Provider for the Waffo acquiring gateway.
type Waffo struct {
	instanceID string
	config     map[string]string
	client     *waffo.Waffo
}

// NewWaffo validates the instance config and builds the SDK client.
func NewWaffo(instanceID string, config map[string]string) (*Waffo, error) {
	for _, k := range []string{"apiKey", "privateKey", "waffoPublicKey", "merchantId"} {
		if strings.TrimSpace(config[k]) == "" {
			return nil, fmt.Errorf("waffo config missing required key: %s", k)
		}
	}
	cfg := cloneStringMap(config)
	for _, k := range []string{"apiKey", "merchantId", "payMethodType", "notifyUrl"} {
		cfg[k] = strings.TrimSpace(cfg[k])
	}

	privateKey, err := normalizeWaffoPrivateKey(cfg["privateKey"])
	if err != nil {
		return nil, fmt.Errorf("waffo config privateKey: %w", err)
	}
	publicKey, err := normalizeWaffoPublicKey(cfg["waffoPublicKey"])
	if err != nil {
		return nil, fmt.Errorf("waffo config waffoPublicKey: %w", err)
	}
	cfg["privateKey"], cfg["waffoPublicKey"] = privateKey, publicKey

	currency, err := payment.WaffoCurrency(cfg)
	if err != nil {
		return nil, fmt.Errorf("waffo config currency: %w", err)
	}
	cfg["currency"] = currency

	env := waffoconfig.Production
	switch strings.ToLower(strings.TrimSpace(cfg["environment"])) {
	case "", "prod":
		cfg["environment"] = "prod"
	case "test":
		cfg["environment"] = "test"
		env = waffoconfig.Sandbox
	default:
		return nil, errors.New(`waffo config environment must be "prod" or "test"`)
	}

	builder := waffoconfig.NewConfigBuilder().
		APIKey(cfg["apiKey"]).
		PrivateKey(privateKey).
		WaffoPublicKey(publicKey).
		MerchantID(cfg["merchantId"]).
		Environment(env)
	if apiBase := strings.TrimRight(strings.TrimSpace(cfg["apiBase"]), "/"); apiBase != "" {
		parsed, err := url.Parse(apiBase)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			return nil, errors.New("waffo config apiBase must be an http(s) URL")
		}
		cfg["apiBase"] = apiBase
		builder = builder.CustomTransport(&waffoBaseURLTransport{
			from: env.BaseURL(), to: apiBase, next: waffonet.NewDefaultHttpTransport(),
		})
	}
	sdkConfig, err := builder.Build()
	if err != nil {
		return nil, fmt.Errorf("waffo config: %w", err)
	}
	return &Waffo{instanceID: instanceID, config: cfg, client: waffo.New(sdkConfig)}, nil
}

// waffoBaseURLTransport rewrites the SDK's fixed API base URL (used for private deployments and tests).
type waffoBaseURLTransport struct {
	from, to string
	next     waffonet.HttpTransport
}

func (t *waffoBaseURLTransport) Send(ctx context.Context, req *waffonet.HttpRequest) (*waffonet.HttpResponse, error) {
	if strings.HasPrefix(req.URL, t.from) {
		req.URL = t.to + strings.TrimPrefix(req.URL, t.from)
	}
	return t.next.Send(ctx, req)
}

var waffoPEMMarker = regexp.MustCompile(`-----(BEGIN|END) [A-Z0-9 ]+-----`)

// decodeWaffoKeyDER strips PEM markers (also when pasted into a single-line field without line breaks)
// and whitespace, then base64-decodes the key.
func decodeWaffoKeyDER(raw string) ([]byte, error) {
	raw = strings.ReplaceAll(raw, `\n`, " ") // 转义形式的换行（例如从 JSON 复制）
	raw = waffoPEMMarker.ReplaceAllString(raw, "")
	return base64.StdEncoding.DecodeString(strings.Join(strings.Fields(raw), ""))
}

// normalizeWaffoPrivateKey accepts base64 or PEM, PKCS#8 or PKCS#1, and returns base64 PKCS#8 (the SDK format).
func normalizeWaffoPrivateKey(raw string) (string, error) {
	der, err := decodeWaffoKeyDER(raw)
	if err != nil {
		return "", err
	}
	if _, err := x509.ParsePKCS8PrivateKey(der); err != nil {
		key, pkcs1Err := x509.ParsePKCS1PrivateKey(der)
		if pkcs1Err != nil {
			return "", errors.New("not an RSA private key in PKCS#8 or PKCS#1 format")
		}
		if der, err = x509.MarshalPKCS8PrivateKey(key); err != nil {
			return "", err
		}
	}
	out := base64.StdEncoding.EncodeToString(der)
	if err := waffoutils.ValidatePrivateKey(out); err != nil {
		return "", err
	}
	return out, nil
}

// normalizeWaffoPublicKey accepts base64 or PEM, X.509 (PKIX) or PKCS#1, and returns base64 X.509 (the SDK format).
func normalizeWaffoPublicKey(raw string) (string, error) {
	der, err := decodeWaffoKeyDER(raw)
	if err != nil {
		return "", err
	}
	if _, err := x509.ParsePKIXPublicKey(der); err != nil {
		key, pkcs1Err := x509.ParsePKCS1PublicKey(der)
		if pkcs1Err != nil {
			return "", errors.New("not an RSA public key in X.509 or PKCS#1 format")
		}
		if der, err = x509.MarshalPKIXPublicKey(key); err != nil {
			return "", err
		}
	}
	out := base64.StdEncoding.EncodeToString(der)
	if err := waffoutils.ValidatePublicKey(out); err != nil {
		return "", err
	}
	return out, nil
}

func (w *Waffo) Name() string        { return "Waffo" }
func (w *Waffo) ProviderKey() string { return payment.TypeWaffo }
func (w *Waffo) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{payment.TypeWaffo}
}

// MerchantIdentityMetadata 返回写入订单快照的商户号与币种，用于 webhook / 查单 / 退款一致性校验。
func (w *Waffo) MerchantIdentityMetadata() map[string]string {
	if w == nil {
		return nil
	}
	return map[string]string{"currency": w.config["currency"], "merchant_id": w.config["merchantId"]}
}

func (w *Waffo) CreatePayment(ctx context.Context, req payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	orderID := strings.TrimSpace(req.OrderID)
	if orderID == "" || len(orderID) > waffoMaxRequestIDLength {
		return nil, fmt.Errorf("waffo create payment: order id must be 1-%d characters", waffoMaxRequestIDLength)
	}
	amount, err := decimal.NewFromString(strings.TrimSpace(req.Amount))
	if err != nil || amount.LessThanOrEqual(decimal.Zero) {
		return nil, fmt.Errorf("waffo create payment: invalid amount %s", req.Amount)
	}
	notifyURL, err := w.notifyURL(req)
	if err != nil {
		return nil, err
	}
	currency := w.config["currency"]
	description := strings.TrimSpace(req.Subject)
	if description == "" {
		description = "Order " + orderID
	}
	returnURL := strings.TrimSpace(req.ReturnURL)
	params := &waffoorder.CreateOrderParams{
		PaymentRequestID:   orderID,
		MerchantOrderID:    orderID,
		OrderCurrency:      currency,
		OrderAmount:        amount.StringFixed(int32(payment.CurrencyMaxFractionDigits(currency))),
		OrderDescription:   description,
		NotifyURL:          notifyURL,
		SuccessRedirectURL: returnURL,
		FailedRedirectURL:  returnURL,
		CancelRedirectURL:  returnURL,
		MerchantInfo:       &waffoorder.MerchantInfo{MerchantID: w.config["merchantId"]},
		// sub2api 不向服务商传递用户资料；与 new-api 一致使用订单号与占位邮箱。
		UserInfo: &waffoorder.UserInfo{
			UserID:       orderID,
			UserEmail:    orderID + "@" + waffoPlaceholderEmailDom,
			UserTerminal: waffoUserTerminalWeb,
		},
		PaymentInfo: &waffoorder.PaymentInfo{ProductName: waffoProductOneTime, PayMethodType: w.config["payMethodType"]},
		GoodsInfo:   &waffoorder.GoodsInfo{GoodsName: description},
	}
	resp, err := w.client.Order().Create(ctx, params, nil)
	if err != nil {
		return nil, fmt.Errorf("waffo create payment: %w", err)
	}
	if !resp.IsSuccess() || resp.Data == nil {
		return nil, fmt.Errorf("waffo create payment: code %s: %s", resp.Code, resp.Message)
	}
	payURL := resp.Data.FetchRedirectURL()
	if payURL == "" {
		return nil, errors.New("waffo create payment: missing redirect url")
	}
	return &payment.CreatePaymentResponse{
		TradeNo:    resp.Data.AcquiringOrderID,
		PayURL:     payURL,
		Currency:   currency,
		ResultType: payment.CreatePaymentResultOrderCreated,
	}, nil
}

// notifyURL returns the configured webhook URL, or the site origin taken from the return URL.
func (w *Waffo) notifyURL(req payment.CreatePaymentRequest) (string, error) {
	for _, candidate := range []string{req.NotifyURL, w.config["notifyUrl"]} {
		if candidate = strings.TrimSpace(candidate); candidate != "" {
			return candidate, nil
		}
	}
	if parsed, err := url.Parse(strings.TrimSpace(req.ReturnURL)); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		return parsed.Scheme + "://" + parsed.Host + waffoWebhookPath, nil
	}
	return "", errors.New("waffo create payment: notify URL is not configured")
}

// QueryOrder inquires by acquiring order id (the trade number stored at creation) and falls back to
// the payment request id (out_trade_no).
func (w *Waffo) QueryOrder(ctx context.Context, tradeNo string) (*payment.QueryOrderResponse, error) {
	ref := strings.TrimSpace(tradeNo)
	if ref == "" {
		return nil, errors.New("waffo query order: missing order reference")
	}
	resp, err := w.client.Order().Inquiry(ctx, &waffoorder.InquiryOrderParams{AcquiringOrderID: ref}, nil)
	if err == nil && (!resp.IsSuccess() || resp.Data == nil) && len(ref) <= waffoMaxRequestIDLength {
		resp, err = w.client.Order().Inquiry(ctx, &waffoorder.InquiryOrderParams{PaymentRequestID: ref}, nil)
	}
	if err != nil {
		return nil, fmt.Errorf("waffo query order: %w", err)
	}
	if !resp.IsSuccess() || resp.Data == nil {
		return nil, fmt.Errorf("waffo query order: code %s: %s", resp.Code, resp.Message)
	}
	data := resp.Data
	result := &payment.QueryOrderResponse{TradeNo: data.AcquiringOrderID, Status: payment.ProviderStatusPending}
	switch data.OrderStatus {
	case waffocore.OrderStatusPaySuccess:
		result.Status = payment.ProviderStatusPaid
		result.Amount = parseWaffoAmount(data.OrderAmount)
		merchantID := w.config["merchantId"]
		if data.MerchantInfo != nil && strings.TrimSpace(data.MerchantInfo.MerchantID) != "" {
			merchantID = strings.TrimSpace(data.MerchantInfo.MerchantID)
		}
		result.Metadata = map[string]string{
			"currency":    strings.ToUpper(strings.TrimSpace(data.OrderCurrency)),
			"merchant_id": merchantID,
			"status":      data.OrderStatus,
		}
	case waffocore.OrderStatusOrderClose:
		result.Status = payment.ProviderStatusFailed
	}
	return result, nil
}

// CancelPayment closes an unpaid order when sub2api expires or cancels it.
func (w *Waffo) CancelPayment(ctx context.Context, tradeNo string) error {
	ref := strings.TrimSpace(tradeNo)
	if ref == "" {
		return errors.New("waffo cancel payment: missing order reference")
	}
	params := &waffoorder.CancelOrderParams{AcquiringOrderID: ref, MerchantID: w.config["merchantId"]}
	resp, err := w.client.Order().Cancel(ctx, params, nil)
	if err != nil {
		return fmt.Errorf("waffo cancel payment: %w", err)
	}
	if !resp.IsSuccess() {
		return fmt.Errorf("waffo cancel payment: code %s: %s", resp.Code, resp.Message)
	}
	return nil
}

type waffoNotification struct {
	EventType string                               `json:"eventType"`
	Result    *waffocore.PaymentNotificationResult `json:"result"`
}

// VerifyNotification verifies X-SIGNATURE with the Waffo public key and maps PAYMENT_NOTIFICATION with
// PAY_SUCCESS to a successful notification. Other events and statuses are acknowledged and ignored.
func (w *Waffo) VerifyNotification(_ context.Context, rawBody string, headers map[string]string) (*payment.PaymentNotification, error) {
	signature := strings.TrimSpace(headers[waffoSignatureHeader])
	if signature == "" {
		signature = strings.TrimSpace(headers[waffoAltSignatureHeader])
	}
	if signature == "" {
		return nil, errors.New("waffo webhook missing X-SIGNATURE header")
	}
	if !waffoutils.Verify(rawBody, signature, w.config["waffoPublicKey"]) {
		return nil, errors.New("waffo webhook signature mismatch")
	}
	var event waffoNotification
	if err := json.Unmarshal([]byte(rawBody), &event); err != nil {
		return nil, fmt.Errorf("waffo parse webhook: %w", err)
	}
	if event.EventType != waffocore.EventPayment || event.Result == nil {
		return nil, nil
	}
	result := event.Result
	if result.OrderStatus != waffocore.OrderStatusPaySuccess || strings.TrimSpace(result.MerchantOrderID) == "" {
		return nil, nil
	}
	merchantID := w.config["merchantId"]
	if id, ok := result.MerchantInfo["merchantId"].(string); ok && strings.TrimSpace(id) != "" {
		merchantID = strings.TrimSpace(id)
	}
	return &payment.PaymentNotification{
		TradeNo: result.AcquiringOrderID,
		OrderID: strings.TrimSpace(result.MerchantOrderID),
		Amount:  parseWaffoAmount(result.OrderAmount),
		Status:  payment.NotificationStatusSuccess,
		RawData: rawBody,
		Metadata: map[string]string{
			"currency":    strings.ToUpper(strings.TrimSpace(result.OrderCurrency)),
			"merchant_id": merchantID,
			"status":      result.OrderStatus,
		},
	}, nil
}

// TappoWebhookSuccessResponse returns the signed success body Waffo expects in reply to a webhook.
func (w *Waffo) TappoWebhookSuccessResponse() (string, map[string]string, error) {
	body, signature := w.client.Webhook().BuildSuccessResponse()
	if signature == "" {
		return "", nil, errors.New("waffo webhook response signing failed")
	}
	return body, map[string]string{"X-SIGNATURE": signature, "Content-Type": "application/json"}, nil
}

// Refund requests a refund of the paid order. The refund request id is derived from the order and amount,
// so retrying the same refund is idempotent at Waffo.
func (w *Waffo) Refund(ctx context.Context, req payment.RefundRequest) (*payment.RefundResponse, error) {
	acquiringOrderID := strings.TrimSpace(req.TradeNo)
	if acquiringOrderID == "" {
		return nil, errors.New("waffo refund: missing acquiring order id")
	}
	amount, err := decimal.NewFromString(strings.TrimSpace(req.Amount))
	if err != nil || amount.LessThanOrEqual(decimal.Zero) {
		return nil, fmt.Errorf("waffo refund: invalid amount %s", req.Amount)
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "refund"
	}
	refundRequestID := waffoRefundRequestID(acquiringOrderID, req.Amount)
	resp, err := w.client.Order().Refund(ctx, &waffoorder.RefundOrderParams{
		RefundRequestID:       refundRequestID,
		AcquiringOrderID:      acquiringOrderID,
		MerchantRefundOrderID: refundRequestID,
		MerchantID:            w.config["merchantId"],
		RefundAmount:          req.Amount,
		RefundReason:          reason,
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("waffo refund: %w", err)
	}
	if !resp.IsSuccess() || resp.Data == nil {
		return nil, fmt.Errorf("waffo refund: code %s: %s", resp.Code, resp.Message)
	}
	out := &payment.RefundResponse{RefundID: refundRequestID, Status: waffoRefundStatus(resp.Data.RefundStatus)}
	if out.Status == payment.ProviderStatusFailed {
		return out, fmt.Errorf("waffo refund failed: status %s", resp.Data.RefundStatus)
	}
	return out, nil
}

// QueryRefund looks up a refund created by Refund (refund id = refund request id).
func (w *Waffo) QueryRefund(ctx context.Context, req payment.RefundQueryRequest) (*payment.RefundResponse, error) {
	refundID := strings.TrimSpace(req.RefundID)
	if refundID == "" && strings.TrimSpace(req.TradeNo) != "" && strings.TrimSpace(req.Amount) != "" {
		refundID = waffoRefundRequestID(strings.TrimSpace(req.TradeNo), req.Amount)
	}
	if refundID == "" {
		return nil, errors.New("waffo query refund: missing refund id")
	}
	resp, err := w.client.Refund().Inquiry(ctx, &wafforefund.InquiryRefundParams{RefundRequestID: refundID}, nil)
	if err != nil {
		return nil, fmt.Errorf("waffo query refund: %w", err)
	}
	if !resp.IsSuccess() || resp.Data == nil {
		return nil, fmt.Errorf("waffo query refund: code %s: %s", resp.Code, resp.Message)
	}
	return &payment.RefundResponse{RefundID: refundID, Status: waffoRefundStatus(resp.Data.RefundStatus)}, nil
}

func waffoRefundStatus(status string) string {
	switch status {
	case waffocore.RefundStatusFullyRefunded, waffocore.RefundStatusPartiallyRefunded:
		return payment.ProviderStatusSuccess
	case waffocore.RefundStatusFailed:
		return payment.ProviderStatusFailed
	default:
		return payment.ProviderStatusPending
	}
}

func waffoRefundRequestID(acquiringOrderID, amount string) string {
	sum := sha256.Sum256([]byte("refund|" + acquiringOrderID + "|" + strings.TrimSpace(amount)))
	return hex.EncodeToString(sum[:])[:waffoMaxRequestIDLength]
}

func parseWaffoAmount(raw string) float64 {
	amount, err := decimal.NewFromString(strings.TrimSpace(raw))
	if err != nil {
		return 0
	}
	return amount.InexactFloat64()
}
