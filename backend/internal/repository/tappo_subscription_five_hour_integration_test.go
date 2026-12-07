//go:build integration

package repository

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// tappo: 订阅 5 小时滚动窗口限额的集成测试（真实 PostgreSQL + Redis）。

type tappoFiveHourRow struct {
	usage       float64
	windowStart *time.Time
}

func tappoReadFiveHourRow(t *testing.T, subscriptionID int64) tappoFiveHourRow {
	t.Helper()
	var row tappoFiveHourRow
	require.NoError(t, integrationDB.QueryRowContext(context.Background(),
		"SELECT five_hour_usage_usd, five_hour_window_start FROM user_subscriptions WHERE id = $1", subscriptionID,
	).Scan(&row.usage, &row.windowStart))
	return row
}

func tappoCreateFiveHourFixture(t *testing.T, limit float64) (*service.User, *service.Group, *service.APIKey, *service.UserSubscription) {
	t.Helper()
	client := testEntClient(t)
	user := mustCreateUser(t, client, &service.User{
		Email:        fmt.Sprintf("tappo-five-hour-%d@example.com", time.Now().UnixNano()),
		PasswordHash: "hash",
	})
	group, err := func() (*service.Group, error) {
		g := &service.Group{
			Name:             "tappo-five-hour-" + uuid.NewString(),
			Platform:         service.PlatformOpenAI,
			Status:           service.StatusActive,
			SubscriptionType: service.SubscriptionTypeSubscription,
			RateMultiplier:   1,
			FiveHourLimitUSD: &limit,
		}
		return g, NewGroupRepository(client, integrationDB).Create(context.Background(), g)
	}()
	require.NoError(t, err)
	apiKey := mustCreateApiKey(t, client, &service.APIKey{
		UserID:  user.ID,
		GroupID: &group.ID,
		Key:     "sk-tappo-five-hour-" + uuid.NewString(),
		Name:    "tappo-five-hour",
	})
	sub := mustCreateSubscription(t, client, &service.UserSubscription{UserID: user.ID, GroupID: group.ID})
	// 计费仓储自开事务，夹具只能直接提交；结束后硬删除，避免影响按全表计数的其他测试。
	t.Cleanup(func() {
		ctx := context.Background()
		for _, stmt := range []struct {
			sql string
			id  int64
		}{
			{"DELETE FROM user_subscriptions WHERE id = $1", sub.ID},
			{"DELETE FROM api_keys WHERE id = $1", apiKey.ID},
			{"DELETE FROM groups WHERE id = $1", group.ID},
			{"DELETE FROM users WHERE id = $1", user.ID},
		} {
			if _, err := integrationDB.ExecContext(ctx, stmt.sql, stmt.id); err != nil {
				t.Logf("cleanup %q: %v", stmt.sql, err)
			}
		}
	})
	return user, group, apiKey, sub
}

func TestTappoFiveHourLimit_GroupColumnRoundTrip(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	groupRepo := NewGroupRepository(client, integrationDB)
	_, group, apiKey, _ := tappoCreateFiveHourFixture(t, 12.5)

	got, err := groupRepo.GetByID(ctx, group.ID)
	require.NoError(t, err)
	require.NotNil(t, got.FiveHourLimitUSD)
	require.InDelta(t, 12.5, *got.FiveHourLimitUSD, 1e-9)

	// 网关鉴权按需 Select 分组列，必须带上 five_hour_limit_usd，否则限额在热路径上不生效。
	authKey, err := NewAPIKeyRepository(client, integrationDB).GetByKeyForAuth(ctx, apiKey.Key)
	require.NoError(t, err)
	require.NotNil(t, authKey.Group)
	require.NotNil(t, authKey.Group.FiveHourLimitUSD)
	require.InDelta(t, 12.5, *authKey.Group.FiveHourLimitUSD, 1e-9)

	got.FiveHourLimitUSD = nil
	require.NoError(t, groupRepo.Update(ctx, got))
	cleared, err := groupRepo.GetByID(ctx, group.ID)
	require.NoError(t, err)
	require.Nil(t, cleared.FiveHourLimitUSD)
}

func TestTappoFiveHourUsage_BillingOpensAccumulatesAndRollsWindow(t *testing.T) {
	ctx := context.Background()
	repo := NewUsageBillingRepository(testEntClient(t), integrationDB)
	user, _, apiKey, sub := tappoCreateFiveHourFixture(t, 10)

	apply := func(cost float64) {
		t.Helper()
		result, err := repo.Apply(ctx, &service.UsageBillingCommand{
			RequestID:        uuid.NewString(),
			APIKeyID:         apiKey.ID,
			UserID:           user.ID,
			SubscriptionID:   &sub.ID,
			SubscriptionCost: cost,
		})
		require.NoError(t, err)
		require.True(t, result.Applied)
	}

	require.Nil(t, tappoReadFiveHourRow(t, sub.ID).windowStart, "新订阅的 5 小时窗口未开始")

	apply(1.5)
	first := tappoReadFiveHourRow(t, sub.ID)
	require.InDelta(t, 1.5, first.usage, 1e-9)
	require.NotNil(t, first.windowStart)
	require.WithinDuration(t, time.Now(), *first.windowStart, time.Minute)

	apply(2)
	second := tappoReadFiveHourRow(t, sub.ID)
	require.InDelta(t, 3.5, second.usage, 1e-9)
	require.True(t, first.windowStart.Equal(*second.windowStart), "窗口内累加不移动起点")

	// 日用量照常累加，不受 5 小时窗口影响。
	var daily float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT daily_usage_usd FROM user_subscriptions WHERE id = $1", sub.ID).Scan(&daily))
	require.InDelta(t, 3.5, daily, 1e-9)

	// 窗口结束后的首次计费重新开窗，用量从本次费用开始。
	_, err := integrationDB.ExecContext(ctx,
		"UPDATE user_subscriptions SET five_hour_window_start = NOW() - INTERVAL '5 hours 1 minute' WHERE id = $1", sub.ID)
	require.NoError(t, err)
	apply(0.25)
	rolled := tappoReadFiveHourRow(t, sub.ID)
	require.InDelta(t, 0.25, rolled.usage, 1e-9)
	require.WithinDuration(t, time.Now(), *rolled.windowStart, time.Minute)
}

func TestTappoFiveHourUsage_LegacyIncrementAndReset(t *testing.T) {
	ctx := context.Background()
	repo := NewUserSubscriptionRepository(testEntClient(t))
	_, _, _, sub := tappoCreateFiveHourFixture(t, 10)

	require.NoError(t, repo.IncrementUsage(ctx, sub.ID, 4))
	require.NoError(t, repo.IncrementUsage(ctx, sub.ID, 1))
	row := tappoReadFiveHourRow(t, sub.ID)
	require.InDelta(t, 5, row.usage, 1e-9)
	require.NotNil(t, row.windowStart)

	got, err := repo.GetByID(ctx, sub.ID)
	require.NoError(t, err)
	require.InDelta(t, 5, got.FiveHourUsageUSD, 1e-9)
	require.NotNil(t, got.FiveHourWindowStart)

	resetter, ok := repo.(interface {
		TappoResetFiveHourUsage(ctx context.Context, id int64) error
	})
	require.True(t, ok, "订阅仓储需实现 5 小时窗口重置")
	require.NoError(t, resetter.TappoResetFiveHourUsage(ctx, sub.ID))
	row = tappoReadFiveHourRow(t, sub.ID)
	require.Zero(t, row.usage)
	require.Nil(t, row.windowStart)

	require.ErrorIs(t, resetter.TappoResetFiveHourUsage(ctx, -1), service.ErrSubscriptionNotFound)
}

func TestTappoFiveHourUsage_RenewalClearsWindow(t *testing.T) {
	ctx := context.Background()
	repo := NewUserSubscriptionRepository(testEntClient(t))
	_, _, _, sub := tappoCreateFiveHourFixture(t, 10)
	require.NoError(t, repo.IncrementUsage(ctx, sub.ID, 4))

	got, err := repo.GetByID(ctx, sub.ID)
	require.NoError(t, err)
	got.FiveHourWindowStart = nil
	got.FiveHourUsageUSD = 0
	require.NoError(t, repo.Update(ctx, got))

	row := tappoReadFiveHourRow(t, sub.ID)
	require.Zero(t, row.usage)
	require.Nil(t, row.windowStart)
}

func TestTappoFiveHourSubscriptionCache(t *testing.T) {
	ctx := context.Background()
	rdb := testRedis(t)
	cache := NewBillingCache(rdb)
	userID, groupID := int64(101), int64(202)
	key := billingSubKey(userID, groupID)

	start := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, cache.SetSubscriptionCache(ctx, userID, groupID, &service.SubscriptionCacheData{
		Status:              service.SubscriptionStatusActive,
		ExpiresAt:           time.Now().Add(24 * time.Hour),
		FiveHourUsage:       2,
		FiveHourWindowStart: &start,
	}))
	got, err := cache.GetSubscriptionCache(ctx, userID, groupID)
	require.NoError(t, err)
	require.InDelta(t, 2, got.FiveHourUsage, 1e-9)
	require.True(t, start.Equal(*got.FiveHourWindowStart))

	// 窗口内累加。
	require.NoError(t, cache.UpdateSubscriptionUsage(ctx, userID, groupID, 1.5))
	got, err = cache.GetSubscriptionCache(ctx, userID, groupID)
	require.NoError(t, err)
	require.InDelta(t, 3.5, got.FiveHourUsage, 1e-9)
	require.True(t, start.Equal(*got.FiveHourWindowStart))
	require.InDelta(t, 1.5, got.DailyUsage, 1e-9)

	// 窗口结束后重新开窗。
	expired := time.Now().Add(-5*time.Hour - time.Minute).Unix()
	require.NoError(t, rdb.HSet(ctx, key, subFieldFiveHourWindowStart, strconv.FormatInt(expired, 10)).Err())
	require.NoError(t, cache.UpdateSubscriptionUsage(ctx, userID, groupID, 0.75))
	got, err = cache.GetSubscriptionCache(ctx, userID, groupID)
	require.NoError(t, err)
	require.InDelta(t, 0.75, got.FiveHourUsage, 1e-9)
	require.WithinDuration(t, time.Now(), *got.FiveHourWindowStart, time.Minute)

	// 升级前写入的缓存没有 5 小时字段：读取视为未开窗，首次累加开窗。
	legacyUser := int64(103)
	legacyKey := billingSubKey(legacyUser, groupID)
	require.NoError(t, rdb.HSet(ctx, legacyKey, map[string]any{
		subFieldStatus:       service.SubscriptionStatusActive,
		subFieldExpiresAt:    time.Now().Add(time.Hour).Unix(),
		subFieldDailyUsage:   1,
		subFieldWeeklyUsage:  1,
		subFieldMonthlyUsage: 1,
	}).Err())
	got, err = cache.GetSubscriptionCache(ctx, legacyUser, groupID)
	require.NoError(t, err)
	require.Zero(t, got.FiveHourUsage)
	require.Nil(t, got.FiveHourWindowStart)
	require.NoError(t, cache.UpdateSubscriptionUsage(ctx, legacyUser, groupID, 2))
	got, err = cache.GetSubscriptionCache(ctx, legacyUser, groupID)
	require.NoError(t, err)
	require.InDelta(t, 2, got.FiveHourUsage, 1e-9)
	require.NotNil(t, got.FiveHourWindowStart)
	require.InDelta(t, 3, got.DailyUsage, 1e-9)
}
