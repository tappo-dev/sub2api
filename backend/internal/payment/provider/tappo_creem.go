package provider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
)

// tappo: Creem（Merchant of Record 托管收银台）。
//
// 下单时用固定的一次性商品创建结账会话，custom_price 覆盖为订单金额（最小货币单位），
// request_id 填 sub2api 的 out_trade_no；用户跳转到 Creem 收银台付款，结果以 checkout.completed
// webhook（creem-signature = hex(HMAC-SHA256(原始报文, webhook 密钥))）为准，查单用
// GET /v1/checkouts?checkout_id=。Creem 未公开退款接口，Refund 返回不支持。

const (
	creemProdAPIBase        = "https://api.creem.io"
	creemTestAPIBase        = "https://test-api.creem.io"
	creemHTTPTimeout        = 15 * time.Second
	creemMaxResponseSize    = 1 << 20
	creemSignatureHeader    = "creem-signature"
	creemEventCheckoutDone  = "checkout.completed"
	creemCheckoutCompleted  = "completed"
	creemOrderPaid          = "paid"
	creemOrderTypeRecurring = "recurring"
	creemCheckoutIDPrefix   = "ch_"
	// custom_price 允许范围（最小货币单位，例如美分）。
	creemMinCustomPrice = 100
	creemMaxCustomPrice = 99999999
)

// Creem implements payment.Provider for Creem hosted checkout.
type Creem struct {
	instanceID string
	config     map[string]string
	httpClient *http.Client
}

// NewCreem validates the instance config.
func NewCreem(instanceID string, config map[string]string) (*Creem, error) {
	for _, k := range []string{"apiKey", "webhookSecret", "productId"} {
		if strings.TrimSpace(config[k]) == "" {
			return nil, fmt.Errorf("creem config missing required key: %s", k)
		}
	}
	cfg := cloneStringMap(config)
	cfg["productId"] = strings.TrimSpace(cfg["productId"])

	currency, err := payment.CreemCurrency(cfg)
	if err != nil {
		return nil, fmt.Errorf("creem config currency: %w", err)
	}
	cfg["currency"] = currency

	switch strings.ToLower(strings.TrimSpace(cfg["environment"])) {
	case "", "prod":
		cfg["environment"] = "prod"
	case "test":
		cfg["environment"] = "test"
	default:
		return nil, errors.New(`creem config environment must be "prod" or "test"`)
	}

	apiBase := strings.TrimRight(strings.TrimSpace(cfg["apiBase"]), "/")
	if apiBase == "" {
		apiBase = creemProdAPIBase
		if cfg["environment"] == "test" {
			apiBase = creemTestAPIBase
		}
	}
	parsed, err := url.Parse(apiBase)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return nil, errors.New("creem config apiBase must be an http(s) URL")
	}
	cfg["apiBase"] = apiBase

	return &Creem{instanceID: instanceID, config: cfg, httpClient: &http.Client{Timeout: creemHTTPTimeout}}, nil
}

func (c *Creem) Name() string        { return "Creem" }
func (c *Creem) ProviderKey() string { return payment.TypeCreem }
func (c *Creem) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{payment.TypeCreem}
}

// MerchantIdentityMetadata 返回写入订单快照的商品与币种，用于 webhook / 查单一致性校验。
func (c *Creem) MerchantIdentityMetadata() map[string]string {
	if c == nil {
		return nil
	}
	return map[string]string{"currency": c.config["currency"], "product_id": c.config["productId"]}
}

type creemCheckoutRequest struct {
	ProductID   string            `json:"product_id"`
	RequestID   string            `json:"request_id"`
	Units       int               `json:"units"`
	CustomPrice int64             `json:"custom_price"`
	SuccessURL  string            `json:"success_url,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// creemRef accepts either an ID string or an expanded object with an "id" field.
type creemRef struct{ ID string }

func (r *creemRef) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return nil
	}
	if data[0] == '"' {
		return json.Unmarshal(data, &r.ID)
	}
	var obj struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	r.ID = obj.ID
	return nil
}

type creemOrder struct {
	ID             string `json:"id"`
	Amount         int64  `json:"amount"`
	DiscountAmount int64  `json:"discount_amount"`
	AmountPaid     int64  `json:"amount_paid"`
	Currency       string `json:"currency"`
	Status         string `json:"status"`
	Type           string `json:"type"`
}

type creemCheckout struct {
	ID          string          `json:"id"`
	Status      string          `json:"status"`
	Mode        string          `json:"mode"`
	RequestID   string          `json:"request_id"`
	CheckoutURL string          `json:"checkout_url"`
	Product     creemRef        `json:"product"`
	Order       json.RawMessage `json:"order"`
}

// order returns the embedded order when it is expanded (not just an ID string).
func (ch *creemCheckout) order() *creemOrder {
	raw := bytes.TrimSpace(ch.Order)
	if len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	var o creemOrder
	if json.Unmarshal(raw, &o) != nil {
		return nil
	}
	return &o
}

func (c *Creem) CreatePayment(ctx context.Context, req payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	orderID := strings.TrimSpace(req.OrderID)
	if orderID == "" {
		return nil, errors.New("creem create payment: missing order id")
	}
	currency := c.config["currency"]
	price, err := payment.AmountToMinorUnit(req.Amount, currency)
	if err != nil {
		return nil, fmt.Errorf("creem create payment: %w", err)
	}
	if price < creemMinCustomPrice || price > creemMaxCustomPrice {
		return nil, fmt.Errorf("creem create payment: amount %s %s is outside the range Creem accepts", req.Amount, currency)
	}
	body := creemCheckoutRequest{
		ProductID:   c.config["productId"],
		RequestID:   orderID,
		Units:       1,
		CustomPrice: price,
		SuccessURL:  strings.TrimSpace(req.ReturnURL),
		Metadata:    map[string]string{"order_id": orderID},
	}
	var checkout creemCheckout
	if err := c.doJSON(ctx, http.MethodPost, "/v1/checkouts", body, &checkout); err != nil {
		return nil, fmt.Errorf("creem create payment: %w", err)
	}
	if strings.TrimSpace(checkout.ID) == "" || strings.TrimSpace(checkout.CheckoutURL) == "" {
		return nil, errors.New("creem create payment: missing checkout id or checkout url")
	}
	return &payment.CreatePaymentResponse{
		TradeNo:    checkout.ID,
		PayURL:     checkout.CheckoutURL,
		Currency:   currency,
		ResultType: payment.CreatePaymentResultOrderCreated,
	}, nil
}

// QueryOrder retrieves the checkout created for the order (trade number = checkout id).
func (c *Creem) QueryOrder(ctx context.Context, tradeNo string) (*payment.QueryOrderResponse, error) {
	checkoutID := strings.TrimSpace(tradeNo)
	if !strings.HasPrefix(checkoutID, creemCheckoutIDPrefix) {
		return nil, fmt.Errorf("creem query order: %q is not a checkout id", checkoutID)
	}
	var checkout creemCheckout
	if err := c.doJSON(ctx, http.MethodGet, "/v1/checkouts?checkout_id="+url.QueryEscape(checkoutID), nil, &checkout); err != nil {
		return nil, fmt.Errorf("creem query order: %w", err)
	}
	result := &payment.QueryOrderResponse{TradeNo: checkout.ID, Status: payment.ProviderStatusPending}
	order := checkout.order()
	if strings.EqualFold(checkout.Status, creemCheckoutCompleted) && order != nil && strings.EqualFold(order.Status, creemOrderPaid) {
		result.Status = payment.ProviderStatusPaid
		result.Amount = c.orderAmount(order)
		result.Metadata = c.orderMetadata(&checkout, order)
	}
	return result, nil
}

type creemWebhookEvent struct {
	ID        string        `json:"id"`
	EventType string        `json:"eventType"`
	Object    creemCheckout `json:"object"`
}

// VerifyNotification checks the creem-signature HMAC and maps a paid checkout.completed to a
// successful notification. Other events, unpaid or recurring orders, and checkouts without a
// request id are ignored.
func (c *Creem) VerifyNotification(_ context.Context, rawBody string, headers map[string]string) (*payment.PaymentNotification, error) {
	signature := strings.TrimSpace(headers[creemSignatureHeader])
	if signature == "" {
		return nil, errors.New("creem webhook missing creem-signature header")
	}
	if !verifyCreemSignature(rawBody, signature, c.config["webhookSecret"]) {
		return nil, errors.New("creem webhook signature mismatch")
	}
	var event creemWebhookEvent
	if err := json.Unmarshal([]byte(rawBody), &event); err != nil {
		return nil, fmt.Errorf("creem parse webhook: %w", err)
	}
	if event.EventType != creemEventCheckoutDone {
		return nil, nil
	}
	checkout := &event.Object
	order := checkout.order()
	if strings.TrimSpace(checkout.RequestID) == "" || order == nil ||
		!strings.EqualFold(order.Status, creemOrderPaid) || strings.EqualFold(order.Type, creemOrderTypeRecurring) {
		return nil, nil
	}
	metadata := c.orderMetadata(checkout, order)
	metadata["event_id"] = event.ID
	return &payment.PaymentNotification{
		TradeNo:  checkout.ID,
		OrderID:  strings.TrimSpace(checkout.RequestID),
		Amount:   c.orderAmount(order),
		Status:   payment.NotificationStatusSuccess,
		RawData:  rawBody,
		Metadata: metadata,
	}, nil
}

// Refund is not available: Creem does not document a refund API.
func (c *Creem) Refund(context.Context, payment.RefundRequest) (*payment.RefundResponse, error) {
	return nil, errors.New("creem does not support refunds via API; refund in the Creem dashboard")
}

// orderAmount 是税前、扣除折扣后的金额（major units），对应下单时的 custom_price。
// 买家被收取的税费由 Creem 承担计算（amount_paid 含税），不计入与订单金额的比对。
func (c *Creem) orderAmount(order *creemOrder) float64 {
	currency := strings.ToUpper(strings.TrimSpace(order.Currency))
	if currency == "" {
		currency = c.config["currency"]
	}
	return payment.MinorUnitToAmount(order.Amount-order.DiscountAmount, currency)
}

func (c *Creem) orderMetadata(checkout *creemCheckout, order *creemOrder) map[string]string {
	return map[string]string{
		"currency":   strings.ToUpper(strings.TrimSpace(order.Currency)),
		"product_id": strings.TrimSpace(checkout.Product.ID),
		"order_id":   order.ID,
		"mode":       checkout.Mode,
	}
}

func verifyCreemSignature(rawBody, signature, secret string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(rawBody))
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(strings.ToLower(signature)), []byte(expected))
}

func (c *Creem) doJSON(ctx context.Context, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.config["apiBase"]+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("x-api-key", c.config["apiKey"])
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, creemMaxResponseSize))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		summary := strings.TrimSpace(string(respBody))
		if len(summary) > 300 {
			summary = summary[:300]
		}
		return fmt.Errorf("creem api %s %s: http %d: %s", method, path, resp.StatusCode, summary)
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("creem api %s %s: decode response: %w", method, path, err)
	}
	return nil
}
