-- tappo: 订阅 5 小时滚动窗口限额。
-- 文件名以 tappo_ 开头，按文件名排序总在上游数字编号迁移之后执行；列名与上游 PR #3992 保持一致，
-- 上游以后合入同名列时 ADD COLUMN IF NOT EXISTS 不会冲突。
ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS five_hour_limit_usd DECIMAL(20, 8) DEFAULT NULL;

COMMENT ON COLUMN groups.five_hour_limit_usd IS '订阅分组 5 小时滚动窗口限额（USD），NULL 表示不限制';

ALTER TABLE user_subscriptions
    ADD COLUMN IF NOT EXISTS five_hour_window_start TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS five_hour_usage_usd DECIMAL(20, 10) NOT NULL DEFAULT 0;

COMMENT ON COLUMN user_subscriptions.five_hour_window_start IS '当前 5 小时窗口起点：窗口过期后的首次计费时刻';
COMMENT ON COLUMN user_subscriptions.five_hour_usage_usd IS '当前 5 小时窗口内的用量（USD）';
