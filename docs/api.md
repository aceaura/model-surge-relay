# ModelSurge Relay API

独立三协议模型网关的客户端与管理接口。Docker Compose 默认 Base URL 为 `http://127.0.0.1:8081`；Go 直跑默认监听 `:8080`。

> 本版本不保留旧 `/v1/dispatch`、`/v1/results`、Collection、UserModel 和脚本策略接口。Group 名是公开模型名，Member 是实际上游端点。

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

返回已启用 Group 及其 Member 支持的协议，不包含上游凭据。

```json
{"data":[{"id":"fast","object":"model","protocols":["openai_chat","anthropic"]}]}
```

### 调用三种协议

| 方法与路径 | 协议 | 上游匹配值 |
| --- | --- | --- |
| `POST /v1/chat/completions` | OpenAI Chat Completions | `openai_chat` |
| `POST /v1/responses` | OpenAI Responses | `openai_responses` |
| `POST /v1/messages` | Anthropic Messages | `anthropic` |

body 必须为对应协议的原生 JSON，`model` 为 Group 名。Relay 将 body 中的 `model` 改为选中 Member 的 `native_model`，随后依次应用 `defaults`（根键缺失才填）、`overrides`（根键强制覆盖）与 `strip`（按点路径最后删除）。其余未显式配置的请求字段保持原样。

OpenAI Chat 示例：

```json
{"model":"fast","messages":[{"role":"user","content":"hello"}],"stream":true}
```

Anthropic 示例：

```json
{"model":"fast","max_tokens":1024,"messages":[{"role":"user","content":"hello"}],"stream":true}
```

成功响应保持上游状态码、JSON 或 SSE 字节流及非逐跳响应头。`stream=true` 时 Relay 收到上游数据后立即 Flush。

错误使用入口协议的原生信封：

```json
{"error":{"type":"invalid_request_error","message":"model is required"}}
```

Anthropic 使用：

```json
{"type":"error","error":{"type":"invalid_request","message":"model is required"}}
```

| 场景 | 状态 |
| --- | --- |
| Group 不存在 | 404 |
| Group 禁用 | 403 |
| 请求 JSON 或 `model` 非法 | 400 |
| 没有同协议可用 Member | 503 `no_available_member` |
| 所有候选在响应前失败 | 503，不泄漏最后一条上游响应或凭据 |

### 故障切换规则

按组内 `position` 升序选择已启用、未冷却且同协议的 Member；同一 Member 在一次请求中至多尝试一次。

- 传输错误、401、403、408、429、5xx：响应尚未提交时可尝试下一 Member。
- 其他 4xx：原样透传，不切换。
- 已向客户端写出状态、响应头或 body 后：不再切换。
- 客户端取消：同步取消上游请求。

## 管理接口：Group

### 列出或创建

```http
GET /admin/groups
POST /admin/groups
Authorization: Bearer <admin-key>
```

Group：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 稳定 UUID |
| `name` | string | 公开模型名，唯一，匹配 `[A-Za-z0-9._-]+` |
| `note` | string | 备注 |
| `enabled` | bool | 禁用后客户端调用返回 403 |
| `created_at` / `updated_at` | time | 时间戳 |

创建 body：

```json
{"name":"fast","note":"低延迟池","enabled":true}
```

GET 返回 `{"groups":[...]}`；POST 返回 201 + Group。重名返回 409。

### 查询、修改或删除

```http
GET /admin/groups/{id}
PUT /admin/groups/{id}
DELETE /admin/groups/{id}
```

PUT 接收完整 `{name,note,enabled}` 并返回 Group。公开名修改会影响存量客户端。DELETE 返回 204，级联删除组内 Member 和运行态。

## 管理接口：Member

### 列出 Member

```http
GET /admin/groups/{id}/members
```

返回 `{"members":[...]}`，按 `position` 排序。Member：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` / `group_id` | string | 稳定标识 / 所属组 |
| `name` | string | 组内显示名 |
| `protocol` | string | `openai_chat` / `openai_responses` / `anthropic` |
| `base_url` | string | HTTP(S) 上游 Base URL |
| `api_key_configured` | bool | 是否已保存密钥；读响应永不返回 `api_key` |
| `native_model` | string | 转发给上游的真实模型名 |
| `headers` | object | 非认证自定义请求头 |
| `defaults` | object | 默认参数，仅根键在客户端 body 中缺失时填入；恒为 `{}` 或对象 |
| `overrides` | object | 覆盖参数，强制覆盖对应根键；在 defaults 之后执行 |
| `strip` | array<string> | 点路径清除列表，在 defaults/overrides 之后最后执行 |
| `enabled` | bool | 是否参与路由 |
| `position` | int | 组内优先级，由数组顺序生成 |
| `created_at` / `updated_at` | time | 时间戳 |

### 整组保存 Member

```http
PUT /admin/groups/{id}/members
Content-Type: application/json
```

```json
{
  "members": [
    {
      "id": "已有-member-uuid",
      "name": "primary",
      "protocol": "openai_chat",
      "base_url": "https://api.example.com",
      "native_model": "gpt-5.2",
      "headers": {"x-tenant":"demo"},
      "defaults": {"temperature":0.6},
      "overrides": {"max_tokens":4096},
      "strip": ["metadata.internal_trace"],
      "enabled": true
    },
    {
      "name": "local-backup",
      "protocol": "openai_chat",
      "base_url": "http://127.0.0.1:9000",
      "api_key": "",
      "native_model": "local-model",
      "headers": {},
      "enabled": true
    }
  ]
}
```

提交数组即最终有序列表，后端在一个事务内完成新增、修改、删除和排序。已有 Member 的 `api_key` 缺省表示保留，显式空串表示清除；新 Member 可空密钥以支持无认证上游。返回 200 + 完整 `{members:[...]}`。

Base URL 去尾部 `/` 后，若已以 `/v1` 结尾则直接追加资源名，否则先补 `/v1`。自定义 headers 不能覆盖 `Authorization`、`x-api-key` 等由 Relay 管理的认证字段。

## Dry-run

```http
POST /admin/groups/{id}/dry-run
```

```json
{"protocol":"openai_chat","tried_ids":["member-uuid"]}
```

返回：

```json
{
  "candidates":[{"id":"member-2","name":"backup","protocol":"openai_chat","native_model":"gpt-5.2","position":1}],
  "excluded":[{"member_id":"member-1","name":"primary","reason":"cooling"}]
}
```

排除原因包括 `disabled`、`protocol_mismatch`、`cooling`、`already_tried`。Dry-run 不访问上游、不写运行态。

## 运行态

### 列出

```http
GET /admin/runtime
```

返回所有 Member，包括尚未产生记录的 Member：

```json
{
  "runtime": [{
    "member_id":"member-1",
    "member_name":"primary",
    "group_id":"group-1",
    "group_name":"fast",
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

`has_record=false` 时健康字段为零值，UI 显示“无记录”而非“故障”。成功请求清失败计数并解除冷却；限流 Retry-After 可立即冷却；可信时间必须晚于当前且不超过 24 小时。

### 重置健康状态

```http
DELETE /admin/runtime/{member_id}
```

返回 204。清除冷却与连续失败，保留全部用量。

## 健康检查

```http
GET /healthz
```

```json
{"ready":true,"process":true,"database":true,"cache":true,"configuration":true,"status":"ok"}
```

PostgreSQL 是唯一权威存储，数据库不可用返回 503。Redis 仅作可降级配置缓存，未配置或不可用时 `cache=false`，但仍返回 200；运行态始终直读 PostgreSQL。该响应不使用管理错误信封。

## 管理错误码

| code | HTTP | retryable | 含义 |
| --- | --- | --- | --- |
| `unauthorized` | 401 | 否 | 管理密钥错误或缺失 |
| `not_found` | 404 | 否 | Group 或 Member 不存在 |
| `invalid_request` | 400 | 否 | 字段或 JSON 校验失败 |
| `conflict` | 409 | 否 | 唯一名称冲突 |
| `internal_error` | 500 | 是 | 内部失败，底层细节和凭据不外泄 |
