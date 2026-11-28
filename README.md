# model-surge-relay

独立的 OpenAI / Anthropic 兼容模型网关：用一个公开模型名代表一组上游 Member，按优先级选择同协议端点，直接转发非流式或 SSE 流式请求，并记录冷却、失败与用量。

## 运行架构

```text
Flutter Windows 管理端
        ↓ /admin/*
Go 后端：三协议入口、Group/Member 路由、原生代理、运行态
        ↓
PostgreSQL 16（唯一权威存储） + Redis 7（可降级配置缓存）
```

- PostgreSQL 保存 Group、Member、冷却、失败与累计用量；不使用 SQLite 作为运行降级。
- Redis 仅缓存 Group 和路由配置。未配置、超时或宕机时自动回退 PostgreSQL，不影响模型请求。
- 运行态始终直读直写 PostgreSQL，不经过 Redis。

## 快速开始

```bash
export MSR_GATEWAY_KEY='替换为客户端调用密钥'
export MSR_ADMIN_KEY='替换为独立管理密钥'
docker compose up -d --build
```

Compose 提供 PostgreSQL 16、Redis 7 和后端，网关绑定 `127.0.0.1:8081`。开发环境的 PG/Redis 分别映射到本机 `5433/6380`，生产部署不应公开这些端口。

启动 `frontend/` 下的 Flutter Windows 管理端，在「连接设置」填写 `http://127.0.0.1:8081` 和 `MSR_ADMIN_KEY`，然后创建模型组并添加 Member。

从旧 SQLite 版本升级时，先按 [迁移指南](docs/migration.md) 离线搬迁；新服务不会自动读取或迁移 SQLite。

## 调用模型

Group 的名称就是公开 `model`。Relay 只把请求交给相同协议的 Member，不做跨协议转换。

| 客户端协议 | Relay 端点 | Member `protocol` |
| --- | --- | --- |
| OpenAI Chat Completions | `POST /v1/chat/completions` | `openai_chat` |
| OpenAI Responses | `POST /v1/responses` | `openai_responses` |
| Anthropic Messages | `POST /v1/messages` | `anthropic` |

客户端端点使用 `Authorization: Bearer $MSR_GATEWAY_KEY`：

```bash
curl http://127.0.0.1:8081/v1/chat/completions \
  -H "Authorization: Bearer $MSR_GATEWAY_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"my-group","messages":[{"role":"user","content":"hello"}],"stream":false}'
```

Relay 改写上游地址、认证头和真实 `model`，再按 defaults（缺失才填）→ overrides（强制覆盖）→ strip（点路径最后删除）处理参数。`stream=true` 时逐块转发原生 SSE。`GET /v1/models` 返回已启用 Group 及其支持的协议。

## Group 与 Member

- **Group**：公开模型名、备注和启停状态。
- **Member**：名称、协议、Base URL、可选 API Key、真实模型名、自定义 headers、默认参数、覆盖参数、点路径清除、启停和组内顺序。
- **Runtime**：Member 级冷却、连续失败、请求次数、输入/输出/缓存 tokens 和更新时间。

API Key 可空，以支持无认证上游。读取配置时永不返回 API Key 明文；已有密钥缺省保留，显式空串表示清除。

成员增删改和拖拽先保存为本地草稿，只有「保存整组」才通过一次事务提交。过滤只影响显示，不会删除隐藏成员；过滤状态下禁用拖拽。

## 路由、故障切换与缓存

Relay 按 Member 的 `position` 选择同协议、已启用且未冷却的目标，同一次请求中每个 Member 至多尝试一次。

- 传输错误、401、403、408、429 和 5xx：响应尚未提交时尝试下一 Member。
- 其他 4xx：原样返回，不切换。
- 响应字节一旦提交：不再切换。
- 连续失败达到阈值进入冷却；可信 Retry-After 可立即设置冷却。
- 成功请求清零失败并解除冷却；重置健康保留累计用量。
- Dry-run 只返回候选和排除原因，不访问上游、不写运行态。

Redis 只缓存 Group 与路由快照。路由快照包含上游 API Key，因此 Redis 与 PG 同属秘密存储边界：不得向公网开放、不得记录缓存 value。配置在 PG 提交后删除缓存键，后续读取回填；运行态不缓存。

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
| `MSR_LISTEN` | 否 | `:8080` | 服务监听地址 |
| `MSR_COOLDOWN_THRESHOLD` | 否 | `3` | 启发式冷却的连续失败阈值 |
| `MSR_COOLDOWN_DURATION` | 否 | `1m` | 启发式冷却时长 |
| `MSR_RESPONSE_HEADER_TIMEOUT` | 否 | `60s` | 上游响应头超时，不限制正常流式总时长 |

## 健康检查

`GET /healthz` 免鉴权。PG 不可用返回 503；Redis 未配置或不可用只显示 `cache=false`，仍返回 200。

```json
{"ready":true,"process":true,"database":true,"cache":true,"configuration":true,"status":"ok"}
```

服务日志不记录请求 body、API Key、Authorization 或缓存值，仅记录 request_id、公开模型名、协议、Member ID、尝试次数、状态和耗时。

## 管理 UI

`frontend/` 是独立 Flutter Windows 应用，包含「模型组」「上游管理」「运行态」「连接设置」四页。上游管理聚合全部 Member，支持搜索过滤、新建、编辑、拷贝、启停和删除；模型组页支持 Member 排序、dry-run 和 Member→Runtime 联动。页面常驻并带脏草稿保护。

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

cd ../frontend
flutter analyze
flutter test
flutter build windows
```

完整接口见 [API 参考](docs/api.md)，旧版升级见 [SQLite 迁移指南](docs/migration.md)。
