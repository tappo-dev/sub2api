//go:build unit

package handler

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

// tappo: Waffo Pancake webhook 的 out_trade_no 提取。
func TestTappoExtractOutTradeNoWaffoPancake(t *testing.T) {
	body := `{"id":"evt","eventType":"order.completed","storeId":"STO_x","mode":"prod","data":{"orderId":"ORD_1","orderMerchantExternalId":" sub2_20261207abcd1234 "}}`
	require.Equal(t, "sub2_20261207abcd1234", extractOutTradeNo(body, payment.TypeWaffoPancake))
	require.Empty(t, extractOutTradeNo(`{"data":{"orderId":"ORD_1"}}`, payment.TypeWaffoPancake))
	require.Empty(t, extractOutTradeNo(`not json`, payment.TypeWaffoPancake))
}
