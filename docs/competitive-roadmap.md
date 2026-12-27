# 竞品逻辑优点与 Relay 演进路线

> 调研检索日期：2026-12-25。本文只吸收与 Relay 产品定位兼容的调度、弹性、配额与可解释性逻辑，不照搬竞品宣传口径或商业版包装。每条方向都标明收益、代价与边界契合方式，供后续排期直接取用。

## 0. 结论先行

Relay 当前最有价值的差异化不是「支持多少种协议互转」，而是：**同协议纯转发、单 Policy 内可解释的选前排序、严格的重试与响应提交边界、PG 故障下数据面持续可用，以及每次决策都能给出人类可读理由**。竞品调研印证了这一路线——闭源云控制面、跨协议 IR 转换和不可解释黑盒路由恰恰是运维事故与厂商锁定的主要来源。

后续投入优先级：

1. **先把单次请求的失败归因与冷却粒度做细（P0-1、P0-2）**：冷却不被窗口 refill 提示误放大、凭证权限错误与过载错误分开算账、阶梯冷却与换 Key 清旧账。这是直接减少「好节点被误伤冷却、坏节点反复被试」的投入。
2. **再做热路径削峰与缓存亲和（P0-3、P0-4）**：限流拒绝不占额与热路径快照/分片削峰在本轮已打基础；下一步收益最大的是长 system prompt / Agent 工具定义场景的前缀哈希缓存亲和（在不破坏显式亲和与故障切换的前提下降低上游缓存未命中成本）。
3. **用模板降低配置门槛，而不是增加运行时模式（P0-5）**：12 个顶层 mode 已足够表达策略，缺的是「我该选哪个」的场景化起点。纯前端「应用模板」展开填充现有表单即可，不引入新的运行时分支。
4. **调参建议、影子试算与分层优先级放 P1/P2**：坚持先离线对比、人工确认，再考虑灰度；不引入黑盒自动改权重。

---

## 1. 硬边界与证据等级

### 1.1 Relay 不可违背的四条边界

1. **只做同协议转发**（`openai_chat`、`openai_responses`、`anthropic`）。不做跨协议转换，不做跨模型或跨 `NativeModel` fallback。能力（图像、推理档等）不符在游标预留前返回 `400 capability_unsupported`，不冷却、不重试、不计尝试。
2. **一个下游绑定一个 Policy；后备是同一候选集上的选前排序内联后备**（`rule_based → session_affinity → 9 基础序`，最深 2 跳），不是跨 Policy 调用链。响应一旦提交绝不切换上游；同一上游单次请求内绝不重试；单次请求尝试总数受全局 `MaxAttempts` 约束。
3. **成本与配额均为本网关观测/声明值**（`routing.pricing` 声明单价、PG 分钟/UTC 日窗口用量），不是厂商真实账单余额，也不向客户端承诺厂商账户剩余额度。
4. **降级不牺牲数据面与控制面语义清晰**：PG 不可用时转发走本地快照与本地状态，恢复后确定性重放；`/livez` 只看进程存活，`/healthz` 反映 PG 可用性；Redis 限流/缓存失败降级本地并在语义上明确标注单实例口径。

任何演进建议若与上述四条冲突，直接归入「不建议学」，不因竞品已实现而破例。

### 1.2 证据等级约定

- **官方文档确证**：来自竞品官方文档站公开页面。
- **官方源码/API 确证**：直接核对公开仓库源码或 OpenAPI/Go 结构体定义，优先级最高（用于纠正文档超前宣传）。
- **厂商自测基准**：厂商自己发布的性能数据（如网关开销微秒数），受测试环境与方法影响，仅作量级参考。
- **社区/媒体信息**：仅用于发现线索，不作为设计依据。
- 本文**不引用**任何未经证实的「成本下降 X%」「延迟降低 Y%」厂商营销数字作为收益承诺；下文收益均以机制因果推导表述。

---

## 2. 行业状态核实与常见误读勘误

调研中发现的竞品现状与宣传偏差，直接影响「值不值得学」的判断：

| 对象 | 核实结论 | 对 Relay 的含义 |
| --- | --- | --- |
| TensorZero | 官方仓库 `tensorzero/tensorzero` 已于 **2026-06-12 归档为只读**。其配置中的 `adaptive` 并非文档惯称的 epsilon-greedy / Thompson 采样，而是 **track-and-stop best-arm identification**；配置中也没有独立的冷却阶梯或主动 healthcheck 配置键。 | **不引入对其组件的依赖**；它的 best-arm 思路只适合离线参考，不能当成「成熟在线自适应范式」照搬。 |
| Portkey AI Gateway | GitHub 仓库未归档，但最后 tag 停在 v1.15.2；Palo Alto Networks 于 **2026-05-29 宣布完成对 Portkey 的收购**。源码核实：OSS 中 circuit breaker 主要是钩子骨架（核心状态机在托管/企业侧），部分文档配置在 OSS 代码路径中并不生效。 | 学它的**重试条件分类、退避抖动、canary 配置结构**（有源码可核），不学「文档写了但 OSS 是空壳」的承诺方式；Relay 文档必须与代码逐条对齐。 |
| Envoy AI Gateway | 已更名为 **Agent Router**（`aigateway.envoyproxy.io` 301 跳转 `theagentrouter.ai`，原 GitHub 组织/仓库重定向）。 | 引用与跟踪改用新名称与 `theagentrouter` 仓库，避免照旧文档找错项目。 |
| Bifrost | 明确拆分 **OSS 与 Enterprise 授权边界**：Held-key 旁路冷却、Adaptive Routing、Circuit Breaker 属于 **Enterprise**；OSS 可核实的是 `weightedrandom` 无锁选 key、`plugins/governance/limitstate.go` 的不可变值快照 + CAS + 异步增量落库等实现。 | 学 OSS 源码里可核实的**并发与状态落库结构**（CAS 快照、异步计数合并），把 Enterprise 机制只当设计灵感，不把它的开源可用性当成事实写进对比。 |
| LiteLLM | 官方文档明确警告 `usage-based-routing` 依赖 Redis 延迟、不建议高流量生产；`cache_aware_routing` 实际是 **K8s pod rendezvous hashing**，不是按 prompt 前缀内容哈希。 | 性能敏感路径不能把每次选上游都同步绑死在 Redis RTT 上；前缀哈希缓存亲和需按 prompt 前缀内容自行定义（见 P0-4）。 |
| New API | 渠道亲和支持 `SkipRetryOnFailure` 一类开关。 | 这是**反面教材**：为了缓存亲和在失败时不切换，牺牲故障恢复。Relay 的 `prefer` 模式允许「先亲和、失败必切」，绝不学 `SkipRetryOnFailure: true`。 |

主要来源：
- TensorZero 归档与配置参考：<https://github.com/tensorzero/tensorzero>、<https://github.com/tensorzero/tensorzero/blob/main/docs/gateway/configuration-reference.mdx>、<https://github.com/tensorzero/tensorzero/blob/main/docs/gateway/guides/retries-fallbacks.mdx>
- Portkey 收购与源码：<https://www.paloaltonetworks.com/company/press/2026/palo-alto-networks-completes-acquisition-of-portkey-to-secure-ai-agents>、<https://github.com/Portkey-AI/gateway/blob/main/src/handlers/retryHandler.ts>、<https://github.com/Portkey-AI/gateway/blob/main/src/globals.ts>
- Agent Router：<https://theagentrouter.ai/>、<https://github.com/theagentrouter/agent-router/blob/main/api/v1beta1/ai_gateway_route.go>
- Bifrost 文档与源码：<https://docs.getbifrost.ai/features/retries-and-fallbacks.md>、<https://docs.getbifrost.ai/features/keys-management.md>、<https://docs.getbifrost.ai/features/governance/budget-and-limits.md>、<https://docs.getbifrost.ai/providers/session-affinity.md>、<https://docs.getbifrost.ai/enterprise/adaptive-routing/how-it-works.md>、<https://docs.getbifrost.ai/enterprise/circuit-breaker.md>、<https://github.com/maximhq/bifrost/blob/dev/plugins/governance/limitstate.go>
- LiteLLM：<https://docs.litellm.ai/docs/routing>、<https://docs.litellm.ai/docs/proxy/reliability>、<https://docs.litellm.ai/docs/proxy/rate_limits>、<https://docs.litellm.ai/docs/proxy/load_balancing>、<https://docs.litellm.ai/docs/traffic_mirroring>、<https://docs.litellm.ai/docs/proxy/cache_aware_routing>
- New API：<https://github.com/QuantumNous/new-api/blob/main/service/channel.go>、<https://github.com/QuantumNous/new-api/blob/main/setting/operation_setting/channel_affinity_setting.go>

---

## 3. 本轮硬化已建立的能力基线（不再重复造轮子）

以下能力已在仓库代码中存在（具体字段与口径以 `docs/api.md` 为准），后续路线在此基础上增量演进：

- **12 个顶层调度 mode 与 2 跳内联后备**：`failover`、`round_robin`、`weighted_random`、`least_busy`、`latency_based`、`cost_first`、`quota_aware`、`adaptive`、`session_affinity`、`rule_based`、`sticky_failover` 等；后备为同候选集选前排序（`rule_based → session_affinity → 基础序`），`FallbackInfo` 记录 `used/order/reason`（含 `rule_empty_candidates` 等细分原因码）。
- **规则可解释与严格过滤**：`rule_based` 支持多算子矩阵与 `continue_on_empty`、命中但滤空后的 `fallback_order`；敏感请求头（40 项凭证/逐跳头清单）在保存规则与亲和条件时直接 400 拒绝；转发时 Upstream 自定义头强制忽略 `Authorization`/`Proxy-Authorization`/`x-api-key`/`Host`/`Content-Length` 及标准逐跳头。
- **失败归因与运行健康解耦**：`runtime.RecordFailureClass` 区分权限（401/403）、速率限制（429）、5xx、传输错误、超时、客户端 4xx 等类别；权限冷却限幅在 `[5s, 30s]` 且阈值至少 2 次；普通 4xx / 调用方取消 / 已提交 2xx 流由 `RecordFinal` 中性处理，不污染健康计数与 `SuccessEWMA`。
- **半开单探针租约与手动恢复**：半开探针租约 30s，同一冷却窗口内只有一个请求充当探针；`ResetHealth` 同步清 PG 与本地 overlay 的 `cooling_until`、`probe_until`、`consecutive_failures`、`success_ewma` 并释放探针租约。
- **流中断与空闲超时**：支持 `stream_idle_timeout_seconds`（系统设置 0 走默认 120s，合法区间 5–3600，3s 周期跨实例单调同步）；首字节前失败可按 `retry_on` 切换，响应提交后断流不重试但日志落 `response_interrupted`/`stream_idle_timeout` 且 `StatusClass` 记为 `upstream_error`（即使 HTTP 状态是 200）。
- **能力复核共用同一管线**：真实转发预检、dry-run 与 Upstream 重排共用 `ApplyBodyPipeline`（`defaults → effort → overrides → strip`）后的请求体重新计算非 extension 推理档与图像需求，保证「试算看到的」与「真实发出的」一致。
- **Downstream 限速与配额**：PG 分钟/UTC 日窗口观测配额；Downstream `rpm` 经 Redis Lua 跨实例固定分钟桶共享（失败降级本地计数），`max_concurrency` 为单实例并发门控；限速 429 输出 `X-RateLimit-Limit`/`X-RateLimit-Remaining`/`Retry-After` 并落日志 `status=429, error=rate_limit_exceeded`、trace 终态 `rejected`。
- **PG 故障降级与多实例 pin**：PG 不可用时读本地配置快照、写本地 `localOp`（捕获 `at` 时间戳保证重放确定性），恢复后重放并与 PG 状态机共用 `applyOpToState`；`sticky_failover` 共享 pin 落 PG，多实例可见且默认不自动回切。
- **成本估算与横比观测**：`EstimateRequestCost` 在 `cache_read_micros_per_million == 0` 时回退普通输入价；提供 `GET /admin/usage/policy-comparison` 横比（成功率、重试率、切换次数、TTFT P50/P95、估算成本）与 `/metrics` Prometheus 指标（仅挂管理监听面）。
- **配置生命周期工具**：Policy dry-run、改前/改后对比（共用同一 `offset` 与 `activeID`，只读 `CurrentOffset`、绝不预留游标/写 PG/请求上游）、版本历史与回滚（`policy_revisions` 快照）、导入导出（不含 API Key、整批事务回滚）、409 引用保护（`details.downstreams` 列出引用下游 id/name）。

---

## 4. 本轮集成批次落地的两项竞品精选改进

以下两项直接从竞品机制中提炼，**不改数据库 schema、不改公开 JSON 配置结构、不改前端解析契约**，随本轮硬化代码集成与全量 `-race` 验收一同收口：

### 4.1 `Retry-After` 来源优先级与毫秒退避头（源自 P0-1 子集）

- **竞品依据**：Portkey 的 `retryHandler` 区分显式 `Retry-After` 与普通错误退避；Azure OpenAI / 部分兼容网关返回 `retry-after-ms` 或 `x-ms-retry-after-ms`。厂商返回的 `x-ratelimit-reset-tokens` 等是**配额窗口 refill 提示**，语义上不等于「请 N 秒后再试这个 key」。
- **Relay 病灶**：旧 `protocol.retryAfter` 把 `Retry-After` 与 5 种 reset 提示头混在一起取「最晚时间」，导致上游说「2 秒后重试」却被 `x-ratelimit-reset-tokens` 放大成数分钟冷却。
- **落地规则**：
  1. `retry-after-ms`、`x-ms-retry-after-ms`（按优先级取首个合法的 `>=0` 毫秒数，支持小数）；
  2. `Retry-After`（秒数或 HTTP 日期），一旦存在合法值立即采用，**不被任何 reset 提示头放大**；
  3. 仅当上述显式退避头全部缺失/非法时，才从 `anthropic-ratelimit-unified-reset`、`anthropic-ratelimit-reset`、`x-ratelimit-reset-requests`、`x-ratelimit-reset`、`x-ratelimit-reset-tokens` 中取**最早的未来时间**（最快可重试窗口）；没有未来时间则不设上游建议退避，走 Relay 自身阈值冷却。
- 上游建议退避仍受运行态 `trustedRetryAfter` 的「不早于 now 且不超过 now+24h」保护；在未配置 `retry_policy` 时**只影响冷却参考时长**，不改变单次请求内的重试间隔（重试间隔由 `retry_backoff_ms` 决定），配置 `retry_policy` 后由 `respect_retry_after`/`max_wait_ms` 决定切换退避（401/403 仍恒零退避）；两种情况下都不改变「同一上游单次请求内绝不重试」的边界。

来源：<https://github.com/Portkey-AI/gateway/blob/main/src/handlers/retryHandler.ts>、<https://docs.portkey.ai/docs/product/ai-gateway/automatic-retries.md>

### 4.2 Downstream RPM「拒绝不占额」与本地降级一致（源自 P0-3 子集）

- **竞品依据**：Kong `ai-rate-limiting-advanced` 与主流令牌/计数窗口限流均区分「检查配额」与「消费配额」；被限流拒绝的请求不应继续消耗或膨胀窗口计数。
- **Relay 病灶**：旧 Lua 脚本无条件 `INCR` 后再由 Go 判断 `count > rpm`，导致被 429 拒绝的流量持续写 Redis 并推高计数；本地降级计数同样无条件自增。
- **落地规则**：Lua 在单次原子执行内先读当前计数，`>= rpm` 直接返回拒绝（不 `INCR`、不写 Redis），未超限才 `INCR`（首写设 70s TTL 兜底回收）；本地降级在锁内同样先判 `< rpm` 再自增。由于 key 含 Unix 分钟桶号（`msr:ratelimit:rpm:<downstreamID>:<minuteUnix>`），跨自然分钟自动换新 key，因此 429 的 `Retry-After`（距下一自然分钟秒数，下限 1s）保持精确，不引入 TTL 70s 的误差。
- 注意：`max_concurrency` 仍为**单实例**并发门控（多实例部署时总并发上限为实例数 × 配置值），文档与 UI 均如实标注，不包装成全局精确并发限制。

来源：<https://developer.konghq.com/plugins/ai-rate-limiting-advanced/>、<https://docs.litellm.ai/docs/proxy/rate_limits>

---

## 5. P0 演进方向（建议优先排期）

### P0-1 剩余项：细粒度 `retry_policy` 条件退避与单次请求等待预算

> **状态：已实现（2026-12-25，不含 `max_same_upstream_retries`——按铁律恒为 0）**
> - `domain.StrategyConfig.retry_policy` 可选字段已落地：`per_condition_max_retries`（`rate_limit/auth/server_error/transport/timeout` 五类，0–32，只收紧 `retry_on` 与 `max_attempts`）、`backoff`（`initial_ms` 0–10000、`max_ms` 1–60000 默认 5000、`multiplier` 1–10 默认 2、`jitter_ratio` 0–1 向下抖动）、`respect_retry_after`（默认 true；`Retry-After` 等待 ≤ `max_wait_ms` 才等待，超过立即 0ms 切换）、`max_wait_ms`（1–60000，默认 5000，单次等待硬上限，`ctx.Done()` 可取消）。`retry_policy` 缺省时行为与旧版完全一致；`CloneStrategyConfig` 深拷贝；写 DTO/草稿 dry-run 共用 `ValidatePolicyInput` 返回精确 `error.field`。
> - **401/403 铁律与默认口径**：仓库现状 `DefaultRetryConditions()` 含 `status_401`/`status_403`（下文原稿「默认不含 401/403」为笔误，实际代码默认保持不变、不暗改存量策略）；一旦勾选 `status_401`/`status_403` 进入未提交切换，无论 `Retry-After` 与退避参数如何**始终零退避立即切换**（且优先级高于 `Retry-After`）。未勾选进 `retry_on` 的状态（如不含 `status_429` 时的 429）按原响应提交透传（`retry.reason=not_retryable`），不触发分类上限。
> - 停止切换返回 503 `no_available_upstream`，trace 与 `request_attempts.retry_reason` 均记 `condition_max_retries`（`terminal.reason=max_attempts`）；dry-run 三个接口响应回显归一化 `retry_policy`；前端策略表单「调度策略」内新增默认折叠「细粒度重试与退避（高级）」（含分类上限、指数退避四参、`Retry-After` 开关、`max_wait_ms`、折叠区外错误横幅、脏检查规范化快照）及 dry-run 中文摘要。
> - 验证：容器 `verify-race.sh` 对 `domain`/`trace`/`gateway`/`adminapi` 全部 0 race、0 fail、0 SKIP、exit 0（含真实 PG16/Redis7 下的 429 分类上限、401 零退避、`Retry-After` 长短预算、指数退避间隔、退避中取消不请求下一上游、trace/`request_attempts` 原因断言）；前端 `flutter analyze` 0 issue、全量 `flutter test` 243 全过；9 组变异（5 Go + 4 前端）全部编译通过且被杀、源码恢复一致。

- **与本轮的关系**：本轮已完成失败分类记录、`Retry-After` 来源优先级和线性有界退避（`retry_backoff_ms * attempts`，封顶 5000ms，`ctx.Done()` 可取消）。本项是补齐**按错误类别配置退避与上限**的精细控制。
- **竞品依据**：Portkey `automatic-retries` 支持按状态码/错误类型配置 `onStatusCodes` 与退避策略；LiteLLM `retry_policy` 区分 `AuthenticationErrorRetries`、`RateLimitErrorRetries`、`TimeoutErrorRetries` 等；OpenRouter provider routing 对 429/5xx 与 4xx 的重试态度不同。
- **设计要点**：
  - 在 `StrategyConfig` 增加可选 `retry_policy` 对象（向后兼容：缺省时完全走当前 `max_attempts` + `retry_on` + `retry_backoff_ms`）：
    - `per_condition_max_retries`：`{"rate_limit": 1, "auth": 0, "server_error": 2, "transport": 1}` 等，**只收紧不放大**——最终可尝试目标数仍受全局 `max_attempts` 与候选集大小双重封顶，杜绝 LiteLLM `num_retries` × 条件重试的预算乘积放大。
    - `max_same_upstream_retries`：默认保持 Relay 铁律 **0**（同一上游单次请求内绝不重试）；若未来为特定场景开放，必须显式 >0 且仍计入全局 `max_attempts`，本轮建议**不开放同上游重试**，字段仅预留语义说明或不加。
    - `backoff`：`{initial_ms, max_ms, multiplier, jitter_ratio}` 有界指数退避 + 全抖动/等抖动（替代纯线性）。
    - `respect_retry_after`（默认 true）：当上游返回合法 `Retry-After`（或 `retry-after-ms`）且不超过 `max_wait_ms`（如默认 5000ms）时，下一次**切换到其他上游**的等待尊重该提示；若超过 `max_wait_ms`，说明当前窗口太短不值得等，直接立即切换其他候选而不是原地睡大觉。
  - **401/403 认证失败**：默认 `retry_on` 不含 401/403（与现状一致），但提供显式可勾选项；即便勾选，也是**零退避立即换目标上游**，绝不退避后重试同一个坏 Key。
- **边界契合**：同协议、同 Policy、同一候选集；不放大全局尝试次数；响应提交后不触发；单次等待不超过 `max_wait_ms` 且可被客户端断开取消。
- **收益 / 成本**：收益是减少无谓退避等待、避免认证错误空耗退避预算；成本是 `domain.StrategyConfig` 增加校验、前端策略表单增加一块折叠高级配置、补充分类退避单测与 dry-run 预览展示。预计 2–3 天。

来源：<https://docs.portkey.ai/docs/product/ai-gateway/automatic-retries.md>、<https://docs.litellm.ai/docs/routing>、<https://openrouter.ai/docs/guides/routing/provider-selection>、<https://github.com/Portkey-AI/gateway/blob/main/src/globals.ts>

### P0-2 剩余项：冷却阶梯、原因维度与凭证变更清账

> **状态：已实现（2026-12-25，真实 Windows UI 隔离冒烟纳入本轮收尾统一执行）**
> - **存储与契约列（实加 4 列，未加 `last_escalated_at`）**：`upstream_runtime` 幂等 DDL（含 legacy 7 列旧表 `ALTER TABLE ... ADD COLUMN IF NOT EXISTS` 升级）新增 `cooldown_level INTEGER NOT NULL DEFAULT 0`、`cooldown_reason TEXT NOT NULL DEFAULT ''`、`cooldown_base_seconds INTEGER NOT NULL DEFAULT 0`、`credential_fingerprint TEXT NOT NULL DEFAULT ''`，未加 `last_escalated_at`（升档直接由 `state` 与 `op.at` 决定，无额外时间戳列需求）。`domain.Runtime`/`RuntimeView` 同步透出 `cooldown_level`（始终输出）、`cooldown_reason`/`cooldown_base_seconds`/`credential_fingerprint`（`omitempty`）；`readRuntimePG`/`stateForUpdate`/`saveState`/`List` 全链路读写。
> - **原因白名单与映射**：`NormalizeCooldownReason` 只放行 `rate_limit`、`permission`、`upstream_5xx`、`transport`、`stream_idle`、`manual` 六个受控枚举，其余（含上游错误原文、大小写/空白变体）一律归 `""`，绝不落库或回显。`CooldownReasonForStatus`：401/403→`permission`、429→`rate_limit`、`transport || status==0`→`transport`、408/5xx→`upstream_5xx`、其余→`""`。网关失败上报统一走 `RecordFailureWithContext`/`RecordCommittedFailureWithContext`（`FailureContext{Reason, StartedAt, CredentialFP}`）：断流记 `transport`、流空闲超时记 `stream_idle`、401/403 committed 记 `permission`、429/5xx/408 committed 与未提交按状态映射，旧 `RecordFailureClass`/`RecordCommittedFailure` 签名保留兼容委托。
> - **阶梯与状态机纯函数（本地 overlay 与 PG `applyOpInTx` 及恢复重放共用 `applyOpToState`）**：`ladderCooldownDuration` 在 `level <= 0` 时严格返回 `effectiveCooldown(base)`（**level 0 精确零抖动**，`base<=0` 默认 30s）；`level > 0` 先钳 `maxCooldownLevel=8`，按 `base × 2^min(level,5)` 计算并预封顶 15m，再加 `SHA-256(upstreamID|level|at.UTC().Unix())` 前 8 字节取模 `d/5` 的 `[0,20%)` **确定性正抖动**，最后 `min(15m)` 封顶（故高倍率预截断为 15m 后加抖动再截断恒为精确 15m；与原稿「`cooling_until.Unix()` 派生 seed」不同，采用 `at.UTC().Unix()` 保证在 `CoolingUntil` 计算前纯函数可求值且重放一致）。
>   - **探针原档 hold**：`op.isProbe`（含 `ProbeUntil`/`activeProbes` 自动识别）失败保持当前 `CooldownLevel` 不变（负值钳 0），按当前档重算冷却并与 `CoolingUntil`/可信 `Retry-After` `later` 合并，不升档。
>   - **权限独立不混升档（非探针流量）**：401/403 非探针失败维持 `[5s,30s]` 限幅与 `max(threshold,2)` 阈值；触发权限冷却（达阈值或可信 `Retry-After`）时强制 `CooldownLevel=0`、`CooldownReason="permission"`、`CooldownBaseSeconds=int(d/s)`；未触发时不写权限原因也不冷却。`switch` 分支优先级为 `op.isProbe` > `isPermission` > `default`：半开探针返回 401/403 时走探针原档 hold（保持原 `CooldownLevel`、按当前档位重算冷却基数与时长、`CooldownBaseSeconds` 记原冷却基数秒数），同时更新 `CooldownReason="permission"`（保持探针失败无视权限门槛立即重冷却语义）。注意 `threshold=1` 时首次非冷却失败也会使 `ConsecutiveFailures >= threshold` 触发既有 `decorateHalfOpen` 半开判定，后续请求可能被作为探针执行，属既有半开契约。
>   - **可信 `Retry-After` 精确不放大**：`now < t <= now+24h` 时只 `later(retryAfter)`（不乘倍率、不升 `CooldownLevel`），`reason` 非空更新受控原因并记基础秒数。
>   - **在途/并发不升档、过期迟到不重启冷却**：非权限、非探针且无有效 `Retry-After`、达阈值分支内，`lateInflight = startedAt 非零 && prevCoolingUntil != nil && startedAt.Before(prevCoolingUntil)`：冷却仍生效（`wasCooling`）时保持 `prevCoolingUntil` **不重启、不顺延、不升档**；冷却已过期时**不重启 `CoolingUntil`、不升档**（仅累加连续失败数/EWMA/已响应 usage）。`startedAt` 为零的旧调用冷却期内 `wasCooling` 分支保持 level 不变但按当前档 `later` 顺延（兼容既有测试与旧调用语义）。首次冷却或冷却过期后非迟到的 `default` 分支：仅当 `prevCoolingUntil != nil && state.CooldownReason == reason`（同因）时 `nextLevel = min(level+1, maxCooldownLevel)`，否则 `nextLevel = 0`，写回 level/reason/base 并 `later` 新冷却截止时间。
> - **凭证指纹换 Key 清账与旧凭证隔离**：
>   - `domain.CredentialFingerprint(apiKey)`：空串返回 `""`，否则 SHA-256 小写 hex（不落明文）。`store.UpdateUpstream` 改为单事务 `SELECT ... FOR UPDATE` 锁上游行：当 `oldFP != newFP || (storedFP != "" && storedFP != newFP)` 时 `UPDATE`（**不 INSERT**）已有 `upstream_runtime` 行清空冷却/探针/失败数/阶梯并写 `credential_fingerprint = newFP`，**保留累计 usage、TTFT/吞吐样本、`updated_at`（`HasRecord` 不变）**；原本无行的上游换 Key 后仍 `HasRecord=false`。同 Key 改名/参数更新、`SetUpstreamEnabled` 启停均不清账；仅补空 `storedFP`。`adminapi` `PUT /admin/upstreams/{id}` 在 Key 变化后调 `s.Runtime.NoteCredentialChanged`。
>   - `isStaleCredentialOp`：`op.suppressHealth || (op.credentialFP != "" && state.CredentialFingerprint != "" && op.credentialFP != state.CredentialFingerprint)`。命中时失败（含 `permission`）与 `opSuccess` **只累加已响应观测 usage（未响应失败不动 usage）**，绝不清除/新建冷却、不动 `ConsecutiveFailures`/EWMA/阶梯/`UpdatedAt`（`opSuccess` 的 `UpdatedAt` 照旧）/指纹，`applyOpInTx` 与 `runWriteOp` 也不会因 stale 探针/成功误删 `activeProbes`/`probeLeases` 租约。非 stale 失败在 `state.CredentialFingerprint == ""` 时补记首个 `credentialFP`；`opSuccess` 正常清零阶梯三字段并在 `op.credentialFP != ""` 时更新指纹；`opResetHealth`（`ResetHealth`）清零阶梯三字段、`SuccessEWMA`、冷却/探针，**保留 `CredentialFingerprint` 与用量**，对无行上游不 INSERT、不改零值 `UpdatedAt`。
>   - `NoteCredentialChanged(upstreamID, fingerprint)`：清本地 `probeLeases`/`activeProbes`，重置本地镜像冷却/阶梯/失败数/EWMA 并设新指纹（保留 `UpdatedAt`），并把 `unflushed` 队列中所有 `opFailure`/`opCommittedFailure` 标 `suppressHealth=true`——后续 PG 恢复重放这些换 Key 前的旧失败只记 usage，绝不重新冷却新 Key。
> - **前端 UI**：健康页新增「档位 / 原因」列（`runtime-cooldown-level-<id>`/`runtime-cooldown-reason-<id>`，level>0 用警示色；中文标签 `限流`/`权限拒绝`/`上游 5xx`/`传输失败`/`流空闲超时`/`手动冷却`，非枚举一律 `—` 不回显原文）及阶梯说明行（`upstream-health-ladder-note`）；`RuntimeState` 模型兼容旧响应缺省解析 4 字段。策略表单在 `failover`/`sticky_failover` 模式显示恢复回切提示（`policy-failover-recovery-hint`），**勘误并纠正原稿下方第 142 行写反的回切方向**：代码事实是 `failover` 严格按 `position` 选首个健康候选，排前主上游冷却恢复后**会自动回切**；`sticky_failover` 按 `policy_id+protocol` 持久化最近完整成功上游，原主恢复后**不自动回切**（需自动回切请选 `failover` 并把主上游排第一）。UI 提示与 README 已按代码事实写准，原 mode hint 字符串保持不变以兼容既有契约断言。
> - **测试与门禁**：新增 `runtime/cooldown_ladder_test.go`（含纯函数矩阵、PG 在线 vs 断网入队恢复重放 vs 纯函数三方逐字段及分钟/日窗口分桶一致性、换 Key 清账/同 Key 与启停不清、旧凭证迟到失败/成功与 `suppressHealth` 守卫、`ResetHealth` 不建行）、`adminapi/cooldown_key_change_test.go`（HTTP PUT 与 `GET /admin/runtime` JSON 字段级验证）、`gateway/cooldown_reason_test.go`（429/Retry-After/503/401 权限下限/403 Retry-After/transport/断流/422 透传真实 HTTP 归因）与前端 `cooldown_ladder_ui_test.dart`。下文原稿与上述口径冲突处以本状态块为准。

- **与本轮的关系**：本轮已实现权限冷却 `[5s,30s]` 限幅、阈值 `max(threshold,2)`、`retryAfter` 不被放大、`ResetHealth` 清探针/EWMA 和 `RecordFailureClass` 归因。本项补齐**连续失败的阶梯升级**与**换 API Key 自动清旧账**。
- **竞品依据**：Bifrost Held-key 机制对反复失败的 key 按档位延长 hold，且**探针遇网络错误或 5xx 时按原档位重 hold 不升档**（网络抖动不代表凭证问题加重）；Bifrost 区分「哪个 key 的错」与「请求本身的错」（参数非法、调用方取消不记 key 头上）。
- **设计要点**：
  - PG `upstream_runtime` 增加受控列（随 `store` 启动幂等 DDL 迁移）：`cooldown_level INTEGER NOT NULL DEFAULT 0`、`cooldown_reason TEXT NOT NULL DEFAULT ''`、`cooldown_base_seconds INTEGER NOT NULL DEFAULT 0`、`credential_fingerprint TEXT NOT NULL DEFAULT ''`、`last_escalated_at TIMESTAMPTZ`（具体列名以实施时 schema 评审为准，控制在 5 列以内）。
  - `cooldown_reason` 使用受控枚举（`rate_limit`、`permission`、`upstream_5xx`、`transport`、`stream_idle`、`manual`），**绝不存上游错误原文**（防止泄露敏感信息或无界膨胀）。
  - 阶梯纯函数（本地 overlay 与 PG `applyOpInTx` **共用同一个 Go 纯函数**，输入只依赖 `state` 与带 `at` 的 `op`，保证 PG 恢复后 `localOp` 重放结果与在线执行一致）：
    - 基础冷却时长按档位递增（如 30s → 60s → 120s → 300s，封顶 15 分钟），叠加确定性哈希抖动（由 `upstream_id + cooldown_until.Unix()` 派生，不用全局随机源，否则重放不确定）。
    - **在途迟到的失败不升档**：若某失败的请求实际发起于上一次冷却生效之前（`op.at` 早于冷却起点对应的请求发出时间，或该上游已在冷却期外完成过成功请求），只记录观测不抬升 `cooldown_level`。
    - **网络/5xx 探针失败不盲目加倍**：半开探针失败按原档位重冷却（学 Bifrost 的克制），只有同原因连续真实流量失败才升档；权限类失败维持独立限幅逻辑，不与 5xx 阶梯混算。
    - **换 API Key 清旧账**：保存 Upstream 时对比新旧 API Key 的 SHA-256 指纹（不落明文），指纹变化时自动清除该上游旧的 `permission`/`rate_limit` 冷却并归零 `cooldown_level`（凭证换了，旧凭证的账不应由新凭证继承）。
  - 半开恢复（Recovering）在 UI 上展示状态即可，**不暗改 `failover` 的顺序语义**：`failover` 就是严格按配置顺序选第一个健康候选；希望「主上游恢复后自动切回」的用户应在 UI 引导使用 `sticky_failover`（粘住当前健康上游、失败后切换）或在策略说明中明确提示，避免文档语义与运行行为两张皮。
- **边界契合**：同协议同候选集、只影响候选排序/冷却过滤、不跨 Policy、不改 `MaxAttempts`、重放确定性有保证。
- **收益 / 成本**：收益是显著降低「反复打正在限流/故障的节点」和「换 Key 后仍被旧冷却卡住」两类运维痛点；成本是 PG 幂等迁移、状态机纯函数化重构、阶梯与重放一致性测试矩阵。预计 3–5 天。

来源：<https://docs.getbifrost.ai/features/keys-management.md>、<https://docs.getbifrost.ai/enterprise/circuit-breaker.md>、<https://docs.litellm.ai/docs/proxy/reliability>

### P0-3b 剩余项：热路径分片/快照削峰与观测批量落库

> **状态：已实现（2026-12-25，真实 Windows UI 隔离冒烟纳入本轮收尾统一执行）**
> - **本地降级限流 64 分片锁（`ratelimit/limiter.go`）**：本地 RPM 计数与在途并发门控从单把 `l.mu` 改为固定 64 分片（`fnv1a32(downstreamID) % limiterShards`）互斥锁数组，消除单锁热点；各分片独立维护 `localCounts` 与 `active`，旧分钟桶惰性清理。既有契约完全保留：并发门控先于 RPM 检查且拒绝不占 RPM、RPM 拒绝本地计数停在 `rpm` 不自增、返回的 `release` 在对应分片锁下幂等递减（`<=1` delete）。Redis 主路径与 Lua 脚本未改动。
> - **在途与预估 token 预留 32 分片原子计数（`runtime/runtime.go` + `runtime/hotpath.go`）**：`inflight` 改为 `[32]inflightShard`（FNV-1a 分片，每片 `sync.Map` 存常驻 `*inflightCounter{count, tokens atomic.Int64}`，entry 常驻不删除避免释放与新建并发 ABA）；`BeginAttemptWithReservation` 负预占 token 钳 0，返回的 `release` 用 `sync.Once` 保证只减一次；`InflightSnapshot`/`ReservedTokensSnapshot` 只输出 `>0` 项。未采用全量 `atomic.Pointer[immutableSnapshot]` 替换 `localStates`（冷却跃迁、半开探针与恢复重放仍需互斥确定性写），热路径用 `StatesForRouting` + 分片原子计数消除锁竞争（对应原稿「`atomic.Pointer` 或分片」二选一中的分片路线）。
> - **纯观测窗口 250ms 批量落库与双通道严格分流（`hotpath.go`、`local_overlay.go`）**：仅放宽 `upstream_usage_windows` 纯观测 4 列（`input_tokens`/`output_tokens`/`cache_read_tokens`/`request_count`）；`upstream_runtime` 累计用量、连续失败、冷却/阶梯、EWMA、探针租约仍同步事务写 PG。在线成功（`pgErr == nil`）只进本地 `pendingWindows`（按 `op.at` 原始 UTC 分钟/日截断分桶，不按 flush 时刻归桶），不进入 `unflushed`；PG 失败入队 `unflushed` 的操作在 `flushUpstream` 重放事务内 `writeWindows=true` 补写窗口，**绝不进入 `pendingWindows`**，每条增量只走一个通道。`pendingWindows` 非空时后台 250ms ticker 运行、flush 后为空则在 `winMu` 下置 `winTickerRunning=false` 退出（有新增量再唤醒）。批量 SQL 单事务 `UNNEST` 7 列数组执行 `ON CONFLICT DO UPDATE SET col = upstream_usage_windows.col + excluded.col` **累加** upsert（因各实例提交的是本地增量 delta，加法累加天然防跨实例覆盖，未采用 `GREATEST`/时间戳保护——那会丢掉并发实例增量）。提交协议为「`winMu` 内复制 batch 快照不预删 → PG 事务提交 → `NotePGSuccess` → `winMu` 内按 `committed` 逐字段相减、全 0 删 key 并置 `routingWinSnap=nil`」，并发新到达增量保留、失败 `NotePGFailure` 整批原封保留返回 false。
> - **强一致读与熔断/重放死锁规避（`local_overlay.go`）**：`winFlushMu` 从 flush 前一直持有到 `readWindowsPG`/`readRuntimePG` 与 `pendingWindows` 快照结束，保证批量通道不与读 PG 交错双计。`States`/`CurrentUsageWindows`（管理面、dry-run、`CurrentQuotaUsage` 继续使用）先 `flushUnflushed` 再刷 `pendingWindows`，`skipPGRead = !flushedOps && ctx.Err() == nil`；`pgOK` 时返回 `clone(pgWindows)` 叠加 `pendingWindows` 与 `unflushed` 增量，`!pgOK` 时用已含全部本地在线+断网增量的 `localWindows`/`localStates` 副本；`CurrentUsageWindows` 的 PG 读另保留原版 `!PGCircuitOpen()` 守卫。`flushUnflushed`/`flushUpstream` **不被 `PGCircuitOpen()` 短路**：恢复后 `flushUpstream` 以有界批量（每批 50、首败即停不串行探测其余上游）直接重试 PG，提交成功即 `NotePGSuccess()`（直接 `Store(0)` 立即闭合共享 2s 固定窗口熔断）——若被熔断短路会造成「熔断开着→拒绝重放→无人发成功 PG 调用闭合熔断→永久只读本地镜像」死锁（首轮容器 `-race` 在 `TestPGOutageLocalOverlayProbeAndRecovery` 实锤暴露并已修复，同时列入回归变异 `flush_upstream_short_circuits_circuit_breaker` 被杀）。窗口批量 flush 失败而 PG 可读时，`States` 仍读 PG 并用 `overlayPendingWindows` 精确叠加未落库增量，同时借成功 PG 读闭合熔断。
> - **网关选路热路径读取（`hotpath.go`、`gateway/gateway.go`）**：`serveWithSource` 由 `States`/`CurrentQuotaUsage` 改为 `StatesForRouting` + `QuotaUsageForRouting`。`StatesForRouting` 在 PG 未熔断且可读时每次新鲜 `readRuntimePG`（**不跨请求缓存 `cooling_until`/`HalfOpen`**，保证半开单探针与多实例冷却即时生效），叠加本实例 `unflushed` 状态增量、有效探针租约与 32 分片 `inflight`；`WindowUsage` 恒置 `nil`（网关选路由 `options.Usage` 提供窗口用量，`router` 优先使用 `options.Usage`）；PG 熔断或读失败回退 `localStates` 镜像且不返回错误，且不触发 `flushUnflushed` 同步重放。`QuotaUsageForRouting` 先查 250ms TTL `routingWinSnap`（命中直接 clone + 叠 `pendingWindows`）；未命中时 `winFlushMu.TryLock()` 成功则在锁内读 PG 刷新快照（内部仍查 `PGCircuitOpen`）并叠 `pendingWindows`，抢锁失败（他人正在刷新）时走 stale-while-revalidate 返回现有快照 + `pendingWindows`（无快照回退 `localWindows` 副本）不排队阻塞；`finishRoutingWindows` 仅在 `pgBase=true` 时叠加 `m.unflushed`（`localWindows` 已含全部本地增量，`pgBase=false` 不重复叠加），最后 `mergeReservedIntoWindows` 合并预留 token。
> - **跨实例纯窗口可见性与崩溃暴露面（明确文档口径，已写入 `README.md` 与 `docs/api.md`）**：`upstream_runtime` 累计用量/健康/冷却跨实例强一致不变；`upstream_usage_windows` 本实例增量立即可见且强读精确不双计，其他实例的内存 `pendingWindows` 在刷入 PG 前不可见，跨实例纯窗口计数可见延迟最多约一个批量周期（≤250ms，另加刷库事务耗时），随后由加法 upsert 确定性收敛到精确总和。进程被强杀最多损失最后一次成功 flush 后未落库的**纯窗口观测增量**，累计用量与健康/冷却状态无额外损失。**本项无前端配置或 UI 变更**（纯后端并发与存储分级优化）。
> - **`/metrics` 抓取削峰未降 TTL**：核查 `backend/metrics/metrics.go` 原已内置 PG 聚合结果 5s 进程内缓存（`snapshotTTL=5s`）+ `pgMu` 互斥单飞与 PG 不可达时 1s 降级缓存（`degradedTTL=1s`），已优于原稿 1–2s 建议；若降为 1–2s 反而把 PG 聚合查询频率提高 2.5–5 倍，故保持 5s/1s 不变，并在文档注明纯窗口表 250ms 批量使分钟/日配额利用率额外滞后最多约 250ms。
> - **验证**：容器 `verify-race.sh ./ratelimit ./runtime ./gateway ./adminapi ./store` 5 包全 `ok`、274 个 PASS 行、`SKIP=0`、`FAIL=0`、`DATA RACE=0`、内部 `exit_code=0`（其后仅调整 `runtime` 测试内两处锁/缓存编排，又单独复跑 `./runtime` `-race` 54 PASS、0 SKIP、0 race、exit 0；宿主机 `go vet ./...` 通过）；`scripts/smoke-pg-outage.sh` 通过（exit 0，`[7/7] SMOKE PG OUTAGE PASSED`：PG pause 期间 `/livez` 200、`/healthz` 503 `database:false`、数据面 3/3 返回 200，恢复后 `request_logs` 1→3、`msr_postgres_up 1`）。变异测试在仓库外副本与专用容器内串行执行，33 组有效非等价变异全部编译通过且 `--- FAIL:` 被杀、副本字节 sha256 恢复一致，输出 `ALL_P03B_GO_MUTANTS_KILLED`（首轮 28/33 直接被杀：4 组因删除变量最后一次读取触发 `declared and not used` 编译失败，改用 `removed*0`、`ops[:0]`、`count*0` 等保留变量引用的等价行为构造后全部杀死；1 组 `quota_for_routing_blocks_on_winflush_lock` 真存活暴露 `TestQuotaUsageForRoutingCacheMergeExactAndNoFlush` 在 `winFlushMu` 占用阶段缓存仍处 250ms TTL 内、`quotaFromFreshCache` 提前返回而未覆盖 `TryLock` 失败分支的真实测试盲区，已在测试内先将 `routingWinSnap.at` 过期（保留非 nil 快照）后复跑 `-race` 通过并将该变异杀死）。设计阶段已排除纯性能等价变异（如 `limiterShards=1`、网关 `StatesForRouting` 换回 `States` 在强一致结果下外部等价、`inflight` 负预留钳制删除在快照 `>0` 过滤下不可见等）。下文原稿与上述口径冲突处以本状态块为准。

- **与本轮的关系**：本轮已落地 Redis 原子窗口限流拒绝不占额、`localOverlay` 解耦 PG 热路径与 `MaxConns` 可调（`MSR_PG_MAX_CONNS`/`MSR_PG_MIN_CONNS`）。本项针对高 QPS 下单进程锁竞争与 PG 写放大。
- **竞品依据**：
  - Bifrost `limitstate.go`：不可变值快照 + CAS 乐观锁 + 异步增量落库（避免每次请求对共享 map 大锁写）；
  - Bifrost `keyselectors/weightedrandom.go`：用 Go 1.20+ 全局线程安全随机源 `rand.Float64()` 替代独占大锁保护的 `rand.Rand`；
  - LiteLLM `usage-based-routing` 官方文档自承「频繁 Redis 读写延迟高，不建议高流量生产使用」——证明**热路径强依赖 Redis 同步 RTT 是反模式**。
- **设计要点**：
  - `ratelimit.Limiter` 本地降级计数改为固定桶数组分片锁（如 64 分片，按 `downstreamID` FNV 哈希取模），消除单 `l.mu` 热点。
  - `runtime.Manager` 的只读热路径（`States` / `isCooling` / 当前 `inflight` 读取）改为 `atomic.Pointer[immutableSnapshot]`（或按 `upstream_id` 哈希的 32 分片 RWMutex）；`inflight` 用 `atomic.Int64` 增减。写路径（冷却跃迁、探针租约、EWMA 更新）保持现有事务与互斥正确性优先，不为性能牺牲状态机确定性。
  - PG 落库分级：**租约获取/释放、冷却跃迁、半开探针状态**保持同步写 PG（正确性优先）；**纯观测累计计数**（分钟请求数、token 累计等）允许在本地聚合后按 200–500ms 周期批量 upsert，且 SQL 使用「取 `GREATEST` 或按 `generation`/单调时间戳保护」防止旧快照覆盖新值（绝不直接盲写绝对值覆盖并发实例的更新）。
  - `/metrics` 采集加 1–2s 短 TTL 缓存 + `singleflight`，防止 Prometheus 高频抓取把 PG 聚合查询打满。
- **边界契合**：纯内部并发与存储优化，对外行为契约与配置 JSON 不变；所有放宽一致性的部分仅限「纯观测计数」并明确文档口径。
- **收益 / 成本**：收益是高并发下尾延迟与 PG CPU 显著下降；成本是快照原子更新改造面较大，需重点跑多实例并发与 `-race` 压测。预计 3–4 天。

来源：<https://github.com/maximhq/bifrost/blob/dev/plugins/governance/limitstate.go>、<https://docs.litellm.ai/docs/proxy/load_balancing>

### P0-4 Prompt 前缀哈希缓存亲和与显式会话粘性参数化

> **状态：已实现（2026-12-25，真实 Windows UI 隔离冒烟纳入本轮收尾统一执行）**
> - `AffinityConfig` 新增 `auto_prefix_hash`（默认 false）、`min_prefix_chars`（0/省略默认 4000，显式非零允许 64–262144）、`max_prefix_chars`（0/省略默认 32768，显式非零允许 64–1048576，且有效 min ≤ 有效 max）、`scope_by_downstream`（`*bool` nil 默认 true）、`idle_ttl_seconds`（0/省略默认 3600，显式非零允许 60–86400）、`pin_enabled`（`*bool` 三态：nil 跟随 `auto_prefix_hash`，true 强制开启，false 关闭；与 `auto_prefix_hash` 正交）。全部新字段为零值时 `Normalize()` 只补 `fallback`、存储 JSON 省略新键，存量 `session_affinity` 存储 JSON 与纯 rendezvous 行为逐字节不变。`CloneStrategyConfig`/`Normalized` 深拷贝 `Affinity`（含 `*bool` 指针与切片）；`Validate` 越界或 min>max 在保存与草稿校验返回 400 `error.field="config.affinity"`。
> - **会话键来源优先级**（`selection.ResolveAffinitySessionKey`，`BuildRequestFactsChecked` 与 `selectSessionAffinity` 直接调用在未预填 `SessionKey` 时统一走此函数）：显式 `headers` → 显式 `body_paths`（`explicit`）→ 内置默认 4 头 `x-session-id`/`x-conversation-id`/`x-thread-id`/`x-user-id` → 默认 8 个 body path `/session_id`、`/conversation_id`、`/thread_id`、`/user`、`/metadata/session_id`、`/metadata/conversation_id`、`/metadata/thread_id`、`/metadata/user_id`（均 `default`）→ `auto_prefix_hash=true` 且前缀 rune 数 ≥ `min_prefix_chars` 时前缀哈希（`prefix_hash`，键值 `pfx:<64hex>`）→ 无键 `none`（`SessionKey=""` 走 `affinity.fallback`）。显式 `body_paths` 优先于默认 `x-user-id` 头；会话键标量 TrimSpace、长度 1–512 字节；`affinity.headers` 敏感凭据头黑名单继续强制拦截。升级兼容说明：旧版非空 `headers`/`body_paths` 为替换对应默认列表，新版为显式优先未命中级联回落默认字段（有意使显式 `body_paths` 优先于默认 `x-user-id`）。
> - **稳定前缀提取精确规则（同协议内提取）**：`openai_chat`/`anthropic` 取 `system` 文本 + `tools`（递归剔除 `cache_control` 后序列化规范 JSON）+ `messages` 去掉末尾最后一条增量消息后的前 16 条（`len<2` 时无消息段）；`openai_responses` 取 `instructions` 文本 + `tools` + 字符串 `input` 或 `input` 列表去掉最后一条后的前 16 条。每条消息只取 `role`（缺失回退 `type`，再缺回退 `item`）与纯文本（`type` 为 `text`/`input_text`/`output_text` 或空 `type` 的块，忽略图片/文档/`cache_control` 与非文本块；文本为空时回退 `output`/`arguments`）。按换行拼接并 TrimSpace 后按 **rune 数**计量阈值与 `max_prefix_chars` 截断；哈希为 `SHA-256("msr-prefix-v1\x00" + protocol + "\x00" + 请求 body.model + "\x00" + 截断前缀)`——采用确定性域分隔盐（**不采用原稿实例随机盐**，否则跨实例 rendezvous 与 pin 键不一致）。Redis 键为 `msr:v7:affinity-pin:` + 双层 SHA-256 hex（原料含 `policyID`、按 `scope_by_downstream` 取 `downstreamID` 或 `*`、`SHA256(SessionKey)` hex），pin 值仅为 `upstream_id`；Redis 与 PG 绝不落 prompt 前缀或会话键明文。
> - **Pin 语义、降级与未采纳项**：pin 绑定具体 `upstream_id`（天然绑定该上游及其 `native_model`，不再额外把 `native_model` 混入 pin 键），生效条件为 `session_affinity` 主模式或 `rule_based`（含其后备进入 `session_affinity` 分支）且 pin 有效开启、`facts.SessionKey != ""`。Pin 只在已通过启停、协议、能力、冷却/探针与 `tried` 过滤的健康候选集内把被 pin 候选提到首位（其余 rendezvous 相对顺序不变）；被 pin 上游冷却/不可用/已尝试/非本策略成员时**自然顺延且不判 `pin_hit`、绝不 `SkipRetryOnFailure`**。Redis Lua 保证 NX 首写（不存在 `SET EX`，同主 `EXPIRE` 续期，异主返回 0 不覆盖——`repin_on_failover` 恒 false 语义，普通失败切换绝不改写他人 pin）；仅在**完整 2xx 成功**后写入（断流与流空闲超时在 `FailureKind` 分支提前拦截，另有 `result.Complete` 双保险；失败 503、4xx 透传、客户端取消均不写）。`Lookup` 严格只读（不 `EXPIRE`、不写本地 LRU）；Redis 权威 miss（`redis.Nil`）直接判未命中、不读本地陈旧缓存；仅 Redis 不可达/未配置时降级进程内有界 LRU（默认容量 100000、滑动 TTL、同主续期/异主不覆盖、LRU 淘汰）。原稿 `prefer`/`balanced` `factor + gap` 双阈值绕行**未采纳**（保持「健康即置顶、不健康即顺延」确定性语义，避免评分噪声抖动 pin）。下文原稿与上述口径冲突处以本状态块为准。
> - **dry-run 与前端 UI**：`POST /admin/downstreams/{id}/dry-run`、`POST /admin/policies/dry-run`、`POST /admin/policies/dry-run-compare` 在 `session_affinity`/`rule_based` 模式下返回 `affinity_key_source`、`affinity_pin_enabled`（pin 有效开启且本次有会话键）、`affinity_pin_hit`、`affinity_key_hash`（`SHA256(SessionKey)` 前 12 hex，无会话键为 `""`）及查到 pin 时非空的 `affinity_pinned_upstream_id`；dry-run 只读 pin（不建 pin、不续 TTL）且不推游标、不请求上游、不泄露前缀明文或完整会话键。策略表单「会话亲和」区新增前缀哈希开关、min/max 字符数、按下游作用域开关、Pin 空闲 TTL、pin 三态下拉（自动跟随/开启/关闭）与中文预检横幅，默认保存省略新键、应用模板与版本回滚同步新字段；dry-run 结果卡新增「会话亲和」中文来源与 pin 状态摘要行。
> - **验证**：容器 `verify-race.sh` 对 `selection`/`affinitypin`/`domain`/`router`/`trace`/`gateway`/`adminapi` 7 包全绿（`-race` 0 race、0 fail、0 SKIP、exit 0；覆盖跨实例 Redis pin 共享与覆盖 rendezvous、pin 目标冷却顺延不改写、4xx/503/断流/默认配置不写 pin、本地 LRU 滑动续期与容量驱逐、Redis 故障本地降级与恢复权威 miss、dry-run pin 命中且 TTL 不变/游标不变/非成员 pin 不命中不改序）；`go vet ./...` 0 issue；前端 `flutter analyze` 0 issue、全量 `flutter test` 250 全过；变异测试 Go 26 组有效非等价变异与前端 10 组变异全部编译通过且被杀、恢复字节一致（变异过程暴露并补齐了「已提交 200 断流不写 pin」「非成员 pin 不命中不改序」「直接 `Select` 未预填 `SessionKey` 时统一走默认会话字段与前缀兜底」三处盲区，另 2 组无效构造/等价变异经归因剔除）。

- **竞品依据**：OpenRouter prompt caching 文档强调「保持 prompt 前缀稳定并路由到同一 provider 端点以命中缓存」；Bifrost session affinity 仅在缓存读取价低于普通输入价时才值得启用（务实经济学前提）、60 分钟滑动 TTL、作用域细到 `账号 + 模型 + 会话` 三元组；SGLang router 使用 radix tree / 前缀路由提升 KV cache 命中率；New API 渠道亲和则提供了「失败跳过」的反面教训。
- **为什么适合 Relay**：Relay 只做同协议转发，Agent/编程场景（Claude Code、Codex 类客户端）请求体里 system prompt + 工具定义往往长达数千至数万字符且逐轮不变，KV cache 命中收益极高。当前 `session_affinity` 依赖显式会话键（header 或 body 字段），客户端不传会话 ID 时无法受益；前缀哈希是**从请求体自动推导会话粘性键**的自然补充。
- **设计要点**（扩展 `AffinityConfig`，全部向后兼容、默认不改变现有行为）：
  - `auto_prefix_hash`（默认 `false`）：开启后，**显式配置的会话键（header/body path）仍然最高优先**；仅当请求没有显式会话键时，才用前缀哈希兜底生成粘性键。
  - 前缀提取（同协议内定义，不跨协议解析）：`openai_chat` / `anthropic` 取 messages 前若干条非临时内容的规范化拼接（跳过末尾最后一条 user/assistant 增量消息与易变时间戳字段——具体规则需按协议定死并写文档）；`openai_responses` 取 `instructions` + 前部 `input` 稳定项。提取后做 **SHA-256（加盐，盐为实例级或 Policy 级随机串）** 得到定长哈希作为粘性键，**Redis 与 PG 中绝不落明文 prompt 前缀**。
  - `min_prefix_chars`（默认 4000）：前缀不足该长度时**不做前缀哈希**（防止短 system prompt 让所有用户/请求全员粘到同一台上游造成热点）。`max_prefix_chars`（如默认 32768）封顶参与哈希的前缀长度，控制解析开销。
  - `scope_by_downstream`（默认 `true`）：粘性键纳入 `downstreamID`（必要时再纳入 `native_model`，但 Relay 单 Policy 内候选 `native_model` 可不同——同协议下不同 `native_model` 的前缀缓存并不共享，故默认纳入 `native_model` 更合理），避免不同业务线/不同模型互相污染粘性。
  - `idle_ttl_seconds`（默认 3600，滑动过期：每次成功请求后续期，而非固定窗口过期）；本地内存映射设 LRU 上限（如 10 万条）防内存无界增长。
  - **不破坏故障切换（铁律）**：亲和只影响 `session_affinity` 模式下候选的排序优先级（把 pin 中的上游提到首位），**被 pin 上游冷却/不可用/排除时立即顺延到下一候选**；绝不做 New API 那种 `SkipRetryOnFailure`。`prefer` / `balanced` 模式可配 `factor + gap` 双阈值绕行：仅当非 pin 候选评分显著优于 pin 候选（差值超过 `gap` 且 pin 候选健康因子低于阈值）时才改选，但**普通失败切换不改写 pin**（`repin_on_failover` 默认 `false`，与 `sticky_failover` 的显式 pin 语义区分开）。
  - **失败/取消不写不改 pin**：只有上游返回成功（含正常流结束）才建立或刷新 pin，避免把一次偶发成功的错误路由固化。
  - 存储：跨实例共享用 Redis `SET key NX`（仅首次建立不覆盖他人）+ 成功后续期 `EXPIRE`，Redis 不可用时降级本地 LRU map；延续 `sensitiveRuleHeader` 限制，不允许拿 `Authorization` 等敏感头做亲和键。
- **边界契合**：同协议转发、同 Policy 候选集内排序、不跨模型 fallback、失败照常切换、不改重试边界。
- **收益 / 成本**：收益是对长 system prompt 客户端**零配置**提升上游 KV/prompt cache 命中率、降低 TTFT 与缓存未命中输入成本（本地观测口径）；成本是三种协议稳定前缀提取规则需严谨单测（防止把变化部分算进哈希导致永不命中）、Redis/LRU 与 `session_affinity` 模式排序融合。预计 4–6 天。上线前建议先用 `GET /admin/policies/dry-run` 扩展返回「本次推导的亲和键来源（显式/前缀哈希/无）与是否命中 pin」做可解释验证。

来源：<https://openrouter.ai/docs/guides/best-practices/prompt-caching>、<https://docs.getbifrost.ai/providers/session-affinity.md>、<https://github.com/sgl-project/sglang/blob/main/sgl-router/README.md>、<https://github.com/sgl-project/sglang/blob/main/sgl-router/REFERENCE.md>、<https://github.com/QuantumNous/new-api/blob/main/setting/operation_setting/channel_affinity_setting.go>

### P0-5 Routing profile 场景预设模板（纯前端本地展开）

> **状态：已实现**（2026-12-25）：策略表单顶部新增「场景模板」下拉 +「应用模板」+ 预览/回退摘要与 401/403 透明说明；只填本地草稿不自动保存、不改已选成员与顺序，脏表单/已有成员弹确认框；模板展开后可继续编辑、dry-run 对比与手动保存。Flutter analyze、全量 widget 测试与变异验证已通过。

- **竞品依据**：Portkey `config-object` 用声明式 JSON 组合 `retry`/`fallback`/`loadbalance`/`cache`/`canary` 策略，用户按「目标场景」拼装；Kong AI Gateway 2.0 `AI Model` 实体提供按场景命名的 balancer 配置模板。它们的共同优点是**给用户一个能跑起来的正确起点**，而不是让用户面对 20 个空字段发呆。
- **为什么做成纯前端模板而非新运行时 mode**：Relay 已有 12 个 mode，再引入 `profile: "ha"` 之类的运行时概念会造成「mode 与 profile 谁覆盖谁」的双重真相。模板只在**策略表单层**把一组经过推敲的 `mode + config + 成员顺序建议` 展开填进现有表单，用户保存后落库的就是标准 `PolicyInput`，dry-run、版本回滚、导入导出天然全部兼容。
- **设计要点**：
  - 位置：策略新建/编辑表单顶部「场景模板」下拉 +「应用模板」按钮 + 一行说明文字。**只填充本地表单 state，不自动保存**，用户可继续改每个参数后点保存。
  - 若表单已有非空成员或自定义配置，点击应用时弹确认框「将覆盖当前表单中的模式与调度参数（不改动已选上游成员，除非模板含顺序建议）」，避免误清空用户已填内容。
  - 首批 6 个模板（参数值在实现前用 dry-run 与 `-race` 回归核对）：
    1. **高可用主备（`ha_failover`）**：`mode: failover`，`max_attempts = min(3, 成员数)`，`retry_on = [transport, status_5xx, status_429]`，`retry_backoff_ms = 200`；说明「严格按成员顺序优先主节点，失败后依次切换；401/403 默认不重试」。
    2. **会话粘滞高可用（`sticky_ha`）**：`mode: sticky_failover`，`max_attempts = min(3, 成员数)`，`retry_on = [transport, status_5xx, status_429]`；说明「跨实例共享当前可用上游 pin，仅失败时切换，不自动回切；如需主备严格顺序请选『高可用主备』」。
    3. **延迟自适应优选（`latency_adaptive`）**：`mode: adaptive`，`explore_every = 20`（带 `max_attempts` 默认）；说明「以近期成功率与延迟表现为主要依据并保留少量探索，适合上游性能随时间波动的场景」。
    4. **配额均衡（`quota_balanced`）**：`mode: quota_aware`，引导用户在 Upstream 上配置 RPM/TPM/RPD/TPD 限额（模板本身填 `max_attempts` 与 `retry_on`）；说明「优先把流量分给剩余配额充足的上游，配额为 0 表示不限额的语义按配额策略定义处理」。
    5. **成本优先（`cost_first`）**：`mode: cost_first`，提示需在各 Upstream `routing.pricing` 填写声明价（含缓存读取价，0 回退输入价）；说明「按声明单价估算成本从低到高排序，成本为本网关估算而非厂商账单」。
    6. **会话缓存亲和（`session_cache_affinity`）**：`mode: session_affinity`，`affinity` 子配置预填示例会话头（如 `x-session-id`，**显式避开 40 项敏感头**）+ `fallback_order` 指向 `round_robin`；说明「同一 session 尽量固定上游以利用上下文缓存，会话头缺失或目标不可用时回退轮询，绝不因亲和放弃故障切换」。
  - **`retry_on` 透明展示**：每个模板在说明文字里明确写出默认 `retry_on` 是否包含 401/403（上述默认均不含，避免坏凭证掩盖），用户勾选了什么就是什么，保存后所见即所得。
- **边界契合**：不新增运行时 mode、不落库 profile 名、不自动提交，完全复用 dry-run 改前/改后对比、版本历史回滚和导出导入。
- **收益 / 成本**：收益是策略配置上手时间从「读懂 12 个 mode 文档」降到「选一个场景再微调」；成本仅前端一个模板常量文件 + 表单按钮/确认弹窗 + widget 测试。预计 1 天。

来源：<https://docs.portkey.ai/docs/api-reference/inference-api/config-object.md>、<https://developer.konghq.com/ai-gateway/entities/ai-model/>、<https://developer.konghq.com/ai-gateway/load-balancing/>

---

## 6. P1 演进方向（中期观察，先验证收益再动 schema）

### P1-1 `adaptive` 近优候选缓冲与软性能偏好
> **状态：已实现（2026-12-25，真实 Windows UI 隔离冒烟纳入本轮收尾统一执行）**
> - `config.adaptive.performance_margin`（整数 `0–50`，默认 `0`；`Validate` 越界返回 `adaptive performance_margin must be between 0 and 50`，domain 写入边界映射到 `config.adaptive`，`ValidatePolicyInput` 同时覆盖 `adaptive` 主模式、`session_affinity`/`rule_based` 后备到 `adaptive` 的共享子配置；`CloneStrategyConfig` 深拷贝）。为 `0` 时 Go `json:"performance_margin,omitempty"` 与前端 `AdaptiveConfig.toJson` 均省略该键，候选顺序、`Note` 与序列化结果与旧版逐字节一致。
> - 有效时延评分沿用既有公式（`score = (TTFTEWMA + expectedOutput/throughput) / max(sr, 0.05)`，越低越好），不重复叠加成功率权重。当 `performance_margin > 0` 且 warm 非空、`best = warm[0].score` 有限且 ≥0 时，取 warm 前缀满足 `score <= best*(1+margin/100)` 的 `nearCount` 个近优候选（冷候选永不进近优块；非有限分数候选不进入近优），按游标 `start = normalizeOffset(offset, nearCount)` 旋转该近优块后拼接 `warm[nearCount:]`（非近优 warm 保持原相对顺序）。候选输入先按游标预旋转再稳定排序的既有行为不变。
> - 冷候选探索预算保持现有槽位语义：探索周期仍为 `period = max(explore_every, 2)`，仅当 `offset % period == 0` 且存在 warm 与冷候选时把 `cold[0]`（已探索标记 `explore=true`）提升到首位，其余 warm 按 `warmOrdered` 依次排列。**探索预算占比无需新增独立旋钮**：每个探索槽固定只提升 1 个冷候选、非探索槽 0 个，因此冷探索流量占比恒为 `1/period`，天然不随候选数增长而失控（原稿担心「候选很多时探索比例失控」在当前实现中已由固定槽位比例保证，新增占比旋钮只会与 `explore_every` 产生双写歧义）。
> - 可解释性：`Explanation.NearOptimal *bool`（`json:"near_optimal,omitempty"`）在 `margin>0` 时对 warm 候选分别返回 `true`/`false`，冷候选与探索提升冷候选保持 `nil`；近优 `Note` 追加 `near-optimal rotated (margin N%)`、非近优追加 `outside near-optimal margin (margin N%)`。`dry-run` 的 `reason` 在 `near_optimal == true` 时追加中文 `（近优打散候选）`；`Explain` 与 `Select` 共用同一 `computeAdaptive`，解释开关不改变候选顺序。
> - 前端：自适应/后备自适应参数区新增「近优候选打散幅度（%）」输入框（`0–50` 整数表单校验，拦截非整数/负数/>50 提交），接入 dirty 检测、模板应用（内置 `latency_adaptive` 模板 margin 为 0 会重置回 0）、草稿试算请求体与版本回滚回填；保存默认 `0` 省略键。
> - 验证与口径覆盖：容器 `-race`（`selection`/`domain`/`router`/`adminapi` 4 包）0 SKIP / 0 FAIL / 0 race / exit 0，补强化探索槽旋转断言后 `selection` 单包复跑 0 SKIP / 0 FAIL / 0 race / exit 0；前端 `flutter analyze` 0 issue、全量 `flutter test` 259 项全绿。变异验证：Go 14 组非等价变异全杀；Flutter 9 组非等价变异全杀（首轮 1 个 `int.tryParse(...) ?? 0` fallback 改为 `?? 10` 的变异存活，归因为校验器已拦截一切非整数输入、`??` 右侧不可达属等价变异，替换为保存时硬编码 `performanceMargin: 0` 的非等价变异后全杀），变异后原位 sha256 恢复校验通过。下文原稿与上述口径冲突处以本状态块为准。
- **现状**：`adaptive` 已将 `SuccessEWMA`、近期延迟与失败惩罚纳入打分，并按固定周期（`period = max(explore_every, 2)`）在有 warm 候选时把冷候选提到首位探索。
- **改进点**：参考多臂老虎机中的「近优集合（near-optimal arm set）」思想——设 `performance_margin`（例如得分与第一名差距在 5% 以内的候选都算近优），近优集合内部轮询打散而非永远只打第一名，降低所有实例同时涌向同一「当前最优」造成的同步震荡（thundering herd）；同时给探索设「探索预算占比上限」而非单纯固定 N 取 1，避免候选很多时探索比例失控。
- **边界注意**：只改 `adaptive` 内部排序，不碰其他 mode；`SuccessEWMA` 已入分，不要重复叠加导致双重计权。TensorZero 的 track-and-stop 属离线 best-arm 识别，不直接搬入秒级转发。
- 来源：<https://docs.getbifrost.ai/enterprise/adaptive-routing/how-it-works.md>、<https://github.com/tensorzero/tensorzero>

### P1-2 Upstream 优先级分层与同层权重（共享全局 `MaxAttempts`）
- **竞品依据**：OpenRouter provider routing 的 `order` 列表 + 同层负载、LiteLLM `order` 分层路由、Portkey `loadbalance` / targets 权重。它们共同的坑是**分层 × 重试导致总尝试次数膨胀**。
- **Relay 做法**：若引入可选 `priority_tier`（成员默认全为 0，同层内按策略排序、层间严格按 tier 升序），**绝不改变全局 `max_attempts` 的含义**——不管分几层，`max_attempts=3` 就是单次请求最多尝试 3 个上游，杜绝 LiteLLM 文档中 order 分层与 `num_retries` 叠加产生超预期的上游调用次数。Bifrost 的 fallback 与 retry 预算也有类似乘积陷阱，必须在设计上从第一天禁止。
- **排期建议**：现有 12 个 mode 大多已能在单候选集内表达偏好顺序，`priority_tier` 属于 schema 与 UI 双重变更，只有当用户明确提出「想要 failover 的严格分层 + 同层 round_robin 负载」这类混合诉求且现有 mode 无法表达时才做。
- 来源：<https://openrouter.ai/docs/guides/routing/provider-selection>、<https://openrouter.ai/docs/guides/providers/traffic-routing>、<https://docs.litellm.ai/docs/routing>、<https://docs.getbifrost.ai/features/retries-and-fallbacks.md>、<https://docs.portkey.ai/docs/product/ai-gateway/load-balancing.md>

### P1-3 Shadow / Dark-launch 影子流量异步旁路试算
> **状态：已实现离线历史回放替代（2026-12-25；真影子流量异步旁路明确不做；真实 Windows UI 隔离冒烟纳入本轮收尾统一执行）**
> - **取舍**：不实施向厂商真实发送镜像流量的 Shadow / Dark-launch 旁路（每次镜像都真实消耗上游 token 配额与费用，且需要额外有界队列、丢弃指标与独立健康/配额隔离 worker，极易污染主策略 EWMA/冷却/配额）。采用下文原稿指定的优先替代项「离线历史回放」，零上游费用、零配额消耗地回答「若当时用当前草稿配置，首选与候选顺序如何变化」。
> - **接口**：新增只读 `POST /admin/policies/dry-run-replay`（拒绝未知字段）。入参 `policy`（可选草稿 `PolicyInput`，先 `Normalized()` 再过 `ValidatePolicyInput`，省略/`null` 时取 `policy_id` 对应已保存策略配置，此时 `policy_id` 不存在返回 404）、`policy_id` 与 `downstream_id`（至少一个非空，否则 400 `field="policy_id"`；同时非空为 SQL `AND` 过滤）、`since_hours`（0/省略归一 24，合法 1–720，越界 400 `field="since_hours"`）、`limit`（0/省略归一 50，合法 1–100，越界 400 `field="limit"`）。SQL 按 `created_at >= now - since_hours` 过滤、`ORDER BY created_at DESC, id DESC LIMIT limit` 取最新样本。
> - **回放口径**：读 `request_logs` 的 `trace` 与脱敏 `request_body`。历史顺序取 `attempts[0].selection.candidates` 按 `rank` 升序（同 rank 按 `upstream_id`）稳定排序并去重去空，历史首选取 `attempts[0].chosen`（空回退候选首位，名称兜底取候选 `Name`）；协议非三协议、`trace` 解析失败、`attempts` 为空或历史候选与首选全空的行计入 `skipped_count` 不进 `samples`（`samples` 恒非 nil 数组），严格满足 `sample_count = evaluated_count + skipped_count`。回放调纯只读 `router.SelectAt`（`Explain=false`）：`facts.Now = created_at`（`hour/weekday/time` 规则按历史时刻求值）、`body` 用脱敏 JSON 经 `protocol.ExtractRequirements` 重提取 `Requirements` 并覆盖 `trace.facts` 的图片标记（提取失败回退 `EffortKindNone`，若 `trace.facts.effort_name` 非空补 `EffortKindLevel`）、`stream`/`raw_bytes`/`declared_output_tokens` 取 `trace.facts`；`headers={}`、`text=""`；会话键以 `"replay-h:" + SessionKeyHash` 伪键保留分组（仅 `session_key_found && session_key_hash != ""` 时），`Offset`/`Seed`/`ActiveUpstreamID` 取 `trace.context`，`PinnedUpstreamID=""`（不读当前 pin，也不读当前 `policy_active_upstreams`）、`tried={}`（首次尝试视角）。健康/配额/在途快照每批次只取一份共享（`Runtime.States` 强一致 flush 后读、`CurrentUsageWindows` 经 `dryRunUsageSnapshot`、`InflightSnapshot`）。`downstream_id` 非空时若该下游存在则借用并强制 `enabled=true` 作选路上下文，不存在不报错（用合成 `draft-preview` Downstream）。
> - **指标与无候选口径**：`first_changed = history_first_upstream_id != replay_first_upstream_id`；`order_changed` 取两侧共同候选（去重、按历史相对先后排列）在回放候选位置中相邻共同项出现逆序（共同候选 <2 恒 `false`，子集裁剪/新候选插入本身不算乱序）。无可用候选计入 `evaluated_count` 与 `no_candidate_count`，历史首选非空时同时计 `first_changed`，`order_changed=false`，`replay_error` 为 `no_available_candidates`（或 `SelectAt` 返回错误字符串），样本仍保留在 `samples`。变化率分母均为 `evaluated_count`（为 0 时比率为 0）。`limitations` 固定 6 条中文近似口径说明，草稿 `config.rule.rules[].when` 中 `source` 为 `header`/`text`（忽略大小写与首尾空白）时按「先 header 后 text」追加专项提示。
> - **只读保证**：不调 `ReserveOffset`、不写会话 pin（不 `Lookup` 当前 pin，更不会 `EstablishOrTouch`）、不改 `policy_active_upstreams`、不占探针租约、不写 `request_logs`、不向上游 URL 发 HTTP（集成测试断言多次回放前后游标 offset 与行数、`request_logs` 行数、mock 上游 HTTP 调用数完全不变）。
> - **前端**：策略表单「草稿试算与改前对比」末尾新增离线历史回放区（分组 ID 默认空、提示「留空取当前分组 ID」，编辑态留空自动取 `editing.id`；历史下游 ID；回溯小时数默认 `24`；样本上限默认 `50`；「运行离线历史回放」按钮）。本地拦截空过滤、非 1–720 整数 `since_hours`、非 1–100 整数 `limit`（中文错误提示，不调用整表 `_formKey.validate()`，新建态名称留空也能回放）；请求体只带非空 `policy_id`/`downstream_id` 及草稿 `policy`，不产生任何写库请求。结果展示首选/顺序变化率百分比 pill、无候选红色告警 pill、「近似口径与限制说明」卡片（`limitations` 非空必渲染）与逐样本「历史首选/回放首选 + 历史顺序/回放顺序链」对照（带 `首选变化/首选一致` 与 `顺序变化/顺序一致` pill，`replay_error == 'no_available_candidates'` 时显示中文原因），后端 400 展示 `ValidationException.message`。
> - **验证与变异**：容器 `-race ./adminapi` 50 PASS / 0 SKIP / 0 FAIL / 0 race / exit 0（覆盖 7 组 400 field 与 404、三种过滤与窗口/上限边界、skip/no-candidate/变化率分母/共同候选顺序口径、hour 规则历史时刻重放、header/text 专项 limitations、只读计数核对与纯函数表驱动）；前端 `flutter analyze` 0 issue、全量 `flutter test` 263 项全过（回放文件 4 测试）。变异验证：Go 21 组非等价变异 **21/21 全杀**（`compiled=True ran_tests=True`）；Flutter 16 组非等价变异 **16/16 全杀**（全部 `compiled=True`，首轮即全杀无等价变异替换），原位恢复 sha256 校验通过。下文原稿与上述口径冲突处以本状态块为准。
- **竞品依据**：LiteLLM `traffic_mirroring`、Portkey `canary-testing`、Kong AI Gateway 流量拆分。把一部分真实流量复制给候选新上游做「只看不回包」对比，验证新上游或新策略参数的真实表现。
- **Relay 风险与克制方案**：
  - **费用与配额**：影子请求会**真实消耗上游厂商配额与费用**，且 Relay 观测成本/配额如果误记会把影子流量算进主策略配额。因此影子流量必须默认关闭、按 Policy 显式开启、设每日最大影子请求数硬上限，并在日志/横比中用独立标记区分（不污染主策略的成功率、EWMA、冷却和配额）。
  - **流式与健康**：影子请求走独立的轻量异步 worker，不占主请求 `max_concurrency` 额度、不写 `runtime` 冷却状态、不影响主请求返回延迟（绝不 `go func` 无上限裸起 goroutine，必须有有界队列 + 丢弃计数指标 `msr_shadow_dropped_total`）；流式影子只读到首 chunk 或固定字节上限即关闭，避免长流白烧 token。
  - **优先做离线替代**：在投入真影子流量前，先把已有的 `dry-run-compare` 和 `policy-comparison` 横比做强（例如支持按历史 `request_logs` 回放计算「若当时用草稿配置，选中顺序如何变化」的离线模拟，零上游费用、零配额风险）。离线回放能回答 80% 的调参问题，真影子流量留到确有需要时再做。
- 来源：<https://docs.litellm.ai/docs/traffic_mirroring>、<https://docs.portkey.ai/docs/product/ai-gateway/canary-testing.md>

### P1-4 配额 Token 预留精细化、缓存成本观测与错误语义细分
> **状态：部分已实现（2026-12-25；PG `reserved` 软预留列明确不做；真实 Windows UI 隔离冒烟纳入本轮收尾统一执行）**
> - **缓存命中节省观测（已实现，严格按声明单价估算）**：统一节省公式为 `clamp(cache_read_tokens, 0, input_tokens) × max(0, input_price − effective_cache_price) / 1e6`（micros）；当上游未单独声明缓存读取价（`cache_price = 0`）时回退按输入价计，此时节省为 `0`，缓存价高于输入价（负差）不计负节省，超报 `cache_read_tokens > input_tokens` 截断到 `input_tokens`。新增 Prometheus gauge `msr_policy_cache_savings_micros{policy_id,currency,window="15m"}` 与 `msr_upstream_cache_savings_micros{upstream_id,currency,window="15m"}`（纯函数 `estimateCacheSavingsMicros` 与 SQL 表达式同口径），均带 `currency` 标签，绝不跨币种相加。
> - **横比多币种分桶（顺带修复既有混算缺陷）**：`GET /admin/usage/policy-comparison` 新增恒非 null 数组 `costs[]`（元素 `currency`、`estimated_cost_micros`、`estimated_cache_savings_micros`、`cache_read_tokens`，按 `currency` 字典序排列），SQL 仅统计 `currency <> ''` 的已定价 attempt 并按 `(policy_id, currency)` 分组聚合。旧实现直接 `SUM` 成本导致同策略多币种混加到一个数字上，现已彻底消除：顶层 `estimated_cost_micros` 与 `currency` 仅在 `len(costs) == 1` 时镜像唯一币种桶作兼容投影，多币种或无定价桶时恒为 `0` / `""`。前端用量页横比表新增「缓存节省」列，「估算成本」与「缓存节省」两列均按 `row.costs` 逐币种分行显示（`USD` 前缀 `$`、`CNY` 前缀 `¥`、其它币种显示 `CODE 金额`；`costs` 为空显示 `—`），附声明价估算 tooltip 与副标题「按上游声明价估算（1 主单位 = 1,000,000 micros），非厂商账单；多币种分行展示，绝不混加」；前端模型对缺少 `costs` 的旧响应按顶层 `currency`/`estimated_cost_micros` 合成单元素兼容。
> - **4xx 中文语义细分（纯 UI 展示层，后端契约零改动）**：后端 `status_class` 五值枚举、`error_kind`、冷却/失败率口径、`RecordUsageOnly` 与重试决策全部不变。仅在 Flutter 展示层新增 `clientErrorSemanticLabelZh` / `isClientPassthroughStatus` / `clientErrorExplanationZh`：非 401/403/429 的 4xx（且 `status_class` 非 `rejected`/`upstream_error`）按状态码与 `invalid_request` 错误码显示具体中文短标签（如 `400` → `请求参数/格式错误`（`error_code == "invalid_request"` 时 `请求参数非法`）、`404` → `模型或接口路径不存在`、`422` → `参数语义校验未通过` 等）；日志列表短标签 + tooltip、详情页 `ClientErrorNotice` 说明卡（明确写出「未切换其他上游重试、未冷却上游、未惩罚失败率（仅记录已发生用量）」）、尝试明细「客户端语义」与最终结果「透传上游客户端错误（流程结束）」（替代易误导的「正常完成」，并附「客户端错误语义」字段）。401/403/429 保持既有鉴权/限速分类说明，不冒充普通 4xx 透传；`log_filter_bar` 过滤项仍为「客户端错误」。
> - **明确不做 PG `reserved` 软预留列**：流式与大上下文请求 `max_tokens` 未声明时输出上限不可知，软估算偏差会直接误伤配额准入（把本可成功的请求误判超 TPM 拒绝或放行后击穿），且需对配额分钟桶做 schema 迁移并处理多实例并发预留/释放一致性，风险与复杂度大于收益；现有「观测配额非厂商余额、超限后按响应 usage 记账与冷却换上游」口径保持不动。
> - **验证与变异**：容器 `-race`（`verify-race.sh`，0 SKIP）`./reqlog ./metrics` 39 PASS / 0 SKIP / 0 FAIL / 0 race / `exit_code = 0`，`./adminapi` 50 PASS / 0 SKIP / 0 FAIL / 0 race / `exit_code = 0`；前端 `flutter analyze` 0 issue、全量 `flutter test` 272 项全过（新增 `policy_cost_and_client_error_test.dart` 9 项，覆盖多币种/兼容解析、标签与说明全表、横比三分行与无混算断言、900×600 最小窗口无溢出、列表 tooltip 与详情说明卡/终止原因及 401 反例）。变异验证：Go 15 组非等价变异 **15/15 全杀**（`compiled=True ran_tests=True`）；Flutter 16 组非等价变异 **16/16 全杀**（全部 `compiled=True`、首轮即全杀无等价变异替换），原位恢复 sha256 校验通过。下文原稿与上述口径冲突处以本状态块为准。
- **改进点**：
  - 当前 TPM/RPM 观测基于已完成响应 usage 或保守估算；可探索「请求前按估算 input + `max_tokens` 上限预留、响应后按真实 usage 多退少补」的软预留（PG 分钟桶内加 `reserved` 列），减少大上下文请求瞬间击穿 TPM 的情况。难点是流式请求 `max_tokens` 未传时上限估不准，宁可保守估小并标注「软配额」。
  - 成本观测增加缓存命中节省量的展示（`input_price - cache_read_price` × cache_read_tokens），但仍严格标注「按声明单价估算」。
  - 错误语义细分：在上游 400/422 透传给客户端前，区分「客户端请求体本身不合法」（换任何同协议上游都一样失败，应直接透传 400 不冷却上游）与「上游特定限制导致的不支持」（如某上游不支持的参数组合，可记观测但不罚 EWMA）。当前 `RecordFinal` 对普通 4xx 已健康中立，此处主要是日志 `error_kind` 与 `status_class` 的展示可读性增强。
- 来源：<https://docs.litellm.ai/docs/proxy/rate_limits>、<https://docs.getbifrost.ai/features/governance/budget-and-limits.md>

---

## 7. P2 演进方向（长期储备，不承诺排期）

### P2-1 基于分组横比的调参「建议器」与人工确认灰度
> **状态：已实现（2026-12-25，纯前端确定性实现、零后端接口变更；统一真实 Windows UI 隔离冒烟与容器全量 `-race` 终验纳入本轮收尾统一执行）**
> - **确定性规则 R1–R4（纯函数 `buildPolicyTuningAdvice`，位于 `frontend/lib/policy_tuning.dart`）**：统一最小样本门槛 `kTuningMinAttempts = 10`；时延比容差 `1e-6`、成功率差容差 `1e-9`；`!policy.enabled` 恒返回空列表；同分组内建议严格按 R1 → R2 → R3 → R4 顺序确定性追加，**每张建议卡独立基于当前已保存成员列表计算，一次只应用一条**（不叠加多条建议生成复合草稿）。
>   - **R1 `promote_faster`**（`promote:<policyId>:<upstreamId>`）：仅顺序敏感模式（`failover`、`sticky_failover`）且启用成员 ≥2；第 1、第 2 启用成员窗口尝试均 ≥10 且均耗非空、`firstAvg > 0`、`secondAvg <= firstAvg * 0.7 + 1e-6`（均耗低 ≥30%，`kTuningLatencyRatio = 0.7`）且 `secondRate >= firstRate` → 生成可执行草稿：在**原 `upstreams` 数组**中交换这两个启用成员的位置（保留禁用成员原位，交换后 position 重排为 0..n-1，其余成员顺序与调度参数不变）。
>   - **R2 `low_success`**（`low-success:<policyId>:<upstreamId>`）：按 `upstreams` 原序遍历启用成员，自身窗口尝试 ≥10 且成功率比「同组其它启用且窗口尝试 ≥10 的成员最高成功率」（参照池不含禁用成员）低 ≥10pp（`drop >= kTuningSuccessDrop - 1e-9`，`kTuningSuccessDrop = 0.10`）→ 按模式分流：加权模式（`weighted_random`/`weighted_round_robin`）且 `weight > 1` 给「权重减半向下取整（`weight ~/ 2`）、顺序不变」草稿，`weight == 1` 已达下限转人工核查；顺序敏感模式存在后方启用成员时给「与后方最近启用成员交换位置（后移一位）」草稿，已处启用队尾转人工核查；其余模式（顺序/权重不直接决定主选路）只给人工检查限额/Key/调度模式建议。所有转人工分支 `targetUpstreams == null`（`actionable == false`，标「人工核查建议」、不渲染「一键填入草稿」按钮）。
>   - **R3 `cooling_review`**（`cooling:<policyId>:<upstreamId>`）：遍历启用成员查 `/admin/runtime` **实时快照** `cooling == true`（不要求窗口内有尝试行，无行时明示「窗口内无该上游尝试记录」），展示中文冷却原因（`cooldownReasonLabel`，如 `rate_limit` → `限流`）、连续失败次数与冷却等级并注明「当前实时状态，非历史窗口聚合」；**恒不给自动改权重/改序草稿**（`actionable == false`），只给「查看上游运行态」按钮（`Key('usage-tuning-runtime-<adviceId>')`）切到用量页「上游健康」tab 查看冷却截止/档位/原因并人工处置（如更换 API Key 清除冷却）。
>   - **R4 `group_lag`**（`group-lag:<policyId>`）：本组 `policy-comparison` 请求 ≥10 且本组成功率比其它请求 ≥10 分组的最高成功率低 ≥10pp（`>= 0.10 - 1e-9`）→ 展示本组成功率/重试率/切换率/TTFT P50/P95 与最高他组对比，**恒为纯事实参考**（`actionable == false`），明确不建议跨分组合并或自动改道。
> - **数据窗口、聚合口径与诚实边界（`frontend/lib/pages/policy_tuning_card.dart`）**：
>   - 窗口选项 `windowOptions = ['15m', '1h', '24h']`（默认 `15m`，标签「近 15 分钟」「近 1 小时」「近 24 小时」）。后端 `range` 枚举仅支持 `all/today/7d/30d`，故前端统一构造 `LogFilter(range: '', from: fromUtc, to: toUtc)`（`toQuery` 在 `range` 为空时不传 `range`，只传 RFC3339 `from`/`to`），绝不误传 `range=7d` 放大窗口。
>   - 成员指标取自 `GET /admin/usage/breakdown?by=upstream&policy_id=...`（SQL 基于 `request_attempts`：`COUNT(*)` 为尝试次数、`status BETWEEN 200 AND 299 AND COALESCE(error_kind,'')=''` 计成功、`AVG(duration_ms)` 为平均单次尝试耗时），**不是 TTFT P95，也不是逐分钟连续时间序列**；原稿举例的「TTFT P95 连续 15 分钟」「冷却次数占比 >20%」未照搬，卡片固定口径说明文案已明示「成员指标为 by=upstream 的尝试次数、尝试成功率与平均单次尝试耗时（非 TTFT P95、非逐分钟连续序列），横比 TTFT 来自 policy-comparison，均非厂商账单或 SLA」。横比指标（`requests`、`success_rate`、`retry_rate`、`switch_rate`、`ttfb_p50_ms`、`ttfb_p95_ms`）来自 `GET /admin/usage/policy-comparison`（基于 `request_logs`）；多币种声明价估算与缓存节省沿用 P1-4 `costs` 分桶在上方横比卡逐币种分行展示，不混加。
>   - 候选分组：从 `policy-comparison` 窗口行过滤 `requests > 0` 且 `policy_id` 非空的行（保持接口返回的请求量降序），取前 `maxEvaluatedPolicies = 20` 个并发拉取 `getPolicy` 与 `usageBreakdown(by=upstream)`；`!policy.enabled` 分组跳过且不计入 `_evaluatedCount`、不产建议。卡片副标题如实显示窗口起止本地时间与「窗口内活跃分组 X 个，参与评估 Y 个」。
>   - 生命周期与容错：页面未激活（`active == false`）时 `initState` 不预取、`didUpdateWidget` 在 `false → true` 时触发评估，未激活且尚未评估时显示静态 idle 文案「页面激活后开始评估调参建议」（`Key('usage-tuning-idle')`，不含无限 spinner）。`listRuntime()` 独立 `catchError` 容错：失败仅置 `_runtimeAvailable = false` 并显示非致命降级提示（`Key('usage-tuning-runtime-degraded')`），本轮不产 R3 冷却建议，R1/R2/R4 窗口统计建议不受影响；主统计请求失败显示错误与「重试评估」按钮（`usage-tuning-error` / `usage-tuning-retry`）。窗口切换、手动「重新评估」（`usage-tuning-refresh`）、`client` 更换均递增 `_generation` 丢弃过期异步响应，`dispose` 自增防卸载后 `setState`。
> - **草稿预填与人工确认安全闭环（绝不自动保存）**：
>   - **零写请求预填链路**：点「一键填入草稿」（`Key('usage-tuning-apply-<adviceId>')`）只构造新的 `PolicyDraftSeed`（`models.dart` 新增不可变类：`policyId, upstreams, title, summaryLines, baseUpdatedAt`，其中 `baseUpdatedAt` 取建议生成时的 `policy.updatedAt`；每次新建实例保证 `ValueNotifier` 值变化触发监听，断连/重连 `_apply` 时 `main.dart` 将 `_policyDraftSeed.value` 置空），经 `PolicyTuningCard.onApplyDraft` → `UsagePage.onApplyPolicyDraft` → `main.dart` 跨页 `ValueNotifier<PolicyDraftSeed?>`（`_openPolicyDraftSeed` 先 `_draftGuards.confirmLeave(_page, '填入分组调参草稿')` 再 `setState(_page = 'policies')` 并赋值 notifier）→ `PoliciesPage` 监听 `_onDraftSeed`（非 null 才调 `_adoptDraftSeed`）。**整条链路不发任何 `POST`/`PUT`/`PATCH`/`DELETE` 写请求**（CARD-10 变异专门验证注入写请求立即被测试杀死）。
>   - **版本冲突拒填与竞态防护**：`_adoptDraftSeed` 每次进入递增 `_draftSeedGeneration`，异步 await 后核对 `mounted && generation == _draftSeedGeneration`（过期结果直接丢弃）；遇 `_formBusy` 提示「分组保存进行中，请稍后再填入建议草稿」；`_showForm && _formDirty` 先弹 `confirmDiscard(context, action: '填入调参建议草稿')` 确认放弃。随后调 `getPolicy(seed.policyId)` 拉服务端最新详情，当 `seed.baseUpdatedAt != null && detail.updatedAt != null && !detail.updatedAt!.isAtSameMomentAs(seed.baseUpdatedAt!)`（两侧均非空且时刻不同）时 `showError` 提示「分组「…」在建议生成后已被修改，为避免覆盖新改动未填入草稿，请刷新建议后重试」并 return（不开表单、不改页面编辑状态、不填草稿）；`getPolicy`/`listUpstreams` 异常同样 `showError` 且不打开表单。
>   - **采纳与 dirty 基线隔离**：版本核对通过后合并 `listUpstreams()` 与 `detail.upstreams` 内嵌上游对象，外层 `setState` 置 `_upstreams = merged, _editing = detail, _copyFrom = null, _prefillUpstreams = List.of(seed.upstreams), _formDirty = false, _formBusy = false, _formResetEpoch++, _showForm = true` 并弹 `TopToast`「已填入调参建议草稿（未保存），请 dry-run 对比后手动保存」。`PolicyForm` 中 `assert(initialUpstreams == null || editing != null)`，`_initialBindings()`（dirty 对比基线）始终由 `_source?.upstreams` 服务端原值构建，`_seedBindings()`（初始成员种子）才取 `widget.initialUpstreams ?? _source?.upstreams`；`initState` 在 `widget.initialUpstreams != null` 时立即 `_dirty = _computeDirty()` 并调用 `widget.onDirtyChanged?.call(_dirty)` 上报外层（预填导致成员/权重变化时 `_dirty` 即为 true，离开表单正常触发未保存确认）。表单顶部渲染 `Key('policy-prefill-advice-banner')` 未保存横幅（展示建议标题与变更说明），且「草稿试算与改前对比」折叠区（`Key('policy-draft-dry-run-section')`）在 `initialUpstreams != null` 时 `initiallyExpanded: true` 默认展开，引导先 dry-run/对比再手动保存。
>   - **保存、清理与回滚**：底部固定操作栏「保存」走既有 `updatePolicy`（`PUT /admin/policies/{id}`）并产生 `policy_revisions` 版本（可经版本弹窗一键回滚）。`PoliciesPage` 在关闭/离开表单、`_openCreate` 新建、`_openDetail` 编辑/拷贝、`_formDone` 保存完成、`_handleRolledBack` 回滚成功（`_editing = fresh, _prefillUpstreams = null`，防止回滚后用旧预填种子覆盖刚回滚的成员列表）五条路径均递增 `_draftSeedGeneration` 并将 `_prefillUpstreams` 置空；`_formResetEpoch` 变化强制 `PolicyForm` 重置内部初始状态。
> - **四条铁律与文档**：① 只在既有分组的既有成员内调序/调权重，绝不引入跨协议、跨模型/`NativeModel` 或跨分组改道（R4 明示不改道），不动预留前 400 `capability_unsupported` 语义；② 不动选前内联后备层级、`max_attempts` 硬顶、同上游单次不重试、响应提交后绝不切换；③ 成本/缓存节省仅展示本网关按上游声明价估算值（多币种分行），标注非厂商账单/SLA；④ R3 只读内存 `/admin/runtime` 快照且失败非致命降级，PG 统计接口故障时显示可重试错误，不改变 PG 故障降级语义。因零后端接口变更，`docs/api.md` 无需修改；`README.md` 已补「调参建议卡」使用与口径说明。
> - **验证与变异**：前端 `flutter analyze` 0 issue（RC=0）；全量 `flutter test` **303 项全过**（基线 281 + 新增 `frontend/test/policy_tuning_test.dart` **22 项**，覆盖 R1–R4 阈值与容差临界、样本 9/10 门槛、禁用成员排除、模式与权重下限/队尾分支、R3 无窗口行与中文原因、卡片窗口参数与 20 组上限、`active=false` 静态 idle 不预取与切激活再评估、运行态降级、一键填入零写请求、预填 banner/dirty 隔离/dry-run 默认展开、版本冲突拒填、保存写库与回滚清种子；期间修正 3 类测试自身问题：未激活卡片原渲染含无限 spinner 的 loading 分支致 `pumpAndSettle` 超时→补正式 idle 静态分支、测试夹具 `failover` 不渲染权重框→改 `weighted_random`、回滚后重拉详情测试桩固定返回旧对象→回滚后返回回滚快照）。Flutter 原位变异 **51 组非等价变异 51/51 首轮全杀**（`PT-01..28` 规则 28 组、`CARD-01..13` 建议卡 13 组、`FORM-01..05` 表单 5 组、`PAGE-01..03` 页面 3 组、`MAIN-01..02` 主壳 2 组；51 个锚点预检全部唯一命中 `ANCHORS_OK total=51`；每项均编译通过且跑出 `'Some tests failed'`（单轮约 16–28s），无编译失败、无超时、无存活、无等价变异替换；原位恢复 sha256 全部一致 `RESTORE_SHA256_ALL_OK`，恢复后 `flutter analyze` RC=0 且全量 `flutter test` RC=0）。容器 `verify-race.sh ./...` 全量 `-race`（0 SKIP，统一覆盖 P2-4 顺延的 `TestRuleTraceSkippedForNonRuleBased`）、`smoke-pg-outage.sh` 与统一真实 Windows UI 隔离冒烟纳入本轮收尾终验。下文原稿与上述口径冲突处以本状态块为准。

- 利用已有 `GET /admin/usage/policy-comparison` 和 `/metrics` 横比数据，在用量页提供「调参建议卡」：纯确定性规则（如「候选 B 的 TTFT P95 连续 15 分钟比当前首选低 30% 且成功率不更低 → 建议将 B 上移一位」或「某成员冷却次数占比 >20% → 建议检查限额或调低权重」）。
- **红线**：只生成建议与「一键填入草稿（仍走 dry-run 对比 + 用户手动保存）」，**绝不做黑盒定时自动改权重**。保存即产生 `policy_revisions` 版本，出问题一键回滚——这条闭环 Relay 已经具备，是相比黑盒自动调参的最大安全优势。
- 来源：<https://openrouter.ai/docs/guides/best-practices/prompt-caching>（路由策略观测思路参考）、Relay 自身版本回滚机制。

### P2-2 多窗口与日/周配额日历对齐扩展
- 在现有「滚动/固定分钟 + UTC 日窗口」之外，增加可配置的日重置时区（如北京时间 UTC+8 零点重置日配额，通过 Policy/Upstream 配额配置里的 `tz` 字段显式指定，默认仍 UTC）与周窗口（固定周一零点或滚动 7 天二选一，写清口径）。
- 所有窗口继续标注「本网关观测配额，非厂商账户账单配额」；与厂商账单存在口径差异时在 UI 提示。
- 来源：<https://docs.litellm.ai/docs/proxy/rate_limits>、<https://developer.konghq.com/plugins/ai-rate-limiting-advanced/>

### P2-3 自建推理集群专属信号观察项（KV 使用率、Admission 与外部缓存索引）
- **适用前提**：仅面向用户自建 SGLang / vLLM 推理集群的 Upstream（这些指标从推理引擎 `/metrics` 或响应头暴露，商业闭源 API 没有）。用户自有 NAS/自托管偏好使这一方向长期有价值。
- **做法**：作为 `latency_based` / `least_busy` 的可选扩展信号源（默认关闭）：定时异步拉取自建的推理引擎的 KV cache 使用率或排队深度，归一化为 0–1 负载因子参与打分。拉取失败/超时一律视为「无信号」回退原策略，绝不因抓取指标失败冷却上游。
- 不引入重型外部语义缓存索引服务作为转发前提；若未来做前缀亲和增强，优先进程内/Redis 轻量结构（见 P0-4）。
- 来源：<https://github.com/sgl-project/sglang/blob/main/sgl-router/REFERENCE.md>、<https://theagentrouter.ai/>

### P2-4 可解释条件规则表达力演进与插件边界观察
> **状态：已实现（2026-12-25；明确不引入用户脚本沙箱；真实 Windows UI 隔离冒烟纳入本轮收尾统一执行）**
> - **条件源取舍（与既有能力去重）**：现有 `body` JSON Pointer（如 `/max_tokens`、`/max_output_tokens`）已支持 `gt/gte/lt/lte` 数值比较，`hour`/`time` 已支持 `timezone` 时段分流，故不重复造 `max_tokens` 数值算子或 `time_of_day` source。只补两个现有做不到的纯函数确定性来源：`output_tokens`（协议归一声明输出上限：`openai_chat` 依次取 `max_completion_tokens`、`max_tokens`，`openai_responses` 只取 `max_output_tokens`，`anthropic` 取 `max_tokens`，仅 >0 整数有效，未声明/非正整数返回 `found=false`）与 `message_count`（先 `messages` 后 `input`：数组取长度、空字符串计 0、非空非占位符文本字符串计 1，并精确解析 `reqlog.RedactRequest` 脱敏占位符 `"[N item/items]"`（含 `Atoi` 溢出返回 `found=false`），保证实时请求与脱敏离线回放计数一致）。
> - **校验与求值语义**：两来源支持 `exists`、`eq/neq/gt/gte/lt/lte` 与非空 `in`，比较值必须是 JSON number 非负整数（拒绝字符串数值、负数、小数，HTTP 400 `field="config.rule"`）。沿用统一 `!found` 语义：值不存在（`found=false`）时除 `exists` 外所有算子一律返回 `false`（含 `neq`，无 `not_exists` 算子）。
> - **dry-run `rule_trace` 明细契约**：仅 `mode=rule_based` 时 dry-run 响应含非 null 数组 `rule_trace`，非 `rule_based` 不含该键。条目字段 `rule_index, rule_name, percent, reached, conditions_met, percent_passed, percent_bucket, where_matched_count, outcome, conditions`；`percent_passed` 未走到灰度判定时为 `null`，`percent_bucket` 仅在 `0 < percent < 100` 且走到灰度判定时给出 0–99 桶号；6 种 `outcome`：`matched`（直接命中生效，`Fallback.Used=false`）、`empty_fallback`（`ContinueOnEmpty` 下最终触发 `rule_empty_candidates` 后备的规则，仅 `sawEmpty && !directMatched` 时标记最后一条滤空规则）、`empty_skipped`（命中但滤空被跳过且非最终后备来源）、`condition_not_met`、`percent_not_met`、`not_reached`，只有 `matched` 与 `empty_fallback` 对应 `Result.RuleIndex`。`conditions[]` 含 `source, key, op, expected, actual, found, matched, reason`（`reason` 五值：`exists_present, matched, comparison_false, value_missing, eval_error`）。同步澄清并修正文档歧义：灰度桶为 `FNV-1a("%d|%d|%s|%s", offset, ruleIndex, rule.Name, SessionKey) % 100`，其中哈希种子是 `Select` 偏移实参 `offset`（`selectRuleBased` 第 5 实参），不是 dry-run JSON 的 `"seed"` 字段（`api.md` 已改准）。
> - **零选路漂移与回放一致性**：条件级 `matched` 直接调用生产 `ruleConditionMatches` 的权威结果；`ExplainRuleTrace` 仅在 `options.Explain == true` 且 `order == OrderRuleBased` 时构建，`Result.RuleTrace` 与 `router.Selection.RuleTrace` 标 `json:"-"` 纯只读传递。400 组固定种子模糊测试断言 Explain 开关下 `MatchedRule/RuleIndex/Fallback/Candidates/Excluded` `reflect.DeepEqual` 完全一致。`policy_replay.go` 零改动复用同一 `router.SelectAt`（`OutputTokens` 取 `trace.facts.declared_output_tokens`，`Body` 用脱敏 map 精确还原 `message_count`，`Now` 取 `created_at`），新来源在回放中精确一致且固定 6 条 `limitations` 文案未改。
> - **前端**：规则编辑器来源新增「输出 token 上限」「消息条数」（非 header/body 来源隐藏并清空 key 控制器、算子白名单收敛为 8 个、非负整数单值与 `in` 列表本地校验且按 JSON 数值序列化）；dry-run 结果面板在 `ruleTrace` 非空时渲染逐条规则结局 `StatusPill`、灰度桶号与逐条条件中文摘要/实际值/未命中原因（`value_missing` 明示「除 exists 外均不命中，含不等于」）。
> - **明确不引入脚本沙箱**：Lua/JS/Starlark 插件存在超时、内存占用与非确定性风险，会破坏 dry-run 与离线回放的一致性并引入调试黑盒，维持声明式纯函数条件矩阵。
> - **验证与变异**：容器 `verify-race.sh`（0 SKIP）整包 `-race ./selection ./router ./adminapi` **311 PASS / 0 SKIP / 0 FAIL / 0 DATA RACE / `exit_code = 0`**（其后补的 `TestRuleTraceSkippedForNonRuleBased` 已在容器基线 PASS 并被变异 18 杀死，最终容器全量 `./...` `-race` 终验统一覆盖）；前端全量 `flutter analyze` 0 issue、全量 `flutter test` **281 项全过**（新增 `policy_rule_trace_test.dart` 9 项，含三协议 `output_tokens` 与脱敏一致性对应的前端序列化、6 类 outcome 与中文标签、key 清空与数值校验边界、最小 900×600 窗口无溢出）。变异验证：Go 22 组非等价变异 **22/22 全杀**；Flutter 19 组非等价变异 **19/19 全杀**（首轮 18/19，`f13_source_switch_keeps_old_key` 存活归因于原测试只断言导出 `RuleCondition.key`（该 getter 按 source 过滤恒空）而未断言内部 `TextEditingController` 切回 `header` 后无残留复活，补真实控制器残留回归断言后重跑 19/19 全杀，非等价变异替换 0 个；原位恢复 sha256 校验通过）。下文原稿与上述口径冲突处以本状态块为准。
- 在 `rule_based` 现有算子矩阵上按需补充少量**纯函数、无副作用、确定性**的条件（如对请求体 `max_tokens` 数值比较、`messages` 轮数区间、请求时段 `time_of_day` 配合 `tz` 的工作时段分流），并继续要求所有条件在 dry-run 中展示逐条命中/未命中原因。
- **明确不引入用户脚本沙箱**（Lua/JS/Starlark 插件）：脚本一旦进入选路上下文，就会带来超时、内存、非确定性（破坏 dry-run 与回放一致性）和调试黑盒。若未来确有外部扩展需求，宁可用进程外 admin 钩子异步产出标签，也不让脚本阻塞转发热路径。
- 来源：<https://docs.portkey.ai/docs/api-reference/inference-api/config-object.md>（声明式条件参考）、<https://developer.konghq.com/ai-gateway/entities/ai-model/>

---

## 8. 明确「不建议学」的 12 条清单

以下做法在竞品中存在或有商业诱因，但与 Relay 定位、可解释性或可靠性铁律冲突，**明确拒绝引入**：

1. **跨协议 IR 转换（Responses ↔ Chat ↔ Anthropic Messages 桥接）**
   - 工具调用 ID、加密思考块（thinking signature）、cache control 断点、流式事件状态机跨协议转换极易出静默语义错。Relay 坚持同协议转发，能力不符在预留游标前返回 `400 capability_unsupported`。
2. **跨模型 / 跨 `NativeModel` 隐式 fallback 与模型映射改道**
   - 用户指定模型却悄悄换成更弱/更贵的模型，是灾难性的行为（编程任务能力骤降、计费口径改变）。Policy 内即使多个 Upstream 的 `native_model` 不同，也是用户显式配置并能在候选列表里看到的，且**能力（图像、推理档）必须在预留前复核通过**；绝不根据报错文本自动把请求改道到另一个未声明的模型或跨 Policy fallback。
3. **跨上游共享响应缓存与向量语义缓存直接回包**
   - 不同上游安全策略、知识截止时间、温度与工具能力不同，向量相似度 0.95 对「忽略 system prompt / 工具定义差异直接返回旧答案」在编程与 Agent 场景极其危险。Relay 是转发网关，不做响应代答缓存。
4. **跨上游切换时静默篡改客户端推理上下文（剥离加密思考/历史块）**
   - 某些网关为了把 Anthropic 请求塞给不支持 thinking 签名的目标，静默剥掉历史思考块或签名字段。Relay 的参数处理只允许用户在 `defaults / overrides / strip` 中**显式声明**，且能力复核在管线后重算、试算与真实转发一致；绝不在切换上游时暗自动手改上下文语义。
5. **无界重试预算乘积放大与篡改重试库私有状态的黑盒退避**
   - 反例：分层 `order` 数 × `num_retries` × fallback 链导致一次客户端请求打出几十次上游调用；或通过 monkey-patch 修改第三方重试库内部私有计数器/异常状态强行终止重试。Relay 单次请求尝试数恒由全局 `max_attempts` 严格封顶、同一上游单次请求内绝不重试、退避计时器自持且可取消。
6. **不可解释的黑盒语义路由、LLM-as-Router 与照搬闭源权重打分**
   - 用一个 LLM 判断「该把请求发给哪个模型」既增加一次 LLM 延迟与成本，又让 dry-run 和线上结果不可复现。Relay 坚持确定性规则/打分 + 中文 `reason` + `detail` + `explanation` + 完整 `trace`，每次选择都能回放解释。
7. **依赖厂商云控制面、商业订阅绑定或重型集群共识协议作为数据面前提**
   - Portkey 部分熔断/治理能力绑在商业侧、Bifrost Adaptive/Circuit Breaker 属 Enterprise——印证了把核心数据面可用性押在商业控制面上的风险。Relay 数据面只依赖本地 PG 配置（PG 故障还有本地快照兜底）与可选 Redis，自托管单容器即可完整工作。
8. **把依赖外部人工反馈与重型存储的在线实验平台直接接入秒级转发控制面（含停维护组件依赖）**
   - TensorZero 已归档只读，其路线深度绑定 ClickHouse/实验反馈基础设施；把在线 bandit 实验平台或已停止维护的组件作为转发控制面依赖，会把归档/供应链风险直接引进网关。Relay 的 `adaptive` 只用进程内/PG 轻量健康信号。
9. **用「权重加底数」制造假停流，或把自动测活直接改回人工禁用的节点**
   - 用户把权重设为 0 或停用某上游就是明确要求停流（假停流指内部 `weight+1` 导致仍有 1% 流量打过去）；自动健康探测恢复绝不能把管理员手动 `enabled=false` 或绑定 `enabled=false` 的上游自动拉起来。Relay 的 `enabled` 与权重 0 语义必须硬。
10. **治理/路由元数据混进上游请求参数，或允许请求头任意指定上游与凭证**
    - 不把 Relay 内部路由标签、session pin 标记写进发给上游的 body 未知字段（严格 schema 上游会 400）；不允许客户端随便传 `x-target-upstream` / `x-api-key` 覆盖路由或凭证（客户端的 `Authorization`/`x-api-key` 一律由 Relay 按选中 Upstream 重写；亲和头白名单显式排除 40 项敏感头；`dry-run` 的 headers 输入仅用于条件匹配不发给上游）。
11. **把单实例内存并发计数包装成「全局限流」，或对探针的网络抖动一律加倍惩罚**
    - Relay `max_concurrency` 如实标注单实例口径；跨实例 RPM 用 Redis Lua 并明确 Redis 故障降级本地。同时反面也成立：不能因为探针遇到一次网络抖动或普通 5xx 就把冷却档位翻倍（学 Bifrost 对网络类失败保持原档重 hold 的克制）。
12. **把声明价当厂商真实账单承诺，或盲信超长 `Retry-After` 与原始错误体回显**
    - 成本数字永远标注为按 `routing.pricing` 估算的参考值（横比涉及多币种时 `currency` 置空、不硬凑总额符号）；上游返回的 `Retry-After` 超过 24h 或荒谬时长时不盲信（`trustedRetryAfter` 24h 上限保护），冷却上限由 Relay 自己的阶梯/封顶控制；上游原始错误体回显给客户端前必须脱敏（不泄露上游 API Key、内部代理地址或堆栈）。

---

## 9. 落地检查清单（每个后续 P0/P1 项动工前自查）

- [ ] 是否保持同协议转发、单 Policy 候选集、响应提交后不切换、同一上游单次请求内不重试？
- [ ] 尝试总数是否仍受全局 `max_attempts` 硬封顶，无分层/条件/回退导致的乘积放大？
- [ ] 新状态转换在本地 overlay 与 PG `applyOpInTx` 是否共用同一纯函数，且只依赖 `op.at` 与确定性哈希（保证 PG 故障恢复 `localOp` 重放结果一致）？
- [ ] 新配置字段缺省时行为是否与旧版**逐字节一致**？启动幂等 DDL 是否只增不毁？
- [ ] dry-run / dry-run-compare 是否与真实转发走同一能力预检与排序代码，且不预留游标、不写 PG、不请求上游？
- [ ] 文档（`README.md`、`docs/api.md`）描述是否与代码实际分支逐条一致，没有把单实例指标写成全局、没有把估算成本写成账单？
- [ ] 是否通过容器内 `-race -p 1` 真 PG16/Redis7 全量测试（0 race、0 fail、0 SKIP）与真实 Windows UI 冒烟截图验收？
