# SQLite → PostgreSQL 迁移

本命令用于从旧版 Go + SQLite Relay 升级。迁移是显式、离线的运维动作；`cmd/server` 不会自动读取 SQLite，也不会进行 SQLite/PG 双写。

## 1. 停止写入并备份

1. 停止旧 Relay backend，确保没有新请求改变 SQLite。
2. 使用 SQLite backup 生成一致快照。若直接复制文件，必须同时保留主文件及可能存在的 `-wal`、`-shm`。
3. 备份目标 PostgreSQL。目标非空时必须先做 `pg_dump`，不能使用迁移器覆盖现有生产数据。

示例（Python 标准库生成一致快照）：

```bash
python -c "import sqlite3; s=sqlite3.connect('relay.db'); d=sqlite3.connect('relay-backup.db'); s.backup(d); d.close(); s.close()"
```

保留原始文件和备份，迁移完成前不要删除。

## 2. 执行离线迁移

在 `backend/` 下运行：

```bash
MSR_PG_DSN='postgres://msr:msr@127.0.0.1:5433/msr?sslmode=disable' \
go run ./cmd/migrate-sqlite --sqlite /absolute/path/relay-backup.db
```

迁移器执行：

- SQLite 只读 integrity、外键、表结构、UUID、协议、headers JSON 与时间预检。
- 单 PostgreSQL 事务，按 groups → members → member_runtime 导入。
- 保留 UUID、公开名、非连续 position、API Key、headers、冷却、连续失败、全部用量和时间戳。
- 同 ID 全字段一致则跳过；同 ID 内容不同、公开名冲突或目标有额外记录则整批回滚。
- 提交前逐表计数、逐 ID 字段和逐行/全局 SUM 校验。

## 3. 验证与切换

1. 检查命令输出的三表计数和三类 tokens、request_count 汇总；输出不包含 API Key。
2. 使用相同备份重复执行，结果必须为零新增、零修改、零用量叠加。
3. 配置 `MSR_PG_DSN` 和可选 Redis，启动新 backend。
4. 验证 `/healthz`、Group/Member/Runtime、dry-run 及一条真实三协议请求后才开放流量。
5. 旧 SQLite 仅作只读归档，不再作为运行主库，也不设置 SQLite/PG 双写。

## 失败与回滚

- 预检或事务失败：PostgreSQL 整体回滚，SQLite 不变。
- 切换前发现问题：停止新后端，修正后重跑迁移；不要恢复旧 SQLite 服务继续写入。
- 切换后回滚：使用迁移前 PG 备份；新服务已接流量后以 PostgreSQL 备份/PITR 为准。
- 不支持的冲突：同 ID 内容不同、公开名对应不同 ID、目标含额外记录。迁移器不会擅自覆盖或合并这些情况。
