//go:build unit

package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// tappo: 二开支付服务商的 webhook 单号提取与签名应答。
func TestTappoExtractOutTradeNoWaffoPancake(t *testing.T) {
	body := `{"id":"evt","eventType":"order.completed","storeId":"STO_x","mode":"prod","data":{"orderId":"ORD_1","orderMerchantExternalId":" sub2_20261207abcd1234 "}}`
	require.Equal(t, "sub2_20261207abcd1234", extractOutTradeNo(body, payment.TypeWaffoPancake))
	require.Empty(t, extractOutTradeNo(`{"data":{"orderId":"ORD_1"}}`, payment.TypeWaffoPancake))
	require.Empty(t, extractOutTradeNo(`not json`, payment.TypeWaffoPancake))
}

func TestTappoExtractOutTradeNoCreem(t *testing.T) {
	body := `{"id":"evt_1","eventType":"checkout.completed","object":{"id":"ch_1","request_id":"sub2_20261208abcd1234","order":{"id":"ord_1"}}}`
	require.Equal(t, "sub2_20261208abcd1234", extractOutTradeNo(body, payment.TypeCreem))
	require.Empty(t, extractOutTradeNo(`{"object":{"id":"ch_1"}}`, payment.TypeCreem))
	// 非二开服务商仍走上游逻辑。
	require.Empty(t, extractOutTradeNo(body, payment.TypeStripe))
}

func TestTappoExtractOutTradeNoWaffo(t *testing.T) {
	body := `{"eventType":"PAYMENT_NOTIFICATION","result":{"acquiringOrderId":"A1","merchantOrderId":"sub2_20261208abcd1234","orderStatus":"PAY_SUCCESS"}}`
	require.Equal(t, "sub2_20261208abcd1234", extractOutTradeNo(body, payment.TypeWaffo))
	require.Empty(t, extractOutTradeNo(`{"eventType":"PAYMENT_NOTIFICATION","result":{}}`, payment.TypeWaffo))
}

type tappoSignedResponder struct {
	payment.Provider
	err error
}

func (r tappoSignedResponder) TappoWebhookSuccessResponse() (string, map[string]string, error) {
	return `{"result":"success"}`, map[string]string{"X-SIGNATURE": "sig=="}, r.err
}

type tappoPlainProvider struct{ payment.Provider }

func (tappoPlainProvider) ProviderKey() string { return payment.TypeStripe }
func (tappoPlainProvider) VerifyNotification(context.Context, string, map[string]string) (*payment.PaymentNotification, error) {
	return nil, nil
}

func TestTappoSignedWebhookSuccessResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	run := func(prov payment.Provider, providerKey string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
		if prov != nil {
			tappoRememberVerifiedProvider(c, prov)
		}
		writeSuccessResponse(c, providerKey)
		return rec
	}

	// 要求签名应答的服务商：写出签名后的 JSON 应答。
	rec := run(tappoSignedResponder{}, payment.TypeWaffo)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, `{"result":"success"}`, rec.Body.String())
	require.Equal(t, "sig==", rec.Header().Get("X-SIGNATURE"))

	// 签名失败或普通服务商：回落到上游默认应答。
	rec = run(tappoSignedResponder{err: errors.New("boom")}, payment.TypeWaffo)
	require.Equal(t, "success", rec.Body.String())
	require.Empty(t, rec.Header().Get("X-SIGNATURE"))
	rec = run(tappoPlainProvider{}, payment.TypeStripe)
	require.Empty(t, rec.Body.String(), "Stripe keeps the upstream empty 200")
	rec = run(nil, payment.TypeWaffo)
	require.Equal(t, "success", rec.Body.String(), "no verified provider (e.g. unknown order instance)")
}
