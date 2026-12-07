package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/shopspring/decimal"
	pancake "github.com/waffo-com/waffo-pancake-sdk-go"
)

// tappo: Waffo Pancake（Merchant of Record 托管收银台）。
//
// 下单时用固定的一次性商品（productId）创建匿名结账会话，按订单金额覆盖价格（priceSnapshot），
// orderMerchantExternalId 填 sub2api 的 out_trade_no；用户跳转到 Pancake 收银台付款，
// 结果以 order.completed webhook 为准（RSA 签名，按实例配置的环境选择 Waffo 公钥），
// 查单走 GraphQL。SDK v0.3.1 没有商户侧退款接口，Refund 返回不支持。

const (
	waffoPancakeSessionTTLSeconds  = 30 * 60 // 与 sub2api 默认订单超时一致
	waffoPancakeHTTPTimeout        = 15 * time.Second
	waffoPancakeEventOrderComplete = "order.completed"
	waffoPancakeSignatureHeader    = "x-waffo-signature"
	waffoPancakePaymentSucceeded   = "succeeded"
	waffoPancakeOrderCompleted     = "completed"
)

// WaffoPancake implements payment.Provider for Waffo Pancake hosted checkout.
type WaffoPancake struct {
	instanceID string
	config     map[string]string
	client     *pancake.Client

	// webhookPublicKey 非空时覆盖 SDK 内置的 Waffo 公钥，仅供测试使用。
	webhookPublicKey string
}

// NewWaffoPancake validates the instance config and builds a signed API client.
func NewWaffoPancake(instanceID string, config map[string]string) (*WaffoPancake, error) {
	for _, k := range []string{"merchantId", "privateKey", "storeId", "productId"} {
		if strings.TrimSpace(config[k]) == "" {
			return nil, fmt.Errorf("waffo pancake config missing required key: %s", k)
		}
	}
	cfg := cloneStringMap(config)
	for _, k := range []string{"merchantId", "storeId", "productId"} {
		cfg[k] = strings.TrimSpace(cfg[k])
	}

	cfg["currency"] = strings.TrimSpace(cfg["currency"])
	currency, err := payment.WaffoPancakeCurrency(cfg)
	if err != nil {
		return nil, fmt.Errorf("waffo pancake config currency: %w", err)
	}
	cfg["currency"] = currency

	environment, err := normalizeWaffoPancakeEnvironment(cfg["environment"])
	if err != nil {
		return nil, err
	}
	cfg["environment"] = string(environment)

	apiBase, err := normalizeWaffoPancakeAPIBase(cfg["apiBase"])
	if err != nil {
		return nil, err
	}
	cfg["apiBase"] = apiBase

	client, err := pancake.New(pancake.Config{
		MerchantID: cfg["merchantId"],
		PrivateKey: cfg["privateKey"],
		BaseURL:    apiBase,
		HTTPClient: &http.Client{Timeout: waffoPancakeHTTPTimeout},
	})
	if err != nil {
		return nil, fmt.Errorf("waffo pancake config: %w", err)
	}
	return &WaffoPancake{instanceID: instanceID, config: cfg, client: client}, nil
}

func normalizeWaffoPancakeEnvironment(raw string) (pancake.Environment, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(pancake.EnvironmentProd):
		return pancake.EnvironmentProd, nil
	case string(pancake.EnvironmentTest):
		return pancake.EnvironmentTest, nil
	default:
		return "", fmt.Errorf("waffo pancake config environment must be %q or %q", pancake.EnvironmentProd, pancake.EnvironmentTest)
	}
}

func normalizeWaffoPancakeAPIBase(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return pancake.DefaultBaseURL, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", fmt.Errorf("waffo pancake config apiBase must be an http(s) URL")
	}
	return raw, nil
}

func (w *WaffoPancake) Name() string        { return "Waffo Pancake" }
func (w *WaffoPancake) ProviderKey() string { return payment.TypeWaffoPancake }
func (w *WaffoPancake) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{payment.TypeWaffoPancake}
}

// MerchantIdentityMetadata 返回下单时写入订单快照的商户标识，用于 webhook 与快照一致性校验。
func (w *WaffoPancake) MerchantIdentityMetadata() map[string]string {
	if w == nil {
		return nil
	}
	return map[string]string{
		"currency": w.config["currency"],
		"store_id": w.config["storeId"],
	}
}

func (w *WaffoPancake) environment() pancake.Environment {
	return pancake.Environment(w.config["environment"])
}

func (w *WaffoPancake) CreatePayment(ctx context.Context, req payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	amount, err := decimal.NewFromString(strings.TrimSpace(req.Amount))
	if err != nil || amount.LessThanOrEqual(decimal.Zero) {
		return nil, fmt.Errorf("waffo pancake create payment: invalid amount %s", req.Amount)
	}
	orderID := strings.TrimSpace(req.OrderID)
	if orderID == "" {
		return nil, errors.New("waffo pancake create payment: missing order id")
	}
	currency := w.config["currency"]
	ttl := waffoPancakeSessionTTLSeconds
	params := pancake.AnonymousCheckoutParams{
		ProductID: w.config["productId"],
		Currency:  currency,
		PriceSnapshot: &pancake.PriceInfo{
			Amount:      amount.StringFixed(int32(payment.CurrencyMaxFractionDigits(currency))),
			TaxCategory: pancake.TaxCategorySaaS,
		},
		ExpiresInSeconds:        &ttl,
		OrderMerchantExternalID: &orderID,
		Metadata:                map[string]string{"order_id": orderID},
	}
	if returnURL := strings.TrimSpace(req.ReturnURL); returnURL != "" {
		params.SuccessURL = &returnURL
	}

	session, err := w.client.Checkout.Anonymous.Create(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("waffo pancake create payment: %w", err)
	}
	if strings.TrimSpace(session.CheckoutURL) == "" {
		return nil, errors.New("waffo pancake create payment: missing checkout url")
	}
	// TradeNo 留空：Pancake 订单号（ORD_*）在付款完成后才生成，查单按 out_trade_no 进行。
	return &payment.CreatePaymentResponse{
		PayURL:     session.CheckoutURL,
		Currency:   currency,
		ResultType: payment.CreatePaymentResultOrderCreated,
	}, nil
}

// waffoPancakePaymentNode is the subset of the GraphQL Payment type used for order queries.
type waffoPancakePaymentNode struct {
	ID                      string  `json:"id"`
	Status                  string  `json:"status"`
	OrderMerchantExternalID *string `json:"orderMerchantExternalId"`
	OnetimeOrder            *struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Store  *struct {
			ID string `json:"id"`
		} `json:"store"`
	} `json:"onetimeOrder"`
	SnapshotAmountDetails *struct {
		Currency string `json:"currency"`
		Subtotal string `json:"subtotal"`
		Total    string `json:"total"`
	} `json:"snapshotAmountDetails"`
}

const (
	waffoPancakeOrderIDPrefix = "ORD_"

	waffoPancakePaymentsByRefQuery = `query ($ref: String!) {
  payments(filter: { orderMerchantExternalId: { eq: $ref } }) {
    id status orderMerchantExternalId
    onetimeOrder { id status store { id } }
    snapshotAmountDetails { currency subtotal total }
  }
}`
	waffoPancakeOrderPaymentsQuery = `query ($id: ID!) {
  onetimeOrder(id: $id) {
    payments {
      id status orderMerchantExternalId
      onetimeOrder { id status store { id } }
      snapshotAmountDetails { currency subtotal total }
    }
  }
}`
)

// QueryOrder looks up payments by out_trade_no (orderMerchantExternalId). After a webhook the
// order's trade number becomes the Pancake order id (ORD_*), which is queried directly.
func (w *WaffoPancake) QueryOrder(ctx context.Context, tradeNo string) (*payment.QueryOrderResponse, error) {
	ref := strings.TrimSpace(tradeNo)
	if ref == "" {
		return nil, errors.New("waffo pancake query order: missing order reference")
	}
	payments, err := w.queryPayments(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("waffo pancake query order: %w", err)
	}

	result := &payment.QueryOrderResponse{Status: payment.ProviderStatusPending}
	for _, p := range payments {
		if !strings.EqualFold(p.Status, waffoPancakePaymentSucceeded) {
			continue
		}
		result.Status = payment.ProviderStatusPaid
		// 查单结果同样要经过订单快照校验（店铺、币种），与 webhook 元数据保持同样的键。
		result.Metadata = map[string]string{"payment_id": p.ID, "store_id": w.config["storeId"]}
		if p.OnetimeOrder != nil {
			result.TradeNo = p.OnetimeOrder.ID
			if p.OnetimeOrder.Store != nil && strings.TrimSpace(p.OnetimeOrder.Store.ID) != "" {
				result.Metadata["store_id"] = strings.TrimSpace(p.OnetimeOrder.Store.ID)
			}
		}
		if p.SnapshotAmountDetails != nil {
			result.Amount = waffoPancakeAmount(p.SnapshotAmountDetails.Subtotal, p.SnapshotAmountDetails.Total)
			if currency := strings.ToUpper(strings.TrimSpace(p.SnapshotAmountDetails.Currency)); currency != "" {
				result.Metadata["currency"] = currency
			}
		}
		break
	}
	return result, nil
}

func (w *WaffoPancake) queryPayments(ctx context.Context, ref string) ([]waffoPancakePaymentNode, error) {
	if strings.HasPrefix(ref, waffoPancakeOrderIDPrefix) {
		resp, err := pancake.GraphQLQuery[struct {
			OnetimeOrder *struct {
				Payments []waffoPancakePaymentNode `json:"payments"`
			} `json:"onetimeOrder"`
		}](ctx, w.client, pancake.GraphQLParams{Query: waffoPancakeOrderPaymentsQuery, Variables: map[string]any{"id": ref}})
		if err != nil {
			return nil, err
		}
		if len(resp.Errors) > 0 {
			return nil, errors.New(resp.Errors[0].Message)
		}
		if resp.Data.OnetimeOrder == nil {
			return nil, nil
		}
		return resp.Data.OnetimeOrder.Payments, nil
	}
	resp, err := pancake.GraphQLQuery[struct {
		Payments []waffoPancakePaymentNode `json:"payments"`
	}](ctx, w.client, pancake.GraphQLParams{Query: waffoPancakePaymentsByRefQuery, Variables: map[string]any{"ref": ref}})
	if err != nil {
		return nil, err
	}
	if len(resp.Errors) > 0 {
		return nil, errors.New(resp.Errors[0].Message)
	}
	return resp.Data.Payments, nil
}

// VerifyNotification verifies the X-Waffo-Signature header with the Waffo public key of the
// configured environment and maps order.completed to a successful payment notification.
// Other event types, other environments and events without a merchant reference are ignored.
func (w *WaffoPancake) VerifyNotification(_ context.Context, rawBody string, headers map[string]string) (*payment.PaymentNotification, error) {
	signature := strings.TrimSpace(headers[waffoPancakeSignatureHeader])
	if signature == "" {
		return nil, errors.New("waffo pancake webhook missing X-Waffo-Signature header")
	}
	opts := &pancake.VerifyWebhookOptions{Environment: w.environment()}
	if w.webhookPublicKey != "" {
		opts = &pancake.VerifyWebhookOptions{PublicKey: w.webhookPublicKey}
	}
	event, err := pancake.VerifyWebhookTyped[pancake.WebhookEventData](rawBody, signature, opts)
	if err != nil {
		return nil, fmt.Errorf("waffo pancake verify webhook: %w", err)
	}
	if event.StoreID != w.config["storeId"] {
		return nil, fmt.Errorf("waffo pancake webhook store mismatch: got %s", event.StoreID)
	}
	if event.Mode != "" && event.Mode != w.environment() {
		return nil, nil
	}
	if event.EventType != waffoPancakeEventOrderComplete {
		return nil, nil
	}
	if event.Data.OrderMerchantExternalID == nil || strings.TrimSpace(*event.Data.OrderMerchantExternalID) == "" {
		return nil, nil
	}
	if event.Data.PaymentStatus != nil && !strings.EqualFold(*event.Data.PaymentStatus, waffoPancakePaymentSucceeded) {
		return nil, fmt.Errorf("waffo pancake order.completed has payment status %s", *event.Data.PaymentStatus)
	}

	metadata := map[string]string{
		"currency": strings.ToUpper(strings.TrimSpace(event.Data.Currency)),
		"store_id": event.StoreID,
		"mode":     string(event.Mode),
		"event_id": event.ID,
	}
	if event.Data.PaymentID != nil {
		metadata["payment_id"] = *event.Data.PaymentID
	}
	return &payment.PaymentNotification{
		TradeNo:  event.Data.OrderID,
		OrderID:  strings.TrimSpace(*event.Data.OrderMerchantExternalID),
		Amount:   waffoPancakeAmount(event.Data.Amount, derefWaffoPancakeString(event.Data.Subtotal)),
		Status:   payment.NotificationStatusSuccess,
		RawData:  rawBody,
		Metadata: metadata,
	}, nil
}

// Refund is not available: Waffo Pancake SDK v0.3.1 exposes refunds only to buyers.
func (w *WaffoPancake) Refund(context.Context, payment.RefundRequest) (*payment.RefundResponse, error) {
	return nil, errors.New("waffo pancake does not support merchant-initiated refunds; refund in the Waffo Pancake dashboard")
}

// waffoPancakeAmount 返回第一个可解析的金额。Pancake 金额为展示格式字符串（"29.00"、JPY "4500"），
// 均为下单时 priceSnapshot 对应的税前价格；税额单独给出。
func waffoPancakeAmount(candidates ...string) float64 {
	for _, raw := range candidates {
		if raw = strings.TrimSpace(raw); raw == "" {
			continue
		}
		if amount, err := decimal.NewFromString(raw); err == nil {
			return amount.InexactFloat64()
		}
	}
	return 0
}

func derefWaffoPancakeString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
