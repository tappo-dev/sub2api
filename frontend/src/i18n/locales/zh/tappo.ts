// tappo: 二开新增文案，集中在 tappo 命名空间，避免与上游 key 冲突、方便合并上游。
export default {
  fiveHour: {
    label: '5 小时',
    short: '5h',
    limitLabel: '5 小时限额（USD）',
    limitHint: '滚动窗口：上一个窗口结束后的首次请求开始计时，5 小时后重置。留空表示不限制。',
    planLimit: '5 小时限额',
    resetQuotaConfirm:
      "确定要重置 '{user}' 的 5 小时、每日、每周和每月用量配额吗？用量将归零，5 小时窗口在下次请求时重新开始，其余窗口从今天开始重新计算。"
  }
}
