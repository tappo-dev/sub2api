//go:build unit

package handler

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

// tappo: 二开支付服务商 webhook 的 out_trade_no 提取。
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
