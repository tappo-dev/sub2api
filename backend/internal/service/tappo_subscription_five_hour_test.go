//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

// tappo: 订阅 5 小时滚动窗口限额的单元测试。

func tappoFiveHourGroup(limit float64) *Group {
	return &Group{ID: 20, SubscriptionType: SubscriptionTypeSubscription, FiveHourLimitUSD: &limit}
}

// tappoActivatedSub 返回日/周/月窗口均已激活的订阅，避免窗口维护分支干扰 5 小时判断。
func tappoActivatedSub(now time.Time, fiveHourStart *time.Time, fiveHourUsage float64) *UserSubscription {
	day := now.Add(-time.Hour)
	return &UserSubscription{
		ID:                  1,
		UserID:              10,
		GroupID:             20,
		Status:              SubscriptionStatusActive,
		StartsAt:            now.AddDate(0, 0, -1),
		ExpiresAt:           now.AddDate(0, 0, 30),
		DailyWindowStart:    &day,
		WeeklyWindowStart:   &day,
		MonthlyWindowStart:  &day,
		FiveHourWindowStart: fiveHourStart,
		FiveHourUsageUSD:    fiveHourUsage,
	}
}

func tappoTimePtr(t time.Time) *time.Time { return &t }

func requireFiveHourResetsAt(t *testing.T, err error, want time.Time) {
	t.Helper()
	require.ErrorIs(t, err, ErrFiveHourLimitExceeded)
	appErr := infraerrors.FromError(err)
	require.NotNil(t, appErr)
	require.Equal(t, want.Format(time.RFC3339), appErr.Metadata["window_resets_at"])
}

func TestTappoFiveHourWindow_UsageAndResetTime(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	notStarted := tappoActivatedSub(now, nil, 3)
	require.Zero(t, notStarted.FiveHourUsageAt(now))
	require.Nil(t, notStarted.FiveHourResetTimeAt(now))

	start := now.Add(-2 * time.Hour)
	active := tappoActivatedSub(now, &start, 3)
	require.Equal(t, 3.0, active.FiveHourUsageAt(now))
	require.Equal(t, start.Add(5*time.Hour), *active.FiveHourResetTimeAt(now))

	// 窗口在 start+5h 时刻结束（与 SQL 中 window_start <= NOW() - 5h 一致）。
	ended := tappoActivatedSub(now, tappoTimePtr(now.Add(-5*time.Hour)), 3)
	require.Zero(t, ended.FiveHourUsageAt(now))
	require.Nil(t, ended.FiveHourResetTimeAt(now))
}

func TestTappoValidateAndCheckLimits_FiveHour(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	svc := NewSubscriptionService(groupRepoNoop{}, userSubRepoNoop{}, nil, nil, nil)
	svc.now = func() time.Time { return now }
	group := tappoFiveHourGroup(10)
	start := now.Add(-time.Hour)

	_, err := svc.ValidateAndCheckLimits(tappoActivatedSub(now, &start, 10.5), group)
	requireFiveHourResetsAt(t, err, start.Add(5*time.Hour))

	// 与日限额一致：用量恰好等于限额时预检查放行。
	_, err = svc.ValidateAndCheckLimits(tappoActivatedSub(now, &start, 10), group)
	require.NoError(t, err)

	// 窗口已结束：旧用量不再计入，也不需要窗口维护。
	expired := now.Add(-6 * time.Hour)
	needsMaintenance, err := svc.ValidateAndCheckLimits(tappoActivatedSub(now, &expired, 100), group)
	require.NoError(t, err)
	require.False(t, needsMaintenance)

	// 分组未配置 5 小时限额时不限制。
	_, err = svc.ValidateAndCheckLimits(tappoActivatedSub(now, &start, 100), &Group{ID: 20, SubscriptionType: SubscriptionTypeSubscription})
	require.NoError(t, err)

	// 日限额先于 5 小时限额报告。
	daily := 5.0
	both := tappoFiveHourGroup(10)
	both.DailyLimitUSD = &daily
	sub := tappoActivatedSub(now, &start, 11)
	sub.DailyUsageUSD = 6
	_, err = svc.ValidateAndCheckLimits(sub, both)
	require.ErrorIs(t, err, ErrDailyLimitExceeded)
}

func TestTappoCheckUsageLimits_FiveHourAdditionalCost(t *testing.T) {
	svc := NewSubscriptionService(groupRepoNoop{}, userSubRepoNoop{}, nil, nil, nil)
	now := time.Now()
	start := now.Add(-time.Hour)
	sub := tappoActivatedSub(now, &start, 8)
	group := tappoFiveHourGroup(10)

	require.NoError(t, svc.CheckUsageLimits(context.Background(), sub, group, 2))
	require.ErrorIs(t, svc.CheckUsageLimits(context.Background(), sub, group, 2.5), ErrFiveHourLimitExceeded)
}

type tappoFiveHourCacheStub struct {
	BillingCache
	data *SubscriptionCacheData
}

func (c *tappoFiveHourCacheStub) GetSubscriptionCache(context.Context, int64, int64) (*SubscriptionCacheData, error) {
	cp := *c.data
	return &cp, nil
}

func TestTappoCheckSubscriptionEligibility_FiveHourFromCache(t *testing.T) {
	now := time.Now()
	start := now.Add(-time.Hour)
	group := tappoFiveHourGroup(10)
	cache := &tappoFiveHourCacheStub{data: &SubscriptionCacheData{
		Status:              SubscriptionStatusActive,
		ExpiresAt:           now.Add(24 * time.Hour),
		FiveHourUsage:       10,
		FiveHourWindowStart: &start,
	}}
	svc := &BillingCacheService{cache: cache}
	sub := tappoActivatedSub(now, nil, 0)

	// 缓存路径与日/周/月一致：用量达到限额即拒绝。
	err := svc.checkSubscriptionEligibility(context.Background(), sub.UserID, group, sub)
	require.ErrorIs(t, err, ErrFiveHourLimitExceeded)

	cache.data.FiveHourUsage = 9.99
	require.NoError(t, svc.checkSubscriptionEligibility(context.Background(), sub.UserID, group, sub))

	expired := now.Add(-5*time.Hour - time.Second)
	cache.data.FiveHourUsage = 50
	cache.data.FiveHourWindowStart = &expired
	require.NoError(t, svc.checkSubscriptionEligibility(context.Background(), sub.UserID, group, sub))
}

func TestTappoCheckFixedChargeSubscription_FiveHour(t *testing.T) {
	now := time.Now()
	start := now.Add(-time.Hour)
	cache := &tappoFiveHourCacheStub{data: &SubscriptionCacheData{
		Status:              SubscriptionStatusActive,
		ExpiresAt:           now.Add(24 * time.Hour),
		FiveHourUsage:       8,
		FiveHourWindowStart: &start,
	}}
	svc := &BillingCacheService{cache: cache}
	group := tappoFiveHourGroup(10)

	require.NoError(t, svc.checkFixedChargeSubscription(context.Background(), 10, group, 2))
	require.ErrorIs(t, svc.checkFixedChargeSubscription(context.Background(), 10, group, 2.01), ErrFiveHourLimitExceeded)
}

func TestTappoCalculateProgress_FiveHour(t *testing.T) {
	svc := NewSubscriptionService(groupRepoNoop{}, userSubRepoNoop{}, nil, nil, nil)
	now := time.Now()
	start := now.Add(-time.Hour)
	group := tappoFiveHourGroup(10)

	progress := svc.calculateProgress(tappoActivatedSub(now, &start, 12), group)
	require.NotNil(t, progress.FiveHour)
	require.Equal(t, 10.0, progress.FiveHour.LimitUSD)
	require.Equal(t, 12.0, progress.FiveHour.UsedUSD)
	require.Zero(t, progress.FiveHour.RemainingUSD)
	require.Equal(t, 100.0, progress.FiveHour.Percentage)
	require.Equal(t, start.Add(5*time.Hour), progress.FiveHour.ResetsAt)

	expired := now.Add(-6 * time.Hour)
	require.Nil(t, svc.calculateProgress(tappoActivatedSub(now, &expired, 12), group).FiveHour)
	require.Nil(t, svc.calculateProgress(tappoActivatedSub(now, nil, 0), group).FiveHour)
}

func TestTappoNormalizeExpiredWindows_FiveHour(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	active := now.Add(-time.Hour)
	expired := now.Add(-6 * time.Hour)
	subs := []UserSubscription{*tappoActivatedSub(now, &active, 3), *tappoActivatedSub(now, &expired, 4)}

	normalizeExpiredWindowsAt(subs, now)

	require.Equal(t, active, *subs[0].FiveHourWindowStart)
	require.Equal(t, 3.0, subs[0].FiveHourUsageUSD)
	require.Nil(t, subs[1].FiveHourWindowStart)
	require.Zero(t, subs[1].FiveHourUsageUSD)
}

func TestTappoRenewedSubscriptionTerm_ClearsFiveHourWindow(t *testing.T) {
	now := time.Now()
	start := now.Add(-time.Hour)
	renewed := renewedSubscriptionTerm(tappoActivatedSub(now, &start, 7), "", now, now.AddDate(0, 0, 30))
	require.Nil(t, renewed.FiveHourWindowStart)
	require.Zero(t, renewed.FiveHourUsageUSD)
}

type tappoFiveHourResetRepoStub struct {
	resetQuotaUserSubRepoStub
	fiveHourResetCalled bool
}

func (r *tappoFiveHourResetRepoStub) TappoResetFiveHourUsage(_ context.Context, id int64) error {
	r.fiveHourResetCalled = true
	if r.sub == nil || r.sub.ID != id {
		return ErrSubscriptionNotFound
	}
	r.sub.FiveHourUsageUSD = 0
	r.sub.FiveHourWindowStart = nil
	return nil
}

func TestTappoAdminResetQuota_FiveHourOnly(t *testing.T) {
	start := time.Now().Add(-time.Hour)
	stub := &tappoFiveHourResetRepoStub{resetQuotaUserSubRepoStub: resetQuotaUserSubRepoStub{
		sub: &UserSubscription{ID: 1, UserID: 10, GroupID: 20, FiveHourWindowStart: &start, FiveHourUsageUSD: 9},
	}}
	svc := NewSubscriptionService(groupRepoNoop{}, stub, nil, nil, nil)

	result, err := svc.TappoAdminResetQuota(context.Background(), 1, true, false, false, false)
	require.NoError(t, err)
	require.True(t, stub.fiveHourResetCalled)
	require.False(t, stub.resetDailyCalled || stub.resetWeeklyCalled || stub.resetMonthlyCalled)
	require.Nil(t, result.FiveHourWindowStart)
	require.Zero(t, result.FiveHourUsageUSD)
}

func TestTappoAdminResetQuota_FiveHourWithOtherWindows(t *testing.T) {
	stub := &tappoFiveHourResetRepoStub{resetQuotaUserSubRepoStub: resetQuotaUserSubRepoStub{
		sub: &UserSubscription{ID: 1, UserID: 10, GroupID: 20, FiveHourUsageUSD: 9},
	}}
	svc := NewSubscriptionService(groupRepoNoop{}, stub, nil, nil, nil)

	_, err := svc.TappoAdminResetQuota(context.Background(), 1, true, true, true, true)
	require.NoError(t, err)
	require.True(t, stub.fiveHourResetCalled)
	require.True(t, stub.resetDailyCalled && stub.resetWeeklyCalled && stub.resetMonthlyCalled)
}

func TestTappoAdminResetQuota_WithoutFiveHourDelegates(t *testing.T) {
	stub := &tappoFiveHourResetRepoStub{resetQuotaUserSubRepoStub: resetQuotaUserSubRepoStub{
		sub: &UserSubscription{ID: 1, UserID: 10, GroupID: 20},
	}}
	svc := NewSubscriptionService(groupRepoNoop{}, stub, nil, nil, nil)

	_, err := svc.TappoAdminResetQuota(context.Background(), 1, false, true, false, false)
	require.NoError(t, err)
	require.False(t, stub.fiveHourResetCalled)
	require.True(t, stub.resetDailyCalled)

	_, err = svc.TappoAdminResetQuota(context.Background(), 1, false, false, false, false)
	require.ErrorIs(t, err, ErrInvalidInput)
}

func TestTappoAdminResetQuota_Errors(t *testing.T) {
	stub := &tappoFiveHourResetRepoStub{resetQuotaUserSubRepoStub: resetQuotaUserSubRepoStub{
		sub: &UserSubscription{ID: 1, UserID: 10, GroupID: 20},
	}}
	svc := NewSubscriptionService(groupRepoNoop{}, stub, nil, nil, nil)
	_, err := svc.TappoAdminResetQuota(context.Background(), 2, true, false, false, false)
	require.ErrorIs(t, err, ErrSubscriptionNotFound)
	require.False(t, stub.fiveHourResetCalled)

	// 仓储未实现 5 小时重置时返回错误，而不是静默成功。
	plain := &resetQuotaUserSubRepoStub{sub: &UserSubscription{ID: 1, UserID: 10, GroupID: 20}}
	svc = NewSubscriptionService(groupRepoNoop{}, plain, nil, nil, nil)
	_, err = svc.TappoAdminResetQuota(context.Background(), 1, true, false, false, false)
	require.True(t, errors.Is(err, errTappoFiveHourResetUnsupported))
}

func TestTappoBulkSubscriptionAction_ValidatesFiveHourReset(t *testing.T) {
	input := &BulkSubscriptionActionInput{SubscriptionIDs: []int64{1}, Action: "reset_quota", FiveHour: true}
	require.NoError(t, input.Validate())

	input.FiveHour = false
	require.ErrorIs(t, input.Validate(), ErrInvalidInput)
}
