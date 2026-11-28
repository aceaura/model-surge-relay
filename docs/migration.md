# 旧版升级到三级 N:N 模型

当前版本使用 `upstreams`、`groups`、`downstreams`、`group_upstreams`、`downstream_groups`、`upstream_runtime`。旧版 Group 1:N Member 数据可升级为 Downstream → Group → Upstream，原公开模型名、ID、密钥、参数、顺序与运行态均保留。

## 一、已有 PostgreSQL 旧 schema：启动时自动升级

若 PG 中仍存在旧 `groups/members/member_runtime`，新 `cmd/server` 启动时会在 schema advisory lock 和单个事务内执行：

1. 每个旧 Member 保留 ID，转为独立 Upstream；连接、API Key、headers、`defaults/overrides/strip`、启停和时间戳不变。
2. 旧 `group_id + position` 转为 Group—Upstream 绑定，绑定 `enabled=true`，原 Upstream 启停保留在 Upstream 本体。
3. 每个旧 Group 保留为内部 Group，同时生成同 ID、同名称、同备注和同启停的 Downstream。
4. 每个旧 Group 生成一条 Downstream—Group 绑定，`position=0`、`enabled=true`，因此原公开模型调用方式不变。
5. `member_runtime.member_id` 原样转为 `upstream_runtime.upstream_id`，冷却、失败计数、三类 tokens、请求数和时间戳不变。
6. 新数据及外键验证由同一 PG 事务保证，成功后删除旧 `members/member_runtime`；再次启动不会重复导入。

**升级前必须备份 PG。** 建议先停止旧后端写入，执行 `pg_dump`，再启动一个新版本实例并检查 `/healthz`、公开模型列表、dry-run 和真实请求。不要在多个新旧版本之间并行写入同一数据库。

## 二、旧 SQLite：显式离线迁移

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
- 在内存中把旧 Group/Member 转换成上述三级实体和两类 N:N 绑定。
- 单 PostgreSQL 事务导入六张新表，保留 UUID、公开名、非连续 position、API Key、headers、参数、冷却、失败、全部用量和时间戳。
- 同 ID 或同绑定全字段一致则跳过；内容不同、公开名冲突或目标有额外记录则整批回滚。
- 提交前逐表计数、逐 ID 字段、逐绑定及逐行/全局用量 SUM 校验。
- 提交后失效完整 Redis 路由快照；输出只包含计数，不包含 API Key。

### 3. 验证与切换

1. 检查命令输出的 Group、Upstream、Downstream、两类 bindings 和 Runtime 计数，以及三类 tokens、request_count 汇总。
2. 使用相同备份重复执行，结果必须为零新增、零修改、零用量叠加。
3. 配置 `MSR_PG_DSN` 和可选 Redis，启动新 backend。
4. 验证 `/healthz`、三级管理接口、`/v1/models`、Downstream dry-run 及一条真实三协议请求后才开放流量。
5. 旧 SQLite 仅作只读归档，不再作为运行主库，也不设置 SQLite/PG 双写。

## 失败与回滚

- 预检或事务失败：PostgreSQL 整体回滚，SQLite 不变。
- PG 自动升级失败：整个 schema DDL 事务回滚，旧表仍保留；查看安全日志并修复后重启。
- 切换前发现问题：停止新后端，修正后重跑迁移；不要恢复旧 SQLite 服务继续写入。
- 切换后回滚：使用迁移前 PG 备份；新服务已接流量后以 PostgreSQL 备份/PITR 为准。
- 不支持的冲突：同 ID 内容不同、公开名对应不同 ID、绑定内容不同或目标含额外记录。迁移器不会擅自覆盖或合并这些情况。
