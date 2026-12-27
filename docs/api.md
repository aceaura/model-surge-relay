# ModelSurge Relay API

独立三协议模型网关的客户端与管理接口。Docker Compose 与 Go 直跑默认将管理面监听在 `:12346`（本机 Base URL 为 `http://127.0.0.1:12346`），公共协议面监听在 `:12347`（本机 Base URL 为 `http://127.0.0.1:12347`）。管理监听挂载 `/admin/*`、`/healthz`、`/livez` 与 `/metrics`；公共协议监听挂载 `/v1/*`、`/healthz`、`/livez`（不挂 `/metrics`）。两个监听不能跨端口访问另一面的路由。

> 当前架构为 **Downstream → Policy → Upstream**。Downstream 名是公开模型名且恰好引用一个 Policy；Policy 是有序上游分组及同协议调度配置；Upstream 是独立端点。旧 `/admin/groups*` 与 `/admin/downstreams/{id}/groups` 已移除。Relay 只做同协议转发，不做跨协议转换或跨模型 fallback。

## 认证与通用约定

| 范围 | 请求头 | 密钥 |
| --- | --- | --- |
| `/v1/*` | `Authorization: Bearer <key>` | `MSR_GATEWAY_KEY`（运行时以 `system_settings` 中同步后的值为准） |
| `/admin/*` | `Authorization: Bearer <key>` | `MSR_ADMIN_KEY` |
| `/healthz`、`/livez` | 无 | 免鉴权（两个监听均挂载） |
| `GET /metrics` | 无 | 免鉴权（仅管理监听挂载，供内网 Prometheus 抓取） |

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
{"data":[{"id":"fast","name":"fast","object":"model","protocols":["chat_completions"],"capabilities":{"chat_completions":{"common":{"vision":"mixed","levels_known":true,"levels":["low"],"supports_off":"supported","supports_budget":"unknown","effort_names_known":true,"effort_names":["low"]},"profiles":[]}}}]}
```

### 混合分组的能力不兼容规则

Policy 允许包含推理档或识图能力不同的成员。每次请求先解析协议原生的 `has_images` 与推理需求，再与每个上游 `Plan` 的结果匹配：图片只选识图 `supported` 成员（`unknown` 不视为支持）；显式档名只选映射或原生档位声明能承接的成员；无显式需求的请求不按能力过滤。每次重试也在同一合格集合内执行原 12 种策略；能力排除不进入冷却、`tried_ids` 或真实尝试次数 `max_attempts`。

能力静态无候选时返回 HTTP 400 `capability_unsupported`（OpenAI 为 `error.code` + `error.param`，Anthropic 保留 `error.type=invalid_request_error` 并在 `error` 内附 `code`/`param`），上游调用数、游标、tried/attempt、冷却和 pin 均不变。存在合格候选但冷却/配额/已尝试耗尽、达到 `max_attempts` 或真实重试耗尽时返回 503 `no_available_upstream`。上游返回的非 retry 400/422 原状态与 body 透传，不重试、不冷却、不换模型。跨 Downstream 选择、OCR 或降级由 harness 决定。`sticky_failover` 的原 pin 若因能力不足被绕过，本次成功不会覆盖持久 pin。

### 调用三种协议

| 方法与路径 | 协议 | Upstream 匹配值 |
| --- | --- | --- |
| `POST /v1/chat/completions` | OpenAI Chat Completions | `chat_completions` |
| `POST /v1/responses` | OpenAI Responses | `responses` |
| `POST /v1/messages` | Anthropic Messages | `anthropic` |

body 必须为对应协议的原生 JSON，`model` 为 Downstream 名。Relay 只展开该下游唯一 Policy 的成员，先过滤策略、成员、Upstream 启停、协议不匹配、冷却/探针租约占用与已尝试项，再按策略顺序执行；同一 Upstream 在一次请求中至多尝试一次。

`failover` 按成员 `position` 故障转移；`round_robin` 通过 PostgreSQL 持久化游标轮换有效候选起点（PG 故障期回退进程内互斥游标）。`mode` 直接保存全部 12 种算法，`config` 统一携带 `max_attempts`（0 表示全部有效候选）、`retry_on`（`transport`、`status_401`、`status_403`、`status_408`、`status_429`、`status_5xx`）与可选 `retry_backoff_ms`（0–10000，非 0 时按 `min(retry_backoff_ms*已完成尝试数, 5000ms)` 线性退避后再切换，退避期间客户端取消立即中止）。单请求内重试复用首次预留偏移。只有真正发起了下一次 attempt 才记 `retried=true`。

**重试与冷却解耦、半开探针**：`retry_on` 只控制「本次是否换上游」，传输错误、429、5xx、流中断与流空闲超时即使未勾选 `retry_on`（客户端直接收到原始失败）也会记入上游失败计数、`success_ewma` 与冷却判断；401/403 按权限类冷却处理。冷却到期上游进入半开，通过 `probe_until` 租约每次只放行 1 个探针请求，其他并发请求避开它选剩余候选。

**上游建议退避时间（`Retry-After` 来源优先级）**：作为冷却参考的上游建议时间按以下顺序解析（三协议适配器一致）：
1. `retry-after-ms`、`x-ms-retry-after-ms`：毫秒数值（支持小数，仅 `>=0` 有效），按此顺序取首个合法值；
2. `Retry-After`：秒数或 HTTP 日期，合法即采用，**不会被 `x-ratelimit-reset-*` 等窗口 refill 提示头放大**；
3. 窗口 refill 提示 fallback：仅当前两类显式头全部缺失/非法时，从 `anthropic-ratelimit-unified-reset`、`anthropic-ratelimit-reset`、`x-ratelimit-reset-requests`、`x-ratelimit-reset`、`x-ratelimit-reset-tokens` 中采纳**最早的未来时间**（过去时间忽略）；全部无未来时间则不设建议冷却，走阈值冷却。

该建议时间仅作为 `RecordFailureClass`/`RecordCommittedFailure` 的冷却参考（仍须满足 `now < t <= now+24h` 的可信窗口约束，且冷却仍受各失败类别自身规则约束），**在未配置 `retry_policy` 时不决定单次请求内切换前的 sleep**（此时切换前退避只由 `retry_backoff_ms` 决定）；配置 `retry_policy` 且 `respect_retry_after` 为真（默认）时，未提交失败的非 401/403 切换退避可按 `Retry-After` 提示等待（不超过 `max_wait_ms` 时），401/403 仍始终零退避立即切换。任何情况都不改变「同一上游单次请求内绝不重试」。上游返回 401/403/408/429/5xx 时，无论是否勾选 `retry_on`（切换上游或响应提交后原样透传）均会将该建议时间作为冷却参考传入健康记账；普通非重试 4xx（如 400/404）不做冷却。

选中 Upstream 后，Relay 将 body 中的 `model` 改为 `native_model`，随后依次应用 `defaults`（递归补缺）、推理档映射、`overrides`（递归强制压盖）与 `strip`（按点路径最后删除）。路由前的推理档能力预检同样基于该完整管线产出的最终 body（`overrides`/`strip` 改写后能力会被正确复核），图像需求始终按原始请求判定；`proxy` 转发时对未配置参数的 Fast Path 原样透传字节。其余请求字段保持原样。

```json
{"model":"fast","messages":[{"role":"user","content":"hello"}],"stream":true}
```

成功响应保持上游状态码、JSON 或 SSE 字节流及非逐跳响应头。流式数据收到后立即 Flush。流式传输受到设置项 `stream_idle_timeout_seconds`（默认 120s，每次读取的流空闲超时，非整段流总时长上限）约束。

| 场景 | 状态 |
| --- | --- |
| Downstream 不存在 | 404 |
| Downstream 禁用 | 403 `disabled` |
| 请求 JSON、`model` 或 `reasoning_level` 非法 | 400 |
| 能力静态不满足（识图/推理档，含 overrides/strip 后复核不满足） | 400 `capability_unsupported`（不推游标、不冷却、不计尝试） |
| 触发下游 `rpm` / `max_concurrency` 主动限速 | 429 `rate_limit_exceeded`，带 `Retry-After`、`X-RateLimit-Remaining: 0`（`rpm>0` 时另带 `X-RateLimit-Limit`） |
| 没有同协议可用 Upstream / 达到 `max_attempts` / 无剩余候选 | 503 `no_available_upstream` |
| 已提交响应后上游断流或流空闲超时 | HTTP 已提交状态保持（通常 200），不切换上游；日志记 `status_class=upstream_error` 与 `error_code=response_interrupted` / `stream_idle_timeout` |

传输错误与勾选的 401、403、408、429、5xx 可在响应提交前切换；其他非重试 4xx（如 400/404）原样透传且不惩罚上游健康。已向客户端写出响应后不再切换。客户端取消会同步取消上游请求并记 `status_class=canceled`（`status=0`）。PG 短时不可达时，路由快照、游标、pin 与健康冷却使用进程内本地降级副本继续服务（见「健康检查」一节）。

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
| `protocol` | string | `chat_completions` / `responses` / `anthropic` |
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
  "protocol":"chat_completions",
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

**更换 API Key 自动清健康旧账**：PUT 在单事务内对比新旧 API Key 的 SHA-256 指纹（`credential_fingerprint` 只存 64 位小写 hex，绝不落明文），指纹变化（或库内已存指纹与新 Key 指纹不一致）时自动将该上游 `upstream_runtime` 已有行的 `cooling_until`、`probe_until` 置空、`consecutive_failures`/`cooldown_level`/`cooldown_base_seconds` 归零、`cooldown_reason` 置 `''`、`success_ewma` 置 `NULL`，并写入新指纹；**保留累计 token/请求用量、TTFT/吞吐样本与 `updated_at`**（`has_record` 不变）。原本没有运行态行的上游换 Key **不会新建 `upstream_runtime` 行**（`has_record` 仍为 `false`）。仅改名称/参数等不换 Key 的 PUT 以及 `PATCH /enabled` 启停均**不会**清除冷却或阶梯。换 Key 成功后控制面同步清理本实例本地镜像冷却与探针租约，并把断网队列里尚未重放的旧失败标记为仅计用量；换 Key 前已发出的旧凭证在途请求（含迟到成功与迟到失败）按尝试开始时捕获的指纹判定为过期凭证，只累加已响应观测用量，绝不清除新凭证冷却、不触发新凭证冷却/升档、不覆盖新指纹，也不误删新凭证探针租约。

### 独立启停

```http
PATCH /admin/upstreams/{id}/enabled
Content-Type: application/json

{"enabled":false}
```

列表启停使用独立 PATCH，只接收 `enabled`，返回更新后的 UpstreamRead；不需要、也不接受用空 `api_key` 绕过完整更新校验。

Base URL 去尾部 `/` 后，若已以 `/v1` 结尾则直接追加资源名，否则先补 `/v1`。保存 Upstream 自定义 `headers` 时不拒敏感名，但转发时（`proxy.applyUpstreamHeaders`）会强制忽略其中的 `Authorization`、`Proxy-Authorization`、`x-api-key`、`Host`、`Content-Length` 以及标准逐跳头（`connection`、`proxy-connection`、`keep-alive`、`proxy-authenticate`、`te`、`trailer`、`transfer-encoding`、`upgrade`）；客户端原始请求头透传（`copyRequestHeaders`）还会额外忽略 `Connection` 头声明的自定义 token。上游凭据与 `model` 一律由 Relay 按 Upstream 配置写入；Policy 规则/亲和条件中的敏感头限制（保存时 400 拒绝）见上文 Policy 节。

## 管理接口：Policy

### 策略摘要与聚合 CRUD

```http
GET /admin/policies
POST /admin/policies
GET /admin/policies/{id}
PUT /admin/policies/{id}
DELETE /admin/policies/{id}
```

GET 列表返回 `{"policies":[...]}`，每项包含 Policy 本体及 `upstream_count`、`downstream_count`。GET 详情返回完整聚合，包含有序 `upstreams`。POST 返回 201；PUT 接收完整聚合写 DTO，并在同一 PostgreSQL 事务中替换本体、调度参数和成员顺序。POST 创建、PUT 更新与版本回滚都会在**同一事务**写入 `policy_revisions`（含中文差异摘要 `summary` 与完整快照 `snapshot`）并立即失效路由缓存 `msr:v7:routes`，下一次请求即按新配置路由（不等待缓存 TTL）。

```json
{
  "name":"fast-pool",
  "note":"主模型池",
  "enabled":true,
  "mode":"round_robin",
  "config":{
    "max_attempts":3,
    "retry_on":["transport","status_429","status_5xx"],
    "retry_backoff_ms":200
  },
  "upstreams":[
    {"upstream_id":"upstream-2","enabled":true,"weight":1},
    {"upstream_id":"upstream-1","enabled":false,"weight":3}
  ]
}
```

`mode` 直接取下列 12 种算法，不再包含 `custom` 这一层；`config` 可选且不含 `order`。`max_attempts` 为 0–32，0 表示全部有效候选；`config` 缺省时使用 0 和全部默认切换条件。`max_attempts=1` 可空 `retry_on`，0 或大于 1 时 `retry_on` 不得为空，条件必须去重且只能来自 `transport/status_401/status_403/status_408/status_429/status_5xx`。`retry_backoff_ms` 范围 0–10000（缺省 0 = 立即切换；非 0 时在换下一上游前线性退避 `min(retry_backoff_ms*已完成尝试数, 5000ms)`，并响应客户端取消）。可选 `retry_policy` 见下节「细粒度重试 `retry_policy`」。成员 `weight` 范围 1–10000（0 或省略归一为 1），成员 `enabled` 省略时**默认 `true`**，写 DTO 拒绝未知 JSON 字段。

`mode` 与选择依据：

| mode | 实际行为 |
| --- | --- |
| `failover` | 按成员位置稳定排序 |
| `sticky_failover` | 按 PG 持久化的最近完整成功上游优先；失败切换并在成功后换钉，恢复不自动回切 |
| `round_robin` | 用持久化游标轮换候选起点 |
| `random` | 按请求级随机种子无放回排序 |
| `weighted_random` | 按成员 weight 加权无放回抽样（`u^(1/w)`） |
| `weighted_round_robin` | 按 weight 构造平滑加权循环序列并复用游标 |
| `least_inflight` | 每次尝试选择当前进程内在途最少的上游，并列保持成员基序 |
| `adaptive` | 按 TTFT/吞吐 EWMA 与成功率 EWMA 综合有效耗时打分（成功率与样本量按 `half_life_seconds` 做时间半衰期衰减）；冷上游按 `explore_every` 比例限流探索，不抢占全部首选 |
| `quota_aware` | 达到分钟/日请求或 token 限额即排除，其余按配额利用率排序（窗口含进程内预留 token 估算） |
| `cost_first` | 按请求、普通输入、缓存读取与输出 token 的声明 micros 成本升序；缓存读价为 0 回退普通输入价；币种不匹配与价格溢出候选排尾（溢出不再报 503） |
| `session_affinity` | 有会话键（显式/默认/可选前缀哈希）时按 rendezvous 一致性哈希排序（开启 pin 时把健康被 pin 上游提首）；无键时使用 `affinity.fallback`（触发后备 `fallback.reason="session_key_not_found"`） |
| `rule_based` | 按顺序评估首条满足 `when` 条件与 `percent` 灰度的规则，再按 `where` 元数据过滤；支持时段、`timezone`、灰度与 `continue_on_empty` |

子配置与后端校验（`POST`/`PUT` 及 dry-run 草稿共用 `domain.ValidatePolicyInput` 校验，非法一律 400 `invalid_request` 并带 `error.field`）：

- **子配置共享与后备链**：可选子配置为 `adaptive`、`affinity`、`cost`、`rule`。除同名主模式外，`session_affinity` 的后备为 `adaptive` 或 `cost_first` 时可同时携带对应对象；`rule_based` 进入 `fallback_order` 后备时也可为后备链携带相应对象（规则后备支持 `session_affinity`，并可继续按 `affinity.fallback` 携带自适应或成本配置）。主模式和后备模式若同为 `adaptive`/`cost_first`，**共享同一份对应子配置**（不支持分别设置两份不同对象）；与当前主模式和后备链无关的子配置对象会被拒绝。内联后备最深 2 跳（`rule_based → session_affinity → 基础序`）。
- **`retry_policy`**（可选，跨所有 `mode` 通用；缺省/省略时完全不改变旧版 `retry_on` + `max_attempts` + `retry_backoff_ms` 行为）：
  - `per_condition_max_retries`：对象，key 只能取 `rate_limit`（429）/`auth`（401、403）/`server_error`（5xx）/`transport`（传输错误）/`timeout`（408），value 为 0–32 整数（0 表示该类错误绝不切换，省略 key 表示该类别不限次数）。**只收紧不放宽**：仅对已进入未提交重试决策的失败生效，必须同时满足 `retry_on` 已勾选对应条件、`max_attempts` 未到顶、仍有未尝试候选才会切换；同一类别在本请求内已触发的切换次数达到该上限时停止切换，返回 503 `no_available_upstream`，末次 attempt 的 `retry.reason="condition_max_retries"`（`retry.decision="stop"`，`terminal.reason="max_attempts"`），`request_attempts.retry_reason` 同步落 `condition_max_retries`。若某状态码（如 429）未勾选进 `retry_on`，其响应直接提交透传给下游（原状态码透传，`retry.reason="not_retryable"`），不进入重试上限判断。401/403 上游响应未勾选 `retry_on` 且响应已提交时按提交透传处理；已进入未提交重试分支的 401/403 只要 `per_condition_max_retries.auth` 未禁止即零退避立即切换。
  - `backoff`：可选对象 `{initial_ms, max_ms, multiplier, jitter_ratio}`。`initial_ms` 0–10000（默认 0）；`max_ms` 1–60000（缺省/0 归一 5000）；`multiplier` 1–10（缺省/0 归一 2）；`jitter_ratio` 0–1（在 `[base*(1-jitter_ratio), base]` 区间向下抖动）。第 n 次切换（n 从 1 起）退避基数为 `min(initial_ms * multiplier^(n-1), max_ms)`，替代线性 `retry_backoff_ms`。省略 `backoff` 时沿用线性 `retry_backoff_ms` 退避并受 `max_wait_ms` 封顶。
  - `respect_retry_after`：可选布尔，默认 `true`（`null` 亦视为 `true`）。为 `true` 且失败类别非 `auth`（401/403 恒零退避）时：上游 `Retry-After`/`retry-after-ms` 提示的剩余等待若 `<= max_wait_ms` 则按该提示等待，若 `<=0` 或 `> max_wait_ms` 则**立即切换（0ms）**，不原地长睡。
  - `max_wait_ms`：可选整数，1–60000，默认 5000（缺省/0 归一 5000），是单次退避等待的硬上限；所有退避等待均监听客户端取消（`ctx.Done()`），取消立即终止请求且不尝试下一上游。
  - 边界：`max_same_upstream_retries` 不开放（同一上游单次请求内绝不重试的铁律不变）；`retry_policy` 内出现未知字段或非法类型由严格 JSON 解码拒绝，字段值越界时返回 `error.field` 形如 `config.retry_policy.max_wait_ms`、`config.retry_policy.per_condition_max_retries`、`config.retry_policy.backoff.initial_ms` 等。
- **`adaptive`**：`min_samples`（默认 3，≥1）、`explore_every`（默认 16，≥1，表示约每 N 次出现 1 次冷候选探索槽位；内部周期最小为 2，传 1 时按 2 计。仅当存在已有足够样本的非冷候选时，探索槽才把冷候选提升到首位；若候选全为冷启动则直接按冷候选内部排序输出）、`default_output_tokens`（默认 1024，≥1）、`half_life_seconds`（默认 300，1–86400）。`SuccessEWMA` 在 PG 写入时 clamp 在 `[0.01,1]`，读取时按 `1-(1-sr)*0.5^(elapsed/half_life)` 向 1.0 衰减，有效预估耗时除以 `max(sr,0.05)`；已失败冷上游探索优先级低于从未试过的纯新冷上游。`least_inflight` 是当前进程视图。`performance_margin`（整数 0–50，默认 0，为 0 时存储与下发 JSON 均省略 `performance_margin` 键）：>0 时仅对 warm 候选中有效时延评分 `score <= best*(1+performance_margin/100)` 的前缀近优块（要求 `best` 有限且 ≥0，冷候选永不进入近优块）按游标 `offset mod nearCount` 旋转轮询，非近优 warm 候选紧随近优块并保持原相对顺序，冷候选探索规则不变；`margin=0` 完全跳过近优逻辑，候选顺序、`Explanation.Note` 与 JSON 输出与旧版一致。
- **`affinity`**：会话亲和与前缀缓存粘性参数化；全字段零值/省略时与旧版逐字节一致（存储 JSON 也只含非空新键）。
  - 基础字段：`headers`（字符串数组，非空且**后端拒绝凭据类敏感 header**）、`body_paths`（RFC 6901 JSON Pointer，非空且须以 `/` 开头、合法 `~0`/`~1` 转义）、`fallback`（9 种基础序之一，默认 `failover`）。
  - 前缀哈希与 pin 字段（均可选，`omitempty`）：
    - `auto_prefix_hash`（默认 `false`）：无显式/默认会话字段时，用稳定前缀哈希兜底生成会话键。
    - `min_prefix_chars`（0/省略默认 `4000`；显式非零须 `64–262144`）：参与哈希的稳定前缀最少 rune 数，不足则不派生前缀键（防短前缀热点）。
    - `max_prefix_chars`（0/省略默认 `32768`；显式非零须 `64–1048576`）：参与哈希的最大 rune 数（超出截断）；要求有效 `min_prefix_chars ≤ max_prefix_chars`，否则 400 `field="config.affinity"`。
    - `scope_by_downstream`（`*bool`，省略/`null` 默认 `true`）：pin 的 Redis 键是否纳入 `downstream_id`；`true` 按「策略+下游」隔离 pin，`false` 同策略跨下游共享 pin（`policy_id` 始终纳入）。
    - `idle_ttl_seconds`（0/省略默认 `3600`；显式非零须 `60–86400`）：pin 空闲滑动过期秒数，**只在同主完整成功续期时刷新**，读取/查询不刷新。
    - `pin_enabled`（`*bool` 三态）：`null`/省略跟随 `auto_prefix_hash`（开前缀哈希即默认开 pin）；`true` 强制开启 pin（即便 `auto_prefix_hash=false`，配合显式/默认会话键也生效）；`false` 强制关闭 pin（仍可单独开启前缀哈希做 rendezvous）。与 `auto_prefix_hash` 正交。
  - **会话键来源优先级**（网关、dry-run 与未预填 `SessionKey` 的直接 `Select` 完全一致）：显式 `headers` → 显式 `body_paths`（来源 `explicit`，显式 `body_paths` 排在默认 `x-user-id` 头之前）→ 默认 4 头 `x-session-id`/`x-conversation-id`/`x-thread-id`/`x-user-id` → 默认 8 个 body path `/session_id`、`/conversation_id`、`/thread_id`、`/user`、`/metadata/session_id`、`/metadata/conversation_id`、`/metadata/thread_id`、`/metadata/user_id`（来源 `default`）→ `auto_prefix_hash=true` 且达 `min_prefix_chars` 的前缀哈希（来源 `prefix_hash`，会话键为 `pfx:<64hex>`）→ 无键（来源 `none`）。会话键取标量（string/number/bool）并 TrimSpace，字节长须 1–512。**升级兼容说明**：旧版非空 `affinity.headers`/`affinity.body_paths` 会整体替换对应默认列表（显式头缺失时不再回退默认头）；新版改为显式优先、未命中级联回落默认会话字段，因此显式 `body_paths` 也会先于默认 `x-user-id` 头命中。
  - **前缀提取与哈希（同协议内）**：`chat_completions`/`anthropic` 取 `system` + 去 `cache_control` 的 `tools` 规范 JSON + `messages` 去掉最后一条增量消息后的前 16 条；`responses` 取 `instructions` + 去 `cache_control` 的 `tools` + 字符串 `input` 或 `input` 列表去掉最后一条后的前 16 条。每条只取 `role`（缺省回退 `type`/`item`）与 `text`/`input_text`/`output_text` 纯文本（忽略 image/document/`cache_control`/其他非文本块，Responses 补 `output`/`arguments`），按换行拼接后按 rune 截断。哈希为 `SHA-256("msr-prefix-v1\x00" + protocol + "\x00" + body.model + "\x00" + 截断前缀)`（确定性域分隔盐，跨实例一致）。Redis 与 PG 均不保存 prompt 前缀明文。
  - **Pin 存储、作用域与切换边界**：仅对 `session_affinity` 主模式与 `rule_based`（含后备链中的 `session_affinity` 分支）生效。pin 的 Redis 键为 `msr:v7:affinity-pin:<64hex>`（双层 SHA-256，原料为 `policyID`、按 `scope_by_downstream` 决定的 `downstreamID` 或 `*`、`SHA256(SessionKey)` hex），值为被 pin 的 `upstream_id`（固定对应该上游及其 `native_model`），绝不落会话键或前缀明文。`session_affinity` 在健康候选集内先按 `SHA-256(sessionKey + upstreamID)` rendezvous 排序，再把被 pin 候选移到首位（其余候选相对顺序不变）；被 pin 上游冷却、半开占用、禁用、已尝试或不在候选集（如非本策略成员）时自动顺延，不触发重试豁免（不 `SkipRetryOnFailure`），也不覆盖旧 pin（`repin_on_failover` 恒 false 语义）。仅当上游返回**完整 2xx 成功**（正常结束、非断流/流空闲超时）才执行建立或同主续期；4xx 透传、5xx/传输失败 503、客户端取消、断流均不建立也不改写 pin。
  - **Redis 与本地 LRU 降级**：跨实例共享用 Redis Lua 原子完成「不存在则 `SET ... EX`；值相同则 `EXPIRE` 续期；值不同返回不覆盖」。读取（含 dry-run 与热路径 `Lookup`）严格只读：不 `EXPIRE`、不写本地缓存；Redis 明确返回 nil（权威 miss）时直接判未命中，不回退本地陈旧项。仅当 Redis 不可达或未配置时降级到进程内有界 LRU（容量 100000 条、滑动 TTL、本地 NX 不覆盖他人、超限淘汰最久未用项），恢复后以 Redis 权威状态为准。
  - **与 rendezvous 游标关系**：前缀哈希/默认/显式会话键非空时 `NeedsOffset=false`（不读轮询游标起点，dry-run 响应 `offset=0` 且不推进 PG 游标）；无会话键走 `fallback` 时是否需游标由该 `fallback` 基础序决定。
- **`cost`**：`currency`（目标币种，空串时取候选中出现频次最高的非空 `pricing.currency` 作为参考币种，非该币种或无定价候选排尾）、`default_output_tokens`（默认 1024，≥1）、`default_cache_read_tokens`（默认 0，≥0；大于输入估算时按输入量封顶，缓存部分不重复计普通输入价）。价格取自上游 `routing.pricing`（每百万 token 整数 micros，另加每请求 `request_micros`），`cache_read_micros_per_million` 为 0 时回退 `input_micros_per_million`。输入 token 估算为请求 body 字节数 `/4`，均不代表厂商账单或余额。
- **`rule`**：
  - `rules`：数组 1–64 条，规则 `name` 非空且不重复；每条规则含 `name`、`when`（`Condition[]`）、`where`（`{regions, compliance, capabilities, tags}`，`tags` 的 key 不得为空白）与 `percent`（0–100；**0 或 100 表示 100% 全量**，1–99 用 `FNV-1a(offset|ruleIndex|rule.Name|SessionKey) % 100` 计算确定性桶号 `0..99`，桶号 `< percent` 才命中灰度，未中灰度视为未命中并继续匹配后续规则）。注意公式中的 `offset` 是 `Select` 调用传入的偏移量实参（即 `selectRuleBased` 的第 5 个实参，对应响应中的 `offset` 字段），**不是** dry-run 请求 JSON 中的 `"seed"` 字段（`seed` 传给选路的随机序列参数，不参与 `rule_based` 的灰度桶计算）。
  - `timezone`：IANA 时区名（如 `Asia/Shanghai`），空或省略归一为 `Local`；非法时区返回 400。
  - `continue_on_empty`（bool，默认 `false`）：为 `true` 时，某规则 `when` 与灰度均命中但 `where` 过滤后候选为空会继续匹配后续规则；若最终所有命中规则都滤空，统一进入 `fallback_order` 后备排序并记 `fallback.reason` 含 `rule_empty_candidates`（保留 `matched_rule` 与 `rule_index`）。为 `false` 时命中滤空即停止匹配后续规则并走该滤空后备路径。
  - `unmatched`：`reject`（默认，未命中任何规则返回空候选并全部记 `rule_unmatched` 排除）或 `all`（未命中走 `fallback_order` 排序兜底，`fallback.reason` 含 `rule_unmatched`）。`fallback_order` 白名单为 9 种基础序或 `session_affinity`，**禁止 `rule_based`**。
  - `Condition` JSON 为 `{source, key, op, value, values}`；`in` 算子要求 `values` 为非空数组。算子与 `value` 的精确矩阵如下（后端强制校验）：

    | `source` | 允许的 `op` | `value` / `values` 要求（`exists` 除外） |
    | --- | --- | --- |
    | `protocol`、`stream`、`text` | `exists, eq, neq, in, contains, prefix, suffix, gt, gte, lt, lte, regex`（11 种；`regex` 使用 RE2 语法且有长度上限） | `gt/gte/lt/lte` 的 `value` 必须是 **JSON number**（拒绝数字字符串），`in` 用 `values` 数组 |
    | `header` | 同上 11 种 | `key` 非空且不能是敏感 header（同下述敏感头清单） |
    | `body` | 同上 11 种 | `key` 非空且必须是合法 JSON Pointer（如 `/messages/0/role`） |
    | `hour` | `exists, eq, neq, in, gt, gte, lt, lte` | `value` 必须是 JSON number 且 `0..23`；`in` 检查 `values` 每个元素同为合法数值 |
    | `weekday` | `exists, eq, neq, in`（不支持 `gt/gte/lt/lte`） | `value` 为 `"monday"`–`"sunday"`（大小写不敏感）或整数 `0..6`（0=Sunday，与 Go `time.Weekday` 一致）；`in` 用 `values` |
    | `time` | `exists, eq, neq, in, gt, gte, lt, lte` | `value` 为 `"HH:MM"`（`00:00`–`23:59` 正则 `^([01]\d|2[0-3]):[0-5]\d$`），按字典序（即时间先后）比较 |
    | `output_tokens` | `exists, eq, neq, in, gt, gte, lt, lte`（不支持 `contains`/`prefix`/`suffix`/`regex`） | `value` 必须是 **非负整数 JSON number**（拒绝数字字符串如 `"4096"`、负数与小数如 `1.5`）；`in` 要求非空 `values` 且每个元素同为非负整数 |
    | `message_count` | `exists, eq, neq, in, gt, gte, lt, lte` | 同 `output_tokens`：仅接受非负整数 JSON number，`in` 用非空 `values` |

    时段值按请求当前时间在 `rule.timezone` 对应时区中的本地时间求值。`output_tokens` 取协议归一后的声明输出上限（`chat_completions` 按序取 `max_completion_tokens`、`max_tokens`；`responses` 只取 `max_output_tokens`；`anthropic` 取 `max_tokens`；仅收 >0 整数，未声明视为 0 值事实但 **`found=false`**）。`message_count` 依次检查顶层 `body.messages` 与 `body.input`（前者存在且可计数则优先；不可计数如 `nil`/非数组非字符串才尝试后者）：数组/切片取长度（`[]` 为 0），字符串若匹配 `^\[([0-9]+) items?\]$` 解析括号内整数（溢出则视为不可计数），否则非空字符串计 1、空串 `""` 计 0，其它类型（数字、bool、对象、`null`）不可计数（`found=false`）。
    **通用存在性语义**：`exists` 返回 `found`；对非 `exists` 算子，只要 `!found` 一律返回 `false`——包括 `neq`（例如未声明 `max_tokens` 时 `output_tokens neq 4096` 为 `false` 而非 `true`，`message_count neq 3` 在空 body 上同样为 `false`）。这与既有 `header`/`body` 来源的 `!found` 行为完全一致；条件算子中没有 `not_exists`，因此「未声明某字段」不会命中任何非 `exists` 比较，请按「显式声明了阈值的规则在前、未命中走后续规则或 `unmatched`」的顺序设计分流。
  - **敏感 header 后端强制拦截清单**（不区分大小写，`rule` 的 `header` source 与 `affinity.headers` 均适用，保存时直接 400）：`authorization`、`proxy-authorization`、`cookie`、`set-cookie`、`x-api-key`、`api-key`、`x-auth-token`、`x-access-token`、`x-csrf-token`、`x-xsrf-token`、`csrf-token`、`xsrf-token`、`x-session-token`、`session-token`、`access-token`、`refresh-token`、`x-refresh-token`、`id-token`、`x-api-token`、`api-token`、`x-token`、`auth-token`、`x-auth`、`bearer-token`、`x-bearer-token`、`x-access-key`、`access-key`、`secret-key`、`x-secret-key`、`client-secret`、`x-client-secret`、`x-amz-security-token`、`x-amz-session-token`、`x-goog-api-key`、`ocp-apim-subscription-key`、`private-token`、`x-gitlab-token`、`x-github-token`、`x-hub-signature`、`x-hub-signature-256`（即后端 `sensitiveRuleHeader` 完整清单）。

`sticky_failover` 的活动记录保存在 `policy_active_upstreams`，按 `policy_id + protocol` 唯一。只有完整 2xx 成功才写入；普通错误、传输失败、中断流和客户端取消均不换钉。并发时最后完整成功者成为活动上游。活动项被禁用、冷却、协议不符或已尝试时，仍按剩余成员正常切换；恢复后不因旧优先级自动回切。dry-run 可额外返回 `active_upstream_id` 和候选 `active`，但不修改活动记录。

启用策略（`enabled=true`）至少需要一个 `enabled=true` 的成员 Upstream；同一策略内 `upstream_id` 不可重复。成员数组顺序生成 `position`，成员 `enabled` 只影响当前策略，不改变 Upstream 全局启停。目标不存在、成员重复或任一部分校验失败时整个事务回滚。

策略详情中的成员读结构为 `{upstream_id, enabled, weight, position, upstream}`，`weight` 为成员权重整数，`upstream` 是完整 UpstreamRead，不返回 API Key。

**停用与删除保护**：`PUT` 将策略改为 `enabled=false` 时，若仍有 `enabled=true` 的 Downstream 引用该策略，返回 409 `conflict`，事务回滚不改动原策略；`DELETE` 时若仍被任意 Downstream 引用同样返回 409。两者都在 `error.details.downstreams` 返回 `[{"id":"...","name":"..."}]` 引用清单：

```json
{"error":{"code":"conflict","message":"policy is referenced by enabled downstreams: ...","retryable":false,"details":{"downstreams":[{"id":"d1","name":"生产下游"}]}}}
```

未引用删除返回 204，只级联策略成员、版本历史与轮询游标，不删除 Upstream 或运行态。

## 管理接口：Downstream

### CRUD

```http
GET /admin/downstreams
POST /admin/downstreams
GET /admin/downstreams/{id}
PUT /admin/downstreams/{id}
DELETE /admin/downstreams/{id}
```

Downstream 字段为 `{id,name,note,enabled,policy_id,rpm,max_concurrency,created_at,updated_at}`，响应另含 `policy:{name,mode,upstream_count}` 摘要。`name` 是唯一的公开模型名，匹配 `[A-Za-z0-9._-]+`；禁用后客户端调用返回 403，改名会影响存量客户端。

`rpm` 与 `max_concurrency` 语义：

| 字段 | 类型与范围 | 限速语义 |
| --- | --- | --- |
| `rpm` | int，0–1,000,000 | 每分钟请求上限（固定 Unix 分钟窗口）。`rpm>0` 时多实例通过 Redis Lua 原子计数共享配额；Redis 未配置或出错自动降级为每实例本地内存窗口（按 `downstreamID` FNV-1a 哈希分为固定 64 个分片互斥锁计数，消除单锁热点），不会因此 500。**拒绝不占额**：Lua 在锁内先检查当前计数，`>= rpm` 直接拒绝且不 `INCR`（本地降级同语义，计数停在 `rpm`），因此持续超限风暴不会推高 Redis 或本地计数。桶 key 含分钟号，跨自然分钟自动换桶，旧桶惰性清理，`Retry-After` 为距下一自然分钟秒数（下限 1s）。0 表示不限 |
| `max_concurrency` | int，0–100,000 | **单实例**在途并发上限（进程内分片互斥计数，与本地 RPM 同分片锁保证并发门控先于 RPM 原子检查、拒绝回滚并发计数）。0 表示不限；多实例部署时每个实例各自门控 |

POST/PUT 写 DTO 均为完整 `{name,note,enabled,policy_id,rpm,max_concurrency}`（`rpm`/`max_concurrency` 缺省为 0）。`policy_id` 必填且必须存在（不存在返回 400 `invalid_request`，`field="policy_id"`），每个 Downstream 恰好引用一个 Policy，不再接受多策略数组或绑定级启停。**绑定启停约束**：当 `enabled=true` 且目标 Policy 已停用（`enabled=false`）时返回 409 `conflict`（`field="policy_id"`，message 为 `cannot enable a downstream bound to a disabled policy`）；`enabled=false` 允许绑定已停用 Policy 作为草稿保存。POST 返回 201；PUT 返回更新后的 Downstream（同时失效路由缓存 `msr:v7:routes` 使新限速与绑定立即生效）；DELETE 返回 204，只删除 Downstream，不删除 Policy、Upstream 或运行态。

## Dry-run

以下只读试算接口（外加本节末的离线历史回放 `POST /admin/policies/dry-run-replay`），均需 `Authorization: Bearer <admin-key>`，请求体均拒绝未知字段（`DisallowUnknownFields`）：

| 方法与路径 | 用途 | 无可用候选时响应 |
| --- | --- | --- |
| `POST /admin/downstreams/{id}/dry-run` | 已保存下游的当前策略预览 | 非能力静态排除导致 `selected.Err` 时返回 503 `no_available_upstream`；Downstream 禁用返回 403 `disabled` |
| `POST /admin/policies/dry-run` | 未保存草稿（或指定基准 `policy_id`）试算排序 | 返回 **200**，`candidates=[]`、`effective_sequence=[]`，并附 `"selection_error":"no_available_upstream"` 供界面展示完整 `excluded` |
| `POST /admin/policies/dry-run-compare` | 已保存配置（`policy_id`）与草稿并排对比 | 同草稿 dry-run，两侧各自返回 200 结构（含各自的 `selection_error`） |

下游 dry-run 请求示例：

```http
POST /admin/downstreams/{id}/dry-run
```

```json
{"protocol":"chat_completions","tried_ids":["upstream-uuid"],"headers":{"x-session-id":"example-session"},"body":{"model":"fast","messages":[],"max_tokens":1024},"seed":42}
```

草稿 dry-run 请求（`policy` 内只允许 `PolicyInput` 的 `name, note, enabled, mode, config, upstreams` 键，**不要传 `id`**；`upstreams` 项只允许 `upstream_id, enabled, weight`，成员省略 `enabled` 默认 `true`、`weight` 为 0 归一为 1；`protocol` 必须是 `chat_completions`/`responses`/`anthropic` 之一（兼容旧别名 `openai_chat`/`openai_responses` 自动归一）；`policy` 省略或 `null` 在草稿接口返回 400 `field="policy"`）：

```json
{
  "policy": {
    "name": "草稿",
    "note": "",
    "enabled": true,
    "mode": "adaptive",
    "config": {"max_attempts": 3, "retry_on": ["transport", "status_5xx"]},
    "upstreams": [{"upstream_id": "u1", "enabled": true, "weight": 1}]
  },
  "protocol": "chat_completions",
  "downstream_id": "",
  "tried_ids": [],
  "headers": {},
  "body": {"messages": [{"role": "user", "content": "hi"}]},
  "seed": 1
}
```

草稿 dry-run 也允许传入可选 `"policy_id": "<已保存策略ID>"`（复用基准策略的当前游标读数；不传则 `offset=0`）。草稿即使 `enabled=false` 也可正常试算排序（响应里合成的内部策略启用态按可试算处理），不存在的成员 `upstream_id` 返回 400 `field="policy.upstreams"`。

`dry-run-compare` 请求体为草稿 dry-run 相同字段外加**必填** `"policy_id"`（已保存策略 ID，不存在返回 404）；`policy` 省略时用已保存配置作为草稿。`saved` 与 `draft` 两侧使用**同一个**当前游标 `CurrentOffset(policy_id, protocol)` 与同一个 `ActiveUpstream` 快照作为输入，因此差异纯粹反映配置改动。

下游 dry-run 响应示例（草稿/对比中的 `saved`/`draft` 子对象与此同构）：

```json
{
  "requirements": {"has_images": false, "image_count": 0, "effort_kind": "", "effort_name": ""},
  "requirements_satisfied": true,
  "plan_preview": [{"id": "u2", "name": "backup", "plan_status": "native", "mode": "", "effective": "", "adjusted": false}],
  "policy_id": "policy-1",
  "policy_name": "fast-pool",
  "mode": "rule_based",
  "effective_order": "failover",
  "max_attempts": 3,
  "offset": 8,
  "seed": 42,
  "active_upstream_id": "",
  "matched_rule": "",
  "session_key_found": false,
  "candidates": [{
    "id": "upstream-2",
    "name": "backup",
    "protocol": "chat_completions",
    "native_model": "gpt-5.2",
    "position": 1,
    "active": true,
    "weight": 1,
    "inflight": 0,
    "policy_id": "policy-1",
    "policy_name": "fast-pool",
    "rank": 1,
    "score": null,
    "reason": "按命中规则与成员标签筛选；经后备排序：规则未命中，第 1 位",
    "detail": "",
    "explanation": null
  }],
  "effective_sequence": ["upstream-2"],
  "effective_sequence_names": ["backup"],
  "excluded": [{
    "upstream_id": "upstream-1",
    "name": "primary",
    "policy_id": "policy-1",
    "policy_name": "fast-pool",
    "reason": "cooling",
    "reason_label": "冷却隔离中（含探针占用）",
    "cooling_until": "2026-12-25T01:00:00Z",
    "detail": "..."
  }],
  "scores": {},
  "fallback": {"used": true, "order": "failover", "reason": "rule_unmatched"},
  "trace": {"schema": 1}
}
```

关键字段契约（前后端强约定，禁止 mock 编造后端不返回的键）：

- `candidates`：
  - `rank`：1-based 整数，必存在。
  - `score`：`*float64`，**键始终存在、值可为 `null`**（`failover`/`round_robin` 等无评分模式为 `null`；`adaptive` 无评分基线候选、`cost_first` 不可比成本候选等也为 `null`，此时候选按原顺序排在可评分成员之后）。
  - `reason`：**永远非空的中文解释字符串**，包含模式说明、位次、可用指标（评分/预估成本 `micros（币种）`/权重占比/配额利用率/成功率/冷启动/探索标记/灰度桶）以及触发后备时的中文后备链。`adaptive` 开启 `performance_margin > 0` 且候选属于近优 warm 块时 `reason` 追加 `（近优打散候选）`。`cost_first` 下 `estimated_cost` 为 `null` 时，`reason` 明确说明不可比原因（未配置上游定价、定价币种与参考币种不一致不混算成本、超出可比较数值范围或候选均无可用定价币种）而非套用「成本从低到高」。
  - `detail`：字符串（可空串），来自 `Explanation.Note`；`explanation`：`*selection.Explanation`（键始终存在，可为 `null`；非 null 时含 `score`、`estimated_cost`、`quota_utilization`、`estimated_ttft`、`estimated_throughput`、`cold_start`、`explore`、`affinity_hit`、`weight_share`、`success_rate`、`bucket`、`near_optimal`、`note` 的 omitempty 子集；`near_optimal` 为 `*bool`，仅在 `adaptive` 且 `performance_margin > 0` 时对 warm 候选返回（近优 `true`、非近优 `false`），冷候选与探索提升的冷候选及 `margin=0` 时均不返回该键）。
- `effective_order`：触发后备排序时是**实际完成排序的内层 mode**（如 `rule_based` 未命中后备到 `failover` 则为 `"failover"`，若内层 `session_affinity` 也缺会话键再后备到 `failover` 同样为 `"failover"`），未触发后备时等于 `mode`。
- `effective_sequence`（上游 ID）与 `effective_sequence_names`（上游名称）：非 null 字符串数组（空时为 `[]`），顺序与 `candidates` 一致。
- `fallback`：**永远是非 null 对象** `{used: bool, order: string|null, reason: string|null}`。未触发后备为 `{"used": false, "order": null, "reason": null}`；触发后备时 `order` 为最终实际内层 mode，`reason` 为用 `" -> "` 连接的规范原因码链，每段只可能是 `rule_unmatched`、`rule_empty_candidates`、`session_key_not_found`（例如 `"rule_unmatched -> session_key_not_found"`）。
- `excluded`：非 null 数组（空为 `[]`），每项含 `upstream_id`、`name`、`policy_id`、`policy_name`、`reason`、中文标签 `reason_label`（非空）以及可缺省的 `cooling_until`、`detail`。`reason` 全集与中文标签对应：

  | `reason` | `reason_label`（中文） |
  | --- | --- |
  | `disabled` | 上游已停用 |
  | `policy_disabled` | 分组已停用 |
  | `binding_disabled` | 成员绑定已停用 |
  | `protocol_mismatch` | 协议不匹配（仅同协议转发） |
  | `cooling` | 冷却隔离中（含探针占用） |
  | `already_tried` | 本次请求已尝试 |
  | `quota_exhausted` | 配额已用尽 |
  | `rule_unmatched` | 未命中路由规则 |
  | `rule_empty_candidates` | 命中规则但无可用成员 |
  | `upstream_metadata_mismatch` | 成员标签/地域等元数据不匹配 |
  | `vision_unsupported` | 不支持图像输入 |
  | `effort_unsupported` | 不支持当前推理档 |
  | `capability_unknown` | 模型能力未通过预检 |

  未知 `reason` 的 `reason_label` 原样返回该字符串。
- `selection_error`：可选键，仅在策略草稿/对比接口无可用候选时出现，值为 `"no_available_upstream"`。
- `retry_policy`：可选键，当被试算策略的 `config.retry_policy` 非空时返回归一化后的 `retry_policy` 对象（含默认 `max_wait_ms` 与 `backoff` 默认值填充），供前端展示细粒度重试摘要。
- 会话亲和字段：当被试算策略 `mode` 为 `session_affinity` 或 `rule_based` 时返回（其他模式不返回这些键）：`affinity_key_source`（`explicit`/`default`/`prefix_hash`/`none`）、`affinity_pin_enabled`（pin 有效开启且本次有非空会话键，即本次激活 pin 查询）、`affinity_pin_hit`（查到 pin 且被 pin 上游位于最终候选首位才为 `true`；被 pin 上游冷却/非候选导致顺延或未查到 pin 时为 `false`）、`affinity_key_hash`（`SHA256(SessionKey)` 前 12 位小写 hex，无会话键为 `""`，绝不返回完整会话键或前缀明文）以及可选 `affinity_pinned_upstream_id`（仅 `Lookup` 查到 pin 时返回，指向非候选上游时仍返回该值但 `affinity_pin_hit=false`）。
- `rule_trace`：仅当被试算策略 `mode == "rule_based"` 时返回（其他模式**不返回该键**，包括 `failover` 等；0 条规则时返回非 null 空数组 `[]`）。策略草稿 `dry-run`、`dry-run-compare` 的 `saved`/`draft` 两侧以及下游 `dry-run` 共用同一生成逻辑，前端在 dry-run 结果与对比两侧自动渲染中文逐条明细。数组顺序与 `config.rule.rules` 一一对应，每项字段：

  | 字段 | 类型 | 含义 |
  | --- | --- | --- |
  | `rule_index` | int | 规则在 `rules` 中的 0 基下标 |
  | `rule_name` | string | 规则名（原样返回） |
  | `percent` | int | 归一化后的灰度百分比（0/100 表示全量） |
  | `reached` | bool | 是否轮到评估该规则（前序规则已直接命中截断、或前序滤空且 `continue_on_empty=false` 截断时为 `false`） |
  | `conditions_met` | bool | 该规则全部 `when` 条件的 `matched` 之 AND（各条件独立求值；即使 `reached=false` 也会独立求值给出真实条件结论） |
  | `percent_passed` | bool\|null | 灰度抽样是否通过；**未走到灰度判定时（`reached=false` 或 `conditions_met=false`）恒为 `null`**；0/100 全量为 `true`；1–99 抽样给出实际 `true`/`false` |
  | `percent_bucket` | int\|null | 仅 1–99 且走到灰度判定时返回桶号 `0..99`（与 `Select` 使用完全相同的 `offset`/`ruleIndex`/`ruleName`/`SessionKey` 哈希输入），其余情况为 `null` |
  | `where_matched_count` | int | 该规则 `where` 元数据过滤后的候选数（对传入的候选快照统计） |
  | `outcome` | string | 本条规则结局，6 值之一（见下表）；**只有 `matched` 与 `empty_fallback` 会对应 `Result.RuleIndex` / 最终生效规则** |
  | `conditions` | array | 非 null 数组，与 `when` 一一对应；无条件时 `[]` |

  `outcome` 枚举：

  | `outcome` | 中文含义 | 与最终选路关系 |
  | --- | --- | --- |
  | `matched` | 直接命中 | `reached && conditions_met && percent_passed && where_matched_count > 0`，直接生效返回非空候选（`fallback.used=false`），后续规则 `not_reached` |
  | `empty_fallback` | 滤空后触发后备 | 全链路结束后最终触发 `rule_empty_candidates` 后备的那条规则（最后一条滤空规则），对应 `matched_rule`/`rule_index` 且 `fallback.used=true` |
  | `empty_skipped` | 命中但滤空，已跳过 | `where` 过滤后候选为 0，但因前序未截断或 `continue_on_empty=true` 被跳过（非最终后备来源）；若后续规则直接命中，保持 `empty_skipped` 而不会误标为 `empty_fallback` |
  | `condition_not_met` | 条件未满足 | `reached=true` 且 `conditions_met=false`（不进入灰度与 `where` 计数过滤，`percent_passed=null`） |
  | `percent_not_met` | 灰度抽样未中 | 条件全满足但 1–99 抽样桶号 `>= percent`（`percent_passed=false`），继续后续规则 |
  | `not_reached` | 未轮到（前序规则已截断） | `reached=false`（`conditions` 中的条件仍独立给出真实求值结果） |

  `conditions[]` 每项字段：`source`/`key`/`op`（保留配置原字符串）、`expected`（`op=="in"` 时为 `values` 列表，否则为 `value`）、`actual`（实际观测值；`hour` 为 0–23 数字、`weekday` 为小写英文如 `"friday"`、`time` 为 `"HH:MM"`；未找到时为 `null`）、`found`（事实是否存在；时段类恒 `true`）、`matched`（与生产 `ruleConditionMatches` 完全一致的权威布尔结果）、`reason`（`exists_present` 存在性检查通过、`matched` 条件比较成立、`comparison_false` 值存在但比较不成立、`value_missing` 值不存在（含 `neq` 在内的非 `exists` 算子均不命中）、`eval_error` 求值异常按不命中处理）。
- `scores`、`requirements`、`requirements_satisfied` 与 `plan_preview`：`plan_preview` 每项含 `id`、`name`、`plan_status`、`mode`、`effective`、`adjusted`；静态能力候选为空时 HTTP 仍为 200 并返回 `requirements_satisfied=false`（`/admin/downstreams/{id}/dry-run` 的 `trace.terminal` 模拟 `status=400`、`error_code=capability_unsupported`）。
- `trace`：`schema=1`，包含 `route`、`facts`、`context`、`attempts`、`terminal`，与请求日志轨迹结构一致。示例 `body` 非空但省略 `model` 时自动补目标 Downstream 名（草稿用合成名 `draft-preview` 或指定 `downstream_id` 的名称）。
- **只读铁律**：三个 dry-run 接口绝不写 PG（不 `ReserveOffset`、不 `PinActiveUpstream`、不抢占半开探针租约、不计 `BeginAttempt` 在途），只读 `CurrentOffset` 与 `ActiveUpstream`；对会话亲和 pin 同样严格只读（只调 `Lookup`，绝不 `EstablishOrTouch`、不刷新 Redis TTL、不写本地缓存、不建立 pin）；绝不向上游 URL 发出任何 HTTP 请求。示例 headers/body 与会话原值不会写入响应 `facts`，不得用认证密钥作为示例会话标识。

`POST /admin/policies/dry-run-compare` 响应 200：

```json
{
  "saved": {"...": "同 dryRunResponse"},
  "draft": {"...": "同 dryRunResponse"},
  "order_changed": true,
  "first_candidate_changed": true,
  "added": ["u2"],
  "removed": ["u3"],
  "added_names": ["上游B"],
  "removed_names": ["上游C"]
}
```

其中 `order_changed` 比较两侧完整候选顺序，`first_candidate_changed` 比较首选上游是否变化，`added`/`removed`（及对应 `_names`）比较候选集增减，全部为数组（空为 `[]`）。

### 离线历史回放 `POST /admin/policies/dry-run-replay`

用草稿配置对历史 `request_logs` 中的真实选路结果做离线「如果当时用这个草稿会怎样」回放。相比向厂商真实发送镜像流量的 Shadow / Dark-launch，它**零上游配额与费用消耗**，适合在启用新策略或调整参数前验证首选与顺序变化。

请求体（全部字段可选地组合，但 `policy_id` 与 `downstream_id` 至少填一个；拒绝未知字段）：

```json
{
  "policy": {
    "name": "草稿",
    "note": "",
    "enabled": true,
    "mode": "adaptive",
    "config": {"max_attempts": 3},
    "upstreams": [{"upstream_id": "u1", "enabled": true, "weight": 1}]
  },
  "policy_id": "policy-uuid",
  "downstream_id": "downstream-uuid",
  "since_hours": 24,
  "limit": 50
}
```

| 字段 | 类型 | 规则与默认 |
| --- | --- | --- |
| `policy` | `PolicyInput` 对象 | 可选。传入时作为回放草稿（先 `Normalized()`，再过 `ValidatePolicyInput` 全量校验；成员 `upstream_id` 不存在返回 400 `field="policy.upstreams"`）。省略或 `null` 时改取 `policy_id` 对应的已保存策略配置作为草稿（此时 `policy_id` 必填，且 `policy_id` 不存在返回 **404**） |
| `policy_id` | string | 可选。非空时同时用于：① 过滤历史样本 `request_logs.policy_id = policy_id`；② 草稿省略时加载基准策略；③ 选路上下文标识。与 `downstream_id` 同时为空返回 400 `field="policy_id"` |
| `downstream_id` | string | 可选。非空时过滤历史样本 `request_logs.downstream_id = downstream_id`，并作为选路上下文 Downstream（若该 ID 存在则借用其配置并强制 `enabled=true`，不存在或为空则使用合成 `draft-preview` Downstream，不因此报错） |
| `since_hours` | int | 回溯小时数。省略或 `0` 归一为 **24**；合法范围 **1–720**，否则 400 `field="since_hours"` |
| `limit` | int | 拉取的最大历史行数（含后续会被跳过的行）。省略或 `0` 归一为 **50**；合法范围 **1–100**，否则 400 `field="limit"` |

样本筛选与回放口径：

1. SQL 按 `WHERE ($1='' OR policy_id=$1) AND ($2='' OR downstream_id=$2) AND created_at >= now - since_hours` 过滤，`ORDER BY created_at DESC, id DESC LIMIT limit` 取最近样本（`policy_id` 与 `downstream_id` 是 **AND** 关系）。
2. 以下行计入 `sample_count` 与 `skipped_count`，**不进入 `samples` 明细**，保证 `sample_count = evaluated_count + skipped_count`：协议不在 `chat_completions`/`responses`/`anthropic` 内、`trace` JSON 解析失败、`trace.attempts` 为空、或首次尝试历史候选与 `chosen` 均为空。
3. 已评估样本（计入 `evaluated_count` 与 `samples`）：
   - 历史顺序取 `attempts[0].selection.candidates` 按 `rank` 升序（同 rank 按 `upstream_id`）稳定排序并去重去空；历史首选取 `attempts[0].chosen`（为空回退候选首位）。
   - 回放输入：`facts.Now = 样本 created_at`（因此 `hour`/`weekday`/`time` 规则按历史发生时刻求值）、`protocol` 取样本协议、`stream`/`raw_bytes`/`declared_output_tokens`/`has_images`/`image_count` 与 `effort_name`（仅 `ExtractRequirements` 失败回退时）取 `trace.facts`；`body` 为脱敏后的 `request_body` JSON（无则为 `{}`），并从中重新提取 `Requirements`；`headers` 为空 map、`text` 为空串。**新规则来源在回放中的精确度**：`output_tokens` 直接取 `RequestFacts.OutputTokens = trace.facts.declared_output_tokens`（网关选路时已按协议优先级归一记录，回放**精确一致**）；`message_count` 从脱敏 `body` 的顶层 `messages`/`input` 求值，由于脱敏器把这两个键替换为 `"[N items]"`/`"[1 item]"`/`"[0 items]"`（非数组字符串计 1、空串计 0），而 `ruleMessageCount` 内置同一占位符解析规则，**回放与实时请求的 `message_count` 条数及全部比较结果完全一致**（`TestMessageCountLiveVsRedactedParity` 用真实 `RedactRequest` 往返断言验证）。因此只有 `header`/`text`、依赖嵌套在 `messages` 内的 `body` JSON Pointer 等确实丢失原文的条件在回放中为近似，`output_tokens`/`message_count` 不属于近似项。
   - 会话与游标：仅当 `trace.facts.session_key_found && session_key_hash != ""` 时设伪会话键 `"replay-h:" + SessionKeyHash`（`source="session_hash"`，只保留哈希分组一致性，不还原原会话键）；`Offset`、`Seed`、`ActiveUpstreamID` 取 `trace.context`；`tried` 为空集（模拟首次尝试），**不读取当前会话 pin**（`PinnedUpstreamID=""`），也不读取当前 `policy_active_upstreams`（`ActiveUpstreamID` 用历史 trace 值）。
   - 每次回放调用纯只读的 `router.SelectAt`（`Explain=false`），状态、配额窗口（强一致 flush 后快照）、在途快照在整个批次共享同一份只读快照，`now` 用于冷却判断。
   - `first_changed = (history_first_upstream_id != replay_first_upstream_id)`。**无可用候选**（回放候选为空）也计入 `evaluated_count` 与 `no_candidate_count`，此时 `replay_first_upstream_id` 为 `""`，只要历史首选非空即计为 `first_changed=true`，`order_changed=false`，`replay_error` 为 `"no_available_candidates"`（若 `SelectAt` 返回错误则取其错误字符串，同样保留该样本）。
   - `order_changed` 采用**共同候选相对顺序**口径：取同时出现在历史候选与回放候选中的去重候选（保持历史相对先后），若其中任意相邻共同候选在回放候选中的位置发生逆序则 `true`；共同候选少于 2 个恒为 `false`（因此子集裁剪/插入新候选本身不算顺序变化，除非打乱了既有共同候选的先后）。
   - `first_change_rate = first_changed_count / evaluated_count`、`order_change_rate = order_changed_count / evaluated_count`（`evaluated_count == 0` 时均为 `0`）。

响应 200：

```json
{
  "policy_id": "policy-uuid",
  "downstream_id": "",
  "policy_mode": "adaptive",
  "since_hours": 24,
  "limit": 50,
  "window_start": "2026-12-24T08:00:00Z",
  "generated_at": "2026-12-25T08:00:00Z",
  "sample_count": 10,
  "evaluated_count": 8,
  "skipped_count": 2,
  "no_candidate_count": 1,
  "first_changed_count": 3,
  "order_changed_count": 2,
  "first_change_rate": 0.375,
  "order_change_rate": 0.25,
  "samples": [
    {
      "request_id": "req-uuid",
      "created_at": "2026-12-25T07:10:00Z",
      "protocol": "chat_completions",
      "downstream_id": "downstream-uuid",
      "history_policy_id": "policy-uuid",
      "history_first_upstream_id": "u2",
      "history_first_upstream_name": "上游B",
      "history_candidate_ids": ["u2", "u1"],
      "history_candidate_names": ["上游B", "上游A"],
      "replay_first_upstream_id": "u1",
      "replay_first_upstream_name": "上游A",
      "replay_candidate_ids": ["u1", "u2"],
      "replay_candidate_names": ["上游A", "上游B"],
      "first_changed": true,
      "order_changed": true
    }
  ],
  "limitations": [
    "候选排序使用回放时的上游健康、冷却、在途、配额窗口与性能观测快照，非历史请求发生时的状态快照",
    "hour/weekday/time 规则按历史样本 created_at 求值，protocol/stream 与未脱敏顶层 body 字段按历史记录重放",
    "request_body 仅保留脱敏预览（messages/input/system/contents 为占位串、图片与密钥已抹除），且未保存请求头与原始正文，text/header 条件及部分 body 条件为近似回放",
    "会话亲和使用 trace 会话哈希派生的伪会话键分组（不还原原始会话键），不读取当前会话 pin；Percent 百分比抽样桶位可能与历史不同",
    "粘性固定上游取历史 trace.context.active_upstream_id，不读取当前存储的 active_upstream；上游启停、协议与模型能力配置按回放时当前配置生效",
    "比较口径：首选变化指历史首次尝试上游与回放首选不同；顺序变化指历史与回放共同候选（≥2 个）的相对顺序变化；回放无可用候选计入首选变化并单列 no_candidate_count"
  ]
}
```

- `samples` 为空时返回 `[]`（非 `null`），每项除上例外可选带 `"replay_error": "<code>"`（`omitempty`）。历史首选名称若不在历史候选列表内且为空，会尝试用回放候选中的同 ID 名称补齐（仍可能为 `""`）。
- `limitations` 固定包含上述 6 条中文口径说明；若草稿 `config.rule.rules[].when[]` 中存在 `source`（忽略大小写与首尾空白）为 `header` 或 `text` 的条件，末尾会按「先 header 后 text」各追加一条专项提示（说明历史未持久化请求头/原始正文，回放时为空导致相关规则命中必然近似）。客户端/调用方**必须展示 `limitations`**，不得只展示变化率。
- **只读保证**：本接口只读 PG `request_logs` 与既有快照读取接口，绝不调用 `ReserveOffset` 推游标、不写会话 pin、不改 `policy_active_upstreams`、不占探针租约、不写 `request_logs`、不向任何上游 URL 发出 HTTP 请求（已被自动化测试在多次回放前后核对游标 offset/行数、日志行数与上游 HTTP 调用计数不变所验证）。

## 策略版本历史、回滚与导入导出

均需 `Authorization: Bearer <admin-key>`。

### 导出与导入

```http
GET /admin/policies/export
POST /admin/policies/import
```

`GET /admin/policies/export` 返回 200 `PolicyExport`（按名称稳定排序；**绝不包含任何上游 `api_key` 等凭据**）：

```json
{
  "version": 1,
  "exported_at": "2026-12-25T08:00:00Z",
  "policies": [
    {
      "name": "主分组",
      "note": "",
      "enabled": true,
      "mode": "failover",
      "config": {"max_attempts": 3, "retry_on": ["transport"]},
      "upstreams": [{"upstream_id": "u1", "upstream_name": "上游A", "enabled": true, "weight": 1}]
    }
  ]
}
```

`upstreams` 每项只有 `upstream_id`（可省）、`upstream_name`、`enabled`（导入缺省 `true`）、`weight` 四个键。

`POST /admin/policies/import` 请求体为上述 `PolicyExport`（顶层只接受 `version`、`exported_at`、`policies`；`policies[].config` 可省）：

- `version` 必须为 `1`（否则 400，`field="version"`）；`policies` 长度须在 1–500 之间（否则 400，`field="policies"`）。
- 成员解析**优先按 `upstream_name` 精确匹配当前环境上游名称**，匹配不到时再按 `upstream_id` 兜底匹配当前环境上游 ID——因此跨环境迁移只要上游名称一致即可正确绑定，无需关心 UUID 不同。
- 全部成员解析成功后，在**单个 PG 事务**内按 `name` upsert：同名已存在策略走更新（生成新 revision，执行停用引用保护），不同名新建。任一成员上游名无法解析时**整体回滚、不写任何数据**，返回 400 `invalid_request`（`field="policies"`，`message` 含未解析上游名称列表 `unresolved upstream names: ...`）；任一策略触发停用引用冲突则整批回滚并返回 409。
- 成功返回 200：`{"imported": <条数>, "policies": [<PolicyDetailRead>, ...]}`（`policies` 非 null 数组，元素为完整策略详情含 `upstreams`）。

### 版本历史与回滚

```http
GET /admin/policies/{id}/revisions
GET /admin/policies/{id}/revisions/{revision}
POST /admin/policies/{id}/revisions/{revision}/rollback
```

- `GET .../revisions`：按 `revision` 倒序返回最近最多 100 条，响应 `{"revisions": [...]}`（无记录时为 `[]`；`policy_id` 不存在返回 404）。
- `GET .../revisions/{revision}`：返回单个 `PolicyRevision`（外层无包裹键），不存在返回 404：

  ```json
  {
    "id": "rev1",
    "policy_id": "p1",
    "revision": 3,
    "summary": ["模式由 failover 改为 adaptive"],
    "snapshot": {
      "name": "主分组",
      "note": "",
      "enabled": true,
      "mode": "adaptive",
      "config": {"max_attempts": 3, "retry_on": ["transport", "status_5xx"]},
      "upstreams": [{"upstream_id": "u1", "enabled": true, "weight": 1}]
    },
    "created_at": "2026-12-25T08:00:00Z"
  }
  ```

  `summary` 为非空中文差异摘要数组（创建记录为「创建分组「…」，模式 …，成员 N 个」；更新记录列出名称/启停/模式/尝试参数/子配置/成员顺序与权重等逐项差异，无差异时为 `["保存分组（配置无差异）"]`）。`snapshot` 为当时完整 `PolicyInput`。
- `POST .../revisions/{revision}/rollback`：请求 body 传 `{}`，将该版本 `snapshot` 作为一次新的更新写回（同样执行停用引用保护、成员校验、写新 revision、摘要首条为 `"回滚到版本 N"`，并失效路由缓存）。成功返回 200 `PolicyDetailRead`（最新策略详情），版本不存在返回 404，引用冲突返回 409。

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

`runtime` 各项还包含以下健康字段（兼容旧字段不变）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `success_rate` | number\|null | 当前成功率 EWMA（`upstream_runtime.success_ewma`，α=0.2，clamp `[0.01,1]`）；未采样为 `null` |
| `half_open` | bool | 冷却已到期、允许单探针试探且当前未被探针租约占住时为 `true` |
| `probe_until` | time\|null | 当前半开探针租约到期时间（未占用或已过期为 `null`/过期值） |
| `cooldown_level` | int | 当前冷却阶梯档位（非负，默认 `0`；`0` 为基础档，>0 依次表示同因连续冷却升档） |
| `cooldown_reason` | string\|缺省 | 当前受控冷却原因（`rate_limit`/`permission`/`upstream_5xx`/`transport`/`stream_idle`/`manual`）；无受控原因时省略（空串不输出） |
| `cooldown_base_seconds` | int\|缺省 | 最近一次写入冷却时的基础冷却秒数（权限冷却为 `[5s,30s]` 限幅后的秒数） |
| `credential_fingerprint` | string\|缺省 | 当前健康记录关联的 API Key SHA-256 小写 hex 指纹（64 字符，非明文；无指纹时省略） |

**冷却阶梯、原因维度与确定性重放规则**：
- **原因白名单**：只有上述 6 个受控枚举会写入 `cooldown_reason`；上游错误 body、错误文本或未知字符串一律归一为 `""`，绝不落库也不回显到 UI。失败到原因的映射：401/403 → `permission`；429 → `rate_limit`；传输错误或状态 0 → `transport`；408 与 5xx → `upstream_5xx`；已提交 2xx 流中断 → `transport`、流空闲超时 → `stream_idle`；非重试普通 4xx（如 400/404/422）健康中立，`cooldown_reason` 不变。非 `permission` 原因在达到 `cooldown_threshold` 触发冷却（或可信 `Retry-After` 触发冷却）时写入；`permission` 在达到 `max(cooldown_threshold, 2)` 次权限失败（或可信 `Retry-After`）触发权限冷却时写入。
- **阶梯倍率与抖动**：档位 `level <= 0`（基础档）冷却严格等于 `cooldown_duration`（**零抖动**，与历史行为精确一致）；`level > 0` 按 `base × 2^min(level, 5)` 计算（level 上限 8），基础时长先封顶 15 分钟，再叠加由 `upstream_id + level + op.at.UTC().Unix()` 经 SHA-256 派生的确定性 `[0, 20%)` 正抖动，最终再按 15 分钟封顶（因此高倍率被截断到 15m 的档位最终时长为精确 15m）。同一 `(upstream_id, level, base, at)` 输入永远得到同一时长，本地 overlay 与 PG 重放结果一致。
- **在途、并发与探针规则**：
  - 半开探针失败按**原档位 hold**（`cooldown_level` 不变、不升档；`reason` 非空时更新为受控原因），冷却时长按当前档位计算并与既有 `cooling_until`/可信 `Retry-After` 取较晚者。
  - 携带 `started_at`（尝试开始时间）的失败：若 `started_at` 早于上一次冷却截止时间 `prev_cooling_until`，视为冷却前已发出的在途请求——仍在冷却期内则保持原 `cooling_until` **不重启、不顺延、不升档**；冷却已过期才迟到则**不重新触发冷却、不升档**（仅累加连续失败数与用量）。
  - 未携带 `started_at` 的旧调用兼容原行为：冷却期内失败不顺延档位（level 不变）但可 `later` 顺延截止时间；冷却过期后再次触发冷却时，**仅当 `cooldown_reason` 与本次原因相同（同因）才升 1 档**（封顶 `maxCooldownLevel=8`），原因不同则重置回 `level=0` 基础档并记录新原因。
  - **权限冷却独立不混升档（非探针普通流量）**：401/403 非探针失败独立阈值 `max(threshold, 2)` 与时长 `[5s, 30s]` 限幅不变；一旦触发权限冷却（达阈值或可信 `Retry-After`），强制 `cooldown_level = 0`、`cooldown_reason = "permission"`，不进入 5xx/429 阶梯。**半开探针分支优先级高于权限分支**（`switch` 先判 `op.isProbe`）：半开探针返回 401/403 时按探针原档 hold 规则处理（`cooldown_level` 保持原档、`CooldownBaseSeconds` 为原冷却基数秒数、冷却时长按当前档位计算），同时 `cooldown_reason` 更新为受控的 `permission`——保持「探针失败无视权限计数门槛立即重冷却」语义。
  - **可信 `Retry-After` 精确不放大**：满足 `now < t <= now+24h` 的 `Retry-After` 直接按提示时间冷却（与既有 `cooling_until` 取较晚者），不被阶梯倍率放大、不抬升 `cooldown_level`。
- **清除与降级一致性**：完整 2xx 成功（非旧凭证迟到成功）清除冷却、连续失败数、半开租约并把 `cooldown_level`/`cooldown_reason`/`cooldown_base_seconds` 清零，**保留 `credential_fingerprint`** 与累计用量；无指纹的旧式成功调用保留已有指纹。`DELETE /admin/runtime/{upstream_id}` 同样清零阶梯但保留指纹。本地降级 overlay（内存态）与 PG 在线事务（`applyOpInTx`）及 PG 恢复后的 `localOp` 重放共用同一个 `applyOpToState` 纯函数，所有阶梯、原因、指纹、用量与窗口增量逐字段一致；`credential_fingerprint` 不匹配或 `suppressHealth` 的旧凭证操作在本地与重放两侧行为完全一致。前端「上游 → 健康」页展示「档位 / 原因」列（基础档/第 N 档 + 中文原因标签：限流/权限拒绝/上游 5xx/传输失败/流空闲超时/手动冷却）。

`has_record=false` 时 UI 显示“无记录”。完整 2xx 成功清失败计数、关闭冷却与探针租约；可信 Retry-After 可立即冷却。共享 Upstream 的健康与用量在所有绑定间共享。`inflight` 是当前进程在途数（内部由 32 分片 `atomic.Int64` 维护，释放幂等）；`ttft_ms` 和 `throughput_tps` 来自真实完整成功样本的 EWMA（失败样本不更新时延/吞吐 EWMA），未采样时为 null；`window_usage` 是当前 UTC 分钟窗口，日窗口另由调度读取。配额 token 窗口只计输入+输出（不含 cache-read 重复累加），流式未返回 `usage` 时按已读响应字节 `/4` 兜底估算 token。

**观测窗口落库与读取一致性口径（`upstream_usage_windows`）**：

- **同步 vs 批量分级**：`upstream_runtime` 的累计用量（`input_tokens`/`output_tokens`/`cache_read_tokens`/`request_count`）、连续失败、冷却/阶梯、`success_ewma`、TTFT/TPS EWMA 与探针租约始终保持同步事务写 PG，跨实例立即一致。只有**纯观测窗口表** `upstream_usage_windows`（分钟/UTC 日 4 个观测计数列）改为实例内本地聚合（按 `op.at` 原始 UTC 分钟/日桶归属，不按 flush 时刻归桶）后每 **250ms** 单事务 `UNNEST` 批量 `ON CONFLICT DO UPDATE SET col = upstream_usage_windows.col + excluded.col` 累加 upsert（绝不盲写绝对值覆盖并发实例），空闲自动停 ticker、有新增量再唤醒。
- **本实例读精确、不双计**：在线成功写（`pgErr == nil`）只进 `pendingWindows` 批量通道；断网/失败入队 `unflushed` 的操作在 `flushUpstream` 重放事务内直接 `addUsageWindows` 补写窗口，**绝不同时进入 `pendingWindows`**。`pendingWindows` flush 采用「快照复制不预删 → PG 事务提交 → 在锁内按已提交量相减」，并发新到达增量自然保留，失败整批原封不动（无需回合并）。`States(ctx)` 与 `CurrentUsageWindows`（管理面运行态列表、dry-run、本地强一致读取）先重放 `unflushed` 再 flush 本实例 `pendingWindows`（持有 `winFlushMu` 包住 flush、`readWindowsPG` 与 `pendingWindows` 快照，避免重复计算），返回 `PG 窗口 + 未落库 pendingWindows + unflushed` 精确值；若窗口批量 flush 失败但 PG 状态可读，仍通过 `overlayPendingWindows` 叠加返回精确值并允许 `States` 借成功读闭合 PG 熔断器。
- **跨实例纯窗口可见延迟**：实例 A 尚未刷入 PG 的内存 `pendingWindows` 对实例 B 不可见，跨实例纯观测窗口计数的可见延迟最多约一个刷新周期（250ms，另加刷库事务耗时），随后由 additive upsert 确定性收敛到精确总和。实例内自身读写立即可见。
- **崩溃暴露面**：进程被强杀最多损失最后一次成功 flush 之后未落库的**纯窗口观测增量**（正常 250ms 周期内），累计用量、配额硬状态与健康/冷却不受额外影响；网关进程内与重放语义不依赖该表做强一致健康判定。本网关配额与成本均为声明/观测口径（非厂商账单余额），配额 token 窗口另叠加本进程在途预估 token 预留。
- **网关路由热路径读（不供管理面强一致读使用）**：
  - `StatesForRouting(ctx)`：PG 未熔断时每次新鲜读取 `upstream_runtime`（**不跨请求缓存 `cooling_until`/`HalfOpen`**，保证 `UPDATE` 到期的半开探针与多实例冷却即时生效），叠加本实例 `unflushed` 状态增量、有效探针租约与 32 分片 `inflight` 计数；`WindowUsage` 置 `nil`，因为网关选路通过 `options.Usage` 提供窗口用量（`router` 优先用 `options.Usage`）。PG 熔断或查询失败时走本地 `localStates` 镜像，不返回错误。
  - `QuotaUsageForRouting(ctx)`：为路由选路提供窗口配额用量而不强制每请求同步 flush。优先读 250ms TTL 的 PG 窗口快照（缓存命中时直接叠加 `pendingWindows`）；未命中时 `winFlushMu.TryLock()` 成功则读 PG 刷新快照，失败（已有其他 goroutine 在刷新）则返回现有快照做 stale-while-revalidate（无快照时回退 `localWindows`）不排队阻塞。`pgBase=true`（PG/快照基底）时叠加 `m.unflushed` 窗口增量（`localWindows` 基底已含全部本地增量，不重复叠加 `unflushed`），最后合并 `ReservedTokens` 在途 token 预留；PG 熔断时回退 `localWindows` 本地精确镜像。

### 重置健康状态

```http
DELETE /admin/runtime/{upstream_id}
```

返回 204。清除冷却、半开探针租约（`probe_until`）、连续失败计数与成功率 EWMA（`success_ewma` 归 `NULL`），同时把 `cooldown_level`/`cooldown_reason`/`cooldown_base_seconds` 清零并清除进程内本地降级冷却 overlay；**保留 `credential_fingerprint`**、累计用量、TTFT/吞吐样本和配额窗口，不为原本无运行态行的上游新建 `upstream_runtime` 行。

## 健康检查与 Prometheus 指标

```http
GET /livez
GET /healthz
GET /metrics
```

| 端点 | 挂载监听 | 鉴权 | 语义 |
| --- | --- | --- | --- |
| `GET /livez` | 管理面 + 公共协议面 | 免鉴权 | 纯进程存活探针，不查 PG/Redis，返回 `200 {"status":"ok","process":true}`。PG 黑洞期间也始终 200，用于容器 liveness |
| `GET /healthz` | 管理面 + 公共协议面 | 免鉴权 | 就绪探针：PG Ping 有界超时 1.5s。PG 可用且配置就绪返回 200；PG 不可用（含黑洞超时）返回 **503** 且 `database:false`、`process:true`；Redis 未配置或不可用仅 `cache=false`，仍返回 200 |
| `GET /metrics` | **仅管理面**（公共协议面访问为 404） | 免鉴权 | Prometheus 文本暴露（`text/plain`），供内网 Prometheus/Grafana 抓取；PG 不可用时仍返回 200 且 `msr_postgres_up 0` |

正常 `/healthz` 200 响应：

```json
{"ready":true,"process":true,"database":true,"cache":true,"configuration":true,"status":"ok"}
```

**PG 短时故障降级行为**：PG 网络黑洞（如 `docker pause` 冻结进程但 TCP 不 RST）或宕机时，控制面 `/healthz` 按预期 503，但数据面 `/v1/*` **不返回 500**，而是基于进程内最近一次路由快照、本地互斥游标分配、本地 pin 与本地健康冷却/探针 overlay 继续同协议转发（游标/pin/路由回源单次查询有界超时 1.2s，运行态读写与清理操作均带独立超时）。PG 失败触发共享 **2s PG 熔断**（CAS 固定窗口、不被并发失败顺延），熔断期内游标/pin/路由/本地写直接走内存降级，避免多环节串行叠加超时；任一 PG 操作成功或 `/healthz` 探测 `Ping` 成功即立即闭合熔断，轮询游标与 pin 重新以 PG 持久值为准（本地游标不覆盖 PG，未在 PG 提交成功的位次跳变不影响单请求内不重复尝试同一上游的语义）。请求日志写入异步队列，PG 恢复后批量补写，队列满才丢弃并累计 `dropped`。Redis 故障时 RPM 降级单实例本地窗口。

`/metrics` 暴露的指标族（PG 聚合结果带 5s 进程内缓存 + 互斥单飞刷新，PG 不可达时快照缓存 1s 防雪崩，已满足高频 Prometheus 抓取削峰、不降为 1–2s 以免增加查询频率；纯窗口表 `upstream_usage_windows` 的 250ms 批量落库会使 `/metrics` 的分钟/日配额利用率较请求完成额外滞后最多约 250ms；无数据或分母为 0 的比率不输出该行）：

| 指标 | 类型 | 标签 | 口径 |
| --- | --- | --- | --- |
| `msr_up` / `msr_process_uptime_seconds` / `msr_go_goroutines` | gauge | 无 | 进程存活（恒 1）、运行秒数、goroutine 数 |
| `msr_postgres_up` | gauge | 无 | 1.5s 有界探测 PG 可达性：1 可达，0 不可达 |
| `msr_reqlog_queue_depth` / `msr_reqlog_written_total` / `msr_reqlog_dropped_total` / `msr_reqlog_failed_batches_total` | gauge / counter | 无 | 异步日志队列当前积压、累计写入条数、因队列满丢弃条数、写库失败批次数 |
| `msr_upstream_inflight` / `msr_upstream_cooldown_active` / `msr_upstream_cooldown_remaining_seconds` / `msr_upstream_half_open` / `msr_upstream_consecutive_failures` / `msr_upstream_success_ewma` / `msr_upstream_minute_requests` | gauge | `upstream_id` | 本实例实时运行态：在途数、是否冷却、剩余冷却秒、是否可半开探针、连续失败、成功率 EWMA、当前分钟请求数（来自内存 `Runtime` 管理器，PG 故障时仍可用） |
| `msr_policy_requests` | gauge | `policy_id, policy_name, mode, window="15m"` | 近 15 分钟该策略请求数（非空 `policy_id`） |
| `msr_policy_success_rate` | gauge | 同上 | `status_class='success'` 占比 |
| `msr_policy_retry_rate` | gauge | 同上 | 发生真实重试/切换的请求占比（`attempts > 1`） |
| `msr_policy_switch_count` | gauge | 同上 | 换上游次数合计（`SUM(attempts - 1)`，因同一上游单次请求绝不重试） |
| `msr_policy_ttft_p50_ms` / `msr_policy_ttft_p95_ms` | gauge | 同上 | 顶层 `ttfb_ms`（已是最终尝试 TTFB）的 P50 / P95 |
| `msr_policy_estimated_cost_micros` | gauge | `policy_id, currency, window="15m"` | 按 attempt 所属上游声明价估算 micros 成本；`cache_read` 价 0 回退输入价；普通输入 = `max(input-cache_read,0)`；每 attempt 加 `request_micros`；无定价上游不计入 |
| `msr_policy_cache_savings_micros` | gauge | `policy_id, currency, window="15m"` | 按声明价估算的缓存命中节省 micros：`clamp(cache_read_tokens,0,input_tokens) × max(0, input_price − effective_cache_price)`，`cache_price` 为 0 时回退 `input_price`（此时节省为 0），价差 ≤ 0 不计；按 `currency` 分标签绝不混算 |
| `msr_upstream_attempts` / `msr_upstream_attempt_success_rate` | gauge | `upstream_id, window="15m"` | 近 15 分钟执行尝试数 / `error_kind` 为空的尝试占比（200 但断流 `error_kind` 非空计失败） |
| `msr_upstream_cooldown_count` / `msr_upstream_switch_in_count` | gauge | `upstream_id, window="15m"` | 触发冷却的尝试次数（`cooled=true`）/ 换入次数（`seq > 1` 的尝试数） |
| `msr_upstream_ttft_p50_ms` / `msr_upstream_ttft_p95_ms` | gauge | `upstream_id, window="15m"` | attempt 级 `ttfb_ms` P50 / P95 |
| `msr_upstream_estimated_cost_micros` | gauge | `upstream_id, currency, window="15m"` | 上游维度近 15 分钟估算成本 micros（公式同策略成本） |
| `msr_upstream_cache_savings_micros` | gauge | `upstream_id, currency, window="15m"` | 上游维度近 15 分钟缓存命中节省估算 micros（公式同 `msr_policy_cache_savings_micros`） |
| `msr_upstream_quota_limit` / `msr_upstream_quota_utilization_ratio` | gauge | `upstream_id, limit`（`rpm`/`tpm`/`rpd`/`tpd`） | 仅在该限额 > 0 时输出；分子为 PG 当前 UTC 分钟或 UTC 日窗口观测值（token = 输入+输出），分母为上游声明 `routing.quota`，比值可能 > 1 |

## 管理错误码

管理接口错误统一为 `{"error":{"code":"...","message":"...","field":"可选字段名","retryable":bool,"details":可选}}`（`field` 与 `details` 可省略）：

| code | HTTP | retryable | 含义 |
| --- | --- | --- | --- |
| `unauthorized` | 401 | 否 | 管理密钥错误或缺失 |
| `invalid_request` | 400 | 否 | 字段、JSON（含未知字段）、策略参数、规则条件/敏感头/JSON Pointer 或成员数组校验失败（带 `field`） |
| `capability_unsupported` | 400 | 否 | 图像/推理档等原生能力静态不满足（数据面返回协议原生错误格式，管理对话预检返回 `field="content"` 或 `"effort"`） |
| `disabled` | 403 | 否 | Downstream 禁用（或禁用的已保存下游 dry-run） |
| `not_found` | 404 | 否 | Downstream、Policy、Upstream、版本记录或引用目标不存在 |
| `conflict` | 409 | 否 | 唯一名称冲突；启用中 Downstream 绑定已停用 Policy；停用或删除仍被引用的 Policy（附 `error.details.downstreams: [{id,name}]`） |
| `rate_limit_exceeded` | 429 | 是 | 触发限速（数据面下游 RPM/并发主动限速返回协议原生 429 错误并带 `Retry-After` 等限速响应头；日志 `status_class=rejected`） |
| `no_available_upstream` | 503 | 是 | 存在/不存在可用候选但冷却、配额、已尝试或 `max_attempts` 耗尽，或所有候选在响应提交前失败 |
| `service_unavailable` | 503 | 是 | 依赖服务暂不可用 |
| `internal_error` | 500 | 是 | 内部失败，底层细节、SQL 和凭据不外泄 |

## 管理接口：系统设置

```http
GET /admin/settings
PUT /admin/settings
Authorization: Bearer <admin-key>
```

GET 返回 `settings`、只读 `env`、`derived` 和 `log_writer`：

```json
{
  "settings": {
    "gateway_key": "sk-...",
    "cooldown_threshold": 3,
    "cooldown_duration_seconds": 60,
    "response_header_timeout_seconds": 60,
    "stream_idle_timeout_seconds": 120,
    "log_retention_days": 7,
    "capture_bodies": false,
    "updated_at": "2026-12-25T08:00:00Z"
  },
  "env": [{"name": "MSR_PG_MAX_CONNS", "value": "32", "secret": false, "set": true}],
  "derived": {"gateway_listen": ":12347", "admin_listen": ":12346", "redis": {"enabled": true, "cache_ttl_seconds": 300}},
  "log_writer": {"queued": 0, "written": 1234, "dropped": 0, "failed_batches": 0}
}
```

- 7 个可修改字段（PUT 全量提交，**拒绝 `updated_at`、`log_writer` 等额外字段**）：`gateway_key`、`cooldown_threshold`、`cooldown_duration_seconds`、`response_header_timeout_seconds`、`stream_idle_timeout_seconds`、`log_retention_days`、`capture_bodies`。PUT 成功返回 200 `settings.Settings` JSON（即上述 `settings` 对象的同构结构，含 7 个输入字段与 `updated_at`）。
- `stream_idle_timeout_seconds`：上游响应/流每次读取的最大空闲秒数；合法值为 `0`（归一为默认 `120`）或 `5..3600`，其他值（如 `3`）返回 400 且 `field == "stream_idle_timeout_seconds"`。旧库默认迁移为 120。
- `log_writer`：异步日志写入器实时计数器 `queued`（当前队列深度，int）、`written`（累计成功写入条数）、`dropped`（因队列满丢弃条数，>0 时 UI 显示显著告警）、`failed_batches`（PG 写入失败批次数）；未接入写入器时返回全 0 对象。
- `env` 每项含 `name`、`secret`、`set` 与可省略的 `value`：敏感项（`MSR_PG_DSN`、`MSR_ADMIN_KEY`、`MSR_REDIS_PASSWORD`）`secret=true` 且永不回显 `value`；非敏感项（含 `MSR_REDIS_ADDR`、`MSR_REDIS_DB`、`MSR_CACHE_TTL`、`MSR_ADMIN_LISTEN`、`MSR_GATEWAY_LISTEN`、`MSR_PG_MAX_CONNS`、`MSR_PG_MIN_CONNS`）在环境变量已设置（`set=true`）时给出字符串 `value`。
- **多实例同步**：`PUT` 在 PG 事务中写入并以 PG `clock_timestamp()` 更新 `updated_at`，本实例立即生效。每个实例后台按 **3 秒**周期执行 `SyncOnce`，比较 `updated_at` **单调递增**才替换内存快照（锁内二次比较防止旧读覆盖刚写入的新值），因此实例 A 修改后实例 B **≤3 秒内自动生效**，无需重启。PG 故障时同步失败并保留当前内存快照继续使用。
- 监听地址、PostgreSQL、Redis、PG 连接池与缓存 TTL 与管理密钥只能通过环境变量修改并重启。`MSR_GATEWAY_KEY`、`MSR_COOLDOWN_*`、`MSR_RESPONSE_HEADER_TIMEOUT` 环境变量只用于首次初始化 `system_settings`；已有设置行后以数据库为准。

## 管理接口：请求日志与路由轨迹

```http
GET /admin/logs/requests
GET /admin/logs/requests/{request_id}
DELETE /admin/logs/requests
```

列表支持查询参数（由 `reqlog.ParseFilter` 解析，非法参数返回 400 `invalid_request`）：

| 参数 | 取值 | 说明 |
| --- | --- | --- |
| `range` | `all`、`today`（或 `day`）、`7d`（或 `7_days`）、`30d`（或 `30_days`） | 快捷时间窗；`today/day` 结合 `tz`（IANA 时区，非法时区返回 400）取本地零点起一日 |
| `from`、`to` | RFC 3339 时间字符串 | 显式起止时间，须 `from < to` |
| `source` | `gateway` 或 `chat` | 请求来源 |
| `downstream_id`、`policy_id`、`upstream_id`、`request_id` | string | 实体筛选；`upstream_id` 在列表接口按任意一次尝试匹配，横比接口按请求归集 |
| `status_class` | `success`、`client_error`、`upstream_error`、`rejected`、`canceled` | 状态分类精确过滤（其他值 400） |
| `retried` | `true` 或 `false` | 是否发生真实重试/切换（按 `l.attempts > 1` 过滤） |
| `cursor`、`limit` | string / int | 分页游标与每页条数（默认每页 50 条） |

默认返回含 `items`（同 `logs` 字段）与 `next_cursor`（无更多时为 `null`）。详情包含完整 `trace`（`schema=1`）、`attempts` 尝试记录（`request_attempts` 行，含 `upstream_name`、`retry_reason`、`retried`、`error_kind`、`ttfb_ms` 等），以及仅在显式开启 `capture_bodies` 时存在的脱敏请求/响应摘要。DELETE 清空全部请求日志。请求日志异步批量写入，默认保留 7 天；日志写入失败或丢弃不影响转发（计数见 `GET /admin/settings` 的 `log_writer` 与 `/metrics` 的 `msr_reqlog_*`）。

### `status_class` 五值判定口径（`reqlog.StatusClass(status, errorCode)`，按以下优先级顺序）

判定第二参数是顶层 `error_code`（`RequestLog.ErrorCode`），优先级高于 HTTP status：

1. `error_code == "rate_limit_exceeded"` → **`rejected`**（下游自身触发 RPM/并发限速，不是上游故障）。
2. `error_code == "response_interrupted"` 或 `"stream_idle_timeout"` → **`upstream_error`**（上游断流或流空闲超时，即使 HTTP `status` 已是 200 也归此类，UI 列表/详情据此将 200 标红或橙）。
3. `status == 0` → **`canceled`**（客户端主动取消，`error_code` 通常为 `client_canceled`）。
4. `200 <= status < 300` → **`success`**（完整读完的 2xx；`client_write` 写客户端失败但已提交 200 仍归 `success`）。
5. `status == 401 || status == 403` → **`rejected`**（鉴权/权限拒绝）。
6. `status == 429 || status >= 500` → **`upstream_error`**（含上游 429、503 `no_available_upstream` 等）。
7. 其余 4xx（如 400、404、408）→ **`client_error`**。

其他关键口径：

- **`attempts` 与 `request_attempts` 只含真实发起的上游尝试**：不会混入纯路由选择行或半开探针抢租失败但未执行的候选。限速拒绝（`status_class=rejected`、`error_code=rate_limit_exceeded`）与选前能力拒绝（`capability_unsupported`）为 `attempts=0`，详情 `attempts` 为 `[]`。
- **`retried` 只在后面真正发起了下一次 attempt 时为 `true`**：末次失败 `retried=false`；达 `max_attempts` 上限停止时该次 trace `retry.reason="max_attempts"` 并记 `retry.decision="stop"`，无剩余候选时为 `"no_candidates"`。其他 `retry_reason` 枚举包括 `transport`、`status_5xx`、`status_429` 等状态类原因、`success`、`not_retryable`、`condition_max_retries`（命中 `retry_policy.per_condition_max_retries` 分类切换上限而停止）、`client_canceled`、`committed`、`response_interrupted`、`stream_idle_timeout`（`trace` 中 `retry.decision` 为 `"retry"` 或 `"stop"`）。
- **顶层 `ttfb_ms`、`upstream_id`、`upstream_name` 取最终产生对外结果的尝试**（`attempts` 最后一行），不再取首个非空 TTFB：例如上游 A 50ms 返回 502、上游 B 1200ms 返回 200，则顶层 `ttfb_ms` 约为 1200ms。某次 attempt 未拿到首字节时其 `ttfb_ms` 为 `null`（未达首字节的传输失败不记 0ms）。
- **顶层 `error_code`**：上游断流为 `response_interrupted`，流空闲超时为 `stream_idle_timeout`，下游限速为 `rate_limit_exceeded`，客户端取消为 `client_canceled`，重试/无候选耗尽对外 503 时为 `no_available_upstream`；上游直接返回的非重试 HTTP 错误透传时 `error_code` 为空串（由 `status` 决定 `status_class`）。`request_attempts.error_kind` 失败时非空（`"response"`、`"transport"`、`"response_interrupted"`、`"stream_idle_timeout"`），成功尝试为 `NULL`/空。
- **`client_error` 纯展示层中文语义（后端字段与枚举完全不变）**：普通 4xx（非 401/403/429，即 `client_error`）由网关 `RecordUsageOnly` 记录已发生用量后原样透传（`trace.terminal.reason="completed"`、`attempt.outcome.retry.decision="stop"`、`retry.reason="not_retryable"`、`cooled=false`）。管理 UI 仅在前端展示层将其细化为具体中文语义（400/422 `error_code=invalid_request` → 「请求参数非法」、400 → 「请求参数/格式错误」、404 → 「模型或接口路径不存在」、408 → 「请求处理超时」、409 → 「请求状态冲突」、413 → 「请求体过大」、422 → 「参数语义校验未通过」、431 → 「请求头过大」、451 → 「合规原因不可用」、499 → 「客户端主动断开」、其它 4xx → 「客户端请求错误」），并在详情页展示「原样透传、未切换其他上游重试、未冷却上游、未惩罚失败率（仅记录已发生用量）」说明卡与「透传上游客户端错误（流程结束）」终止原因文案；`LogFilterBar` 的 `status_class` 过滤项标签仍为「客户端错误」，后端接口返回值、健康统计与冷却行为均不做任何改动。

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
GET /admin/usage/policy-comparison
```

前四者均支持与请求日志相同的时间和实体筛选参数（`range`、`from`、`to`、`tz`、`source`、`downstream_id`、`policy_id`、`upstream_id`、`status_class`、`retried`、`request_id`，非法参数返回 400 `invalid_request`）。趋势空桶补零；breakdown 按输出 tokens 降序。下游与分组按请求归集；上游 breakdown 的尝试成功计数口径为 `status BETWEEN 200 AND 299 AND COALESCE(error_kind,'')=''`（200 但流中断的尝试不计成功）。分母为 0 的比率返回 `null`。

### 分组效果横比 `GET /admin/usage/policy-comparison`

用于用量页横向比较各 Policy 的实际效果（「adaptive 比 failover 好没好、cost_first 省了多少钱」）。只统计筛选范围内 `policy_id` 非空的 `request_logs` 行，按 `policy_id` 分组、按 `requests DESC, policy_id` 排序；若传入 `policy_id` 筛选则只横比该策略。响应 `200 {"rows":[...]}`（无数据时为 `[]`，非 `null`）：

```json
{
  "rows": [{
    "policy_id": "p1",
    "policy_name": "主分组",
    "mode": "adaptive",
    "requests": 120,
    "success_rate": 0.983,
    "retry_rate": 0.1,
    "switch_rate": 0.05,
    "ttfb_p50_ms": 120.5,
    "ttfb_p95_ms": 340.2,
    "estimated_cost_micros": 123456.0,
    "currency": "USD",
    "costs": [
      {
        "currency": "USD",
        "estimated_cost_micros": 123456.0,
        "estimated_cache_savings_micros": 5200.0,
        "cache_read_tokens": 4200
      }
    ],
    "cache_hit_rate": 0.42,
    "input_tokens": 10000,
    "output_tokens": 2000,
    "cache_read_tokens": 4200
  }]
}
```

| 字段 | 口径 |
| --- | --- |
| `policy_name`、`mode` | 取该分组在筛选窗口内最新一条日志的 `policy_name` 与 `mode` |
| `requests` | 请求数 `COUNT(*)` |
| `success_rate` | `status_class='success'` 请求占比；0 请求为 `null` |
| `retry_rate` | `attempts > 1` 的请求占比 |
| `switch_rate` | 存在 `retried=true` 尝试行的请求占比 |
| `ttfb_p50_ms`、`ttfb_p95_ms` | 顶层 `ttfb_ms` 的 `percentile_cont(0.5/0.95)`（自动忽略 NULL，全 NULL 返回 `null`） |
| `costs` | 按 `(policy_id, currency)` 分组聚合的非空币种桶数组（`currency` 来自 attempt 所属上游 `routing.pricing.currency`，`currency=''` 的未定价上游 attempt 不进入任何币种桶），**恒为非 null 数组**（无定价桶时为 `[]`），按 `currency` 字典序排序；多币种各自成行展示，**绝不跨币种混加** |
| `costs[].currency` | 币种代码（如 `"USD"`、`"CNY"`，非空字符串） |
| `costs[].estimated_cost_micros` | 该币种桶内 attempt 声明价成本合计（`float64` micros）。逐 attempt 公式：`max(input_tokens - cache_read_tokens, 0)*input_price + cache_read_tokens*cache_price + output_tokens*output_price + request_price`（micros/百万 token 价换算），`cache_read_price` 为 0 或缺失回退 `input_price`，`request_price` 仅在该 attempt 关联到上游时累加；请求归集口径为命中筛选请求的该币种 attempt 全部累加 |
| `costs[].estimated_cache_savings_micros` | 该币种桶内缓存命中节省估算（`float64` micros）：逐 attempt 计算 `clamp(cache_read_tokens,0,input_tokens) × max(0, input_price − effective_cache_price) / 1e6` 后求和，其中 `effective_cache_price = cache_price != 0 ? cache_price : input_price`（缓存价 0 回退输入价时节省为 0，缓存价 ≥ 输入价的负差不计） |
| `costs[].cache_read_tokens` | 该币种桶内 `clamp(cache_read_tokens, 0, input_tokens)` 后的缓存读取 token 合计（int64） |
| `estimated_cost_micros` | **兼容投影**：仅当 `costs` 恰有 1 项时等于 `costs[0].estimated_cost_micros`；多币种（`len(costs) >= 2`）或无定价桶时恒为 `0`，**绝不把多币种加成总额** |
| `currency` | **兼容投影**：仅当 `costs` 恰有 1 项时返回 `costs[0].currency`（如 `"USD"`），否则返回 `""`（多币种或空桶不加单一币种符号，前端遍历 `costs` 分行渲染） |
| `cache_hit_rate` | `cache_read_tokens / (input_tokens + cache_read_tokens)`；分母为 0 返回 `null` |
| `input_tokens`、`output_tokens`、`cache_read_tokens` | 窗口内累加的 token 计数（int64） |

成本与缓存节省同样是基于 `routing.pricing` 声明价与日志观测 token 的估算值，不是厂商账单金额。前端「估算成本」与「缓存节省」两列均按 `row.costs` 逐币种分行显示（如 `¥2.5000` 与 `$0.0800` 各占一行），`costs` 为空时显示 `—`。

## 管理接口：对话

```http
GET|POST /admin/chat/sessions
PATCH|DELETE /admin/chat/sessions/{id}
GET|POST|DELETE /admin/chat/sessions/{id}/messages
```

POST 新建会话无需选择下游和协议；POST 消息通过 `downstream_id`、`protocol` 指定本次发送的路由，可选 `effort` 指定推理档名（空字符串表示“自动/不指定”，不发 `reasoning_name`），可选 `attachments` 为 `[{"mime":"image/png","data":"<无 data: 前缀的 base64>"}]`。附件最多 4 张、单张解码后不超过 4 MiB，MIME 限 PNG/JPEG/WebP/GIF 且校验魔数；支持纯图（`content` 为空字符串）、图文混合，纯图默认标题为“图片对话”。历史无附件时保持字符串 `content`，有附件时按 OpenAI `image_url`、Responses `input_image`、Anthropic base64 `image` 原生块构造并跳过 error 消息；附件在 `attachments` JSONB 中持久化。

发送前先对完整历史+本次输入运行共享 `Plan` 求静态合格候选：若无满足图片与档组合的成员，管理 API 返回 HTTP 400 `{"error":{"code":"capability_unsupported","field":"content|effort","retryable":false}}`，不落 user/error 行。通过预检后进入真实网关（严格选择满足组合的子集），若上游或运行失败仍保存 user 与 `role=error` 并返回 HTTP 200 messages；显式选档成功时助手 `meta` 含 `effective_effort` 和 `effort_adjusted`。会话记录最近一次下游和协议供回显。
