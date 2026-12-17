---
name: sync-sub2api-upstream
description: 在 tappo-dev/sub2api 中拉取 Wei-Shaw/sub2api 的上游更新，处理 Git 合并冲突并回归验证本 fork 的改动。用户说“同步上游”“pull 源项目”“跟进原版”“升级到某个 sub2api 版本”时使用。仅拉取 origin、发布镜像或部署不属于此技能。
---

# 同步 Sub2API 上游

目标是更新本地 `tappo`，保留已提交的二开历史与行为。用显式 `fetch` + `merge`，不要裸 `git pull`（它跟踪的是 `origin/tappo`），不要变基已共享的历史。不要改动本地 `main`、推送、创建发布标签或部署。`v*-tappo.*` 的推送会触发镜像发布并移动 `latest`。

## 1. 预览与选点

在仓库根目录运行 `git status -sb`。以下命令中的 `python` 指 Python 3；从预览输出取实际的 `HEAD`、`BASE` 和 `TARGET` 提交值，不要照抄占位符。

```sh
python .agents/skills/sync-sub2api-upstream/scripts/sync.py main
```

- 普通 pull / 同步源码取 `main`。要求升级稳定版时把 `main` 换成 `stable`（仅正式 `vX.Y.Z`）或指定版本，例如 `v0.2.29`。需要同时留稳定版检查点时，先完成稳定版合并再重新预览 main。已包含目标时直接报告，不生成空提交或降级。
- 脚本检查分支、远端、操作状态和工作区，预览只 fetch、计算共同祖先并列出交叉文件。需要新增 upstream 时先核对仓库归属并征得同意。状态不干净时不擅自 stash、丢弃或提交用户文件；已有合并只在确认是本次任务后接续。不要修改远端地址来绕过检查。
- 检查 `git log --oneline HEAD..TARGET`、`git diff --stat BASE TARGET`，重点看交叉文件、迁移、依赖、CI 和构建镜像。用 `git diff BASE HEAD` 识别**所有**本地差异，不只看 `tappo:`。检查新出现的 `monthly_limit_usd`、`MonthlyLimitUSD`、`ErrMonthlyLimitExceeded` 等路径是否需要对应 5 小时处理。
- 上游如果也增加了订阅 `five_hour_*` 列、同名支付渠道，或改变计费/迁移语义，先比较列类型、窗口定义、存量数据和接口；兼容性不明时先向用户确认，不直接覆盖或双重计费。

## 2. 合并与解决冲突

用户要求同步就继续执行，不把命令留给用户自行运行。仅要求预览时止于上一步。使用预览的同一目标名和完整的 `HEAD..TARGET` 参数：

```sh
python .agents/skills/sync-sub2api-upstream/scripts/sync.py main --merge HEAD..TARGET
```

脚本再次核对两端提交，建立 `backup/tappo-*`，然后 `merge --no-ff --no-commit`。提交变化则重新评估。非零退出先看 `git status` 和 `git diff --name-only --diff-filter=U`，区分前置检查错误和真实冲突，不重复发起合并。只在要撤销本次未提交合并且没有新用户改动时用 `git merge --abort`。

用 `git show :1:路径`、`:2:路径`、`:3:路径` 比较基线、我方 tappo、上游。以新版接口为准逐处接回二开，不全局选 ours/theirs。逐文件 `git add -- 路径`，不批量暂存或强加忽略文件。即使自动合并也复核：

- **订阅**：分组与订阅 schema、鉴权 Select/快照、SQL 两条用量写入、Redis 开窗与重置、续费、进度、`/v1/usage`、429 和 `Retry-After`。核对 `api_contract_test.go`、批量重置用例和前端限额展示；不能只靠标记数判断。
- **迁移与 Ent**：已发布的 `backend/migrations/tappo_*.sql` 不改不删。先解 `backend/ent/schema`，在 `backend/` 运行 `go generate ./ent` 重建生成文件。对照暂存区区分生成噪声和真实 `go.mod`/`go.sum` 变化，不能整体还原依赖。
- **支付**：Waffo Pancake、Creem、Waffo 的 SDK、工厂、配置保护、币种、订单快照、回调验签/应答、退款能力与前端表单、订单筛选、中英语言包都要保留。检查新旧 provider 接口和 webhook 路由。
- **基础设施**：保留 `tappo-image.yml`、`update_service.go` 的 `githubRepo = "tappo-dev/sub2api"`、本地私有目录忽略规则和本技能。不要将任何私有资料写入公开代码或提交信息。

## 3. 验收与提交

提交前 `HEAD` 仍是旧 tappo，`MERGE_HEAD` 是目标。在仓库根目录执行：

```sh
git ls-files -u
git diff --cached --check
git diff --cached --stat MERGE_HEAD
python .agents/skills/sync-sub2api-upstream/scripts/verify.py
git diff --cached HEAD -- 'backend/migrations/tappo_*.sql'
```

未合并索引、空白错误和旧迁移变化都应为空。`verify.py` 在临时索引把旧二开完整补丁重放到目标，逐字节核对结果树，不改工作区。重放失败或树不一致并不一定是错误：对照 `git diff BASE HEAD` 与 `git diff --cached MERGE_HEAD` 逐项解释适配差异、补回遗漏，不要为匹配旧代码而覆盖上游修复。匹配也不能代替测试。

- 以目标版本的 `backend/go.mod`、`.github/workflows/backend-ci.yml`、`Dockerfile` 为准。Windows 如缺 `sh`，仅在当前进程将 Git for Windows 的 `bin` 加入 PATH。优先用匹配 CI 的 Linux 容器复核平台差异。前端使用匹配 CI 的 Node/pnpm 容器和独立 `node_modules` 卷，不在 Windows 宿主安装前端依赖。
- 在 `backend/` 跑 `go build ./...`、`go vet ./internal/service/ ./internal/repository/ ./internal/handler/... ./internal/payment/...`、`go test -tags=unit -count=1 ./...`。另跑 `go test -tags=unit -count=1 -v -run 'Tappo|Waffo|Creem' ./internal/service ./internal/handler ./internal/payment/provider`。有 Docker 时跑 `go test -tags=integration -count=1 -v ./internal/repository ./migrations`，确认 `TestTappo` 实际 PASS 而非 SKIP。
- 在 `frontend/` 跑 `pnpm install --frozen-lockfile`、`pnpm run typecheck`、`pnpm run lint:check` 和 `pnpm exec vitest run`。测试失败用同平台的纯 `TARGET` 临时检出复核，不为过测试改动无关上游逻辑。无法解释的新回归先修复或报告阻塞。
- 最后检查 `git status` 和 `git diff --cached --name-status`，确认没有私有文件和非本次改动，且 `MERGE_HEAD` 仍是预览的目标。用 `git commit -m "chore(tappo): 同步上游 <版本或短 SHA>"` 完成合并，再用 `git merge-base --is-ancestor` 分别验证旧提交和目标都在新 `HEAD` 历史中。报告目标、备份、冲突处理、验证范围、未通过项和最终状态。
