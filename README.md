# model-surge-relay

独立的 OpenAI / Anthropic 兼容模型网关：上游模型中心统一管理协议端点，策略分组（Policy）以 12 种内置调度模式与内联后备排序复用有序上游，下游公开模型各引用一个策略，直接转发三协议非流式或 SSE 流式请求，并提供冷却半开、配额与 RPM/并发限速、用量与成本观测。

## 运行架构

```text
Flutter Windows 管理端
        ↓ /admin/*
Go 后端：Downstream → Policy → Upstream 单策略路由、原生代理、运行态
        ↓
PostgreSQL 16（唯一权威存储） + Redis 7（路由缓存与跨实例 RPM 计数，均可降级）
```

- **Upstream**：独立协议端点，保存名称、协议、Base URL、必填 API Key、真实模型名、Logo、headers、`defaults`、`overrides`、推理档映射、`strip` 和启停。Logo 支持内置厂商、自定义上传和默认 Relay 标识；推理档支持 OpenAI、Anthropic 与 Gemini 输出方言的行式映射、预算转换及关思考策略。
- **Policy**：可复用策略分组，保存名称、备注、调度模式和启停；通过有序绑定引用任意多个 Upstream。`mode` 直接选择故障转移、粘性故障转移、轮询、随机、加权随机/轮询、最少在途、性能自适应、配额感知、成本优先、会话亲和或规则路由，统一携带尝试次数、重试条件、切换退避（`retry_backoff_ms`）、可选细粒度重试 `retry_policy`（按错误类别收紧切换次数上限、指数退避与抖动、`Retry-After` 单次等待预算，401/403 零退避铁律不变）和高级子配置。保存与更新自动生成历史版本（`policy_revisions`），支持版本回滚。
- **Downstream**：客户端使用的公开 `model`；每个下游只引用一个 Policy，可配置主动限速 `rpm` 与单实例并发上限 `max_concurrency`（0 表示不限），客户端协议端点只沿该策略解析候选。
- Policy ↔ Upstream 绑定独立保存 `enabled`、`weight` 和 `position`，为 N:N；创建成员省略 `enabled` 时默认 `true`；Downstream → Policy 为 N:1。解除策略成员绑定不会删除 Upstream。启用中的 Downstream 不允许绑定已停用策略（409 `conflict`）；仍被启用 Downstream 引用的策略拒绝停用或删除（409 `conflict`，`error.details.downstreams` 返回引用清单）。
- **Runtime**：按 Upstream 记录冷却、冷却阶梯档位（`cooldown_level`）与受控原因（`cooldown_reason` 六枚举白名单，绝不存上游错误原文）、凭证指纹（`credential_fingerprint` 仅存 SHA-256 hex，更换 API Key 自动清旧冷却/阶梯并保留累计用量）、连续失败、成功率 EWMA（`success_ewma`）、半开探针租约（`probe_until`）、TTFT/吞吐 EWMA、请求次数、输入/输出/缓存 tokens；共享上游在所有策略与实例间共享同一份 PG 健康与用量，轮询游标持久化到 PostgreSQL。

PostgreSQL 保存全部实体、策略配置、绑定、运行态、轮询游标与策略版本历史；Redis 用于路由快照缓存（`msr:v7:routes`）、跨实例下游 RPM 固定窗口计数与会话亲和 pin（`msr:v7:affinity-pin:`，值仅为 `upstream_id`、键为双层哈希，无 prompt 或会话键明文），Redis 未配置或故障时自动回退 PostgreSQL、进程内本地限速窗口与本地有界 LRU pin。不使用 SQLite 作为运行降级。

**PG 短时故障数据面降级**：PG 不可达（含 `docker pause` 丢包保连的网络黑洞）时数据面不返回 500，而是回退进程内最近一次路由快照、本地互斥游标分配、本地 pin 与本地健康/冷却 overlay（游标/pin/路由回源单次查询有界超时 1.2s，运行态读写与锁清理均有独立超时上限，连接 `ConnectTimeout` ≤2s）。任一 PG 操作超时或连接失败会触发实例共享的 **2s PG 熔断窗口**（不随并发失败顺延），熔断期内直接走本地状态；任一 PG 探测或读写成功（含 `Ping`）立即闭合熔断回到 PG 权威状态（轮询游标、pin、路由均以 PG 为准，本地游标不回写覆盖 PG），并补写积压请求日志。期间 `GET /livez` 保持 200，`GET /healthz` 返回 503 `database:false`。请求日志通过有界异步队列批量写 PG，队列满或写入失败计入 `log_writer.dropped` / `failed_batches`，不影响转发。系统设置在 PG 以 `clock_timestamp()` 时间戳单调同步，各实例默认每 3 秒自动拉取其他实例的修改，无需重启。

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

Compose 提供 PostgreSQL 16、Redis 7 和后端。管理面绑定 `127.0.0.1:12346`（`/admin/*`、`/healthz`、`/livez` 与免鉴权 `/metrics`），公共协议面绑定 `127.0.0.1:12347`（`/v1/*`、`/healthz`、`/livez`）。开发环境的 PG/Redis 分别映射到本机 `5433/6380`，生产部署不应公开这些端口；`/metrics` 只在管理监听口挂载，不对公共协议面开放。

存储与 Upstream 一致使用四个外部命名卷：`pgsql-config` 保存 PG 主配置，`pgsql-data` 保存数据目录，`redis-config` 保存 redis.conf，`redis-data` 保存 Redis 数据。配置卷只在缺失时初始化，重建不覆盖管理员修改；四个卷在 `docker compose down` 后仍保留。容器固定命名为 `model-surge-relay-postgres/redis/backend`，不使用 Compose 默认数字后缀。

启动 `frontend/` 下的 Flutter Windows 管理端，首次连接时填写 `http://127.0.0.1:12346` 和 `MSR_ADMIN_KEY`，然后依次：

1. 在「上游」创建独立上游。
2. 在「分组」创建策略分组，勾选、排序上游并直接选择调度模式及其配置，或先在表单顶部选「场景模板」（高可用主备、会话粘滞高可用、延迟自适应优选、配额均衡、成本优先、会话缓存亲和）一键填入本地草稿（只改模式与调度参数，不改动已选成员及顺序，不自动保存，模板 `retry_on` 默认均不含 401/403）；编辑页可直接对未保存草稿做 dry-run 试算、改前/改后并排对比、查看版本历史与回滚。
3. 在「下游」创建公开模型，选择唯一策略并可配置 RPM/并发上限。

从旧 SQLite 版本升级时，先按 [迁移指南](docs/migration.md) 离线搬迁。已有旧版 PostgreSQL 数据启动时会执行策略化预检：每个下游必须恰好绑定一个 Group，才能保留 ID 与成员顺序迁移为单 Policy 路由；零分组或多分组会列出名称并拒绝迁移，不会默认选择首组。原禁用下游绑定迁移后仍保持禁用，启动前仍应先备份 PG。

## 调用模型

Downstream 的名称就是公开 `model`。Relay 只把请求交给相同协议的 Upstream，不做跨协议转换，也不跨模型或跨 Policy fallback。

| 客户端协议 | Relay 端点 | Upstream `protocol` |
| --- | --- | --- |
| OpenAI Chat Completions | `POST /v1/chat/completions` | `chat_completions` |
| OpenAI Responses | `POST /v1/responses` | `responses` |
| Anthropic Messages | `POST /v1/messages` | `anthropic` |

客户端端点使用 `Authorization: Bearer $MSR_GATEWAY_KEY`：

```bash
curl http://127.0.0.1:12347/v1/chat/completions \
  -H "Authorization: Bearer $MSR_GATEWAY_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"my-downstream","messages":[{"role":"user","content":"hello"}],"stream":false}'
```

路由先过滤策略、成员和 Upstream 的启停、协议、冷却/半开探针占用与能力，再按策略生成候选。`failover` 按成员 `position` 依次选第一个健康候选（排前主上游冷却恢复后自动回切）；`round_robin` 使用 PostgreSQL 持久化游标轮换起点（PG 故障期用本地互斥游标）。所有模式的 `config` 都可统一设置尝试上限 `max_attempts`（0–32，0 表示全部有效候选）、重试条件 `retry_on`（`transport/status_401/status_403/status_408/status_429/status_5xx`）和切换退避 `retry_backoff_ms`（0–10000，0 为立即切换；非 0 时第 n 次切换前退避 `min(retry_backoff_ms*n, 5000ms)` 并响应客户端取消）。同一 Upstream 在一次请求中至多尝试一次，单请求重试只预留一次轮询游标。高级折叠区可开启 `retry_policy`：为 429/401·403/5xx/传输错误/408 分别设置切换次数上限（只收紧不放宽 `retry_on` 与 `max_attempts`，达上限记 `retry.reason=condition_max_retries` 并返回 503）、指数退避（`initial_ms`/`max_ms`/`multiplier`/`jitter_ratio`）及 `Retry-After` 等待预算（提示超过 `max_wait_ms` 立即切换，401/403 始终零退避）。

`mode` 可直接选择 12 种内置算法（含 `sticky_failover`），不再经过 `custom.order`：
- `sticky_failover` 按 `policy_id + protocol` 持久化最近完整成功的上游，失败切换并在新上游完整成功后换钉，原上游恢复不自动回切。
- `adaptive` 综合 TTFT/吞吐 EWMA 与成功率 EWMA（按 `half_life_seconds` 默认 300s 做时间半衰期衰减）打分，冷启动采用限比例探索而非全员冷优先轮转，持续失败的冷上游不会反复抢占首选；可选 `performance_margin`（0–50，默认 0）把有效时延评分在最优值 `(1+margin/100)` 以内的 warm 近优候选块按游标位次轮询打散，避免所有请求同时涌向单一最优实例，margin 为 0 时顺序与说明与旧版完全一致。
- `quota_aware` 使用本网关 PG 分钟/UTC 日窗口并合并进程内预留 token 估算，超额硬排除。
- `cost_first` 使用上游 `routing.pricing` 声明的整数 micros 估算成本：缓存读价 `cache_read_micros_per_million` 为 0 时回退普通输入价；未指定 `cost.currency` 时只与最高频参考币种比较（不跨币种混比），溢出候选排尾而不让整个选择报 503。成本、配额均为本网关观测/声明值，不冒充厂商账单或余额。
- `session_affinity` 使用 rendezvous 一致性哈希；会话键按「显式 `affinity.headers` → 显式 `affinity.body_paths` → 内置默认会话头/字段 → 可选 `auto_prefix_hash` 稳定前缀哈希（默认关闭，默认 `min_prefix_chars=4000`、`max_prefix_chars=32768` rune）」优先级解析，未找到会话键时进入 `affinity.fallback` 后备排序。开启 `pin_enabled`（三态，默认跟随 `auto_prefix_hash`）后，完整 2xx 成功会把 `upstream_id` 写入 Redis pin（`idle_ttl_seconds` 默认 3600 秒滑动过期、只在成功时续期，`scope_by_downstream` 默认 true 按策略+下游隔离；Redis 故障降级本地 10 万条 LRU）；下次请求把健康被 pin 上游提至候选首位（其余 rendezvous 相对顺序不变），被 pin 上游冷却/不可用/非成员时自动顺延照常切换（绝不 `SkipRetryOnFailure`、普通失败不覆盖 pin，4xx/5xx/取消/断流均不写 pin），pin 绑定上游即固定其 `native_model`。`affinity` 同样可用于 `rule_based` 的后备链；dry-run 返回 `affinity_key_source`/`affinity_pin_enabled`/`affinity_pin_hit`/`affinity_key_hash` 等只读诊断字段，前端策略表单与 dry-run 面板提供对应配置和中文来源/pin 状态摘要。真实 Windows UI 隔离冒烟纳入本轮收尾统一执行。
- `rule_based` 支持首条命中规则过滤成员元数据，`timezone`（默认 `Local`）下 `hour`/`weekday`/`time` 时段条件、`output_tokens`（协议归一声明输出上限：`chat_completions` 依次取 `max_completion_tokens`/`max_tokens`，`responses` 取 `max_output_tokens`，`anthropic` 取 `max_tokens`，仅认 >0 整数；未声明时 `found=false`，除 `exists` 外含 `neq` 在内的比较一律不命中）与 `message_count`（消息条数：优先 `body.messages` 次 `body.input`，数组取长度、非空字符串计 1、空串计 0；能精确解析脱敏占位符 `"[N items]"`/`"[1 item]"`/`"[0 items]"`，实时请求与离线历史回放结果一致）两类非负整数来源、`percent`（0 或 100 为全量，1–99 为确定性灰度桶）灰度分流、`continue_on_empty`（命中但滤空时继续下一条规则；仍未有非空候选则走 `fallback_order`）。未命中按 `unmatched`（`reject`/`all`）处理。规则与亲和配置的敏感 header、JSON Pointer、数值比较值类型（新来源只收非负整数 JSON number，拒绝字符串数值/负数/小数）、RE2 正则、时区、权重与回退白名单均由**后端在保存时强制校验**，非法返回 400 `invalid_request`。`rule_based` 的 dry-run（策略草稿、对比两侧、已保存下游）额外返回 `rule_trace` 逐条判定明细（每条规则的 `reached`/`conditions_met`/`percent_passed`/`percent_bucket`/`where_matched_count`/`outcome` 与逐条件 `expected`/`actual`/`found`/`matched`/`reason`），前端规则编辑器支持直接选用「输出 token 上限」「消息条数」，dry-run 面板与策略对比视图用中文逐条展示命中/未命中原因。离线回放复用同一选路函数，`output_tokens`（取 `trace.facts.declared_output_tokens`）与 `message_count`（脱敏占位符精确还原条数）均可精确重放，不引入任何用户脚本沙箱，解释器仅在 `Explain=true` 时只读构建、绝不改变选路结果。

内联后备在同一候选集上选前排序，最深 2 跳（`rule_based → session_affinity → 9 种基础序`），不跨 Policy。`explain` 与 dry-run 只读计算，不改变候选顺序或覆盖后备原因；`fallback.reason` 用 `" -> "` 连接规范原因码（`rule_unmatched`、`rule_empty_candidates`、`session_key_not_found`），`effective_order` 返回实际完成排序的内层 mode。

上游 `capabilities` 声明原生识图与推理能力（`unknown/supported/unsupported` 三态，未知不等于不支持），与 `efforts` 参数映射及 `effort_enabled`（仅控制外部原生推理字段转换）分开。能力预检基于应用完整参数管线 `defaults → effort → overrides → strip` 后的最终 body 评估推理档（overrides/strip 改写后会被正确复核），图像需求始终按原始请求判定。静态能力无候选在预留游标前返回 400 `capability_unsupported`（不推游标、不冷却、不计尝试、不记 `tried`）；存在合格候选但临时不可用或重试耗尽才返回 503 `no_available_upstream`。普通上游非重试 4xx 原样透传，不做跨组自动换模型；harness 决定是否换 Downstream、OCR 或降级。`/v1/models` 的 `capabilities` 按协议同时给出 `common` 保守交集和 `profiles` 真实能力元组。`off/none` 不等于 `low`，显式映射 `Name→Value` 不二次 `Coerce`；`reasoning_name`/`reasoning_level` 在开关两种状态下都生效且在 overrides 后强制删除，不泄漏上游。

Relay 改写上游地址、认证头和真实 `model`，再按 defaults（递归补缺）→ 推理档映射 → overrides（递归强制压盖）→ strip（点路径最后删除）处理参数。`stream=true` 时逐块转发原生 SSE。

## 健康反馈、故障切换、限速与缓存

- **重试与冷却解耦**：`retry_on` 只决定是否本次换上游重试；传输失败、429、5xx、流中断与流空闲超时无论是否勾选 `retry_on` 都计入上游健康（连续失败、`success_ewma` 与冷却判断）。HTTP 401/403 归为权限类冷却（达到 `max(threshold,2)` 次才冷却，时长 `min(cooldown_duration, 30s)` 且下限 5s）；非重试普通 4xx（如 400/404）只记用量窗口，不惩罚上游健康。上游建议退避时间按 `retry-after-ms` → `x-ms-retry-after-ms` → `Retry-After` 优先级解析（显式 `Retry-After` 不被窗口 reset 提示头放大；无显式头时才取 reset 提示中最早的未来时间），在未配置 `retry_policy` 时仅作冷却参考（24h 可信上限，对 401/403/408/429/5xx 无论是否勾选 `retry_on` 均生效），不影响切换前退避；配置 `retry_policy` 且 `respect_retry_after=true` 时非 401/403 的未提交切换退避按 `max_wait_ms` 预算尊重该提示。
- **响应提交与流中断**：响应字节一旦提交绝不切换上游。已提交的 SSE/响应流未收到协议完成标记即断开（`response_interrupted`）或超过 `stream_idle_timeout_seconds` 无新字节（`stream_idle_timeout`），均不计成功：日志 `status_class="upstream_error"`（即使 HTTP 状态已是 200）、`error_code` 记对应原因，`consecutive_failures + 1` 且 `success_ewma` 按失败样本更新，但不切换上游。客户端主动取消记 `canceled`（`status=0`、`error_code=client_canceled`），不冷却上游。
- **冷却与半开单探针**：连续失败达到阈值或可信 `Retry-After` 进入冷却，冷却记录存于 PG `upstream_runtime` 按 `upstream_id` 跨策略共享（上游行本身绑定唯一 `protocol + native_model`）。冷却到期进入半开（`half_open=true`），单请求执行前通过 PG 原子 `probe_until` 租约（TTL 30s）抢占唯一探针名额，并发请求只放 1 个探针到该上游，其余避开它选择其他候选；探针成功立即关闭冷却清零失败，探针失败按原档位重新冷却（无视阈值、不升档）。PG 故障期改用进程内互斥租约兜底。
- **冷却阶梯、原因维度与换 Key 清账**：基础档（`level=0`）冷却严格等于 `cooldown_duration`（零抖动，历史行为不变）；冷却过期后同原因再次触发冷却逐级升档（倍率 `2^min(level,5)`、确定性 SHA-256 抖动 `[0,20%)`、上限 8 档、总封顶 15 分钟），不同原因重置回基础档并更新原因。`cooldown_reason` 仅取 `rate_limit`/`permission`/`upstream_5xx`/`transport`/`stream_idle`/`manual` 六枚举，绝不存上游错误原文。带尝试开始时间的失败若在冷却前已发出（在途/并发）：冷却期内保持原截止时间不重启不顺延不升档，冷却过期后才迟到则不重启冷却也不升档；探针失败原档 hold；非探针 401/403 权限冷却维持 `[5s,30s]` 独立限幅与 `max(threshold,2)` 阈值、触发时档位归 0 不混升档（半开探针 401/403 优先按探针原档 hold 重冷却并记 `permission` 原因）；可信 `Retry-After` 精确生效不放大不升档。完整成功或 `DELETE /admin/runtime/{id}` 清零阶梯但保留指纹与用量。保存 Upstream 时 API Key 的 SHA-256 指纹变化会在同事务清除旧冷却/阶梯/失败数/EWMA 并写入新指纹（不新建无记录行、保留 `updated_at` 与累计用量；仅改名或启停切换不清账）；换 Key 前旧凭证的迟到成功/失败与断网未重放旧失败只记已响应用量，绝不冷却新凭证。健康页展示「档位 / 原因」中文标签，策略表单在 `failover`/`sticky_failover` 下明示恢复回切差异（`failover` 自动回切排前恢复上游，`sticky_failover` 保持切换后成功上游不自动回切）。
- **下游主动限速**：Downstream `rpm`（0–1,000,000，跨实例共享 Redis 分钟桶；Redis 故障降级单实例本地窗口，本地计数与并发锁按 `downstreamID` FNV-1a 哈希分为固定 64 分片消除单大锁热点，分片间各下游预算互不干扰；**拒绝不占额**，超限拒绝本身不再推高 Redis 或本地窗口计数）与 `max_concurrency`（0–100,000，单实例在途门控，并发满拒绝同样不消耗 RPM）任一超限即返回 429 `rate_limit_exceeded` 及 `Retry-After`、`X-RateLimit-Limit`（仅 RPM>0 时）、`X-RateLimit-Remaining: 0` 响应头；限速发生在游标预留与候选选择之前，不推游标、不选上游、不请求上游，日志 `status_class="rejected"`、`attempts=0`。
- **热路径分片与观测窗口批量落库**：上游在途数与预估 token 预占采用 32 分片 `atomic.Int64`（计数器指针常驻不删除避免 ABA，释放 `sync.Once` 幂等）；网关选路热路径读 `StatesForRouting`（每次新鲜读 PG `upstream_runtime`，不跨请求缓存冷却/半开态以保证半开单探针与多实例即时性，PG 熔断期短路本地镜像）与 `QuotaUsageForRouting`（250ms PG 窗口快照 + 本地 `pendingWindows` 叠加 + 断网未重放增量叠加 + 在途预留合并，并发刷新用非阻塞 `TryLock` stale-while-revalidate，不每请求同步刷窗口）。分钟/UTC 日纯观测窗口 `upstream_usage_windows` 按原始 `op.at` UTC 桶在本地聚合后每 250ms 用 `UNNEST` 单事务 `ON CONFLICT` **累加**落库（绝不盲写绝对值覆盖其他实例），提交后按已提交量精确相减、失败整批保留；`States(ctx)`/`CurrentUsageWindows` 等强一致读先 flush 本实例 `pendingWindows` 并叠加未提交部分。`upstream_runtime` 累计用量、冷却/阶梯、健康 EWMA 与探针租约始终同步事务写 PG；断网 `unflushed` 重放在重放事务内补写窗口，在线 `pendingWindows` 与重放窗口严格二选一不双计。进程意外退出最多损失一个刷新周期（≤250ms）内尚未落库的**纯窗口观测增量**，累计用量与健康状态不受影响。跨实例纯窗口计数在各实例刷入 PG 前存在最多约一个批量周期的可见延迟，收敛后各实例读值精确一致。
- **重试与 TTFB 统计口径**：`request_logs.attempts` 与 `request_attempts` 只包含真实发起的上游尝试（`attempts=0` 时 `attempts` 列表为 `[]`）。只有后面真正发起了下一次 attempt，前一行 `retried` 才为 `true`（到达 `max_attempts` 而未重试的末次失败 `retried=false` 且 `retry_reason="max_attempts"`，无剩余候选为 `"no_candidates"`）。顶层 `ttfb_ms`、`upstream_id`、`upstream_name` 取最终产生对外结果的尝试（如先 50ms 502 再 1.2s 200，顶层 TTFB 记约 1200ms 而非 50ms），未拿到首字节的尝试 `ttfb_ms` 为 `null`。
- **Dry-run**：支持已保存下游 `POST /admin/downstreams/{id}/dry-run`、未保存草稿 `POST /admin/policies/dry-run` 与改前/改后对比 `POST /admin/policies/dry-run-compare`。返回候选 `rank`、可空 `score`、非空中文 `reason` 与 `explanation`、完整排除列表（含中文 `reason_label`）、`effective_sequence`、`fallback` 与实际 `effective_order`；绝不写 PG（不推游标、不改 pin/在途/探针租约），绝不访问任何上游 URL。
- **离线历史回放（替代烧钱影子流量）**：`POST /admin/policies/dry-run-replay` 以未保存草稿（或已保存 `policy_id` 配置）回放 `request_logs` 中最近 `since_hours`（1–720，默认 24）小时内按 `policy_id`/`downstream_id` 过滤的最多 `limit`（1–100，默认 50）条历史请求，用历史 `trace` 的候选/游标偏移/随机种子/活动上游与脱敏 `request_body` 重放草稿选路，输出首选变化率、共同候选（≥2）相对顺序变化率、无可用候选计数与逐条历史/回放对照，并显式返回 `limitations` 近似口径说明（健康/配额为当前快照、脱敏 body、空 header/text、伪会话键哈希不读当前 pin；草稿含 `header`/`text` 规则时追加专项提示）。与真影子流量不同，它**零厂商配额与费用消耗**、不占游标、不写 pin、不访问上游；策略表单「草稿试算与改前对比」内可直接填过滤条件运行并查看汇总与逐条对照。
- **缓存键与一致性**：Redis 路由快照包含上游 API Key，因此 Redis 与 PG 同属秘密存储边界，不得向公网开放或记录缓存 value。当前路由缓存键为 `msr:v7:routes`（含 Downstream `rpm`/`max_concurrency`）；任何策略、成员、下游或 Upstream 配置在 PG 提交后统一失效该键并立即生效后续读取，不依赖缓存 TTL。旧 `msr:v2`–`msr:v6` 路由快照一律不再读取。会话亲和 pin 键前缀为 `msr:v7:affinity-pin:`（键为含 `policyID` 与可选 `downstreamID` 的双层 SHA-256 hex，值为 `upstream_id`，不含 prompt 或会话键明文），不走路由快照失效，按 `idle_ttl_seconds` 滑动 TTL 自然过期。

API Key 在创建、编辑和拷贝上游时均为必填项，必须手动输入且不能为空白；已有密钥不回显，编辑时需要重新输入。读取配置永不返回 API Key 明文。列表启停使用独立接口，不需要提交密钥。

## 配置项

| 变量 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `MSR_GATEWAY_KEY` | 首次启动 | — | 初始化客户端协议端点 Bearer 密钥；之后由「设置」中的数据库值决定 |
| `MSR_ADMIN_KEY` | 是 | — | `/admin/*` Bearer 密钥，必须与网关密钥不同 |
| `MSR_PG_DSN` | 是 | — | PostgreSQL 16 DSN，唯一权威存储 |
| `MSR_PG_MAX_CONNS` | 否 | `32` | PostgreSQL 连接池最大连接数（≥1） |
| `MSR_PG_MIN_CONNS` | 否 | `4` | PostgreSQL 连接池最小空闲连接数（0 至 `MSR_PG_MAX_CONNS`） |
| `MSR_REDIS_ADDR` | 否 | 空 | Redis 地址；空表示不使用 Redis 缓存与分布式 RPM |
| `MSR_REDIS_PASSWORD` | 否 | 空 | Redis 密码 |
| `MSR_REDIS_DB` | 否 | `0` | Redis 逻辑库 |
| `MSR_CACHE_TTL` | 否 | `5m` | 配置缓存 TTL，必须为正 |
| `MSR_ADMIN_LISTEN` | 否 | `:12346` | 管理面监听地址，挂载 `/admin/*`、`/healthz`、`/livez`、`/metrics` |
| `MSR_GATEWAY_LISTEN` | 否 | `:12347` | 公共协议面监听地址，挂载 `/v1/*`、`/healthz`、`/livez`（不挂 `/metrics`） |
| `MSR_COOLDOWN_THRESHOLD` | 否 | `3` | 首次初始化冷却阈值；之后由「设置」中的数据库值决定 |
| `MSR_COOLDOWN_DURATION` | 否 | `1m` | 首次初始化冷却时长；之后由「设置」中的数据库值决定 |
| `MSR_RESPONSE_HEADER_TIMEOUT` | 否 | `60s` | 首次初始化上游响应头超时；之后由「设置」中的数据库值决定 |

## 健康检查、指标与日志

- `GET /livez`（两个监听口，免鉴权）：纯进程存活探针，不访问 PG/Redis，始终快速返回 `200 {"status":"ok","process":true}`，适合作为容器 `liveness`。
- `GET /healthz`（两个监听口，免鉴权）：就绪探针，PG Ping 有界超时 1.5s。PG 不可用返回 503（`database:false`），Redis 未配置或不可用只显示 `cache=false`，不影响 `ready`：

  ```json
  {"ready":true,"process":true,"database":true,"cache":true,"configuration":true,"status":"ok"}
  ```

- `GET /metrics`（仅管理监听口，免鉴权）：Prometheus 文本格式，暴露进程存活、PG 可达性、策略近 15 分钟窗口请求数/成功率/重试率（`attempts > 1`）/换钉次数/TTFT P50/P95/估算成本、上游尝试成功率/冷却触发次数/换入次数/估算成本、当前分钟与日窗口配额利用率，以及异步日志队列 `msr_reqlog_queue_depth`、`msr_reqlog_dropped_total`、`msr_reqlog_failed_batches_total`。成本按声明 micros 价估算（缓存读价为 0 回退输入价），按 `currency` 标签区分不混币；同时暴露 `msr_policy_cache_savings_micros` 与 `msr_upstream_cache_savings_micros`（`clamp(cache_read,0,input) × max(0, input_price − effective_cache_price)`，缓存价 0 回退输入价时节省为 0，负差不计）估算缓存命中节省，同样按 `currency` 分标签不混币；PG 聚合结果已内置 5s 进程内缓存（PG 不可达时 1s 降级缓存；任一聚合查询失败或中途中断时置 `msr_pg_snapshot_complete 0`，避免把「指标采集坏了」误读为「没有流量」，残缺快照仍按 5s 缓存以免在 PG 过载时放大重聚合频率）与互斥单飞防高频抓取雪崩，不再降短至 1–2s 以免提高 PG 聚合频率；PG 故障时 `/metrics` 仍返回 200 且 `msr_postgres_up 0`。

服务日志不记录请求 body、API Key、Authorization 或缓存值，仅记录 request_id、公开 Downstream 名、协议、Upstream ID、尝试次数、状态和耗时。请求日志异步批量写入 PostgreSQL，记录路由候选、评分、排除原因和每次真实尝试（含上游名称与 `retry_reason`）；对齐 Upstream 长期保留直至显式清空，不按天自动清理。请求/响应内容采集对齐 Upstream 常开、不作为配置项，只保存脱敏、限长摘要。`status_class` 五值口径：`success`（完整成功）、`client_error`（非 401/403/429 的 4xx）、`upstream_error`（429/5xx/503 `no_available_upstream` 以及 `response_interrupted`/`stream_idle_timeout`，含 HTTP 200 的断流）、`rejected`（401/403 与下游自身限速 429 `rate_limit_exceeded`）、`canceled`（`status=0` 客户端取消）。

普通 4xx 透传（`client_error`）在**纯 UI 展示层**细分中文语义：列表状态列显示「请求参数/格式错误」「模型或接口路径不存在」「请求处理超时」「参数语义校验未通过」等具体短标签（悬停显示原因与去向说明），详情抽屉显示语义说明卡与「客户端错误语义」项，终止原因展示「透传上游客户端错误（流程结束）」而非笼统的「正常完成」，并明确告知「网关已将上游响应原样透传给客户端，未切换其他上游重试、未冷却上游、未惩罚失败率（仅记录已发生用量）」。401/403（`rejected`）与 429（`rejected`/`upstream_error`）不混入透传口径。该展示增强不改变后端 `status_class` 五值枚举、`error_kind`、冷却规则、`RecordUsageOnly` 健康中立行为或任何转发决策。

## 管理 UI

`frontend/` 是独立 Flutter Windows 应用，管理区依次为「上游」「分组」「下游」，系统区依次为「对话」「用量」「日志」「设置」。上游编辑分“原生能力声明”和“推理参数转换”，分组编辑非阻塞显示混合能力提示；对话支持自动或显式推理档、显式组合冲突提示，以及回形针/Ctrl+V 图片、预览、历史图片持久化回看，并始终走与公共请求相同的能力过滤与真实网关调度。用量页提供汇总、趋势、按上游/分组/下游分布及「分组效果横比」表（重试率、换钉率、TTFT P50/P95、估算成本、缓存节省、缓存命中率；成本与缓存节省均按 `costs` 逐币种分行展示，多币种绝不混加，顶层 `estimated_cost_micros`/`currency` 仅在单一币种桶时作兼容投影）；「分组效果横比」下方提供确定性「调参建议卡」（可选近 15 分钟 / 近 1 小时 / 近 24 小时短窗口，按 `from/to` 拉取窗口聚合与 `policy-comparison` 横比）：成员指标明确采用 `by=upstream` 窗口聚合的尝试次数、尝试成功率与平均单次尝试耗时（非 TTFT P95、非逐分钟连续序列，非厂商账单或 SLA），实时冷却状态单独取 `/admin/runtime`（获取失败仅降级冷却类建议并提示，不拖垮窗口统计），样本量 ≥10 且按浮点容差判定成员提速（仅 `failover`/`sticky_failover`，次位平均尝试耗时低 ≥30% 且成功率不更低则交换前二启用成员位置）、成员成功率偏低（低于同组合格最佳兄弟 ≥10 个百分点：加权模式权重减半向下取整且下限 1 转人工，顺序敏感模式与后方最近启用成员交换，其余模式仅给人工提示）、实时冷却核查（附中文冷却原因与跳上游运行态入口，不自动调权）与分组横比落后（不建议跨分组改道），每张建议独立展示证据与变更说明。「一键填入草稿」只预填既有策略编辑表单的成员顺序/权重（跳转前核对 `updated_at` 版本未变才填入，不一致拒填防覆盖），绝不自动保存或定时改权重；预填后提示未保存并默认展开 dry-run 改前/改后对比，由用户手动保存走 `PUT /admin/policies/{id}` 生成 `policy_revisions` 版本、可一键回滚。日志列表与详情按 `status_class` 着色（200 但 `upstream_error` 标红/橙），尝试行显示上游名称与中文原因码。分组页支持草稿 dry-run、改前/改后并排对比、版本历史与一键回滚、成员 `enabled` 缺省启用与停用引用冲突提示；下游页支持单策略选择、RPM/并发上限与 dry-run；设置页提供流空闲超时、日志写入队列统计与丢弃告警。界面沿用与 Relay LOGO 一致的**蓝紫品牌主题**、分组侧栏、摘要搜索带、紧凑双行 HoverCard 卡片与内联分区表单。

```bash
cd frontend
flutter run -d windows
```

## 测试

普通本地测试（未设置 `TEST_PG_DSN`/`TEST_REDIS_ADDR` 时真实 PG/Redis 集成用例会按 `testenv` 约定 `t.Skip`，因此本地全绿不等于集成测试跑过）：

```bash
cd backend
TEST_PG_DSN='postgres://msr:msr@127.0.0.1:5433/msr?sslmode=disable' \
TEST_REDIS_ADDR='127.0.0.1:6380' \
go test -count=1 -p 1 -timeout=30m ./...

go vet ./...

cd ../frontend
flutter analyze
flutter test
flutter build windows
```

**固化全量验收（真 PostgreSQL 16 + Redis 7 容器，`-race`，0 SKIP 硬门禁）**：本机无 gcc 也可直接运行，脚本复用本地 `golang:1.25` 镜像（自带 gcc）挂载仓库只读目录，在隔离 Docker 网络 `msr-hardening-net` 上使用专用测试容器 `msr-hardening-pg`/`msr-hardening-redis`（拒绝操作名称含 `model-surge-relay` 的生产容器）：

```bash
# 真 PG16/Redis7 下 go test -race -count=1 -p 1 -v ./...，并以 exit code 校验
# 0 DATA RACE、0 FAIL、0 SKIP、包全 ok；--bench 追加 PG 热行/States 基准测试
scripts/verify-race.sh --ensure-infra --bench

# 真实编译产物 PG 黑洞（docker pause 专用 msr-failover-pg）故障冒烟：
# /livez 200、/healthz 503 database:false 有界响应、数据面持续 200、恢复后日志补写与 msr_postgres_up 1
scripts/smoke-pg-outage.sh
```

脚本强制 `-p 1` 串行执行包测试的原因：`testenv` 按测试二进制文件名哈希选择 Redis DB（`hash % 16`）并在建环境时清空该 DB 的 `msr:*` 测试键，不同包若哈希碰撞到同一 DB 并行执行会互相删键。多实例场景另有 `backend/settings/sync_integration_test.go`（跨实例设置 3 秒内同步）与 `e2e`/`gateway` 多实例并发粘性换钉测试覆盖。

完整接口见 [API 参考](docs/api.md)，旧版升级见 [迁移指南](docs/migration.md)，竞品逻辑优点与演进路线见 [竞品演进路线](docs/competitive-roadmap.md)。
