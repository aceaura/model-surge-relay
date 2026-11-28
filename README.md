# model-surge-relay

独立的 OpenAI / Anthropic 兼容模型网关：下游公开模型通过两级 N:N 动态绑定复用内部组和上游端点，直接转发三协议非流式或 SSE 流式请求，并记录上游冷却、失败与累计用量。

## 运行架构

```text
Flutter Windows 管理端
        ↓ /admin/*
Go 后端：Downstream → Group → Upstream 三级路由、原生代理、运行态
        ↓
PostgreSQL 16（唯一权威存储） + Redis 7（可降级配置缓存）
```

- **Upstream**：独立协议端点，保存名称、协议、Base URL、可选 API Key、真实模型名、headers、`defaults`、`overrides`、`strip` 和启停。
- **Group**：内部编排层，保存名称、备注和启停；通过有序绑定引用任意多个 Upstream。
- **Downstream**：客户端使用的公开 `model`；通过另一组有序绑定引用任意多个 Group。
- 两类绑定都独立保存 `enabled` 和 `position`，均为 N:N。解除或删除绑定不会删除目标实体。
- **Runtime**：按 Upstream 记录冷却、连续失败、请求次数、输入/输出/缓存 tokens 和更新时间；共享上游在所有组中共享同一份健康与用量。

PostgreSQL 保存全部实体、绑定和运行态，不使用 SQLite 作为运行降级。Redis 只缓存完整三级路由快照；未配置、超时或宕机时自动回退 PostgreSQL。运行态始终直读直写 PostgreSQL。

## 快速开始

```bash
export MSR_GATEWAY_KEY='替换为客户端调用密钥'
export MSR_ADMIN_KEY='替换为独立管理密钥'
docker compose up -d --build
```

Compose 提供 PostgreSQL 16、Redis 7 和后端。管理面绑定 `127.0.0.1:12346`，公共协议面绑定 `127.0.0.1:12347`，两个监听仅挂载各自接口和 `GET /healthz`。开发环境的 PG/Redis 分别映射到本机 `5433/6380`，生产部署不应公开这些端口。

启动 `frontend/` 下的 Flutter Windows 管理端，在「连接设置」填写 `http://127.0.0.1:12346` 和 `MSR_ADMIN_KEY`，然后依次：

1. 在「上游管理」创建独立上游。
2. 在「组管理」创建内部组并绑定、排序上游。
3. 在「下游管理」创建公开模型并绑定、排序组。

从旧 SQLite 版本升级时，先按 [迁移指南](docs/migration.md) 离线搬迁。已有旧版 PostgreSQL `groups/members/member_runtime` 会在新版本启动时于单个事务内自动升级：旧 Group 同时生成同 ID 的 Downstream，旧 Member 保留 ID 转为 Upstream，并生成两类绑定；启动前仍应先备份 PG。

## 调用模型

Downstream 的名称就是公开 `model`。Relay 只把请求交给相同协议的 Upstream，不做跨协议转换。

| 客户端协议 | Relay 端点 | Upstream `protocol` |
| --- | --- | --- |
| OpenAI Chat Completions | `POST /v1/chat/completions` | `openai_chat` |
| OpenAI Responses | `POST /v1/responses` | `openai_responses` |
| Anthropic Messages | `POST /v1/messages` | `anthropic` |

客户端端点使用 `Authorization: Bearer $MSR_GATEWAY_KEY`：

```bash
curl http://127.0.0.1:12347/v1/chat/completions \
  -H "Authorization: Bearer $MSR_GATEWAY_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"my-downstream","messages":[{"role":"user","content":"hello"}],"stream":false}'
```

路由先按 Downstream—Group 绑定的 `position` 展开组，再按 Group—Upstream 绑定的 `position` 展开上游。Downstream、Group、两级绑定和 Upstream 的启停都会生效；同一 Upstream 即使被多个组复用，在一次请求中也至多尝试一次。

Relay 改写上游地址、认证头和真实 `model`，再按 defaults（缺失才填）→ overrides（强制覆盖）→ strip（点路径最后删除）处理参数。`stream=true` 时逐块转发原生 SSE。`GET /v1/models` 返回已启用 Downstream，并根据当前有效两级绑定动态推导协议数组。

## 故障切换与缓存

- 传输错误、401、403、408、429 和 5xx：响应尚未提交时尝试下一 Upstream。
- 其他 4xx：原样返回，不切换。
- 响应字节一旦提交：不再切换。
- 连续失败达到阈值进入冷却；可信 Retry-After 可立即设置冷却。
- 成功请求清零失败并解除冷却；重置健康保留累计用量。
- Dry-run 在 Downstream 上执行，只返回完整三级候选和排除原因，不访问上游、不写运行态。

Redis 路由快照包含上游 API Key，因此 Redis 与 PG 同属秘密存储边界：不得向公网开放、不得记录缓存 value。任何实体或绑定配置在 PG 提交后统一失效 `msr:v2:routes`，后续读取回填，避免 N:N 间接变更留下旧缓存。

API Key 可空，以支持无认证上游。读取配置时永不返回 API Key 明文；已有密钥缺省保留，显式空串表示清除。

## 配置项

| 变量 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `MSR_GATEWAY_KEY` | 是 | — | 客户端协议端点 Bearer 密钥 |
| `MSR_ADMIN_KEY` | 是 | — | `/admin/*` Bearer 密钥，必须与网关密钥不同 |
| `MSR_PG_DSN` | 是 | — | PostgreSQL 16 DSN，唯一权威存储 |
| `MSR_REDIS_ADDR` | 否 | 空 | Redis 地址；空表示完全不使用缓存 |
| `MSR_REDIS_PASSWORD` | 否 | 空 | Redis 密码 |
| `MSR_REDIS_DB` | 否 | `0` | Redis 逻辑库 |
| `MSR_CACHE_TTL` | 否 | `5m` | 配置缓存 TTL，必须为正 |
| `MSR_ADMIN_LISTEN` | 否 | `:12346` | 管理面监听地址，仅挂载 `/admin/*` 和健康检查 |
| `MSR_GATEWAY_LISTEN` | 否 | `:12347` | 公共协议面监听地址，仅挂载 `/v1/*` 和健康检查 |
| `MSR_COOLDOWN_THRESHOLD` | 否 | `3` | 启发式冷却的连续失败阈值 |
| `MSR_COOLDOWN_DURATION` | 否 | `1m` | 启发式冷却时长 |
| `MSR_RESPONSE_HEADER_TIMEOUT` | 否 | `60s` | 上游响应头超时，不限制正常流式总时长 |

## 健康检查与日志

`GET /healthz` 免鉴权。PG 不可用返回 503；Redis 未配置或不可用只显示 `cache=false`，仍返回 200。

```json
{"ready":true,"process":true,"database":true,"cache":true,"configuration":true,"status":"ok"}
```

服务日志不记录请求 body、API Key、Authorization 或缓存值，仅记录 request_id、公开 Downstream 名、协议、Upstream ID、尝试次数、状态和耗时。

## 管理 UI

`frontend/` 是独立 Flutter Windows 应用，包含「上游管理」「组管理」「下游管理」「运行态」「连接设置」五页。两类绑定编辑器都支持添加、解除、上下移动、绑定级启停、保存、还原和脏草稿保护；Downstream 详情提供三级路由 dry-run，Runtime 支持按多组位置和上游过滤。

```bash
cd frontend
flutter run -d windows
```

## 测试

```bash
cd backend
TEST_PG_DSN='postgres://msr:msr@127.0.0.1:5433/msr?sslmode=disable' \
TEST_REDIS_ADDR='127.0.0.1:6380' \
go test -count=1 -p 1 -timeout=120s ./...

go vet ./...

cd ../frontend
flutter analyze
flutter test
flutter build windows
```

完整接口见 [API 参考](docs/api.md)，旧版升级见 [SQLite 迁移指南](docs/migration.md)。
