# model-surge-relay

独立的 OpenAI / Anthropic 兼容模型网关：用一个公开模型名代表一组上游 Member，按优先级选择同协议端点，直接转发非流式或 SSE 流式请求，并记录冷却、失败与用量。

## 快速开始

> 当前版本使用全新的 Group → Member 数据模型，不兼容旧 dispatch/results、Collection、UserModel 和脚本策略接口，也不自动迁移旧数据。

```bash
export MSR_GATEWAY_KEY='替换为客户端调用密钥'
export MSR_ADMIN_KEY='替换为独立管理密钥'
docker compose up -d --build
```

服务默认绑定宿主机 `127.0.0.1:8081`，仅允许本机访问。需要远程访问时，应放在启用 TLS 的反向代理之后，不要直接把明文管理面暴露到公网。打开 `frontend/` 下的 Flutter Windows 管理端，在「连接设置」中填写 `http://127.0.0.1:8081` 和 `MSR_ADMIN_KEY`，然后创建模型组并添加 Member。

也可以直接运行 Go 服务：

```bash
cd backend
MSR_GATEWAY_KEY='客户端密钥' \
MSR_ADMIN_KEY='管理密钥' \
MSR_DB_PATH='./relay.db' \
go run ./cmd/server
```

## 调用模型

Group 的名称就是公开 `model`。Relay 只把请求交给相同协议的 Member，不做跨协议转换。

| 客户端协议 | Relay 端点 | Member `protocol` |
| --- | --- | --- |
| OpenAI Chat Completions | `POST /v1/chat/completions` | `openai_chat` |
| OpenAI Responses | `POST /v1/responses` | `openai_responses` |
| Anthropic Messages | `POST /v1/messages` | `anthropic` |

所有客户端端点使用 `Authorization: Bearer $MSR_GATEWAY_KEY`。例如：

```bash
curl http://127.0.0.1:8081/v1/chat/completions \
  -H "Authorization: Bearer $MSR_GATEWAY_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"my-group","messages":[{"role":"user","content":"hello"}],"stream":false}'
```

Relay 只改写上游地址、认证头和真实 `model`，其余请求字段保持原样。`stream=true` 时逐块转发原生 SSE，不等待完整响应。

`GET /v1/models` 返回已启用 Group 及其支持的协议。

## 配置模型

- **Group**：公开模型名、备注和启停状态。
- **Member**：名称、协议、Base URL、可选 API Key、真实模型名、自定义 headers、启停和组内顺序。
- **Runtime**：Member 级冷却、连续失败、请求次数、输入/输出/缓存 tokens 和更新时间。

Member 的 Base URL 可以是服务根地址或以 `/v1` 结尾的地址；Relay 自动追加当前协议资源路径。API Key 可空，以支持无认证的内网或本地上游。读取配置时永不返回 API Key 明文。

## 路由与故障切换

Relay 按 Member 的 `position` 顺序选择同协议、已启用且未冷却的目标。同一次请求中，每个 Member 至多尝试一次。

- 传输错误、401、403、408、429 和 5xx：在尚未向客户端提交响应时尝试下一 Member。
- 其他 4xx：作为请求自身错误原样返回，不切换。
- 响应字节一旦提交给客户端：不再切换，避免拼接两个上游响应。
- 连续失败达到阈值后进入冷却；可信 Retry-After 会立即设置冷却截止时间。
- 成功请求清零失败计数并解除该 Member 的冷却。
- Dry-run 只返回候选与排除原因，不访问上游、不写运行态。

## 配置项

| 变量 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `MSR_GATEWAY_KEY` | 是 | — | 客户端协议端点 Bearer 密钥 |
| `MSR_ADMIN_KEY` | 是 | — | `/admin/*` Bearer 密钥，必须与网关密钥不同 |
| `MSR_LISTEN` | 否 | `:8080` | 服务监听地址 |
| `MSR_DB_PATH` | 否 | 程序数据目录下 `relay.db` | SQLite 文件路径 |
| `MSR_SQLITE_JOURNAL` | 否 | `WAL` | SQLite journal mode；Docker bind mount 建议 `DELETE` |
| `MSR_COOLDOWN_THRESHOLD` | 否 | `3` | 启发式冷却的连续失败阈值；不大于零时禁用 |
| `MSR_COOLDOWN_DURATION` | 否 | `1m` | 启发式冷却时长 |
| `MSR_RESPONSE_HEADER_TIMEOUT` | 否 | `60s` | 上游响应头超时；不限制正常流式响应总时长 |

## 管理 UI

`frontend/` 是独立的 Flutter Windows 应用，包含「模型组」「运行态」「连接设置」三页。

```bash
cd frontend
flutter run -d windows
```

组与成员编辑在保存前均为本地草稿；成员排序和增删改通过一次整组请求提交。运行态重置只清冷却和失败计数，保留用量审计数据。

## 健康与安全

`GET /healthz` 免鉴权，分别报告进程、数据库和配置状态；数据库不可用时返回 503。

服务日志不记录客户端请求 body、API Key、Authorization 或自定义认证头。请求日志仅包含 request_id、公开模型名、协议、Member ID、尝试次数、状态和耗时。

完整接口字段与错误语义见 [API 参考](docs/api.md)。

## 测试

```bash
cd backend
go test ./...

cd ../frontend
flutter analyze
flutter test
flutter build windows
```
