// tappo: strings added by the fork, kept under the tappo namespace so upstream merges never collide.
export default {
  fiveHour: {
    label: '5-hour',
    short: '5h',
    limitLabel: '5-Hour Limit (USD)',
    limitHint:
      'Rolling window: starts with the first request after the previous window ends and resets 5 hours later. Leave empty for no limit.',
    planLimit: '5-Hour Limit',
    resetQuotaConfirm:
      "Reset the 5-hour, daily, weekly, and monthly usage quota for '{user}'? Usage will be zeroed; the 5-hour window restarts on the next request and the other windows restart from today."
  }
}
