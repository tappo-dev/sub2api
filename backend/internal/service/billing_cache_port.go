package service

import (
	"time"
)

// SubscriptionCacheData represents cached subscription data
type SubscriptionCacheData struct {
	Status       string
	ExpiresAt    time.Time
	DailyUsage   float64
	WeeklyUsage  float64
	MonthlyUsage float64
	Version      int64

	// tappo: 5 小时窗口用量与起点；起点为 nil 表示窗口未开始
	FiveHourUsage       float64
	FiveHourWindowStart *time.Time
}
