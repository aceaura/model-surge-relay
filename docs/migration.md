# 旧版升级到单策略路由

当前版本使用 `upstreams`、`policies`、`downstreams`、`policy_upstreams`、`policy_cursors`、`upstream_runtime`。每个 Downstream 恰好引用一个 Policy；Policy 通过有序、可启停的成员绑定复用 Upstream。

统一调度模式升级仍使用启动事务与 schema advisory lock：先删除旧 `policies_custom_check` 和 `policies_mode_check`，再把旧 `mode=custom` 转为 `custom->>order`，最后按 12 种算法重建 CHECK。固定 failover/round_robin 不变，原尝试次数、重试条件和高级配置保留；公共 API 使用 `mode + config`。当前路由缓存键统一为 `store.RoutesCacheKey` = **`msr:v7:routes`**（因 `downstreams` 新增 `rpm`/`max_concurrency` 字段而再次升版）。执行前必须备份 PostgreSQL，并确认迁移前后下游引用、成员顺序和权重未改变。

启动 schema 迁移幂等（`CREATE TABLE IF NOT EXISTS` / `ALTER TABLE ... ADD COLUMN IF NOT EXISTS`），除历史结构外会自动补齐本轮新增的表与列：

- `upstream_runtime`：`success_ewma DOUBLE PRECISION`、`probe_until TIMESTAMPTZ`、`performance_updated_at TIMESTAMPTZ`（旧行 `success_ewma` 为 `NULL` 表示尚无成功率样本，首次评估按无样本处理）；
- `downstreams`：`rpm INTEGER NOT NULL DEFAULT 0`、`max_concurrency INTEGER NOT NULL DEFAULT 0`（默认 0 表示不限速）；
- `system_settings`：`stream_idle_timeout_seconds INT NOT NULL DEFAULT 120`；
- 新表 `policy_revisions`（`UNIQUE (policy_id, revision)`）与索引 `policy_revisions_policy_idx`：仅记录新版本上线后创建/更新/回滚产生的快照，不会为历史行伪造初始版本。

启动后 Redis 中遗留的 `msr:v2:routes`–`msr:v6:routes`（以及旧内部 `cache` 包 `msr:v3:routes` 键）均**不会被读取**，随各自 TTL 自然过期；如需立即清理可手动 `DEL` 上述旧键，切勿在共享 Redis 上使用无差别 `FLUSHDB`。所有配置写入路径仍会在提交后主动失效 `msr:v7:routes`。

## 一、升级前必须整理与备份

1. 停止旧后端写入并执行 `pg_dump`；不要在多个新旧版本之间并行写入同一数据库。
2. 若旧 PG 使用 `downstream_groups`，先在旧版本管理端把每个 Downstream 整理为**恰好一个** Group 绑定。
3. 零分组或至少两个分组的下游会阻止自动升级。新版不会默认选择首组，也不会静默丢弃其他分组。
4. 旧禁用 Downstream—Group 绑定会继续以禁用 Downstream 的形式保留；升级后可在下游页重新启用（注意：启用中的 Downstream 绑定已停用 Policy 会被拒绝，需先启用对应 Policy 或保持 Downstream 禁用）。

## 二、已有 PostgreSQL：启动时事务升级

`cmd/server` 在 schema advisory lock 和单个事务内先预检、再迁移：

1. 统计每个旧 Downstream 的 Group 绑定数；任一数量不为 1 时列出公开下游名称并回滚，不执行 rename 或 drop。
2. `groups` 转为 `policies`，保留 ID、名称、备注、启停和时间戳，默认策略为 `failover`，`custom=NULL`。
3. `group_upstreams` 转为 `policy_upstreams`，保留 Upstream ID、成员启停和位置。
4. 唯一旧 Group 绑定回填 `downstreams.policy_id`；旧绑定禁用时同时令 Downstream 禁用。
5. `upstreams` 与 `upstream_runtime` 既有冷却、连续失败、三类 tokens、请求数和时间戳均保留，并按上述幂等 DDL 补齐 `success_ewma`/`probe_until` 等新列。
6. 删除旧 `downstream_groups`，创建 `policy_cursors` 和新索引；当前路由快照只写入并读取 `msr:v7:routes`，旧 `msr:v2`–`msr:v6` 快照不再读取。

若 PG 中还存在更老的 `groups/members/member_runtime`，会先在兼容迁移中生成旧 Group 1:N 绑定，再执行上述单策略预检。每个旧公开 Group 生成一个同 ID Downstream 和一条启用绑定，因此满足恰好一个策略的约束。

**升级前必须备份 PG。** 建议启动一个新版本实例并检查 `/healthz`、`/livez`、`/metrics`、策略与下游管理接口、公开模型列表、dry-run 和真实请求，确认后再开放流量。上线后短时 PG 故障不会导致数据面 500，但 `/healthz` 会按预期返回 503 `database:false`（`/livez` 仍为 200），监控告警与编排探针应分别使用这两个端点。

## 三、旧 SQLite：显式离线迁移

本命令用于更老的 Go + SQLite Relay。迁移是显式、离线的运维动作；`cmd/server` 不会自动读取 SQLite，也不会进行 SQLite/PG 双写。

### 1. 停止写入并备份

1. 停止旧 Relay backend，确保没有新请求改变 SQLite。
2. 使用 SQLite backup 生成一致快照。若直接复制文件，必须同时保留主文件及可能存在的 `-wal`、`-shm`。
3. 备份目标 PostgreSQL。目标非空时必须先做 `pg_dump`，不能使用迁移器覆盖现有生产数据。

```bash
python -c "import sqlite3; s=sqlite3.connect('relay.db'); d=sqlite3.connect('relay-backup.db'); s.backup(d); d.close(); s.close()"
```

保留原始文件和备份，迁移完成前不要删除。

### 2. 执行离线迁移

在 `backend/` 下运行：

```bash
MSR_PG_DSN='postgres://msr:msr@127.0.0.1:5433/msr?sslmode=disable' \
go run ./cmd/migrate-sqlite --sqlite /absolute/path/relay-backup.db
```

迁移器执行：

- SQLite 只读 integrity、外键、表结构、UUID、协议、headers、参数 JSON 与时间预检。
- 在内存中把旧 Group/Member 转换为 Upstream、Downstream 和兼容旧 Group 绑定，再由服务启动迁移到 Policy。
- 单 PostgreSQL 事务导入，保留 UUID、公开名、非连续 position、API Key、headers、参数、冷却、失败、全部用量和时间戳。
- 同 ID 或同绑定全字段一致则跳过；内容不同、公开名冲突或目标有额外记录则整批回滚。
- 提交前逐表计数、逐 ID 字段、逐绑定及逐行/全局用量 SUM 校验。
- 提交后失效当前路由缓存 `msr:v7:routes`（同时清理旧版 `msr:v6:routes`、`msr:v5:routes`、`msr:v4:routes` 及内部 `cache.RoutesKey()` 快照，不触碰无关 Redis 键）；输出只包含计数，不包含 API Key。

### 3. 验证与切换

1. 检查命令输出的 Group、Upstream、Downstream、bindings 和 Runtime 计数，以及三类 tokens、request_count 汇总。
2. 使用相同备份重复执行，结果必须为零新增、零修改、零用量叠加。
3. 配置 `MSR_PG_DSN` 和可选 Redis，启动新 backend，确认兼容数据已升级为 Policy（启动幂等 DDL 自动补齐 `rpm`、`max_concurrency`、`stream_idle_timeout_seconds`、`success_ewma`、`probe_until` 与 `policy_revisions` 表）。
4. 验证 `/healthz`、`/livez`、`/metrics`、`/admin/policies`、`/admin/downstreams`、`/v1/models`、dry-run 及一条真实三协议请求后才开放流量。
5. 旧 SQLite 仅作只读归档，不再作为运行主库，也不设置 SQLite/PG 双写。

## 失败与回滚

- 预检或事务失败：PostgreSQL 整体回滚，SQLite 不变。
- PG 自动升级失败：整个 schema DDL 事务回滚，旧表仍保留；根据错误列出的下游名称整理后重启。
- 切换前发现问题：停止新后端，修正后重跑迁移；不要恢复旧 SQLite 服务继续写入。
- 切换后回滚：使用迁移前 PG 备份；新服务已接流量后以 PostgreSQL 备份/PITR 为准。
- 不支持的冲突：同 ID 内容不同、公开名对应不同 ID、绑定内容不同或目标含额外记录。迁移器不会擅自覆盖或合并这些情况。
