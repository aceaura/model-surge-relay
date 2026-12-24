# ModelSurge Relay API

独立三协议模型网关的客户端与管理接口。Docker Compose 与 Go 直跑默认将管理面监听在 `:12346`（本机 Base URL 为 `http://127.0.0.1:12346`），公共协议面监听在 `:12347`（本机 Base URL 为 `http://127.0.0.1:12347`）。两个监听仅挂载各自接口与 `/healthz`，不能跨端口访问另一面的路由。

> 当前架构为 **Downstream → Policy → Upstream**。Downstream 名是公开模型名且恰好引用一个 Policy；Policy 是有序上游分组及 relay 调度配置；Upstream 是独立端点。旧 `/admin/groups*` 与 `/admin/downstreams/{id}/groups` 已移除。

## 认证与通用约定

| 范围 | 请求头 | 密钥 |
| --- | --- | --- |
| `/v1/*` | `Authorization: Bearer <key>` | `MSR_GATEWAY_KEY` |
| `/admin/*` | `Authorization: Bearer <key>` | `MSR_ADMIN_KEY` |
| `/healthz` | 无 | 免鉴权 |

两把密钥必须不同。密钥错误或缺失返回 401。请求和响应 JSON 使用 UTF-8；时间为 RFC 3339 UTC；列表空值使用 `[]` 而非 `null`。

管理错误统一为：

```json
{"error":{"code":"invalid_request","message":"native model is required","field":"native_model","retryable":false}}
```

## 客户端接口

### 列出公开模型

```http
GET /v1/models
Authorization: Bearer <gateway-key>
```

返回已启用 Downstream，并根据其唯一 Policy 的有效成员动态推导协议，不包含上游 URL、名称或凭据。新增 `capabilities` 按协议给出 `common`（全员保守交集：`vision`、`supports_off`、`supports_budget` 为 `supported|unsupported|mixed|unknown`，`levels` 与 `effort_names` 在全员能力闭集已知时给交集否则为 `null`）与 `profiles`（真实成员完整能力元组去重，不做 vision × effort 笛卡尔积）。`partial/mixed` 表示并非全员保证。

```json
{"data":[{"id":"fast","name":"fast","object":"model","protocols":["openai_chat"],"capabilities":{"openai_chat":{"common":{"vision":"mixed","levels_known":true,"levels":["low"],"supports_off":"supported","supports_budget":"unknown","effort_names_known":true,"effort_names":["low"]},"profiles":[]}}}]}
```

### 混合分组的能力不兼容规则

Policy 允许包含推理档或识图能力不同的成员。每次请求先解析协议原生的 `has_images` 与推理需求，再与每个上游 `Plan` 的结果匹配：图片只选识图 `supported` 成员（`unknown` 不视为支持）；显式档名只选映射或原生档位声明能承接的成员；无显式需求的请求不按能力过滤。每次重试也在同一合格集合内执行原 12 种策略；能力排除不进入冷却、`tried_ids` 或真实尝试次数 `max_attempts`。

能力静态无候选时返回 HTTP 400 `capability_unsupported`（OpenAI 为 `error.code` + `error.param`，Anthropic 保留 `error.type=invalid_request_error` 并在 `error` 内附 `code`/`param`），上游调用数、游标、tried/attempt、冷却和 pin 均不变。存在合格候选但冷却/配额/已尝试耗尽、达到 `max_attempts` 或真实重试耗尽时返回 503 `no_available_upstream`。上游返回的非 retry 400/422 原状态与 body 透传，不重试、不冷却、不换模型。跨 Downstream 选择、OCR 或降级由 harness 决定。`sticky_failover` 的原 pin 若因能力不足被绕过，本次成功不会覆盖持久 pin。

### 调用三种协议

| 方法与路径 | 协议 | Upstream 匹配值 |
| --- | --- | --- |
| `POST /v1/chat/completions` | OpenAI Chat Completions | `openai_chat` |
| `POST /v1/responses` | OpenAI Responses | `openai_responses` |
| `POST /v1/messages` | Anthropic Messages | `anthropic` |

body 必须为对应协议的原生 JSON，`model` 为 Downstream 名。Relay 只展开该下游唯一 Policy 的成员，先过滤策略、成员、Upstream 启停、协议不匹配、冷却与已尝试项，再按策略顺序执行；同一 Upstream 在一次请求中至多尝试一次。

`failover` 按成员 `position` 故障转移；`round_robin` 通过 PostgreSQL 持久化游标轮换有效候选起点。`mode` 直接保存全部 12 种算法，`config` 统一携带 `max_attempts` 与 `retry_on`；0 表示全部有效候选，其他值限制整次客户端请求尝试数，并仅对 `retry_on` 中的 `transport`、401、403、408、429、5xx 条件切换。单请求内重试复用首次偏移。

选中 Upstream 后，Relay 将 body 中的 `model` 改为 `native_model`，随后依次应用 `defaults`（递归补缺）、推理档映射、`overrides`（递归强制压盖）与 `strip`（按点路径最后删除）。其余请求字段保持原样。

```json
{"model":"fast","messages":[{"role":"user","content":"hello"}],"stream":true}
```

成功响应保持上游状态码、JSON 或 SSE 字节流及非逐跳响应头。流式数据收到后立即 Flush。

| 场景 | 状态 |
| --- | --- |
| Downstream 不存在 | 404 |
| Downstream 禁用 | 403 |
| 请求 JSON 或 `model` 非法 | 400 |
| 没有同协议可用 Upstream | 503 `no_available_upstream` |
| 所有候选在响应前失败 | 503，不泄漏最后一条上游响应或凭据 |

传输错误、401、403、408、429、5xx 可在响应提交前切换；其他 4xx 原样透传。已向客户端写出响应后不再切换。客户端取消会同步取消上游请求。

## 管理接口：Upstream

### 列出或创建

```http
GET /admin/upstreams
POST /admin/upstreams
Authorization: Bearer <admin-key>
```

Upstream 读字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 稳定 UUID |
| `name` | string | 独立显示名 |
| `protocol` | string | `openai_chat` / `openai_responses` / `anthropic` |
| `base_url` | string | HTTP(S) 上游 Base URL |
| `api_key_configured` | bool | 是否已保存密钥；读响应永不返回 `api_key` |
| `logo` | object | 上游标识：`default`、`builtin` 或 `custom` |
| `native_model` | string | 转发给上游的真实模型名 |
| `headers` | object | 非认证自定义请求头 |
| `defaults` | object | 默认参数，与请求体递归合并；客户端已提供的对象键、数组或标量优先 |
| `overrides` | object | 覆盖参数，在推理档映射后递归合并并强制压盖 |
| `efforts` | array<object> | 有序推理档映射 `{name,value}`；`name` 是客户端档或预算阈值，`value` 是上行档、预算或 `none` |
| `effort_format` | string | 上行格式：空为协议内置，或 `openai_chat/openai_responses/anthropic_effort/anthropic_budget/anthropic_adaptive/anthropic_off/gemini_level/gemini_budget` |
| `effort_in` | string | 客户端推理档格式：空为自动，或 `openai_chat/openai_responses/anthropic_effort/anthropic_budget/anthropic_adaptive/anthropic_off` |
| `effort_off` | string | `none` 在 Anthropic 族的写法：空为 `disabled`，或 `between_tools/omit` |
| `effort_budgets` | object<string,int> | 档名到正整数预算的覆盖表；显式映射行中的数字预算优先 |
| `effort_enabled` | bool | 是否读取、转换并重写推理档；旧数据迁移默认为 `false` |
| `strip` | array<string> | 最后执行的点路径清除列表；实际删除后回收变空的中层对象 |
| `routing` | object | 调度元数据：`pricing`、`quota`、`region`、`compliance`、`capabilities`、`tags` |
| `enabled` | bool | 上游全局启停 |
| `created_at` / `updated_at` | time | 时间戳 |

创建示例：

```json
{
  "name":"primary",
  "protocol":"openai_chat",
  "base_url":"https://api.example.com",
  "api_key":"secret",
  "logo":{"kind":"default"},
  "native_model":"gpt-5.2",
  "headers":{"x-tenant":"demo"},
  "defaults":{"temperature":0.6},
  "overrides":{"max_tokens":4096},
  "efforts":[
    {"name":"low","value":"low"},
    {"name":"high","value":"high"}
  ],
  "effort_format":"openai_chat",
  "effort_in":"openai_chat",
  "effort_off":"",
  "effort_budgets":{"low":1024,"high":10000},
  "effort_enabled":true,
  "strip":["metadata.internal_trace"],
  "routing":{
    "pricing":{"currency":"USD","input_micros_per_million":100,"output_micros_per_million":500,"cache_read_micros_per_million":10,"request_micros":0},
    "quota":{"requests_per_minute":600,"tokens_per_minute":1000000,"requests_per_day":10000,"tokens_per_day":20000000},
    "region":"cn","compliance":[],"capabilities":["tools"],"tags":{"quality_tier":"declared"}
  },
  "enabled":true
}
```

POST 返回 201 + UpstreamRead。GET 返回 `{"upstreams":[...]}`。`api_key` 是必填字段，必须手动提交非空、非空白字符串；缺省、空串或纯空白均返回 400 + `field=api_key`。读取响应永不返回密钥明文。

Logo 使用统一对象 `{kind,vendor?,data?,mime?}`。`default` 不携带其他字段；`builtin.vendor` 支持 `anthropic/openai/gemini/kimi/kiro/deepseek/opencode/ark/bailian`；`custom` 使用原始 base64 `data` 和 `mime`，仅支持 PNG/JPEG/WebP 且解码后不超过 256 KiB。缺省 Logo 按 `{"kind":"default"}` 处理，旧数据启动迁移后同样使用默认标识。

推理档与参数定稿顺序为 **defaults → effort → overrides → strip**。`capabilities` 是上游原生能力声明，与转换开关分离：`vision` 与 `reasoning.support`/`supports_off`/`supports_budget` 取 `unknown|supported|unsupported`（缺省 `unknown`）；`reasoning.levels_known=false` 时 `levels` 必须为 `null`，`true` 且 `levels=[]` 表示已知无命名档。`routing.capabilities` 只是 `rule_based` 自由标签，不赋予识图或推理能力。

`effort_enabled` 仅控制**外部原生推理字段**是否进入转换，不拦截显式 Relay 指令。`reasoning_name`（管理端 `effort` 也转为它）和 `reasoning_level` 在开关开启或关闭时都生效：命中 `efforts` 的同名 `Name` 后直接使用该行 `Value` 写入目标格式，禁止把 `Value` 再送 `Coerce`（因此 `low→medium` 与 `medium→high` 并存时 `low` 输出 `medium`）。`off/none` 只有在 `supports_off=supported` 且 `effort_off` 不为 `omit`、目标格式能真实关闭时才兼容，绝不改写成 `low`。数字 `reasoning_level` 必须是合法非负整数，`0` 仅取 `none` 行、`k>=1` 取第 k 行，越界判该候选不支持而不静默钳末行，负数/小数/非数字在入口返回 400。两个扩展键在 overrides 后再次删除，永不发给上游。未指定档时不写 `reasoning_name`，保持上游默认行为。

`routing.pricing` 使用每百万 token 的整数 micros 和请求级 micros，零值表示未知价格；`routing.quota` 的分钟/日请求与 token 限额零值表示不限。配额 token 只计算输入与输出，cache-read 不重复累加。地域、合规、能力和 tags 是管理员声明的静态事实，`quality_tier` 等标签不代表系统执行过 AI 质量评估。旧数据 `routing={}`。

### 查询、修改或删除

```http
GET /admin/upstreams/{id}
PUT /admin/upstreams/{id}
DELETE /admin/upstreams/{id}
```

PUT 接收完整 Upstream 写 DTO，必须手动提交非空 `api_key`；不支持缺省保留或显式空串清除。DELETE 返回 204，并级联删除所有策略成员绑定和该上游运行态，不删除 Policy 或 Downstream 本体。

### 独立启停

```http
PATCH /admin/upstreams/{id}/enabled
Content-Type: application/json

{"enabled":false}
```

列表启停使用独立 PATCH，只接收 `enabled`，返回更新后的 UpstreamRead；不需要、也不接受用空 `api_key` 绕过完整更新校验。

Base URL 去尾部 `/` 后，若已以 `/v1` 结尾则直接追加资源名，否则先补 `/v1`。自定义 headers 不能覆盖 `Authorization`、`x-api-key` 等由 Relay 管理的认证字段。

## 管理接口：Policy

### 策略摘要与聚合 CRUD

```http
GET /admin/policies
POST /admin/policies
GET /admin/policies/{id}
PUT /admin/policies/{id}
DELETE /admin/policies/{id}
```

GET 列表返回 `{"policies":[...]}`，每项包含 Policy 本体及 `upstream_count`、`downstream_count`。GET 详情返回完整聚合，包含有序 `upstreams`。POST 返回 201；PUT 接收完整聚合写 DTO，并在同一 PostgreSQL 事务中替换本体、调度参数和成员顺序。

```json
{
  "name":"fast-pool",
  "note":"主模型池",
  "enabled":true,
  "mode":"round_robin",
  "config":{
    "max_attempts":3,
    "retry_on":["transport","status_429","status_5xx"]
  },
  "upstreams":[
    {"upstream_id":"upstream-2","enabled":true,"weight":1},
    {"upstream_id":"upstream-1","enabled":false,"weight":3}
  ]
}
```

`mode` 直接取下列 12 种算法，不再包含 `custom` 这一层；`config` 可选且不含 order。`max_attempts` 为 0–32，0 表示全部有效候选；`config` 缺省时使用 0 和全部默认切换条件。`max_attempts=1` 可空 `retry_on`，0 或大于 1 时 `retry_on` 不得为空，条件必须去重且只能来自 `transport/status_401/status_403/status_408/status_429/status_5xx`。

`mode` 与选择依据：

| mode | 实际行为 |
| --- | --- |
| `failover` | 按成员位置稳定排序 |
| `sticky_failover` | 按 PG 持久化的最近完整成功上游优先；失败切换并在成功后换钉，恢复不自动回切 |
| `round_robin` | 用持久化游标轮换候选起点 |
| `random` | 按请求级随机种子无放回排序 |
| `weighted_random` | 按成员 weight 加权无放回排序 |
| `weighted_round_robin` | 按 weight 构造公平循环序列并复用游标 |
| `least_inflight` | 每次尝试选择当前进程内在途最少的上游，并列保持成员基序 |
| `adaptive` | 冷启动轮换，采样充足后按 TTFT 与吞吐 EWMA 排序，并周期探索 |
| `quota_aware` | 达到分钟/日请求或 token 限额即排除，其余按配额利用率排序 |
| `cost_first` | 按请求、估算普通输入、缓存读取和输出 token 的整数 micros 成本排序，未知价格置后 |
| `session_affinity` | 有会话键时一致性哈希；无键时使用 `affinity.fallback` |
| `rule_based` | 首条规则条件命中后按上游元数据过滤；默认未匹配即拒绝 |

对应可选配置分别为 `adaptive`、`affinity`、`cost`、`rule`。除同名主模式外，`session_affinity` 的后备为 `adaptive` 或 `cost_first` 时可同时携带对应对象；`rule_based` 未匹配使用全部候选时也可为后备携带这些对象。规则后备支持 `session_affinity`，并可继续按 `affinity.fallback` 携带自适应或成本配置；与当前主模式和后备链无关的对象仍会被拒绝。保存时校验数值、回退、规则条件、RE2 正则与敏感 header。权重范围为 1–10000，缺省为 1；主模式或任一后备为加权策略时读取成员权重。`least_inflight` 是当前进程视图，配额是本网关观测，成本输入 token 是 body 字节数估算，均不代表远端账单或余额。`cost.default_output_tokens` 缺省为 1024；`cost.default_cache_read_tokens` 缺省为 0，表示不估算缓存读取，大于输入估算时按输入量封顶，缓存部分不再重复计普通输入价。启动迁移会把旧 `mode=custom` 转为旧 `custom.order`，保留原尝试、重试和高级配置；固定 failover/round_robin 不变，路由缓存升级为 `msr:v5:routes`。

`sticky_failover` 的活动记录保存在 `policy_active_upstreams`，按 `policy_id + protocol` 唯一。只有完整 2xx 成功才写入；普通错误、传输失败、中断流和客户端取消均不换钉。并发时最后完整成功者成为活动上游。活动项被禁用、冷却、协议不符或已尝试时，仍按剩余成员正常切换；恢复后不因旧优先级自动回切。dry-run 可额外返回 `active_upstream_id` 和候选 `active`，但不修改活动记录。

启用策略至少需要一个 Upstream；同一策略内 Upstream 不可重复。成员数组顺序生成 `position`，成员 `enabled` 只影响当前策略，不改变 Upstream 全局启停。目标不存在、成员重复或任一部分校验失败时整个事务回滚。

策略详情中的成员读结构为 `{upstream_id,enabled,position,upstream}`，`upstream` 是完整 UpstreamRead，不返回 API Key。

DELETE 返回 204。若策略仍被 Downstream 引用，则返回 409，不删除任何数据，并在 `error.details.downstreams` 返回 `[{id,name}]` 引用清单；未引用删除只级联策略成员和轮询游标，不删除 Upstream 或运行态。

## 管理接口：Downstream

### CRUD

```http
GET /admin/downstreams
POST /admin/downstreams
GET /admin/downstreams/{id}
PUT /admin/downstreams/{id}
DELETE /admin/downstreams/{id}
```

Downstream 字段为 `{id,name,note,enabled,policy_id,created_at,updated_at}`，响应另含 `policy:{name,mode,upstream_count}` 摘要。`name` 是唯一的公开模型名，匹配 `[A-Za-z0-9._-]+`；禁用后客户端调用返回 403，改名会影响存量客户端。

POST/PUT 写 DTO 均为完整 `{name,note,enabled,policy_id}`。`policy_id` 必填且必须存在，每个 Downstream 恰好引用一个 Policy，不再接受多策略数组或绑定级启停。POST 返回 201；PUT 返回更新后的 Downstream；DELETE 返回 204，只删除 Downstream，不删除 Policy、Upstream 或运行态。

## Dry-run

```http
POST /admin/downstreams/{id}/dry-run
```

```json
{"protocol":"openai_chat","tried_ids":["upstream-uuid"],"headers":{"x-session-id":"example-session"},"body":{"model":"fast","messages":[],"max_tokens":1024},"seed":42}
```

返回唯一策略的实际执行预览：

```json
{
  "policy_id":"policy-1",
  "policy_name":"fast-pool",
  "mode":"round_robin",
  "effective_order":"round_robin",
  "max_attempts":3,
  "offset":8,
  "seed":42,
  "matched_rule":"",
  "session_key_found":true,
  "candidates":[{
    "id":"upstream-2",
    "name":"backup",
    "protocol":"openai_chat",
    "native_model":"gpt-5.2",
    "position":1,
    "weight":1,
    "inflight":0,
    "policy_id":"policy-1",
    "policy_name":"fast-pool"
  }],
  "excluded":[{
    "upstream_id":"upstream-1",
    "name":"primary",
    "policy_id":"policy-1",
    "policy_name":"fast-pool",
    "reason":"cooling"
  }]
}
```

响应还包含 `scores`（各上游的模式专属评分与判定依据）、`fallback`（实际后备链信息或 `null`）和 `trace`。`trace.schema=1`，结构与请求日志轨迹一致，包含 `route`、`facts`、`context`、`attempts`、`terminal`，可直接用于管理端路由时间线。

`max_attempts=0` 表示不额外限制尝试次数，固定策略也可能返回当前有效候选数作为实际上限。排除原因包括 `disabled`、`policy_disabled`、`binding_disabled`、`protocol_mismatch`、`cooling`、`already_tried`、`quota_exhausted`、`rule_unmatched`、`upstream_metadata_mismatch`，以及能力原因 `vision_unsupported`、`effort_unsupported`、`capability_unknown`（附短 `detail`）。响应还新增 `requirements` 摘要、`requirements_satisfied` 和 `plan_preview`（每成员的 `plan_status`、`mode`、`effective`、`adjusted`）；当静态能力候选为空时 HTTP 仍为 200，但返回 `requirements_satisfied=false` 且 `trace.terminal` 模拟 `status=400`、`error_code=capability_unsupported`。示例 `body` 非空但省略 `model` 时自动补目标 Downstream 名，方便只提交图片或档位片段。Dry-run 不访问上游、不写运行态或在途计数；所有需要游标的策略只读 `CurrentOffset`，不推进 PostgreSQL 游标。示例 headers/body 和会话原值不会出现在响应中，也不得用认证密钥作为示例会话标识。

## 运行态

### 列出

```http
GET /admin/runtime
```

返回所有 Upstream，包括未绑定或尚未产生记录的 Upstream。一个上游可显示多个策略归属：

```json
{
  "runtime":[{
    "upstream_id":"upstream-1",
    "upstream_name":"primary",
    "policy_ids":["policy-1","policy-2"],
    "policy_names":["fast-pool","backup-pool"],
    "enabled":true,
    "has_record":true,
    "cooling":true,
    "cooling_until":"2026-11-28T01:00:00Z",
    "consecutive_failures":3,
    "usage":{"input_tokens":1200,"output_tokens":300,"cache_read_tokens":0,"request_count":1},
    "inflight":2,
    "ttft_ms":123.4,
    "throughput_tps":50.2,
    "window_usage":{"input_tokens":100,"output_tokens":20,"cache_read_tokens":0,"request_count":1},
    "updated_at":"2026-11-28T00:30:00Z"
  }]
}
```

`has_record=false` 时 UI 显示“无记录”。成功请求清失败计数并解除冷却；可信 Retry-After 可立即冷却。共享 Upstream 的健康与用量在所有绑定间共享。`inflight` 是当前进程在途数；`ttft_ms` 和 `throughput_tps` 来自真实样本的 EWMA，未采样时为 null；`window_usage` 是当前 UTC 分钟窗口，日窗口另由调度读取。

### 重置健康状态

```http
DELETE /admin/runtime/{upstream_id}
```

返回 204。清除冷却与连续失败，保留全部用量、性能样本和配额窗口。

## 健康检查

```http
GET /healthz
```

```json
{"ready":true,"process":true,"database":true,"cache":true,"configuration":true,"status":"ok"}
```

PostgreSQL 是唯一权威存储，数据库不可用返回 503。Redis 仅作可降级配置缓存，未配置或不可用时 `cache=false`，但仍返回 200；运行态与轮询游标始终直读直写 PostgreSQL。

## 管理错误码

| code | HTTP | retryable | 含义 |
| --- | --- | --- | --- |
| `unauthorized` | 401 | 否 | 管理密钥错误或缺失 |
| `not_found` | 404 | 否 | Downstream、Policy、Upstream 或引用目标不存在 |
| `invalid_request` | 400 | 否 | 字段、JSON、策略参数或成员数组校验失败 |
| `conflict` | 409 | 否 | 唯一名称冲突或删除仍被引用的 Policy |
| `disabled` | 403 | 否 | Downstream 禁用 |
| `internal_error` | 500 | 是 | 内部失败，底层细节和凭据不外泄 |

## 管理接口：系统设置

```http
GET /admin/settings
PUT /admin/settings
Authorization: Bearer <admin-key>
```

GET 返回 `settings`、只读 `env` 和 `derived`。`settings` 包含 `gateway_key`、`cooldown_threshold`、`cooldown_duration_seconds`、`response_header_timeout_seconds`、`log_retention_days`、`capture_bodies`、`updated_at`。密码类环境变量只返回是否已设置。PUT 全量提交六个可修改字段；校验失败返回字段级 400，成功后新值立即用于后续请求。监听地址、PostgreSQL、Redis、缓存 TTL 与管理密钥只能通过环境变量修改并重启。

`MSR_GATEWAY_KEY`、冷却与响应头超时环境变量只用于首次初始化 `system_settings`；已有设置行后以数据库为准。

## 管理接口：请求日志与路由轨迹

```http
GET /admin/logs/requests
GET /admin/logs/requests/{request_id}
DELETE /admin/logs/requests
```

列表支持 `from`、`to`、`source`、`downstream_id`、`policy_id`、`upstream_id`、`status_class`、`retried`、`request_id`、`cursor`、`limit`。默认每页 50 条，响应含 `items` 与 `next_cursor`。上游筛选按任意一次尝试匹配。详情包含完整 `trace`（schema 版本化）、尝试记录，以及仅在显式开启采集时存在的脱敏请求/响应摘要。DELETE 清空全部请求日志。请求日志异步批量写入，默认保留 7 天；日志失败不影响转发。

## 管理接口：服务日志

```http
GET /admin/logs/service?since=<seq>&limit=<n>&level=<level>&source=<source>
DELETE /admin/logs/service
```

返回 `{entries,next,reset}`。进程内最多保留 2000 条，重启清空；`reset=true` 表示请求的序号早于当前缓冲，调用方应清空本地后重拉。

## 管理接口：用量统计

```http
GET /admin/usage/summary
GET /admin/usage/trend?bucket=auto|hour|day&tz=<IANA>
GET /admin/usage/breakdown?by=downstream|upstream|policy
```

三者支持与请求日志相同的时间和实体筛选。趋势空桶补零；统计按输出 tokens 降序。下游与分组按请求归集，上游按尝试归集。分母为 0 的比率返回 `null`。

## 管理接口：对话

```http
GET|POST /admin/chat/sessions
PATCH|DELETE /admin/chat/sessions/{id}
GET|POST|DELETE /admin/chat/sessions/{id}/messages
```

POST 新建会话无需选择下游和协议；POST 消息通过 `downstream_id`、`protocol` 指定本次发送的路由，可选 `effort` 指定推理档名（空字符串表示“自动/不指定”，不发 `reasoning_name`），可选 `attachments` 为 `[{"mime":"image/png","data":"<无 data: 前缀的 base64>"}]`。附件最多 4 张、单张解码后不超过 4 MiB，MIME 限 PNG/JPEG/WebP/GIF 且校验魔数；支持纯图（`content` 为空字符串）、图文混合，纯图默认标题为“图片对话”。历史无附件时保持字符串 `content`，有附件时按 OpenAI `image_url`、Responses `input_image`、Anthropic base64 `image` 原生块构造并跳过 error 消息；附件在 `attachments` JSONB 中持久化。

发送前先对完整历史+本次输入运行共享 `Plan` 求静态合格候选：若无满足图片与档组合的成员，管理 API 返回 HTTP 400 `{"error":{"code":"capability_unsupported","field":"content|effort","retryable":false}}`，不落 user/error 行。通过预检后进入真实网关（严格选择满足组合的子集），若上游或运行失败仍保存 user 与 `role=error` 并返回 HTTP 200 messages；显式选档成功时助手 `meta` 含 `effective_effort` 和 `effort_adjusted`。会话记录最近一次下游和协议供回显。
