// tappo: 订阅 5 小时滚动窗口（与后端 service/tappo_subscription_five_hour.go 语义一致）。
// 窗口从上一个窗口结束后的首次计费开始，持续 5 小时；已结束的窗口用量按 0 计。
import type { UserSubscription } from '@/types'

export const FIVE_HOUR_WINDOW_MS = 5 * 60 * 60 * 1000

type FiveHourWindow = Pick<UserSubscription, 'five_hour_usage_usd' | 'five_hour_window_start'>

/** 当前窗口的结束时间；窗口未开始或已结束返回 null。 */
export function getFiveHourWindowEnd(
  subscription: FiveHourWindow,
  now: Date = new Date()
): Date | null {
  if (!subscription.five_hour_window_start) return null
  const start = new Date(subscription.five_hour_window_start).getTime()
  if (!Number.isFinite(start)) return null
  const end = start + FIVE_HOUR_WINDOW_MS
  return end > now.getTime() ? new Date(end) : null
}

/** 当前窗口内的用量；窗口未开始或已结束为 0。 */
export function getFiveHourUsage(subscription: FiveHourWindow, now: Date = new Date()): number {
  return getFiveHourWindowEnd(subscription, now) ? subscription.five_hour_usage_usd || 0 : 0
}
