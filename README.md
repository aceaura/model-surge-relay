# model-surge-relay

独立的 OpenAI / Anthropic 兼容模型网关：上游模型中心统一管理协议端点，策略分组通过固定或自定义 relay 规则复用有序上游，下游公开模型各引用一个策略，直接转发三协议非流式或 SSE 流式请求，并记录上游冷却、失败与累计用量。

## 运行架构

```text
Flutter Windows 管理端
        ↓ /admin/*
Go 后端：Downstream → Policy → Upstream 单策略路由、原生代理、运行态
        ↓
PostgreSQL 16（唯一权威存储） + Redis 7（可降级配置缓存）
```

- **Upstream**：独立协议端点，保存名称、协议、Base URL、必填 API Key、真实模型名、Logo、headers、`defaults`、`overrides`、推理档映射、`strip` 和启停。Logo 支持内置厂商、自定义上传和默认 Relay 标识；推理档支持 OpenAI、Anthropic 与 Gemini 输出方言的行式映射、预算转换及关思考策略。
- **Policy**：可复用策略分组，保存名称、备注、调度模式和启停；通过有序绑定引用任意多个 Upstream。`mode` 直接选择故障转移、粘性故障转移、轮询、随机、加权随机/轮询、最少在途、性能自适应、配额感知、成本优先、会话亲和或规则路由，统一携带尝试次数、重试条件和高级配置，不再区分固定与自定义模式。
- **Downstream**：客户端使用的公开 `model`；每个下游只引用一个 Policy，客户端协议端点只沿该策略解析候选。
- Policy ↔ Upstream 绑定独立保存 `enabled` 和 `position`，为 N:N；Downstream → Policy 为 N:1。解除策略成员绑定不会删除 Upstream。
- **Runtime**：按 Upstream 记录冷却、连续失败、请求次数、输入/输出/缓存 tokens 和更新时间；共享上游在所有策略中共享同一份健康与用量，轮询游标独立持久化到 PostgreSQL。

PostgreSQL 保存全部实体、策略配置、绑定、运行态和轮询游标，并以 `system_settings`、`request_logs`、`request_attempts`、`chat_sessions`、`chat_messages` 保存系统设置、请求与尝试日志及控制台对话；不使用 SQLite 作为运行降级。Redis 只缓存单策略路由快照；未配置、超时或宕机时自动回退 PostgreSQL。运行态与游标始终直读直写 PostgreSQL。

## 快速开始

```bash
export MSR_GATEWAY_KEY='替换为客户端调用密钥'
export MSR_ADMIN_KEY='替换为独立管理密钥'
docker volume create model-surge-relay-pgsql-config
docker volume create model-surge-relay-pgsql-data
docker volume create model-surge-relay-redis-config
docker volume create model-surge-relay-redis-data
docker compose up -d --build
```

Compose 提供 PostgreSQL 16、Redis 7 和后端。管理面绑定 `127.0.0.1:12346`，公共协议面绑定 `127.0.0.1:12347`，两个监听仅挂载各自接口和 `GET /healthz`。开发环境的 PG/Redis 分别映射到本机 `5433/6380`，生产部署不应公开这些端口。

存储与 Upstream 一致使用四个外部命名卷：`pgsql-config` 保存 PG 主配置，`pgsql-data` 保存数据目录，`redis-config` 保存 redis.conf，`redis-data` 保存 Redis 数据。配置卷只在缺失时初始化，重建不覆盖管理员修改；四个卷在 `docker compose down` 后仍保留。容器固定命名为 `model-surge-relay-postgres/redis/backend`，不使用 Compose 默认数字后缀。

启动 `frontend/` 下的 Flutter Windows 管理端，首次连接时填写 `http://127.0.0.1:12346` 和 `MSR_ADMIN_KEY`，然后依次：

1. 在「上游」创建独立上游。
2. 在「分组」创建策略分组，勾选、排序上游并直接选择调度模式及其配置。
3. 在「下游」创建公开模型并选择唯一策略。

从旧 SQLite 版本升级时，先按 [迁移指南](docs/migration.md) 离线搬迁。已有旧版 PostgreSQL 数据启动时会执行策略化预检：每个下游必须恰好绑定一个 Group，才能保留 ID 与成员顺序迁移为单 Policy 路由；零分组或多分组会列出名称并拒绝迁移，不会默认选择首组。原禁用下游绑定迁移后仍保持禁用，启动前仍应先备份 PG。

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

路由先过滤策略、成员和 Upstream 的启停、协议与冷却状态，再按策略生成候选。`failover` 按成员 `position` 依次执行；`round_robin` 使用 PostgreSQL 持久化游标轮换起点；所有模式的 `config` 都可统一设置尝试上限和传输、401、403、408、429、5xx 切换条件。`max_attempts=0` 表示全部有效候选。同一 Upstream 在一次请求中至多尝试一次，单请求重试不会重复推进轮询游标。

`mode` 可直接选择 `sticky_failover`、`random`、`weighted_random`、`weighted_round_robin`、`least_inflight`、`adaptive`、`quota_aware`、`cost_first`、`session_affinity` 和 `rule_based`，不再经过 `custom.order`。粘性故障转移按 `policy_id + protocol` 持久化最近完整成功的上游，后续请求优先使用它，失败时才切换并在新上游成功后换钉，原上游恢复不会自动回切。加权使用 Policy 成员 `weight`；Upstream `routing` 保存管理员声明的价格、配额、地域、合规、能力和标签。性能策略使用真实 TTFT/吞吐 EWMA 并周期探索，配额使用本网关分钟/UTC日窗口，成本使用整数 micros 估算；缓存读取 Token 按 `default_cache_read_tokens` 估算，从普通输入量中扣除后使用缓存价，避免重复计费。会话亲和使用一致性哈希，缺失会话键才走回退；规则路由按首条结构化规则匹配请求并过滤元数据，不执行 AI 质量判断。后备链需要的权重、自适应、成本和会话参数与主模式一样可配置，规则未命中也可使用会话亲和，再进入其后备模式。least-inflight 是单进程在途视图，成本 token 是路由估计，不冒充远端账单或余额。

上游 `capabilities` 声明原生识图与推理能力（`unknown/supported/unsupported` 三态，未知不等于不支持），与 `efforts` 参数映射及 `effort_enabled`（仅控制外部原生推理字段转换）分开。混合 Policy 允许成员推理档和识图能力不同：带显式图片或显式档名的请求先在每次调度前过滤出满足该组合的候选，再在候选内运行 12 种策略；静态无候选在预留游标前返回 400 `capability_unsupported`（不推游标、不冷却、不计尝试），候选临时不可用才返回 503。普通上游 400/422 原样透传，不做跨组自动换模型；harness 决定是否换 Downstream、OCR 或降级。`/v1/models` 的 `capabilities` 按协议同时给出 `common` 保守交集和 `profiles` 真实能力元组，避免把不存在的组合伪装成支持。`off/none` 不等于 `low`，显式映射 `Name→Value` 不二次 `Coerce`；`reasoning_name`/`reasoning_level` 在两个开关状态下都生效且在 overrides 后强制删除，不泄漏上游。

Relay 改写上游地址、认证头和真实 `model`，再按 defaults（递归补缺）→ 推理档映射 → overrides（递归强制压盖）→ strip（点路径最后删除）处理参数。推理档可声明客户端输入格式、上游输出格式、有序档位/预算映射和关思考策略。`stream=true` 时逐块转发原生 SSE。

## 故障切换与缓存

- 传输错误、401、403、408、429 和 5xx：响应尚未提交时尝试下一 Upstream。
- 其他 4xx：原样返回，不切换。
- 响应字节一旦提交：不再切换。
- 连续失败达到阈值进入冷却；可信 Retry-After 可立即设置冷却。
- 成功请求清零失败并解除冷却；重置健康保留累计用量。
- Dry-run 在 Downstream 上执行，返回唯一策略、实际顺序、尝试上限、轮询偏移、完整候选和排除原因，不访问上游、不写运行态且不推进游标。

Redis 路由快照包含上游 API Key，因此 Redis 与 PG 同属秘密存储边界：不得向公网开放、不得记录缓存 value。任何策略、成员、下游或 Upstream 配置在 PG 提交后统一失效 `msr:v5:routes`，后续读取回填，避免间接变更留下旧缓存；旧两级 N:N 快照不会被新版路由读取。

API Key 在创建、编辑和拷贝上游时均为必填项，必须手动输入且不能为空白；已有密钥不回显，编辑时需要重新输入。读取配置永不返回 API Key 明文。列表启停使用独立接口，不需要提交密钥。

## 配置项

| 变量 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `MSR_GATEWAY_KEY` | 首次启动 | — | 初始化客户端协议端点 Bearer 密钥；之后由「设置」中的数据库值决定 |
| `MSR_ADMIN_KEY` | 是 | — | `/admin/*` Bearer 密钥，必须与网关密钥不同 |
| `MSR_PG_DSN` | 是 | — | PostgreSQL 16 DSN，唯一权威存储 |
| `MSR_REDIS_ADDR` | 否 | 空 | Redis 地址；空表示完全不使用缓存 |
| `MSR_REDIS_PASSWORD` | 否 | 空 | Redis 密码 |
| `MSR_REDIS_DB` | 否 | `0` | Redis 逻辑库 |
| `MSR_CACHE_TTL` | 否 | `5m` | 配置缓存 TTL，必须为正 |
| `MSR_ADMIN_LISTEN` | 否 | `:12346` | 管理面监听地址，仅挂载 `/admin/*` 和健康检查 |
| `MSR_GATEWAY_LISTEN` | 否 | `:12347` | 公共协议面监听地址，仅挂载 `/v1/*` 和健康检查 |
| `MSR_COOLDOWN_THRESHOLD` | 否 | `3` | 首次初始化冷却阈值；之后由「设置」中的数据库值决定 |
| `MSR_COOLDOWN_DURATION` | 否 | `1m` | 首次初始化冷却时长；之后由「设置」中的数据库值决定 |
| `MSR_RESPONSE_HEADER_TIMEOUT` | 否 | `60s` | 首次初始化上游响应头超时；之后由「设置」中的数据库值决定 |

## 健康检查与日志

`GET /healthz` 免鉴权。PG 不可用返回 503；Redis 未配置或不可用只显示 `cache=false`，仍返回 200。

```json
{"ready":true,"process":true,"database":true,"cache":true,"configuration":true,"status":"ok"}
```

服务日志不记录请求 body、API Key、Authorization 或缓存值，仅记录 request_id、公开 Downstream 名、协议、Upstream ID、尝试次数、状态和耗时。请求日志异步批量写入 PostgreSQL，记录路由候选、评分、排除原因和每次尝试；默认保留 7 天。请求/响应内容采集默认关闭，开启后也只保存脱敏、限长摘要。

## 管理 UI

`frontend/` 是独立 Flutter Windows 应用，管理区依次为「上游」「分组」「下游」，系统区依次为「对话」「用量」「日志」「设置」。上游编辑分“原生能力声明”和“推理参数转换”，分组编辑非阻塞显示混合能力提示；对话支持自动或显式推理档、显式组合冲突提示，以及回形针/Ctrl+V 图片、预览、历史图片持久化回看，并始终走与公共请求相同的能力过滤与真实网关调度。用量汇总请求、tokens、趋势及上游健康；日志记录每个请求的完整路由判定过程；设置可即时修改网关密钥、冷却、超时和日志选项。界面高保真沿用 ModelSurge Upstream 配置中心的翡翠绿主题、分组侧栏、摘要搜索带、HoverCard 卡片与内联分区表单。策略编辑支持上游复选、排序、成员启停和条件式自定义参数；下游提供单策略选择与无副作用 dry-run。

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
