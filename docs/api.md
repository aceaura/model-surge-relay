# ModelSurge Relay API

独立三协议模型网关的客户端与管理接口。Docker Compose 与 Go 直跑默认将管理面监听在 `:12346`（本机 Base URL 为 `http://127.0.0.1:12346`），公共协议面监听在 `:12347`（本机 Base URL 为 `http://127.0.0.1:12347`）。两个监听仅挂载各自接口与 `/healthz`，不能跨端口访问另一面的路由。

> 当前架构为 **Downstream → Group → Upstream**。Downstream 名是公开模型名；Group 是内部编排层；Upstream 是独立端点。两类关系均为有序、可启停的 N:N 绑定。旧 `/admin/groups/{id}/members` 和 Group dry-run 不再挂载。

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

返回已启用 Downstream，并根据当前有效的 Downstream—Group 与 Group—Upstream 绑定动态推导协议，不包含上游 URL 或凭据。

```json
{"data":[{"id":"fast","name":"fast","object":"model","protocols":["openai_chat","anthropic"]}]}
```

### 调用三种协议

| 方法与路径 | 协议 | Upstream 匹配值 |
| --- | --- | --- |
| `POST /v1/chat/completions` | OpenAI Chat Completions | `openai_chat` |
| `POST /v1/responses` | OpenAI Responses | `openai_responses` |
| `POST /v1/messages` | Anthropic Messages | `anthropic` |

body 必须为对应协议的原生 JSON，`model` 为 Downstream 名。Relay 先按下游绑定组的 `position`，再按组内绑定上游的 `position` 展开候选；同协议、实体及绑定均启用且未冷却的上游才可执行。共享 Upstream 在一次请求中至多尝试一次。

选中 Upstream 后，Relay 将 body 中的 `model` 改为 `native_model`，随后依次应用 `defaults`（根键缺失才填）、`overrides`（根键强制覆盖）与 `strip`（按点路径最后删除）。其余请求字段保持原样。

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
| `native_model` | string | 转发给上游的真实模型名 |
| `headers` | object | 非认证自定义请求头 |
| `defaults` | object | 默认参数，仅客户端根键缺失时填入 |
| `overrides` | object | 覆盖参数，在 defaults 后强制压盖 |
| `strip` | array<string> | 最后执行的点路径清除列表 |
| `enabled` | bool | 上游全局启停 |
| `created_at` / `updated_at` | time | 时间戳 |

创建示例：

```json
{
  "name":"primary",
  "protocol":"openai_chat",
  "base_url":"https://api.example.com",
  "api_key":"secret",
  "native_model":"gpt-5.2",
  "headers":{"x-tenant":"demo"},
  "defaults":{"temperature":0.6},
  "overrides":{"max_tokens":4096},
  "strip":["metadata.internal_trace"],
  "enabled":true
}
```

POST 返回 201 + UpstreamRead。GET 返回 `{"upstreams":[...]}`。

### 查询、修改或删除

```http
GET /admin/upstreams/{id}
PUT /admin/upstreams/{id}
DELETE /admin/upstreams/{id}
```

PUT 接收完整 Upstream 写 DTO。已有 Upstream 的 `api_key` 缺省表示保留，显式空串表示清除；新建可空密钥以支持无认证上游。DELETE 返回 204，并级联删除所有组绑定和该上游运行态。

Base URL 去尾部 `/` 后，若已以 `/v1` 结尾则直接追加资源名，否则先补 `/v1`。自定义 headers 不能覆盖 `Authorization`、`x-api-key` 等由 Relay 管理的认证字段。

## 管理接口：Group

### CRUD

```http
GET /admin/groups
POST /admin/groups
GET /admin/groups/{id}
PUT /admin/groups/{id}
DELETE /admin/groups/{id}
```

Group 字段为 `{id,name,note,enabled,created_at,updated_at}`。`name` 是唯一的内部名称，不作为公开模型名，也不使用公开模型名字符正则。禁用 Group 后，所有引用它的 Downstream 都跳过该组。

POST 返回 201；PUT 接收完整 `{name,note,enabled}`；DELETE 返回 204，只级联删除绑定，不删除 Upstream、Downstream 或运行态。

### Group ↔ Upstream N:N 绑定

```http
GET /admin/groups/{id}/upstreams
PUT /admin/groups/{id}/upstreams
```

PUT body 是最终有序绑定数组：

```json
{
  "bindings":[
    {"upstream_id":"upstream-2","enabled":true},
    {"upstream_id":"upstream-1","enabled":false}
  ]
}
```

数组顺序生成 `position`；同一组内 Upstream 不可重复。空数组表示解除全部绑定，但不删除任何 Upstream。整个替换在一个事务中执行，目标不存在、重复或非法时全部回滚。

GET/PUT 返回：

```json
{
  "bindings":[{
    "upstream_id":"upstream-2",
    "enabled":true,
    "position":0,
    "upstream":{"id":"upstream-2","name":"backup","protocol":"openai_chat","native_model":"gpt-5.2"}
  }]
}
```

`upstream` 是完整 UpstreamRead 的安全子集示例，实际响应包含全部读字段且不含密钥。

## 管理接口：Downstream

### CRUD

```http
GET /admin/downstreams
POST /admin/downstreams
GET /admin/downstreams/{id}
PUT /admin/downstreams/{id}
DELETE /admin/downstreams/{id}
```

Downstream 字段为 `{id,name,note,enabled,created_at,updated_at}`。`name` 是唯一的公开模型名，匹配 `[A-Za-z0-9._-]+`；禁用后客户端调用返回 403，改名会影响存量客户端。

POST 返回 201；PUT 接收完整 `{name,note,enabled}`；DELETE 返回 204，只删除 Downstream 及其组绑定，不删除 Group 或 Upstream。

### Downstream ↔ Group N:N 绑定

```http
GET /admin/downstreams/{id}/groups
PUT /admin/downstreams/{id}/groups
```

```json
{
  "bindings":[
    {"group_id":"group-2","enabled":true},
    {"group_id":"group-1","enabled":false}
  ]
}
```

数组顺序生成组级 `position`；同一下游内 Group 不可重复。空数组只解除绑定。响应包含每条 `{group_id,enabled,position,group}`，`group` 是完整 Group。

## Dry-run

```http
POST /admin/downstreams/{id}/dry-run
```

```json
{"protocol":"openai_chat","tried_ids":["upstream-uuid"]}
```

返回完整三级展开结果：

```json
{
  "candidates":[{
    "id":"upstream-2",
    "name":"backup",
    "protocol":"openai_chat",
    "native_model":"gpt-5.2",
    "position":1,
    "group_id":"group-1",
    "group_name":"fast-pool",
    "group_position":0,
    "upstream_position":1
  }],
  "excluded":[{
    "upstream_id":"upstream-1",
    "name":"primary",
    "group_id":"group-1",
    "group_name":"fast-pool",
    "reason":"cooling"
  }]
}
```

排除原因包括 `disabled`、`group_disabled`、`binding_disabled`、`protocol_mismatch`、`cooling`、`already_tried`。共享上游只按第一次出现的位置进入结果。Dry-run 不访问上游、不写运行态。

## 运行态

### 列出

```http
GET /admin/runtime
```

返回所有 Upstream，包括未绑定或尚未产生记录的 Upstream。一个上游可显示多个组位置：

```json
{
  "runtime":[{
    "upstream_id":"upstream-1",
    "upstream_name":"primary",
    "group_ids":["group-1","group-2"],
    "group_names":["fast-pool","backup-pool"],
    "enabled":true,
    "has_record":true,
    "cooling":true,
    "cooling_until":"2026-11-28T01:00:00Z",
    "consecutive_failures":3,
    "usage":{"input_tokens":1200,"output_tokens":300,"cache_read_tokens":0,"request_count":1},
    "updated_at":"2026-11-28T00:30:00Z"
  }]
}
```

`has_record=false` 时 UI 显示“无记录”。成功请求清失败计数并解除冷却；可信 Retry-After 可立即冷却。共享 Upstream 的健康与用量在所有绑定间共享。

### 重置健康状态

```http
DELETE /admin/runtime/{upstream_id}
```

返回 204。清除冷却与连续失败，保留全部用量。

## 健康检查

```http
GET /healthz
```

```json
{"ready":true,"process":true,"database":true,"cache":true,"configuration":true,"status":"ok"}
```

PostgreSQL 是唯一权威存储，数据库不可用返回 503。Redis 仅作可降级配置缓存，未配置或不可用时 `cache=false`，但仍返回 200；运行态始终直读 PostgreSQL。

## 管理错误码

| code | HTTP | retryable | 含义 |
| --- | --- | --- | --- |
| `unauthorized` | 401 | 否 | 管理密钥错误或缺失 |
| `not_found` | 404 | 否 | Downstream、Group、Upstream 或绑定目标不存在 |
| `invalid_request` | 400 | 否 | 字段、JSON 或绑定数组校验失败 |
| `conflict` | 409 | 否 | 唯一名称冲突 |
| `disabled` | 403 | 否 | Downstream 禁用 |
| `internal_error` | 500 | 是 | 内部失败，底层细节和凭据不外泄 |
