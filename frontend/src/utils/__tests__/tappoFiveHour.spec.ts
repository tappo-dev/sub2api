// tappo: 订阅 5 小时窗口工具函数测试
import { describe, expect, it } from 'vitest'
import { FIVE_HOUR_WINDOW_MS, getFiveHourUsage, getFiveHourWindowEnd } from '../tappoFiveHour'

const now = new Date('2026-12-07T12:00:00Z')

describe('tappoFiveHour', () => {
  it('treats a missing window as not started', () => {
    expect(getFiveHourWindowEnd({ five_hour_usage_usd: 3, five_hour_window_start: null }, now)).toBeNull()
    expect(getFiveHourUsage({ five_hour_usage_usd: 3, five_hour_window_start: null }, now)).toBe(0)
    expect(getFiveHourUsage({}, now)).toBe(0)
  })

  it('returns usage and end time for an active window', () => {
    const start = new Date(now.getTime() - 60 * 60 * 1000).toISOString()
    const sub = { five_hour_usage_usd: 1.25, five_hour_window_start: start }
    expect(getFiveHourWindowEnd(sub, now)?.getTime()).toBe(new Date(start).getTime() + FIVE_HOUR_WINDOW_MS)
    expect(getFiveHourUsage(sub, now)).toBe(1.25)
  })

  it('drops usage once the window has ended', () => {
    const start = new Date(now.getTime() - FIVE_HOUR_WINDOW_MS).toISOString()
    const sub = { five_hour_usage_usd: 9, five_hour_window_start: start }
    expect(getFiveHourWindowEnd(sub, now)).toBeNull()
    expect(getFiveHourUsage(sub, now)).toBe(0)
  })
})
