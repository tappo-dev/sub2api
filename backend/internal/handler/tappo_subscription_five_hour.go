package handler

import (
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// tappo: 订阅 5 小时限额在网关 /v1/usage 响应中的展示。

// tappoAddFiveHourUsage 在 resp["subscription"] 中补充 5 小时窗口字段，已结束的窗口按未开始返回。
func tappoAddFiveHourUsage(resp gin.H, group *service.Group, sub *service.UserSubscription) {
	subscriptionInfo, ok := resp["subscription"].(gin.H)
	if !ok {
		return
	}
	now := time.Now()
	subscriptionInfo["five_hour_usage_usd"] = sub.FiveHourUsageAt(now)
	subscriptionInfo["five_hour_limit_usd"] = group.FiveHourLimitUSD
	subscriptionInfo["five_hour_resets_at"] = sub.FiveHourResetTimeAt(now)
}

// tappoFiveHourRemaining 返回 5 小时窗口剩余额度；分组未配置 5 小时限额时 ok 为 false。
func tappoFiveHourRemaining(group *service.Group, sub *service.UserSubscription) (remaining float64, ok bool) {
	if !group.HasFiveHourLimit() {
		return 0, false
	}
	return *group.FiveHourLimitUSD - sub.FiveHourUsageAt(time.Now()), true
}
