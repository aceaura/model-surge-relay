# Relay 日志页对齐 Upstream 单流颗粒度实施规格

> 文档性质：需求分析与实施契约（供实现、代码评审、测试验收三方共用）。
> 目标仓库：`W:\github.com\aceaura\model-surge-relay`，分支 `feat/policy-maturity-hardening`，调研基点 commit `bdc6c9b`。
> 参照仓库（严格只读，禁止修改）：`W:\github.com\aceaura\model-surge-upstream`，调研基点 commit `cfebb962a861233ae14962b776f67024a63d5186`（短哈希 `cfebb96`）。
> 用户拍板原话：「Upstream就没有双tab，只有单Tab，Upstream也能把上下游和服务器的信息都写进去。参照Upstream的颗粒度来做。」

## 一、范围、不可破坏项与标记约定

### 1.1 两条必须同时落地的主线

1. **前端主线**：Relay 日志主页（`frontend/lib/pages/logs_page.dart` 的 `LogsPage`）彻底去掉「请求日志 / 服务日志」双 Tab、页内第二行筛选栏与 10 列 `DataTable`，做成与 Upstream `frontend/lib/pages/logs_page.dart` 颗粒度一致的单一日志流：`PageHeader`（`日志` + `N 个` 计数 + 4 个下拉 + `跟随` + `清空`）+ 单张 `Card` 四列行式列表，数据全部来自内存服务日志环形缓冲。
2. **后端主线**：Relay 后端按 Upstream 颗粒度把下游接入、模型解析、分组/策略与上游选择、发往上游请求体调试视图、上游响应体调试视图（含 SSE 原文）、重试与错误、HTTP 管理面请求、服务器生命周期与设置变更、DB/Redis 异常与恢复、对话（chat）业务、策略拒绝等写入 `svclog.Ring`，由前端单流展示。

### 1.2 不可破坏项（验收红线）

- PG `reqlog` 持久化（`backend/reqlog/writer.go` 的 `Writer.Enqueue`、落库事务、`reqlog` 清理器）继续正常工作，不删表、不停写、不改 `RequestLog` 字段。
- 用量统计（`/admin/usage/*` 及 `usage_page.dart`）继续正常读取 PG 数据。
- 请求详情抽屉 `RequestLogDetailDrawer`（`frontend/lib/pages/request_log_detail.dart`）与 `GET /admin/logs/requests`、`GET /admin/logs/requests/{id}`、`DELETE /admin/logs/requests` 全部继续正常工作，且有真实可达的用户入口。
- 上游参数管线（`proxy.ApplyUpstreamBody`、`protocol.Adapter.RewriteModel`）与重试/选路/亲和/熔断业务语义不得因插桩而改变。
- **品牌色铁律**：只复刻 Upstream 的布局、尺寸、字号、间距、组件结构与交互；颜色一律使用 Relay 自身的 `context.tokens`（蓝紫主色），严禁把 Upstream 的绿色色值写进 Relay 代码。语义色 token 按名字对齐（两边 `theme.dart` 同名 token 已逐一核对，见 2.2 节）。

### 1.3 标记与表格约定

- 标注「现存」的类、函数、字段、接口、路由、文件均已逐行对照源码核实存在，并给出相对仓库根目录的路径与行号。
- 标注「新增」的类、函数、字段、常量、参数、文件、测试用例均为本次实现需新创建的内容，当前仓库中尚不存在。
- 标注「搬迁」表示代码从现有文件原样移动到新文件/新类名，不改变原有业务行为。
- 全文 GFM 表格内联 code 片段中的竖线均转义为 `\|`；正文代码块内保留原始写法。
- 本规格无悬空项、无未拍板的二选一岔路；每个决策点只给唯一实施方案。下文凡提到「自检规则」均用文字描述，不直接写出被禁用的标记字面量。

---

## 二、基线核实：Upstream 颗粒度事实与 Relay 现状差距

### 2.1 Upstream 侧已核实事实（只读核对结果）

| 项目 | Upstream 真实实现（相对 `model-surge-upstream` 的路径） | 对本规格的影响 |
| --- | --- | --- |
| 页面结构 | `frontend/lib/pages/logs_page.dart:257-345`：`Column` → `PageHeader(title: '日志', count: _filtered.length, trailing: [...])` + `Expanded(Padding(EdgeInsets.fromLTRB(24, 0, 24, 20), child: _body(t)))`；无 Tab、无 `DataTable` | Relay `LogsPage` 直接按此结构实现 |
| 页头 trailing 顺序 | 4 个 `StyledDropdown`（`全部来源` / `全部账号` / `全部模型` / `全部级别`，均 `fitContent: true`）与 `跟随`、`清空` 两个 `OutlinedButton`，相邻控件之间都是 `const SizedBox(width: 8)`（共 5 个间隔） | Relay 第 2 个下拉改为 `全部上游`，其余位置、间隔、按钮完全一致 |
| 来源种子 | `logs_page.dart:43-50`：`_sourceSeed = ['proxy', 'resolve', 'chat', 'http', 'server', 'misc']`（6 个） | Relay 在 `proxy`、`resolve` 后插入 `policy`，共 7 个种子（见决策 2） |
| Upstream 实际 source 全集 | 全仓 `ringlog.Push` 调用点核实：`proxy`（`handler.go` 341/348/358/525/580/612/630/693/955/967、`retry.go` 62/80、`main.go` 276/283）、`resolve`（`main.go` 191/194）、`chat`（`chat/chat.go` 398/408）、`http`（`main.go` 303）、`server`（`Push` 空 source 默认值与 std log）、`misc`（`main.go` 214、`quota/kimi.go` 85）、`kiro`（`kiro/response.go` 849、`kiro/transport.go` 320/334/356） | Upstream 本身也有不在 `_sourceSeed` 里的动态来源（`kiro`），靠 `_choices` 从日志并入选项；Relay 无 `kiro`/`quota`/`egress` 包，不照搬 `kiro` |
| 级别选项与胶囊 | `_levelOptions = ['all', 'info', 'warn', 'error']`（无 `debug`）；`_levelLabels` 的 info/warn/error 文案就是小写英文本身；`_row` 里为 `SizedBox(width: _colLevel, child: _levelChip(...))`（52px 紧约束使 `Container` 背景铺满 52px 槽宽） | 级别选项与胶囊配色完全照搬（info 也是中性色 `t.bg`/`t.dim`）；Relay 仅在 52 宽槽内多包一层 `Align(alignment: Alignment.centerLeft)` 让胶囊背景贴合文字左对齐（列宽不变，属 12.7 差异白名单第 4 项）；默认配置下不产生 `DEBUG` 条目 |
| 环形容量与 Entry | `backend/ringlog/ringlog.go:32` `capacity = 2000`；`Entry`（`ringlog.go:34-40`）JSON 为 `seq`（`int64`）、`at`、`level`、`source`、`msg`，**没有 `attrs` 字段** | Upstream 的 `msg` 在 Push 时就是完整正文，前端直接 `SelectableText(e.msg)` 不再拼属性 |
| `Push` 归一化 | `ringlog.go:75-85`：`source == ""` 归 `"server"`，`level == ""` 归 `LevelInfo`（`"info"`）；常量 `LevelInfo="info"`、`LevelWarn="warn"`、`LevelError="error"` | Relay 新增同语义的 `Ring.Push` 并在 `Ring.Append` 单点归一小写 level |
| 拉取与清空接口 | `backend/httpapi/server.go:176-177` 挂 `GET /admin/logs` 与 `DELETE /admin/logs`；`backend/httpapi/logs.go:11-34`：`GET` 返回 `{"entries": Since(since), "next": LastSeq()}`（无 `reset` 字段），`DELETE` 调 `Clear()` 返回 204；`Clear()` 不回退 `nextSeq` | Upstream 游标无 `reset` 概念；Relay 保留自己的 `next`/`reset` 契约并在前端正确处理 `reset` |
| `→` 请求行 | `backend/proxyplane/handler.go:525`：`→ %s %s model=%s account=%s native=%s body=%s`，在模型改写/参数合并后、发上游前推送，level `info`，source `proxy` | Relay 在 `proxy.Attempt.Execute` 内 `Client.Do` 前推等价行，`account=` 换为 `upstream=` |
| `←` 响应行 | `handler.go:684` `io.Copy(out, io.TeeReader(responseBody, capBody))` 在流结束后，于 693 行推一条 `← %d %s model=%s account=%s (%d bytes) body=%s`；`level = status >= 400 ? warn : info`（需核对其上下文 level 变量，同函数 580/630 行另有 `← error model=%s account=%s: %v` warn 行） | Relay 每个 attempt 各产一条自己的 `←` 行（含被重试的上游响应），取舍差异在 6.2 节明确说明 |
| 重试行 | `backend/proxyplane/retry.go:62,80` 推 `↻ retry`（warn，`proxy` source）；OAuth 401 额外在 `handler.go:612` 推 `invalidate access token and retry once` | Relay 无 OAuth 订阅账号令牌轮换逻辑，不做 `invalidate access token` 行；`↻ retry` 在重试退避前推送 |
| 请求体调试视图 | `backend/proxyplane/debuglog.go`：`longTextKeys` 7 个顶层键（`messages`、`input`、`instructions`、`contents`、`system`、`system_instruction`、`prompt`）换 `omittedNote`；`tools` 换 `toolsNote`；其余 `clampStrings` | Relay 原样移植并叠加密钥字段遮蔽（决策 4） |
| 响应体调试视图 | `responseDebugText`：空字节 `"(empty)"`；合法 JSON 压缩序列化并对超长字符串截断；SSE/非 JSON 输出原文头部（**保留原文换行**）；捕获字节数小于总字节数时追加 `" …(%d bytes total)"` | SSE 多行 `data: {...}` 保留真实 `\n`，同一条日志多行展示 |
| 设置变更日志 | `main.go:276` 失败 `ringlog.LevelWarn, "proxy"` 推 `apply settings failed: %v`；`main.go:283` 成功 `ringlog.LevelInfo, "proxy"` 推 `"applied settings: " + state`（`state` 为 `off` 或 `on port=... lan_open=...`，不含密钥） | Relay `settings.Apply` 失败归 `proxy` warn，成功推脱敏状态 `applied settings`（经 slog 进 `proxy` source） |
| HTTP 管理面日志 | `main.go:289-306` `withRequestLog`：只跳过 `/healthz` 与 `/admin/logs`（精确比较 `r.URL.Path`），level 在 `status >= 400` 时 `warn` 否则 `info`，正文 `fmt.Sprintf("%s %s → %d (%s)", r.Method, r.URL.Path, sw.status, time.Since(start).Round(time.Millisecond))` | Relay 用同样模板，额外跳过 `/livez`、`/metrics`，并对 HTTP 错误打 warn |
| 标准库 log 接管 | `main.go:46` 调 `ringlog.CaptureStdLog()`（`ringlog.go:137` 起）接管 std `log` 输出进 ring | Relay 全仓非测试代码**没有任何** `"log"` 标准库导入（已 grep 核实），只有 `log/slog`，不做 std `log` 接管，统一由 `svclog.Tee` 承接 |

### 2.2 品牌色与语义 token 核对（两边 `theme.dart` 对比）

| 语义 token | Relay 浅色值（`frontend/lib/theme.dart`） | Upstream 浅色用途（同名 token） | 结论 |
| --- | --- | --- | --- |
| `t.bg` | `#F5F6F8` | 表头底色、默认级别胶囊底色 | 同名同义，直接写 `t.bg` |
| `t.surface` | `#FFFFFF` | `Card` 卡片表面色（由主题给出） | 同名同义，直接用主题 `Card` |
| `t.ink` | `#171B24` | 正文颜色（`fontSize: 12.5`） | 同名同义，直接写 `t.ink` |
| `t.dim` | `#57606E` | 来源列文字、下拉箭头、默认级别胶囊文字 | 同名同义，直接写 `t.dim` |
| `t.faint` | `#7A8494` | 时间列文字、`count` 后缀「N 个」、空态文案 | 同名同义，直接写 `t.faint` |
| `t.primary` | `#4F5AFB`（蓝紫主色；Upstream 为绿色系 `#16A34A`） | 下拉选中态、主按钮 | 只用 `t.primary`，严禁硬编码 `#16A34A` |
| `t.primaryInk` | `#4338CA`（深色下 `#C7D2FE`；Upstream 为绿色 `#15803D`） | `跟随` 按钮开启态文字/图标色（`foregroundColor`） | 只用 `t.primaryInk`，让跟随开启态呈蓝紫色 |
| `t.primarySoft` | `#E8EAFE` | 下拉选中背景 | 由 Relay `StyledDropdown` 内部使用，无需改 |
| `t.warn` | `#C98A0B` | `warn` 胶囊前景与 `.withValues(alpha: .14)` 背景、warning 确认框色带 | 同名同义，直接写 `t.warn.withValues(alpha: .14)` |
| `t.danger` | `#C03535` | `error` 胶囊前景 | 同名同义，直接写 `t.danger` |
| `t.dangerSoft` | `#FBEAEA` | `error` 胶囊背景 | 同名同义，直接写 `t.dangerSoft` |

补充事实：Relay `theme.dart:10` 已定义 `AppConst.fontMono = 'Cascadia Code'`（现存），代码里一律写 `AppConst.fontMono` 常量，不写死字体名字面量；两边 `withValues(alpha: .14)` 写法均为 Flutter SDK 现存 API。


### 2.3 共用 UI 组件 props 级差异核对

| 组件（文件） | Upstream 现状 | Relay 现状（已核实） | Relay 落地规则 |
| --- | --- | --- | --- |
| `PageHeader`（`ui/page_header.dart`） | `trailing` 为 `required this.trailing`（`List<Widget>`），无 `expandedTrailing` 参数；内部 `Spacer()` + `...trailing` | Relay `ui/page_header.dart:16-27` 多出 `subtitle`、`leading`、`avatar`、`crumb`、`onCrumbTap`、`expandedTrailing`（默认 `false`）；`trailing` 默认 `const []`；`count` 类型 `int?`，内部渲染 `'$count 个'`（`fontSize: 12.5`, `t.faint`，`SizedBox(width: 8)` 间隔）；Upstream `count` 同为 `int?` 同样渲染 `'$count 个'` | 直接复用 Relay 现存 `PageHeader`，不改组件源码；传 `title: '日志'`、`count: _filtered.length`、`trailing: [...]`，**不传 `crumb`**（一级页禁 crumb 铁律），`expandedTrailing` 保持默认 `false`（此分支与 Upstream 渲染等价：padding `fromLTRB(24, 18, 24, 12)`，标题 `fontSize: 16, w600`）。**严禁传 `expandedTrailing: true`**（true 分支走 `Wrap(spacing: 6)`，再叠加 `trailing` 里显式的 8px `SizedBox` 会变成 14px 间距并提前折行）。因 false 分支右侧不会自动插入间距，`trailing` 子项间必须显式放 `SizedBox(width: 8)` |
| `StyledDropdown`（`ui/styled_dropdown.dart`） | 参数：`value`、`options`、`onChanged`、`decoration`、`labelOf`、`showValue`、`dropUp`、`enabled`、`fitContent` | Relay 多 `toolbar`（默认 `false`）、`tooltipOf`、`prefixIcon`、`maxToolbarWidth`；`toolbar: false` 分支与 Upstream 一致：24 高内容、`InputDecorator`、字号 13、`Icons.expand_more_rounded`（size 18，`t.dim`）、`fitContent` 宽度 `min(maxText + 54, 420)` | 调用时不传 `toolbar`/`decoration`/`prefixIcon`，只传 `value`、`options`、`labelOf`、`onChanged`、`fitContent: true`，视觉即与 Upstream 相同 |
| `ConfirmDialog`（`ui/confirm_dialog.dart:9-25`） | 支持 `severity: ConfirmSeverity.warning` | Relay 已有 `ConfirmSeverity { danger, warning }` 枚举与 `severity` 参数（默认 `danger`），warning 色带用 `t.warnSoft` / `t.warnInk` | 直接用 `showDialog<bool>` 包 `ConfirmDialog(..., severity: ConfirmSeverity.warning)`（完整代码见 5.6 节） |
| `confirm()` 与 `showError`（`ui/feedback.dart`） | Upstream `_clear` 未走 `confirm()` helper，直接 `showDialog` | Relay `ui/feedback.dart:121-136` 的 `confirm()` **没有 `severity` 参数**，用它会显示红色 `danger` 色带；`showError(context, e)` 在 `feedback.dart:84` 现存可用 | **禁止**用 `confirm()` 包清空确认框（必须用 `ConfirmSeverity.warning`）；清空失败用 `showError(context, e)` |
| `ErrorPanel`（`ui/feedback.dart:24-34`） | props 为 `error`、`onRetry`、`onOpenSettings` | Relay 同名组件 props 完全一致 | 首载/重载失败直接 `ErrorPanel(error: _error!, onRetry: _reload, onOpenSettings: widget.onOpenSettings)` |
| `SegmentedTabs`（`ui/segmented_tabs.dart`） | 日志页不使用 | Relay `logs_page.dart` 用于主页双 Tab；`request_log_detail.dart`（详情抽屉内部标签）和 `usage_page.dart` 也在使用 | 仅从 `logs_page.dart` 移除，组件文件本身保留（见决策 6） |

### 2.4 任务书预查锚点纠偏表（以实测源码为准）

| 预查描述 | 实测结论（附证据） | 规格采用的真实事实 |
| --- | --- | --- |
| 「`listModels()` 的 m.id、`listAccounts()` 的 a.name」 | Relay 的 `frontend/lib/api_client.dart` **没有** `listModels()` 或 `listAccounts()` 方法（已全文件核实） | 用现存的 `listUpstreams()`（`api_client.dart:124`，返回 `List<Upstream>`，`name` 字段见 `models.dart:1214`）与 `listDownstreams()`（`api_client.dart:199`，返回 `List<Downstream>`，`name` 字段见 `models.dart:1516`） |
| 「`ServiceLogEntry` 字段 `at`/`msg`」 | Relay `models.dart:3542-3577` 现存字段为 `seq`（`int`）、`time`（`DateTime?`）、`level`、`source`、`message`、`attrs`（`Map<String, dynamic>`），JSON tag 为 `time`/`message`/`attrs` | 保留 Relay 现有 JSON 契约与 Dart 字段名，不改成 `at`/`msg`；后端把完整正文写进 `message` |
| 「`_modelRe`/`_accountRe` 为 `(\S+)`」 | Upstream `logs_page.dart` 确实用 `(\S+)`，但 Relay 的 `Upstream.name` 和 `Downstream.name` 允许中文及空格 | 后端统一用 `kvToken` 编码名称（含空白则双引号包裹），前端先匹配带引号形式再回退裸值（见 4.3 节），杜绝含空格名称截断 |
| 「Relay 服务日志目前服务端 `level`/`source` 过滤」 | Relay `adminapi/system.go:148-157` 的 `listServiceLogs` **只解析 `since` 和 `limit`，完全忽略 `level` 和 `source` query**！是旧 `service_log_tab.dart` 自己在切筛选时清空本地列表并重新发请求，造成「服务端过滤」假象 | 后端 handler 不动；新前端切换下拉纯客户端过滤、绝不重新请求（决策 1、决策 2） |
| 「Relay 已有 `RequestLogger` 跳过规则与 `/livez`、`/metrics`」 | `httpapi/request_log.go:12` 只跳 `/healthz` 和 `/admin/logs/service`；`svclog/tee.go:149-154` 的 `skippedPath` 也只跳这两个；`main.go:96-97` 的 `http.Server` 未设 `ErrorLog` | 两处都补齐跳过 `/livez`、`/metrics`（`tee.go` 另跳 `/admin/logs/service`，`RequestLogger` 同时跳 4 个路径）；`RequestLogger` 按状态码分级 |
| 「`Ring` 已有 `Push` 与 `LevelInfo` 常量」 | `svclog/ring.go` 现存只有 `Append`、`Since`、`Clear`、`NewRing`；`svclog` 包内**没有** `LevelInfo`/`LevelWarn`/`LevelError` 常量，`Push` 方法也不存在 | 这些符号在本规格中全部标注为「新增」并在 `svclog` 包实现 |


---

## 三、决策 1（唯一结论）：单一数据源与 API 契约

### 3.1 数据源与 JSON 契约：保留现有接口与字段名，正文唯一由后端写入 `message`

**唯一方案**：前端单流直接消费现有 `GET /admin/logs/service` 与 `DELETE /admin/logs/service`（`adminapi/system.go:21-22` 现存路由，handler 为 `listServiceLogs` 与 `clearServiceLogs`）。不新增 `/admin/logs` 路由、不改响应 JSON 字段名。

- `ServiceLogEntry`（`frontend/lib/models.dart:3542-3577`）与 Go `svclog.Entry`（`backend/svclog/ring.go:11-18`）保持现有字段不变：`seq`、`time`、`level`、`source`、`message`、`attrs`（`omitempty`）。**不改名为 `at`/`msg`**。理由：`system_console_models_test.dart:253`、`system_console_api_client_test.dart:147-152` 以及现有调用方都依赖该契约，保留原名向前兼容且改动最小。
- `ServiceLogBatch`（`models.dart:3579-3604`）保持 `{entries, next, reset}` 不变；Relay 后端 `Since` 的 `reset` 字段必须继续返回并由前端处理（Upstream 没有 `reset` 是因为它没有溢出/清空游标补偿语义，Relay 已有且不能退化成重复追加）。
- `ApiClient` 方法签名（`frontend/lib/api_client.dart`）全部保持不变：
  - `listServiceLogs({int since = 0, int limit = 500, String? level, String? source})`（`api_client.dart:382-399`）：保留 `level`/`source` 可选命名参数以兼容 `system_console_api_client_test.dart:147-152` 中对 `listServiceLogs(since: 3, limit: 200, level: 'ERROR', source: 'gateway')` 参数透传的断言，**新 `LogsPage` 调用时一律不传 `level`/`source`**。
  - `clearServiceLogs()`（`api_client.dart:401`，发 `DELETE /admin/logs/service`）：签名与行为不变。
- **正文格式化责任方：唯一在后端**。写入 ring 的 `Entry.Message`（即前端 `ServiceLogEntry.message`）就是可直接展示的完整正文（含所有 `k=v` 字段与多行 body 文本）。
  - 前端行组件只渲染 `SelectableText(e.message, ...)`，**严禁**在前端拼接 `jsonEncode(e.attrs)`，也**不在前端做 `message + attrs` 二次拼装**（`service_log_tab.dart` 现状的原始 JSON 拼尾做法废弃）。这样多行 SSE 正文不会因为前端在末尾拼 `{"..."}` 而被顶坏结构。
  - `attrs` 字段继续照常写入 JSON（对 slog 通道条目保留结构化键值，便于 API 排障与测试断言；对直推 ring 的业务调试条目 `attrs` 为 `nil`，JSON 里省略 `attrs`）。前端仅不展示 `attrs`，`ServiceLogEntry.fromJson` 的 `_object(json['attrs'])`（`models.dart:173-179` 对 null 返回 `const {}`）已验证兼容空 `attrs`。
- **`model=xxx upstream=yyy` 与多行 body 如何进入 `message`（回答任务书细则）**：
  1. 业务调试事件（`→`、`←`、`← error`、`↻ retry`、`resolve`、`policy` 选择）由发射端用 `fmt.Sprintf` 按固定模板直接生成完整字符串（`model=... upstream=...` 等键值写在模板里，字段顺序固定不靠 map 遍历），调用 `Ring.Push` 直接写入 `message`，`attrs` 为 `nil`。
  2. 普通 slog 事件（`applied settings`、`chat turn failed`、PG/Redis 异常、`reqlog` 队列告警、生命周期 `listening` 等）由 `svclog.Tee` 把收集到的 ring `Attrs`（已剔除 `component` 和内部标记）按 key 字典序拼成 `k=v` 接在 `record.Message` 后面（规则见 3.4 节）。若 slog 本身以 `model`/`upstream`/`request_id` 作 attr key，拼尾后即自然呈现 `model=xxx upstream=yyy request_id=zzz`（排在字母序对应位置）。
  3. `http` 访问日志与 `SlogLogger` 终态行虽然走 slog（以保留 stdout 结构化 JSON 字段），但自己在 `record.Message` 里按固定顺序拼好 `model=`、`upstream=`、`policy=`、`request_id=` 等字段并打上内部 `_svclog_raw` 标记，`Tee` 见到该标记就不再往 `Message` 后拼 `Attrs`。
  4. **多行 body 的物理位置**：`proxy` 的 `←` 行模板末尾是 `body=%s`，`%s` 就是 `responseDebugText` 返回的字符串。当响应是 SSE 时，该字符串内嵌真实的换行符 `\n`（例如 `body=event: content_block_delta\ndata: {"type":"content_block_delta",...}\n\ndata: ...`）。因此 `Entry.Message` 的第 1 行自带 `← 200 text/event-stream model=...` 头部，第 2 行起就是同一条 `Entry.Message` 内的 `data: {...}` 原文；前端四列 `Row(crossAxisAlignment: CrossAxisAlignment.start)` 的第 4 列 `Expanded` 内放不限行数 `SelectableText`，自然呈现「首行左侧有时间/级别/来源，后续行左侧留白、正文在内容列展开」的 Upstream 效果。不会被拆成多条 `seq` 不同的日志。

### 3.2 小写 level 唯一责任方：后端 `svclog` 包（前端零转换）

- **后端是唯一归一化责任方**，存入 ring 的 `Entry.Level` 只能是 `"info"`、`"warn"`、`"error"`、`"debug"` 四个小写值之一。前端 `ServiceLogEntry` 不做 `.toLowerCase()`，小胶囊直接 `Text(e.level)` 显示小写文本，过滤条件直接 `e.level != _level`。
- 新增级别常量（统一放在 **新文件 `backend/svclog/level.go`**，与 9.4 节完整代码一致；`ring.go` 与 `tee.go` 均无需新增 import）：
  - `const ( LevelInfo = "info"; LevelWarn = "warn"; LevelError = "error"; LevelDebug = "debug" )`（注意只导出这 4 个字符串常量；前端级别下拉只暴露前三个加 `all`，见 4.2 节）。
- 新增两个内部归一化函数（均在 `svclog` 包，标注「新增」）：
  - `normalizeSlogLevel(level slog.Level) string`（完整代码见 9.4 节 `level.go`，逐字一致）：按数值区间映射（不依赖 `level.String()` 的字面大小写；`slog.LevelDebug = -4`、`slog.LevelInfo = 0`、`slog.LevelWarn = 4`、`slog.LevelError = 8`）：`level < slog.LevelInfo`（即 `level < 0`，含 `-4`、`-3`、`-100` 等所有低于 Info 的级别）返回 `LevelDebug`；`level < slog.LevelWarn`（经上一分支过滤后即 `0 <= level < 4`）返回 `LevelInfo`；`level < slog.LevelError`（即 `4 <= level < 8`）返回 `LevelWarn`；其余（`level >= 8`，含 `slog.LevelError` 及以上）返回 `LevelError`。
  - `normalizeStringLevel(level string) string`（供 `Append`/`Push` 字符串入口使用）：`strings.ToLower(strings.TrimSpace(level))` 后 switch：`"warn"` 或 `"warning"` → `LevelWarn`；`"error"` → `LevelError`；`"debug"` → `LevelDebug`；其余（含 `""`、`"info"` 及未知值）→ `LevelInfo`。
- **单点强制**：在 `Ring.Append`（`ring.go:39-60`）的锁内设置 `entry.Level = normalizeStringLevel(entry.Level)`；`Tee` 的 `Handle`（`tee.go:41`）构造 `Entry` 时直接写 `Level: normalizeSlogLevel(record.Level)`。两条路径都经过 `Append` 再兜底一次 `normalizeStringLevel`，保证任何调用方（直推 `Push`、直接 `Append`、经 `slog` 的 `Tee`）写入 ring 的 `Level` 全部为小写标准值。stdout JSON（`h.next.Handle`）仍由标准库 `slog.JSONHandler` 输出大写 `"INFO"`/`"WARN"`/`"ERROR"`，不受 ring 小写化影响。

### 3.3 新增 `Ring.Push` 方法与 `EventSink` 接口

- 在 `backend/svclog/ring.go` 新增方法（标注「新增」）：
  ```go
  // Push appends a preformatted debug line with string level and source.
  // It satisfies the EventSink interface used by proxy and gateway.
  func (r *Ring) Push(level, source, msg string) {
      r.Append(Entry{Level: level, Source: source, Message: msg})
  }
  ```
  - `source == ""` 沿用 `Append` 第 47-49 行现存逻辑自动落为 `"server"`。
  - `msg` 原样写入 `Message`（不改写、不拼 `Attrs`），`Attrs` 保持 `nil`。即使 `msg` 包含多行换行也原样保存。
  - `Push` 线程安全：完全复用 `Append` 的 `sync.Mutex` 与 O(1) 环形覆盖（`ring.go:51-58` 写满时移动 `head` 一格，不是 `copy` 平移，比 Upstream 的 O(n) 前移更高效），`cloneAttrs` 在无 attrs 时零开销。

### 3.4 `svclog/tee.go` 改造规则（普通 slog → ring 的格式化与脱敏）

以下行号均对应现存 `backend/svclog/tee.go`：

0. **`tee.go` import 块整体替换为以下 7 项**（现存仅 `context`、`log/slog`、`strings` 3 项；新增 `"fmt"`、`"sort"`、`"strconv"`、`"unicode"` 共 4 项，全部由下方 `formatAttrsMessage`/`formatAttrValue`/`quoteLogString` 使用，`goimports`/`gofmt` 检查零多余零缺失）：

   ```go
   import (
       "context"
       "fmt"
       "log/slog"
       "sort"
       "strconv"
       "strings"
       "unicode"
   )
   ```

1. **内部标记常量（新增）**：`const rawMessageAttrKey = "_svclog_raw"`。约定：只允许在单次 `logger.Info/Warn/Error(msg, ..., "_svclog_raw", true)` 调用中传入，**禁止**通过 `logger.With("_svclog_raw", true)` 预先绑定（因为 `With` 走的 `h.attrs` 不在 `record.Attrs(...)` 回调里，`Handle` 开头的 `hasRaw` 预扫描看不到它，剥离逻辑不会触发，标记键会漏进 stdout JSON；且 `With` 会把该 attr 交给 `h.next`）。原因见下一条。
2. **`Handle` 方法（`tee.go:32-61`）整体替换为以下完整代码**（注意 `slog.Record.Attrs` 是回调方法 `func (r Record) Attrs(f func(Attr) bool)`，不是切片字段；先写 `next` stdout 再写 ring 的原有顺序保持不变）：
   ```go
   func (h *teeHandler) Handle(ctx context.Context, record slog.Record) error {
       outRecord := record
       hasRaw := false
       record.Attrs(func(a slog.Attr) bool {
           if a.Key == rawMessageAttrKey {
               v := a.Value.Resolve()
               if v.Kind() == slog.KindBool && v.Bool() {
                   hasRaw = true
               }
           }
           return true
       })
       if hasRaw {
           clean := slog.NewRecord(record.Time, record.Level, record.Message, record.PC)
           record.Attrs(func(a slog.Attr) bool {
               if a.Key != rawMessageAttrKey {
                   clean.AddAttrs(a)
               }
               return true
           })
           outRecord = clean
       }
       var err error
       if h.next != nil {
           err = h.next.Handle(ctx, outRecord)
       }
       if h.ring == nil {
           return err
       }
       entry := Entry{
           Time: record.Time, Level: normalizeSlogLevel(record.Level), Source: "server", Message: record.Message,
           Attrs: make(map[string]any),
       }
       metadata := &recordMetadata{source: "server"}
       for _, held := range h.attrs {
           applyAttr(entry.Attrs, held.attr, held.groups, metadata)
       }
       record.Attrs(func(attr slog.Attr) bool {
           applyAttr(entry.Attrs, attr, h.groups, metadata)
           return true
       })
       entry.Source = metadata.source
       if metadata.skip {
           return err
       }
       if len(entry.Attrs) == 0 {
           entry.Attrs = nil
       }
       if metadata.raw || len(entry.Attrs) == 0 {
           entry.Message = record.Message
       } else {
           entry.Message = formatAttrsMessage(record.Message, entry.Attrs)
       }
       h.ring.Append(entry)
       return err
   }
   ```
   - `recordMetadata` 结构体（`tee.go:87-90`）新增字段 `raw bool`（标注「新增」）。
   - `h.next` 收到的是已剥离 `_svclog_raw` 的 `outRecord`，因此 **stdout JSON 永远不会出现 `_svclog_raw` 字段**；ring 仍遍历原始 `record` 的 attrs 交给 `applyAttr`（`applyAttr` 遇到 `rawMessageAttrKey` 只置 `metadata.raw = true` 后 return，不入 `Attrs`）。`entry.Time` 为零值时由 `Append` 填 `time.Now().UTC()`（现有逻辑）。
3. **`applyAttr`（`tee.go:92-138`）三处增强（精确定位，不复制嵌套定位代码）**：
   - `rawMessageAttrKey` 分支：在 `if attr.Key == "" { return }`（`tee.go:109-111`）之后、`switch normalizedAttrKey(attr.Key)`（112 行）之前插入独立 `if`：
     ```go
     if attr.Key == rawMessageAttrKey {
         if attr.Value.Kind() == slog.KindBool && attr.Value.Bool() {
             metadata.raw = true
         }
         return
     }
     ```
     注意此处放在 `KindGroup` 递归展开之后，因此即使带 group 也不会误入 `Attrs`，直接 `return` 绝不写 `destination`。
   - 敏感键遮蔽与 `error` 字符串化统一在**走完现有嵌套 `groups` 定位循环之后**的赋值处实现（即替换现存 `tee.go:134` 的 `current[attr.Key] = attr.Value.Any()` 一行，保留 125-133 行 `current := destination; for _, group := range groups { ... }` 原封不动）：
     ```go
     val := attr.Value.Any()
     if isSensitiveAttrKey(attr.Key) {
         val = "***"
     } else if errVal, ok := val.(error); ok {
         if errVal != nil {
             val = errVal.Error()
         } else {
             val = nil
         }
     }
     current[attr.Key] = val
     ```
     随后现存 `if len(groups) > 0 && attr.Key == "duration_ms" { destination[attr.Key] = current[attr.Key] }`（原 135-137 行，把右侧改为已脱敏/字符串化的 `current[attr.Key]` 更稳妥）逻辑保留。这样修复了旧代码把 `error` 接口塞进 `map[string]any` 导致 `json.Marshal` 输出 `{}` 的缺陷，且嵌套 group 下的敏感键同样遮蔽为 `"***"`。
4. **`isSensitiveAttrKey(key string) bool`（新增私有函数，`tee.go`）**：规范化规则与 `reqlog/redact.go:165-170` 的 `normalizedKey` 完全一致（`strings.ToLower(strings.TrimSpace(key))` 后删除 `-` 和 `_`），精确匹配与决策 4 相同的 20 个密钥键名集合（完整 20 键列表见第九节 9.2 表）；**不含**裸 `"key"`（避免误伤 `prompt_cache_key`）。注意 `Tee` 的敏感键遮蔽写在 `entry.Attrs` 的 map 里，因此 ring `Attrs` 与 `formatAttrsMessage` 拼出的正文 `k=v` 中密钥键值都已是 `"***"`；第三轮收尾起发往 `h.next.Handle`（stdout）的属性亦经同源 `sanitizeSlogAttrs` 脱敏（见 §14.1），stdout 敏感键值同样为 `"***"`。
5. **新增 3 个私有函数（`formatAttrsMessage`、`formatAttrValue`、`quoteLogString`）**：完整定稿代码如下（已放入外部临时 Go 模块编译并跑通单测，逐字落地即可）：

   ```go
   func formatAttrsMessage(base string, attrs map[string]any) string {
       topKeys := make(map[string]bool, len(attrs))
       for key := range attrs {
           topKeys[key] = true
       }
       flat := make(map[string]string)
       var walk func(prefix string, values map[string]any)
       walk = func(prefix string, values map[string]any) {
           for key, value := range values {
               full := key
               if prefix != "" {
                   full = prefix + "." + key
               }
               if nested, ok := value.(map[string]any); ok {
                   walk(full, nested)
                   continue
               }
               if prefix != "" && key == "duration_ms" && topKeys["duration_ms"] {
                   continue
               }
               flat[full] = formatAttrValue(value)
           }
       }
       walk("", attrs)
       keys := make([]string, 0, len(flat))
       for key := range flat {
           keys = append(keys, key)
       }
       sort.Strings(keys)
       pairs := make([]string, 0, len(keys))
       for _, key := range keys {
           pairs = append(pairs, key+"="+flat[key])
       }
       if len(pairs) == 0 {
           return base
       }
       joined := strings.Join(pairs, " ")
       if base == "" {
           return joined
       }
       return base + " " + joined
   }

   func formatAttrValue(value any) string {
       switch typed := value.(type) {
       case nil:
           return "-"
       case string:
           return quoteLogString(typed)
       case bool:
           return strconv.FormatBool(typed)
       default:
           return quoteLogString(fmt.Sprint(value))
       }
   }

   func quoteLogString(s string) string {
       s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
       if s == "" {
           return "-"
       }
       if strings.IndexFunc(s, unicode.IsSpace) >= 0 || strings.Contains(s, `"`) {
           return strconv.Quote(s)
       }
       return s
   }
   ```

   行为要点（与上面代码一一对应，测试直接按此断言）：
   - `topKeys` 是 `attrs` **最外层 map 的全部键名**（无论对应值是标量还是嵌套 map）；嵌套去重只针对「裸叶子键名为 `duration_ms`、当前处于嵌套层（`prefix != ""`）、且 `topKeys["duration_ms"]` 为真」这一种情况——精确对应 `applyAttr` 中 `len(groups) > 0 && attr.Key == "duration_ms"` 会额外往顶层 `destination["duration_ms"]` 写一份的复制行为。其余所有嵌套键一律以完整点路径输出（如 `http.path`、`http.status`、`auth.apiKey`），绝不误删。
   - `case string:` 只匹配内建 `string`；命名 string 类型（如 `domain.Protocol("openai_chat")`）落入 `default` 分支经 `fmt.Sprint` 转成字符串后走同一个 `quoteLogString`：空串/换行清洗后为空 → `"-"`；含 Unicode 空白或双引号 → `strconv.Quote`；其余原样输出。`bool` 直接 `strconv.FormatBool`（`true`/`false`）；`nil` 为 `"-"`；整型/浮点/切片/结构体均走 `default` 的 `fmt.Sprint` + `quoteLogString`（例如含空格的切片串 `"[a b]"` 会被双引号包住）。
   - 所有键按**完整键名字典序**（`sort.Strings`，大写字母 ASCII 排在小写前，例如 `"Authorization"` 排在 `"api_key"` 前）排序；`pairs` 为空时返回 `base`；`base` 为空串时只返回 `strings.Join(pairs, " ")`；两者均非空时返回 `base + " " + joined`。
6. **`skippedPath`（`tee.go` 文件末尾）扩展**：把原函数体（先截 `?` query，再 `return path == "/healthz" || path == "/admin/logs/service"`）整体替换为：

   ```go
   func skippedPath(path string) bool {
       if index := strings.IndexByte(path, '?'); index >= 0 {
           path = path[:index]
       }
       switch path {
       case "/healthz", "/livez", "/metrics", "/admin/logs/service":
           return true
       default:
           return false
       }
   }
   ```

   只按精确路径匹配，不用前缀 `HasPrefix`（`/livez/extra`、`/livezxxx` 均不跳过）。另注意现存 `normalizedAttrKey` 会把 `-` 换成 `_` 并截掉最后一个 `.` 之前的前缀，因此传字面 key `"http.path"` 或 `"http_path"` 也会归一成 `"path"` 进入跳过判定（例如 `logger.Info("m", "http.path", "/metrics")` 同样被跳过，这是保留既有规则的预期行为）。

### 3.5 `Since` / `Clear` / `reset` 语义与清空后防复活推演（保留现状不改 `ring.go` 这三处算法）

Relay `Ring.Since(seq, limit)`（`ring.go:64-105`）与 `Clear`（`ring.go:107-113`）算法**原样保留**，前端按以下规则消费（这是与 Upstream `LastSeq` 无 reset 模型的关键差异点，必须按 Relay 语义实现）：

- `Since` 返回 `(entries, next, reset)` 的服务端真值：
  - 缓冲为空且请求 `seq != latest`（例如刚 `Clear()` 后客户端带 `_since = 0` 来拉）：返回 `entries=[]`, `next=latest`（当前最大序号）, `reset=true`（第 72-76 行）。
  - 请求 `seq > latest`（游标比服务端新）或 `seq+1 < oldest`（客户端落后太多，最老条目已被覆盖）：`reset=true`，返回缓冲里可用的全部（最多 `limit` 条），`next` 为最后一条 `seq`（或 `latest`）。
  - 其余正常增量：`reset=false`，返回 `seq` 之后的条目，`next` 为最后一条 `seq`；无新条目时返回 `[]` 且 `next=latest`（注意第 85-86 行 `offset >= count` 分支返回的 `next` 也是 `latest`）。
- 前端处理契约（写进 `LogsPage` 的 `_poll`/`_reload`）：
  - 当 `batch.reset == true` 时：`_entries` 被 **整体替换**为 `batch.entries`（先按 `seq` 去重、升序排序、只保留尾部最多 2000 条），再把 `_since = batch.next`。
  - 当 `batch.reset == false` 时：把 `batch.entries` 按 `seq` 并入本地以 `seq` 为键的 map 去重，按 `seq` 升序排列，若长度超过 2000 则丢弃最前面 `len - 2000` 条，再把 `_since = batch.next`。
- **清空防复活数学验证**：设清空瞬间 `sequence = 500`。用户确认清空 → 服务端 `Clear()` 令 `count=0`、`sequence` 仍为 500 → 前端成功后 `_entries.clear(); _since = 0`。下一次 `_poll` 请求 `since=0`：
  - 若这期间无新日志：`Since(0)` 走空缓冲分支返回 `entries=[]`, `next=500`, `reset=true` → 前端 `_entries` 替换为 `[]`，`_since=500`。界面干净为空，且后续新日志 `seq=501` 从 `since=500` 正常增量拉取。
  - 若这期间产生了 3 条新日志（`seq=501,502,503`）：`Since(0)` 因 `oldest=501`、`seq+1=1 < 501` 返回 `reset=true` 且 `entries=[501,502,503]` → 前端用这 3 条**整体替换**空的 `_entries`，`_since=503`。被清掉的 1..500 旧日志绝不会回到界面。


---

## 四、决策 2（唯一结论）：四个下拉的确切文案、选项与过滤语义

### 4.1 页头控件清单与顺序（严格对齐 Upstream 顺序与数量）

`PageHeader` 的 `trailing` 数组**恰好 11 个元素**（6 个功能控件 + 5 个 `SizedBox(width: 8)` 间隔），顺序严格为：

1. 下拉①：`全部来源`
2. `const SizedBox(width: 8)`
3. 下拉②：`全部上游`（落地 Upstream「全部账号」的位置）
4. `const SizedBox(width: 8)`
5. 下拉③：`全部模型`
6. `const SizedBox(width: 8)`
7. 下拉④：`全部级别`
8. `const SizedBox(width: 8)`
9. `跟随` 按钮（外层 `Tooltip` 包 `OutlinedButton`）
10. `const SizedBox(width: 8)`
11. `清空` 按钮（`OutlinedButton`）

四个下拉统一 `fitContent: true`，不传 `toolbar`、`decoration`、`prefixIcon`、`showValue`。主页面上除此之外**没有任何**其他筛选控件、搜索框、`AutoRefresh` 按钮、`SegmentedTabs` 或「清空 PG 请求日志」按钮。

### 4.2 四个下拉的精确取值、选项与 `labelOf`

| 下拉 | 状态字段（`String` 初值均为 `'all'`） | `value` | `options` 精确表达式 | `labelOf` | 筛选项数量说明 |
| --- | --- | --- | --- | --- | --- |
| ① 全部来源 | `_sourceFilter`（`'all'`） | `_sourceFilter` | `['all', ..._choices(_sourceSeed.toList(), (e) => e.source)]` | `(o) => o == 'all' ? '全部来源' : o` | 空缓冲时种子给 7 个来源 + `全部来源`；运行中出现其他 source 自动按 `_choices` 并入 |
| ② 全部上游 | `_upstreamFilter`（`'all'`） | `_upstreamFilter` | `['all', ..._choices(_knownUpstreams, _upstreamOf)]` | `(o) => o == 'all' ? '全部上游' : o` | `_knownUpstreams` 来自 `listUpstreams()` 的 `name` 列表 |
| ③ 全部模型 | `_modelFilter`（`'all'`） | `_modelFilter` | `['all', ..._choices(_knownModels, _modelOf)]` | `(o) => o == 'all' ? '全部模型' : o` | `_knownModels` 来自 `listDownstreams()` 的 `name` 列表，并集日志中的 `model=` 值 |
| ④ 全部级别 | `_level`（`'all'`） | `_level` | `const ['all', 'info', 'warn', 'error']`（或引用静态常量 `_levelOptions`） | `(o) => _levelLabels[o] ?? o`，其中 `_levelLabels = const {'all': '全部级别', 'info': 'info', 'warn': 'warn', 'error': 'error'}` | **严格 4 项**，不含 `debug` |

各下拉 `onChanged` 统一为纯 `setState`：
- ① `(v) => setState(() => _sourceFilter = v ?? 'all')`
- ② `(v) => setState(() => _upstreamFilter = v ?? 'all')`
- ③ `(v) => setState(() => _modelFilter = v ?? 'all')`
- ④ `(v) => setState(() => _level = v ?? 'all')`

#### 下拉① `_sourceSeed` 定案（7 个值，顺序固定）

```dart
static const _sourceSeed = ['proxy', 'resolve', 'policy', 'chat', 'http', 'server', 'misc'];
```

选择依据与后端发射一致性（每个种子在后端都有真实、非空的发射点，详见决策 3）：

| seed 值 | 后端发射内容 | 后端发射通道（source 如何精确等于该字符串） |
| --- | --- | --- |
| `proxy` | 发往上游 `→`、上游响应 `←`、上游传输/前置错误 `← error`、重试 `↻ retry`、网关请求终态汇总/失败/取消行、上游参数设置应用/失败（`applied settings` / `apply settings failed`）、前置 body/参数拒绝 | `Ring.Push` 直接传 `"proxy"`；slog 通道传 `"component", "proxy"`（`Tee` 把 `component` 映射为 `Source` 且不写入 `Attrs`） |
| `resolve` | 模型解析成功行；公开模型不存在（`Store.Route` 失败）拒绝行 | 成功行走 `Ring.Push(..., "resolve", ...)`；失败行走 `SlogLogger` 的 Branch A 且 `component` = `entry.RejectSource`（值 `"resolve"`） |
| `policy` | 每次真实尝试选定上游行；下游禁用（`disabled`）、下游限速（`rate_limit_exceeded`）、能力不支持无候选（`capability_unsupported`）等命中 `isEarlyRejectCode` 且 `Attempts==0` 的策略拒绝行 | 选择行走 `Ring.Push(..., "policy", ...)`；命中 `isEarlyRejectCode`（仅含 `unauthorized, not_found, invalid_request, capability_unsupported, disabled, rate_limit_exceeded` 6 码）且 `Attempts==0` 的策略拒绝行走 `SlogLogger` Branch A（`level=warn`、`source` 取 `rejectSourceOf(entry)`，其中策略类为 `"policy"`）；未发起尝试即 `no_available_upstream`（503）**不在** `isEarlyRejectCode` 内，即使 `Attempts==0` 也走 Branch B：`level=error`、`source=proxy`、`msg` 为 `gateway request failed ... status=503 error=no_available_upstream attempts=0 ...`（与 §7.3 及 `httpapi_test.go` 的 `"level":"ERROR"` 断言一致） |
| `chat` | 对话页会话模型调用的业务层结果与预网关路由/能力拒绝（`chat turn completed`、`chat turn failed`、`chat route rejected`、`chat capability rejected`） | slog 传 `"component", "chat"`（`chat/service.go`） |
| `http` | 管理面 HTTP 请求行 `METHOD /admin/... → status (dur)` | `httpapi.RequestLogger` slog 传 `"component", "http"` |
| `server` | 服务监听 `listening`、关闭 `shutting down`、致命退出 `server exited`、`http.Server` 内部错误、跨实例设置同步异常与恢复 | slog 不传 `component`（`Tee` 默认 `"server"`）或显式传 `"component", "server"` |
| `misc` | PG 熔断开启与恢复、Redis 限速降级与恢复、`reqlog` 写库队列满/批次失败/关闭超时/保留期清理失败 | slog 传 `"component", "misc"`（`reqlog` 现有 6 处 warn 全部补上该 attr） |

不引入 `kiro`：Relay 后端目录（`adminapi`、`affinitypin`、`chat`、`gateway`、`httpapi`、`proxy`、`reqlog`、`router`、`runtime`、`selection`、`settings`、`store` 等）没有 `kiro` 包，无对应事件。

#### 下拉② 为什么落地为 `全部上游` 而非 `全部账号` 或 `全部下游`（唯一结论及理由）

- Upstream 的 `account` 是「承载模型的上游凭据/渠道实例」，一个模型（`model`）可被解析到不同上游账号。Relay 中对应这一角色的是 **`Upstream`（上游实例，`domain.Upstream`，有 `Name`、`NativeModel`、`BaseURL`）**。
- Relay 的 `Downstream` 是对外暴露给客户端的公开模型端点（`Downstream.Name` 就是客户端请求体 `model` 的值，也是 `GET /v1/models` 返回的模型 `id`），它在语义上对应 Upstream 的 `model` 模型维度，已由下拉③ `全部模型` 覆盖。若再加 `全部下游`，会与 `全部模型` 高度重复并破坏「严格 4 个下拉」。
- 文案定为 **`全部上游`**（不用 `全部账号`）：因为 Relay 领域术语统一叫「上游」（侧栏 Upstream 页、策略成员、管理 API 全部使用 `upstream`/`上游`），用户看到 `全部上游` 能直接对应侧栏「上游」页里配置的实例名称。
- 正文里统一写 **`upstream=<名称>`**（不写 `account=`，也不写纯 UUID `upstream_id=`），与下拉选项值 `Upstream.name` 完全相等，保证选中后精确命中。当个别事件上游名称不可得时写 `upstream=-`，`upstream=-` 不进入下拉选项（提取函数把 `'-'` 视为无值返回 `null`）。

#### 下拉③ `_knownModels` 来源（不臆造 `listModels()` API）

- 已知模型基底：调用现存的 `widget.client.listDownstreams()`（`api_client.dart:199`）取每个 `Downstream.name`（`models.dart:1516`），过滤空串。
- **不把 `Upstream.nativeModel` 混进 `_knownModels` 基底**：正文 `model=` 记录的是**公开模型名**（`route.Downstream.Name`），若把上游私有 native 名放进选项，用户点选后没有任何正文的 `model=` 等于它，会筛出空列表造成困惑。native 模型名仍会出现在 `→`/`←`/`policy` 正文的 `native=` 字段供阅读（Upstream 也是 `model=` 放公开模型、`native=` 放上游模型）。
- 日志中出现的任何曾用过的 `model=` 值（例如刚删除但仍留在内存 ring 里的公开模型名）仍会通过 `_choices` 的日志并集逻辑出现在下拉③中（与 Upstream 完全一致）。

#### 下拉④ 为什么严格 `all/info/warn/error` 而不保留 `debug`（唯一结论）

1. 与 Upstream `_levelOptions`（`logs_page.dart:38`）严格一致。
2. Relay 生产 `main.go:33` 创建的是 `slog.NewJSONHandler(os.Stdout, nil)`，未传 `slog.HandlerOptions{Level: ...}`，默认最低级别为 `slog.LevelInfo`；`svclog/tee.go:28-30` 的 `Enabled` 委托 `h.next.Enabled`，因此 `slog.Debug` 记录在进入 `Handle` 写 ring **之前**就被丢弃。默认运行不会产生 `debug` 级别条目（例如 `settings/service.go:115` 现存的 `slog.Debug("settings sync deferred")` 目前根本不会进 ring，本规格把它改为状态迁移式 `Warn` 后也归入 `warn`）。
3. 本规格新增的所有事件只使用 `info`/`warn`/`error` 三种级别。
4. 兜底说明（不改变实现）：即便未来有人手工调低 `slog` handler level 开启 Debug，`Tee` 也会把它归一为 `level="debug"` 写入 ring，此时在「全部级别」下会正常显示（胶囊颜色走 `_levelChip` 默认分支 `t.bg`/`t.dim`），只是级别下拉没有单独的 `debug` 筛选键。不需要为此在 UI 加第 5 个选项。

### 4.3 名称含空格/引号的编码与提取规则（解决 `(\S+)` 截断缺陷，双方契约一起定死）

Relay 的 `Upstream.name` 与 `Downstream.name` 允许中文与空格（如 `Kimi 官方 01`），若沿用 `model=(\S+)` 只能截到 `Kimi`，会导致「全部上游」选 `Kimi 官方 01` 时筛不出对应日志。为此定死以下**两端共同遵守**的规则：

1. **后端统一编码函数 `kvToken(s string) string`**（新增私有函数，放在 `backend/proxy/debuglog.go` 并在 `gateway`/`httpapi` 需要处各自放同规则小函数或共用导出 helper——为免跨包耦合，在 `backend/svclog` 新增导出函数 `QuoteToken(s string) string` 供 `proxy`/`gateway`/`httpapi` 统一调用；`svclog` 已被这些包传递依赖且不反向依赖它们，零循环风险）：
   - 先用 `strings.TrimSpace` 去掉首尾空白；若结果为空串或 `s == "-"`，返回 `"-"`。
   - 若字符串不含任何空白字符（`strings.IndexFunc(s, unicode.IsSpace) < 0`）且不包含双引号 `"`，原样返回（此时输出 `model=sonnet` 与 Upstream 裸值格式完全一致，无多余引号）。
   - 否则返回 `strconv.Quote(s)`（Go 标准库双引号字符串字面量形式，空格保留在引号内、内部双引号转义为 `\"`、换行转义为 `\n`）。
   - 注意：**仅对通道 P 模板拼接和带 `_svclog_raw` 的 `record.Message` 手工拼接**（如 `model=%s`、`upstream=%s`、`native=%s`、`policy=%s` 的 `%s` 位置与手工拼接的 `request_id=%s`），一律调用 `svclog.QuoteToken(...)`；协议、mode、数字、状态码直接输出，`error`/`reason` 字段输出枚举码（无空白）。
   - **严禁预调 `QuoteToken` 的场景**：**通道 S 的普通 slog 调用**（未带 `_svclog_raw` 标记的 `slog.Info/Warn(...)`）往 attr 里传字符串值时，**直接传原始字符串**（空串也不用管，`Tee` 的 `formatAttrValue` 会把空串输出为 `-`、把含空格或引号的字符串统一 `strconv.Quote`、把裸值原样输出）。若预先调用 `QuoteToken` 把 `"Kimi 官方 01"` 变成 `"\"Kimi 官方 01\""`，`Tee.formatAttrValue` 看到内部有双引号会再 `strconv.Quote` 一次，产生 `model="\"Kimi 官方 01\""` 双层转义，前端解出来的值会带字面引号导致下拉筛不中。
2. **前端提取函数（Dart，在 `logs_page.dart` 内新增私有方法）**：
   - 正则常量（静态 `final`）：
     - `_quotedModelRe = RegExp(r'(?:^|\s)model="((?:[^"\\]|\\.)*)"')`
     - `_bareModelRe = RegExp(r'(?:^|\s)model=([^\s"]+)')`
     - `_quotedUpstreamRe = RegExp(r'(?:^|\s)upstream="((?:[^"\\]|\\.)*)"')`
     - `_bareUpstreamRe = RegExp(r'(?:^|\s)upstream=([^\s"]+)')`
   - 反转义辅助 `_unquoteGroup(String inner)`：Dart 里拼接 `'"$inner"'` 后用 `jsonDecode(...)` 解析成 `String`（`try/catch` 解析失败时原样返回 `inner`）。这与 Go `strconv.Quote` 对普通 ASCII/中文/转义双引号的编码兼容（`strconv.Quote` 对控制字符输出 `\xNN` 的场景仅当名称含不可打印控制字符时出现，正常模型/上游名只有中英文、数字、空格、符号，`jsonDecode` 全部兼容；若用户输入含 `\x` 转义导致 `jsonDecode` 抛错，catch 回退原串亦安全）。
   - `String? _modelOf(ServiceLogEntry e)`：
     - 先 `m = _quotedModelRe.firstMatch(e.message)`：非空则 `v = _unquoteGroup(m.group(1)!)`。
     - 否则 `m = _bareModelRe.firstMatch(e.message)`：非空则 `v = m.group(1)`。
     - 两者都未命中返回 `null`；若 `v` 为空或 `v == '-'` 返回 `null`，否则返回 `v`。**只读 `e.message`，绝不读 `e.attrs`**。
   - `String? _upstreamOf(ServiceLogEntry e)`：与 `_modelOf` 完全对称（把正则换成 `_quotedUpstreamRe`/`_bareUpstreamRe`），返回 `'-'` 视为 `null`。

### 4.4 `_choices` 并集规则与已知列表加载容错

- `_choices(List<String> seed, String? Function(ServiceLogEntry) extract)` 与 Upstream 逻辑一致：
  1. 建 `final set = <String>{};`（Dart 集合字面量的默认实现即插入保序的 `LinkedHashSet`，无需 import `dart:collection`），先加入 `seed` 中所有非空且不等于 `'all'` 的字符串。
  2. 按 `_entries` 当前顺序（已按 `seq` 升序）依次调用 `extract(e)`，结果非 null 就 `add` 进集合。
  3. 返回 `set.toList()`。
  - 效果：已配置的上游/模型即使当前还没产生日志也固定出现在下拉靠前位置；日志里额外出现的历史值排在后面；空缓冲时 `_sourceSeed` 保证 7 个来源立即可选。

- 已知列表字段（在 `_LogsPageState` 新增，与 5.2 节字段表一致）：`List<String> _knownUpstreams = [];`、`List<String> _knownModels = [];`（运行时列表，不用 `const []` 以免误以为不可重新赋新列表引用——此处赋值的是新列表字面量本身，不用 `const` 更清晰统一）。
- 新增方法 `Future<void> _loadFilterChoices()`（对应 Upstream 同名方法）：
  - 两个请求**各自独立 `try/catch`**（修复 Upstream 合并在一个 `try` 里一处失败导致另一个也丢掉的脆弱点，同时不向用户弹错误提示干扰页面）：
    - 调 `widget.client.listUpstreams()` → 提取 `u.name` 非空列表；失败时保留现有 `_knownUpstreams` 不变（首次失败则为 `[]`）。
    - 调 `widget.client.listDownstreams()` → 提取 `d.name` 非空列表；失败时保留现有 `_knownModels` 不变。
  - 并发与容错结构（定死写法，不叠加空列表 `catchError` 以免覆盖已有值）：在 `_loadFilterChoices` 内定义两个局部 `Future<void>` 函数 `loadUpstreams()` 与 `loadDownstreams()`，各自内部用独立的 `try { final list = await widget.client.listUpstreams(); if (mounted) setState(() => _knownUpstreams = ...); } catch (_) {}`（`loadDownstreams` 对称捕获 `listDownstreams()`），失败时 `catch (_) {}` 空块直接保留旧字段不动；外层通过 `await Future.wait([loadUpstreams(), loadDownstreams()])` 并行执行。
  - 调用时机：`initState` 调一次；`didUpdateWidget` 检测到 `!oldWidget.active && widget.active`（重新激活页签）时再调一次。这与 Upstream 行为一致（`active` 变 false 不拉配置，变 true 重拉）。

### 4.5 过滤纯客户端化（严禁切筛选重新拉取或清空列表）

`_filtered` getter 精确实现为（与 Upstream `logs_page.dart:246-254` 结构逐行对应）：

```dart
List<ServiceLogEntry> get _filtered => _entries.where((e) {
      if (_level != 'all' && e.level != _level) return false;
      if (_sourceFilter != 'all' && e.source != _sourceFilter) return false;
      if (_modelFilter != 'all' && _modelOf(e) != _modelFilter) return false;
      if (_upstreamFilter != 'all' && _upstreamOf(e) != _upstreamFilter) {
        return false;
      }
      return true;
    }).toList();
```

语义细则：
- 四个条件为 **AND（交集）**关系，字符串比较为精确相等（`==`），不做子串模糊匹配。
- 条目正文中没有 `model=` 键时 `_modelOf(e)` 返回 `null`：当 `_modelFilter == 'all'` 时正常显示（例如纯 `http` 访问日志、`applied settings` 日志在全部模型下照常展示）；当 `_modelFilter != 'all'` 时这些条目被隐藏。同理 `_upstreamFilter != 'all'` 时隐藏没有 `upstream=` 的条目（与 Upstream 行为一致）。但 `policy` 选择行与 `proxy` 的 `→`/`←` 行**同时带 `model=` 和 `upstream=`**，所以在两个下拉同时选具体值时仍能命中（测试用例会专门覆盖这一点）。
- 切换任何下拉只 `setState` 修改对应的 4 个字段之一：**不调用** `listServiceLogs`、**不清空** `_entries`、**不修改** `_since`、不重置滚动跟随状态。
- `PageHeader.count` 传入 `_filtered.length`（过滤后的条数，不是 `_entries.length`，也不是旧的 `'${_entries.length} / 2000'` 字符串）。首载加载中 `_entries` 为空时 count 显示 `0 个`（与 Upstream 一致）。


---

## 五、前端单流页面精确规格（布局、交互、轮询、跟随、清空）

目标文件：`frontend/lib/pages/logs_page.dart`（整文件重写为单流 `LogsPage`，旧 `_LogsPageState` 双 Tab 代码全部替换）。参照实现：`W:\github.com\aceaura\model-surge-upstream\frontend\lib\pages\logs_page.dart`（严格只读）。

### 5.1 `LogsPage` 类与构造参数（保留 3 个参数，移除 2 个旧参数）

```dart
class LogsPage extends StatefulWidget {
  const LogsPage({
    super.key,
    required this.client,
    this.onOpenSettings,
    this.active = true,
  });

  final ApiClient client;
  final VoidCallback? onOpenSettings;

  /// 当前是否停留在本页：离开页签时停轮询，避免后台空转。
  final bool active;

  @override
  State<LogsPage> createState() => _LogsPageState();
}
```

- **保留参数**：`client`（`ApiClient`，必填）、`onOpenSettings`（`VoidCallback?`，传给 `ErrorPanel`）、`active`（`bool`，默认 `true`，控制周期轮询启停）。注意这三个参数名与类型都和现存 `logs_page.dart:15-35` 完全相同，因此 `main.dart` 调用点几乎不用改（只删掉 `seed: _logSeed` 一行）。
- **移除参数**：`seed`（`ValueNotifier<LogFilter?>?`）和 `initialFilter`（`LogFilter`）从 `LogsPage` **彻底删除**（单流页没有 PG 请求筛选概念；外部跳转改由 `main.dart` 弹窗处理，见决策 5）。全仓 `seed:` 传给 `LogsPage` 的位置只有 `main.dart:269`，一并删除。不需要 `SingleTickerProviderStateMixin`（无 `TabController`）。

### 5.2 状态字段与常量清单（`_LogsPageState`）

| 字段/常量 | 声明（含类型与初值） | 说明 |
| --- | --- | --- |
| `_pollInterval` | `static const _pollInterval = Duration(milliseconds: 1500);` | 与 Upstream 完全一致 |
| `_entryCap` | `static const _entryCap = 2000;` | 与后端 `DefaultCapacity` 一致（`Ring.Since` 对 `limit > capacity` 也会收敛为 2000，`ring.go:67-69`） |
| `_levelOptions` | `static const _levelOptions = ['all', 'info', 'warn', 'error'];` | 与 Upstream 一致 |
| `_levelLabels` | `static const _levelLabels = {'all': '全部级别', 'info': 'info', 'warn': 'warn', 'error': 'error'};` | 与 Upstream 一致 |
| `_sourceSeed` | `static const _sourceSeed = ['proxy', 'resolve', 'policy', 'chat', 'http', 'server', 'misc'];` | 7 个种子（见 4.2 节） |
| `_colTime` / `_colLevel` / `_colSource` / `_colGap` | `64.0` / `52.0` / `68.0` / `12.0`（均 `static const ... = ...0;` 双精度） | 与 Upstream `logs_page.dart:61-64` 完全一致 |
| 列表与滚动 | `final List<ServiceLogEntry> _entries = [];` `final ScrollController _scroll = ScrollController();` | 滚动监听 `_onUserScroll` |
| 游标与定时器 | `Timer? _timer;` `int _since = 0;` `bool _polling = false;` `int _pollGeneration = 0;` | `_polling` 为「新增」防重入标记：上一次 1.5s 轮询未完成时下一次 tick 直接 `return`；`_pollGeneration` 为「新增」代际计数，用于丢弃 `_reload`/`_clear` 前发出的过期在途响应 |
| 4 个筛选值 | `String _level = 'all';` `String _modelFilter = 'all';` `String _upstreamFilter = 'all';` `String _sourceFilter = 'all';` | 全部初值 `'all'` |
| 配置基底 | `List<String> _knownModels = [];` `List<String> _knownUpstreams = [];` | 分别来自 `listDownstreams` / `listUpstreams` |
| 跟随与视图状态 | `bool _follow = true;` `bool _autoPaused = false;` `bool _loading = true;` `Object? _error;` `bool _clearing = false;` | `_clearing` 只在函数内防连点，不改变按钮外观 |

生命周期方法：
- `initState`：`_scroll.addListener(_onUserScroll);` `_loadFilterChoices();` `_reload();`（**注意：即使 `widget.active` 初始为 `false`，`initState` 也照常执行一次 `_reload()` 首载数据**，这与 Upstream 完全一致——`active` 只控制周期 Timer 是否启动，保证切进页面或测试用 `active: false` 时首屏已有数据）。
- `didUpdateWidget(LogsPage oldWidget)`：仅当 `oldWidget.active != widget.active` 时调用 `_syncTimer()`，并在 `widget.active` 为 true 时调用 `_loadFilterChoices()`（与 Upstream `logs_page.dart:122-130` 一致）。当 `widget.active` 从 true 变 false 时 `_syncTimer` 取消 `_timer` 并把 `_timer = null`；变回 true 时 `_syncTimer` 在 `_error == null` 条件下重建 `Timer.periodic`。
- `_syncTimer()`：与 Upstream `logs_page.dart:137-144` 逐行一致：
  ```dart
  if (widget.active && _timer == null && _error == null) {
    _timer = Timer.periodic(_pollInterval, (_) => _poll());
  } else if (!widget.active && _timer != null) {
    _timer?.cancel();
    _timer = null;
  }
  ```
- `dispose`：`_timer?.cancel(); _scroll.removeListener(_onUserScroll); _scroll.dispose(); super.dispose();`。

### 5.3 首载 `_reload` 与增量 `_poll` 精确规则

- `_reload()`（与 5.7 节定稿源码逐行一致）：
  1. `final gen = ++_pollGeneration; setState(() { _loading = true; _error = null; });`（先递增代际计数，使此前在途的 `_poll` 响应全部失效；测试若用 `pump` 一帧观察首载 loading，可见 `CircularProgressIndicator`）。
  2. 调 `final batch = await widget.client.listServiceLogs(since: 0, limit: _entryCap);`（**不传 `level` 和 `source`**）。
  3. 若 `!mounted || gen != _pollGeneration` 直接 return（若等待期间用户完成了一次 `_clear` 或服务端重置后又触发了新一轮重载，丢弃本次过期响应）。否则 `setState`：
     - `_replaceEntries(batch.entries)`（私有 helper：按 `seq` 用 map 去重 → 按 `seq` 升序排序 → 若长度超 2000 只保留尾部 2000 条 → 清空 `_entries` 并 `addAll`）。
     - `_since = batch.next; _loading = false; _error = null;`。
  4. `setState` 后调用 `_followToEnd(); _syncTimer();`。
  5. `catch (e)`：若 `!mounted || gen != _pollGeneration` return（过期失败同样丢弃，绝不覆盖新一次重载或 `_clear` 之后的状态）；否则 `setState(() { _error = e; _loading = false; });`（`_error` 非 null 使 `_syncTimer` 不启动定时器；用户可通过 `ErrorPanel` 的 `onRetry: _reload` 重试，重试成功 `_error` 清空后 `_syncTimer` 自动重启 Timer）。
- `_poll()`：
  1. 首行 `if (_polling || _loading) return; _polling = true;`（首载期间不并发轮询，避免游标回跳），外层 `try { ... } catch (_) { ... } finally { _polling = false; }`。
  2. 先记录 `final gen = _pollGeneration;` 与 `final cursor = _since;`，再调 `final batch = await widget.client.listServiceLogs(since: cursor, limit: _entryCap);`。
  3. 若 `!mounted` 或 `gen != _pollGeneration`（期间执行过 `_reload` 或 `_clear` 成功）直接 return；否则 `setState(() { ... })` 内：
     - `batch.reset` 为 true 时调用 `_replaceEntries(batch.entries)`（整体替换）。
     - `batch.reset` 为 false 时按 `seq` 合并去重（用 `Map<int, ServiceLogEntry>` 收集 `_entries` 与新条目后按 key 升序重建 `_entries`），再裁剪到尾部最多 2000 条。
     - `_since = batch.next;`。
  4. `setState` 后调用 `_followToEnd()`（内部自带 `if (!_follow) return;`，未开启跟随时不会滚动）。
  5. `catch (_) {}`：轮询失败静默吞掉，**不设置 `_error`**、不清空已展示列表、不停 Timer，下一轮（1.5s 后）自动重试（与 Upstream 一致）。

### 5.4 页面骨架、四态 `_body` 与行组件精确规格

`build(BuildContext context)` 返回 `Column(children: [ PageHeader(title: '日志', count: _filtered.length, trailing: [...]), Expanded(child: Padding(padding: const EdgeInsets.fromLTRB(24, 0, 24, 20), child: _body(t))) ])`，其中 `final t = context.tokens;`，不包 `Scaffold`（Relay 外壳已有 Scaffold，与 Upstream 页面一致返回 `Column`）。

关于 `PageHeader` 参数与布局等价性（已逐行核对双方 `ui/page_header.dart`）：
- **不传 `expandedTrailing`**（保持 Relay 默认 `false`）。若误传 `true`，Relay `PageHeader` 会走 `Wrap(spacing: 6, runSpacing: 6)` 分支排 `trailing`，使 `Wrap` 的 6px 间距叠加在清单内 `SizedBox(width: 8)` 上变成 14px 间距并提前折行，破坏 Upstream 的 8px 固定间距。
- 默认 `false` 分支下，Relay `PageHeader` 渲染 `Padding(fromLTRB(24,18,24,12))` → `Row(crossAxisAlignment: center, children: [..., Expanded(Column(... Row([Flexible(Text(title, 16px w600 t.ink)), SizedBox(8), Text('$count 个', 12.5px t.faint)]))...), ...trailing])`；因 `subtitle`/`leading`/`crumb`/`avatar` 全部不传，它与 Upstream 的 `Padding(fromLTRB(24,18,24,12))` → `Row([..., Text(title), SizedBox(8), Text('$count 个'), Spacer(), ...trailing])` 视觉完全等价（标题与 `'$count 个'` 靠左紧凑排列、间距 8px、`trailing` 原样排在 `Row` 末尾右侧，`...trailing` 之间没有任何额外 `Wrap` 间距）。
- `count` 类型为 `int?`，传 `_filtered.length`（`int`），由 `PageHeader` 内部拼成 `'$count 个'`，文案与 Upstream `'$count 个'` 逐字一致。
- 其余辅助方法与顶层/页面级方法（`_choices`、`_modelOf`、`_upstreamOf`、`_unquoteGroup`、正则常量）均按第四节定义写在 `_LogsPageState` 内。

`PageHeader` 的 `trailing` 代码严格照下面清单写（顺序、图标、文案、间距逐字一致；额外补充的固定 `Key` 不影响任何视觉与布局，专供 widget 测试精确定位）：

```dart
trailing: [
  StyledDropdown(
    key: const ValueKey('logs-source-filter'),
    value: _sourceFilter,
    options: ['all', ..._choices(_sourceSeed.toList(), (e) => e.source)],
    labelOf: (o) => o == 'all' ? '全部来源' : o,
    onChanged: (v) => setState(() => _sourceFilter = v ?? 'all'),
    fitContent: true,
  ),
  const SizedBox(width: 8),
  StyledDropdown(
    key: const ValueKey('logs-upstream-filter'),
    value: _upstreamFilter,
    options: ['all', ..._choices(_knownUpstreams, _upstreamOf)],
    labelOf: (o) => o == 'all' ? '全部上游' : o,
    onChanged: (v) => setState(() => _upstreamFilter = v ?? 'all'),
    fitContent: true,
  ),
  const SizedBox(width: 8),
  StyledDropdown(
    key: const ValueKey('logs-model-filter'),
    value: _modelFilter,
    options: ['all', ..._choices(_knownModels, _modelOf)],
    labelOf: (o) => o == 'all' ? '全部模型' : o,
    onChanged: (v) => setState(() => _modelFilter = v ?? 'all'),
    fitContent: true,
  ),
  const SizedBox(width: 8),
  StyledDropdown(
    key: const ValueKey('logs-level-filter'),
    value: _level,
    options: _levelOptions,
    labelOf: (o) => _levelLabels[o] ?? o,
    onChanged: (v) => setState(() => _level = v ?? 'all'),
    fitContent: true,
  ),
  const SizedBox(width: 8),
  Tooltip(
    message: _follow ? '自动跟随：开（点击释放）' : '自动跟随：关（点击激活）',
    child: OutlinedButton(
      key: const Key('logs-follow-button'),
      style: OutlinedButton.styleFrom(
        foregroundColor: _follow ? t.primaryInk : null,
      ),
      onPressed: () {
        setState(() {
          _follow = !_follow;
          _autoPaused = false; // 手动开关优先，不被自动恢复覆盖
        });
        if (_follow) _followToEnd();
      },
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(
            _follow
                ? Icons.vertical_align_bottom_rounded
                : Icons.pause_circle_outline_rounded,
            size: 15,
          ),
          const SizedBox(width: 6),
          const Text('跟随'),
        ],
      ),
    ),
  ),
  const SizedBox(width: 8),
  OutlinedButton(
    key: const Key('logs-clear-button'),
    onPressed: _clear,
    child: const Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        Icon(Icons.delete_sweep_outlined, size: 15),
        SizedBox(width: 6),
        Text('清空'),
      ],
    ),
  ),
],
```

`_body(AppTokens t)` 四态分支（严格按以下优先级）：

| 条件（从上到下判断） | 渲染 widget | 规格说明 |
| --- | --- | --- |
| `_loading` 为 true | `const Center(child: CircularProgressIndicator())` | 首载（或手动重载）显示居中 spinner |
| `_error != null` | `ErrorPanel(error: _error!, onRetry: _reload, onOpenSettings: widget.onOpenSettings)` | 失败面板带重试；轮询中的瞬时失败不会触发此分支 |
| `_filtered.isEmpty` | `Center(child: Text(_entries.isEmpty ? '暂无日志条目，服务产生事件后会自动出现' : '当前筛选条件下暂无日志', style: TextStyle(fontSize: 13, color: t.faint)))` | 两个空态文案一字不差；区分「缓冲本身为空」与「筛选后为空」 |
| 其余 | `Card(clipBehavior: Clip.antiAlias, child: Column(children: [_columnHead(t), const Divider(height: 1), Expanded(child: ListView.separated(key: const Key('service-log-list'), controller: _scroll, padding: const EdgeInsets.symmetric(vertical: 6), itemCount: rows.length, separatorBuilder: (_, _) => const Divider(height: 1, indent: 16, endIndent: 16), itemBuilder: (_, i) => _row(t, rows[i])))])` | 单张 `Card` 承载四列行式列表；`rows` 为 `_filtered`；`ListView.separated` 上的 `key: const Key('service-log-list')` 仅作测试定位标识（沿用旧列表 key 名），视觉属性与 Upstream 完全一致；`Card` 圆角/描边/背景全部走 Relay 主题，不写死绿色 |

`_columnHead(AppTokens t)`（与 Upstream `logs_page.dart:389-407` 一致）：
- `const head = TextStyle(fontSize: 11, fontWeight: FontWeight.w600);`（不设 color，继承默认文字色）。
- 外层 `Container(padding: const EdgeInsets.fromLTRB(16, 8, 16, 8), color: t.bg, child: Row(children: [...]))`。
- 子项依次为：`SizedBox(width: _colTime, child: Text('时间', style: head))`、`SizedBox(width: _colGap)`、`SizedBox(width: _colLevel, child: Text('级别', style: head))`、`SizedBox(width: _colGap)`、`SizedBox(width: _colSource, child: Text('来源', style: head))`、`SizedBox(width: _colGap)`、`Text('内容', style: head)`。

`_row(AppTokens t, ServiceLogEntry e)`（与 Upstream `logs_page.dart:409-454` 对应，颜色与字体 token 用 Relay 同名值）：

| 部位 | 精确实现 |
| --- | --- |
| 外层 Padding | `const EdgeInsets.fromLTRB(16, 5, 16, 5)` |
| Row 对齐 | `crossAxisAlignment: CrossAxisAlignment.start` |
| 时间计算 | `e.time` 为 null 时字符串 `time = '--:--:--'`；非 null 时 `final at = e.time!.toLocal();`，格式为 `HH:mm:ss`（`hour`/`minute`/`second` 各 `toString().padLeft(2, '0')` 以 `:` 连接，**无毫秒、无日期**） |
| 第 1 列 时间 | `SizedBox(width: _colTime, child: Text(time, style: TextStyle(fontSize: 11.5, color: t.faint, fontFamily: AppConst.fontMono)))` |
| 间隔 | `const SizedBox(width: _colGap)`（12px） |
| 第 2 列 级别槽 | `SizedBox(width: _colLevel, child: Align(alignment: Alignment.centerLeft, child: _levelChip(t, e.level)))`（**`Align` 必须加**，原因见下） |
| 间隔 | `const SizedBox(width: _colGap)`（12px） |
| 第 3 列 来源 | `SizedBox(width: _colSource, child: Text(e.source, overflow: TextOverflow.ellipsis, style: TextStyle(fontSize: 11.5, color: t.dim, fontFamily: AppConst.fontMono)))` |
| 间隔 | `const SizedBox(width: _colGap)`（12px） |
| 第 4 列 内容 | `Expanded(child: SelectableText(e.message, style: TextStyle(fontSize: 12.5, color: t.ink, height: 1.45)))`（不传 `maxLines`，默认 null 不限行；`softWrap` 默认 true） |

**关于 `Align` 的必要性（防踩坑说明）**：`SizedBox(width: 52)` 会向下传递紧约束宽度 52。若像 Upstream 源码那样直接 `SizedBox(width: 52, child: Container(padding: ..., decoration: ..., child: Text(...)))`，Flutter 的 `RenderPadding` 会把背景容器撑满 52px。外层套 `Align(alignment: Alignment.centerLeft, ...)` 后，`Align` 占满 52px 槽位但给子级**松约束**（`0 <= width <= 52`），使 `Container` 背景按文字宽度自适应收缩并左对齐，真正实现「小胶囊左对齐、不是占满 52px 的大色块」的目标视觉。

`_levelChip(AppTokens t, String level)`（直接对齐 Upstream `logs_page.dart:456-478`，颜色全用 Relay 同名 token）：

```dart
Widget _levelChip(AppTokens t, String level) {
  final (bg, fg) = switch (level) {
    'warn' => (t.warn.withValues(alpha: .14), t.warn),
    'error' => (t.dangerSoft, t.danger),
    _ => (t.bg, t.dim),
  };
  return Container(
    padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
    decoration: BoxDecoration(
      color: bg,
      borderRadius: BorderRadius.circular(6),
    ),
    child: Text(
      level,
      style: TextStyle(
        fontSize: 10.5,
        fontWeight: FontWeight.w600,
        color: fg,
        fontFamily: AppConst.fontMono,
      ),
    ),
  );
}
```

### 5.5 跟随、自动暂停与手动优先逻辑

以下方法与 Upstream `logs_page.dart:203-218` 保持一致，无改动：

- `_followToEnd()`：
  ```dart
  if (!_follow) return;
  WidgetsBinding.instance.addPostFrameCallback((_) {
    if (!mounted || !_scroll.hasClients) return;
    _scroll.jumpTo(_scroll.position.maxScrollExtent);
  });
  ```
- `_onUserScroll()`：
  ```dart
  if (!_scroll.hasClients) return;
  final p = _scroll.position;
  final atEnd = p.pixels >= p.maxScrollExtent - 40;
  if (_follow && !atEnd) {
    setState(() {
      _follow = false;
      _autoPaused = true;
    });
  } else if (!_follow && _autoPaused && atEnd) {
    setState(() {
      _follow = true;
      _autoPaused = false;
    });
  }
  ```
- 行为矩阵（验收测试必须逐项覆盖）：

| 场景 | 预期结果 |
| --- | --- |
| 初始进入页面 | `_follow = true`，`_autoPaused = false`，按钮呈开启色（`foregroundColor: t.primaryInk`），图标 `vertical_align_bottom_rounded`，Tooltip `'自动跟随：开（点击释放）'`，列表定位在底部 |
| 开启跟随时用户向上滚动，距底超过 40px | `_follow` 变 false、`_autoPaused` 变 true；按钮图标变 `pause_circle_outline_rounded`、前景色恢复默认；后续 `_poll` 拉到新条目也**不会**把视图拽回底部 |
| 自动暂停后用户手动滚回距底 ≤ 40px 处 | `_follow` 自动恢复 true、`_autoPaused` 变 false（阈值 40px 吸收行高取整误差） |
| 用户手动点击 `跟随` 按钮关闭跟随 | `_follow = false`、`_autoPaused` 被强制设为 false；此后即使用户滚回底部，也**不会**自动恢复跟随（尊重显式关闭意图） |
| 手动关闭后再次点击 `跟随` 按钮开启 | `_follow = true`、`_autoPaused = false`，立即调用 `_followToEnd()` 跳到底部 |
| 手动关闭跟随后，列表被 `_clear` 清空或筛选至很短 | 不自动改 `_follow` 状态（与 Upstream 一致） |

### 5.6 清空日志（确认框 + 服务端清空 + 本地清空 + 无 toast）

新增 `_clearing` 防重入布尔字段（初值 `false`），`_clear()` 方法完整逻辑：

```dart
Future<void> _clear() async {
  if (_clearing) return;
  final ok = await showDialog<bool>(
    context: context,
    builder: (ctx) => const ConfirmDialog(
      title: '清空日志',
      message: '将清空服务端缓冲中本次运行的日志，界面上已展示的内容一并消失。',
      confirmLabel: '清空',
      severity: ConfirmSeverity.warning,
    ),
  );
  if (ok != true) return;
  if (!mounted) return;
  setState(() => _clearing = true);
  try {
    await widget.client.clearServiceLogs();
    if (!mounted) return;
    setState(() {
      _pollGeneration++;
      _entries.clear();
      _since = 0;
    });
  } catch (e) {
    if (mounted) showError(context, e);
  } finally {
    if (mounted) setState(() => _clearing = false);
  }
}
```

细则：
- **确认弹窗必须用 `severity: ConfirmSeverity.warning`**（黄色系色带 `t.warnSoft`/`t.warnInk`），**不要用** `ui/feedback.dart` 的 `confirm()` helper（它没有 `severity` 参数，会渲染成红色危险样式）。文案 `title: '清空日志'`、`message: '将清空服务端缓冲中本次运行的日志，界面上已展示的内容一并消失。'`、`confirmLabel: '清空'`、取消按钮 `cancelLabel` 用默认值 `'取消'`。标题、正文、按钮文案与 Upstream 逐字一致。
- **取消时**：`ok` 为 null 或 false，`if (ok != true) return;` 直接返回——**不发起** `DELETE /admin/logs/service` 请求、不清空本地 `_entries`、不修改 `_since`。
- **确认成功**：调用 `widget.client.clearServiceLogs()`（底层发 `DELETE /admin/logs/service`，后端返回 204），成功后清空本地 `_entries` 并置 `_since = 0`，**不弹 `showInfo` / `SnackBar` 提示**（与 Upstream `logs_page.dart:232-244` 一致），按钮图标与文字在清空中保持不变（通过函数开头的 `_clearing` guard 防连点）。
- **确认失败**（如网络错误）：本地 `_entries` 原样保留不清空，调 `showError(context, e)` 弹出错误提示，`_clearing` 在 `finally` 中复位，用户可再次点击。
- **清空期间轮询并发说明**：本规格已内置 `_pollGeneration` 代际守卫（上方代码片段已含 `_pollGeneration++`）。`_reload` 开始与 `_clear` 确认成功时各递增一次 `_pollGeneration`；`_poll` 发出请求前捕获当前代际 `gen`，响应返回时若 `gen != _pollGeneration` 则直接丢弃，不写 `_entries` 也不改 `_since`（`_polling` 由 `finally` 复位）。这样彻底杜绝 `_clear` 清空后又被在途旧响应把已删日志写回列表，同时由于 `_since` 被重置为 `0`，下一轮 `_poll` 会按服务端 `reset=true` 拿到清空后的全新增量。

### 5.7 完整定稿代码（与仓库外沙盒实测逐字一致）

以下为 `frontend/lib/pages/logs_page.dart` 整文件重写后的完整定稿（已 `dart format` 格式化，在仓库外完整前端副本中与第十一节测试一起实测：`flutter analyze` 0 issues、全量 `flutter test` 325 个用例全过）。实现时可按第五节的结构拆解理解，落地时直接用本节全文替换原文件，保证 import、辅助函数签名、行号无关的控件 `Key` 与状态字段完全一致。

```dart
import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/confirm_dialog.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/styled_dropdown.dart';

class LogsPage extends StatefulWidget {
  const LogsPage({
    super.key,
    required this.client,
    this.onOpenSettings,
    this.active = true,
  });

  final ApiClient client;
  final VoidCallback? onOpenSettings;

  /// 当前是否停留在本页：离开页签时停轮询，避免后台空转。
  final bool active;

  @override
  State<LogsPage> createState() => _LogsPageState();
}

class _LogsPageState extends State<LogsPage> {
  static const _pollInterval = Duration(milliseconds: 1500);
  static const _entryCap = 2000;
  static const _levelOptions = ['all', 'info', 'warn', 'error'];
  static const _levelLabels = {
    'all': '全部级别',
    'info': 'info',
    'warn': 'warn',
    'error': 'error',
  };
  static const _sourceSeed = [
    'proxy',
    'resolve',
    'policy',
    'chat',
    'http',
    'server',
    'misc',
  ];
  static const double _colTime = 64.0;
  static const double _colLevel = 52.0;
  static const double _colSource = 68.0;
  static const double _colGap = 12.0;

  static final _quotedModelRe = RegExp(r'(?:^|\s)model="((?:[^"\\]|\\.)*)"');
  static final _bareModelRe = RegExp(r'(?:^|\s)model=([^\s"]+)');
  static final _quotedUpstreamRe = RegExp(
    r'(?:^|\s)upstream="((?:[^"\\]|\\.)*)"',
  );
  static final _bareUpstreamRe = RegExp(r'(?:^|\s)upstream=([^\s"]+)');

  final List<ServiceLogEntry> _entries = [];
  final ScrollController _scroll = ScrollController();
  Timer? _timer;
  int _since = 0;
  bool _polling = false;
  int _pollGeneration = 0;

  String _level = 'all';
  String _modelFilter = 'all';
  String _upstreamFilter = 'all';
  String _sourceFilter = 'all';

  List<String> _knownModels = [];
  List<String> _knownUpstreams = [];

  bool _follow = true;
  bool _autoPaused = false;
  bool _loading = true;
  Object? _error;
  bool _clearing = false;

  @override
  void initState() {
    super.initState();
    _scroll.addListener(_onUserScroll);
    _loadFilterChoices();
    _reload();
  }

  @override
  void didUpdateWidget(LogsPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.active != widget.active) {
      _syncTimer();
      if (widget.active) _loadFilterChoices();
    }
  }

  @override
  void dispose() {
    _timer?.cancel();
    _scroll.removeListener(_onUserScroll);
    _scroll.dispose();
    super.dispose();
  }

  void _syncTimer() {
    if (widget.active && _timer == null && _error == null) {
      _timer = Timer.periodic(_pollInterval, (_) => _poll());
    } else if (!widget.active && _timer != null) {
      _timer?.cancel();
      _timer = null;
    }
  }

  Future<void> _reload() async {
    final gen = ++_pollGeneration;
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final batch = await widget.client.listServiceLogs(
        since: 0,
        limit: _entryCap,
      );
      if (!mounted || gen != _pollGeneration) return;
      setState(() {
        _replaceEntries(batch.entries);
        _since = batch.next;
        _loading = false;
        _error = null;
      });
      _followToEnd();
      _syncTimer();
    } catch (e) {
      if (!mounted || gen != _pollGeneration) return;
      setState(() {
        _error = e;
        _loading = false;
      });
    }
  }

  Future<void> _poll() async {
    if (_polling || _loading) return;
    _polling = true;
    try {
      final gen = _pollGeneration;
      final cursor = _since;
      final batch = await widget.client.listServiceLogs(
        since: cursor,
        limit: _entryCap,
      );
      if (!mounted || gen != _pollGeneration) return;
      setState(() {
        if (batch.reset) {
          _replaceEntries(batch.entries);
        } else {
          final merged = <int, ServiceLogEntry>{
            for (final e in _entries) e.seq: e,
          };
          for (final e in batch.entries) {
            merged[e.seq] = e;
          }
          final keys = merged.keys.toList()..sort();
          final start = keys.length > _entryCap ? keys.length - _entryCap : 0;
          _entries
            ..clear()
            ..addAll([for (final k in keys.sublist(start)) merged[k]!]);
        }
        _since = batch.next;
      });
      _followToEnd();
    } catch (_) {
      // 轮询失败静默保留现有列表，下一轮自动重试。
    } finally {
      _polling = false;
    }
  }

  void _replaceEntries(List<ServiceLogEntry> items) {
    final map = <int, ServiceLogEntry>{for (final e in items) e.seq: e};
    final keys = map.keys.toList()..sort();
    final start = keys.length > _entryCap ? keys.length - _entryCap : 0;
    _entries
      ..clear()
      ..addAll([for (final k in keys.sublist(start)) map[k]!]);
  }

  Future<void> _loadFilterChoices() async {
    Future<void> loadUpstreams() async {
      try {
        final list = await widget.client.listUpstreams();
        if (!mounted) return;
        setState(() {
          _knownUpstreams = [
            for (final u in list)
              if (u.name.isNotEmpty) u.name,
          ];
        });
      } catch (_) {}
    }

    Future<void> loadDownstreams() async {
      try {
        final list = await widget.client.listDownstreams();
        if (!mounted) return;
        setState(() {
          _knownModels = [
            for (final d in list)
              if (d.name.isNotEmpty) d.name,
          ];
        });
      } catch (_) {}
    }

    await Future.wait([loadUpstreams(), loadDownstreams()]);
  }

  List<String> _choices(
    List<String> seed,
    String? Function(ServiceLogEntry) extract,
  ) {
    final set = <String>{};
    for (final s in seed) {
      if (s.isNotEmpty && s != 'all') set.add(s);
    }
    for (final e in _entries) {
      final v = extract(e);
      if (v != null && v.isNotEmpty) set.add(v);
    }
    return set.toList();
  }

  String _unquoteGroup(String inner) {
    try {
      final decoded = jsonDecode('"$inner"');
      return decoded is String ? decoded : inner;
    } catch (_) {
      return inner;
    }
  }

  String? _modelOf(ServiceLogEntry e) {
    String? v;
    final m = _quotedModelRe.firstMatch(e.message);
    if (m != null) {
      v = _unquoteGroup(m.group(1)!);
    } else {
      final b = _bareModelRe.firstMatch(e.message);
      if (b != null) v = b.group(1);
    }
    if (v == null || v.isEmpty || v == '-') return null;
    return v;
  }

  String? _upstreamOf(ServiceLogEntry e) {
    String? v;
    final m = _quotedUpstreamRe.firstMatch(e.message);
    if (m != null) {
      v = _unquoteGroup(m.group(1)!);
    } else {
      final b = _bareUpstreamRe.firstMatch(e.message);
      if (b != null) v = b.group(1);
    }
    if (v == null || v.isEmpty || v == '-') return null;
    return v;
  }

  List<ServiceLogEntry> get _filtered => _entries.where((e) {
    if (_level != 'all' && e.level != _level) return false;
    if (_sourceFilter != 'all' && e.source != _sourceFilter) return false;
    if (_modelFilter != 'all' && _modelOf(e) != _modelFilter) return false;
    if (_upstreamFilter != 'all' && _upstreamOf(e) != _upstreamFilter) {
      return false;
    }
    return true;
  }).toList();

  void _followToEnd() {
    if (!_follow) return;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted || !_scroll.hasClients) return;
      _scroll.jumpTo(_scroll.position.maxScrollExtent);
    });
  }

  void _onUserScroll() {
    if (!_scroll.hasClients) return;
    final p = _scroll.position;
    final atEnd = p.pixels >= p.maxScrollExtent - 40;
    if (_follow && !atEnd) {
      setState(() {
        _follow = false;
        _autoPaused = true;
      });
    } else if (!_follow && _autoPaused && atEnd) {
      setState(() {
        _follow = true;
        _autoPaused = false;
      });
    }
  }

  Future<void> _clear() async {
    if (_clearing) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => const ConfirmDialog(
        title: '清空日志',
        message: '将清空服务端缓冲中本次运行的日志，界面上已展示的内容一并消失。',
        confirmLabel: '清空',
        severity: ConfirmSeverity.warning,
      ),
    );
    if (ok != true) return;
    if (!mounted) return;
    setState(() => _clearing = true);
    try {
      await widget.client.clearServiceLogs();
      if (!mounted) return;
      setState(() {
        _pollGeneration++;
        _entries.clear();
        _since = 0;
      });
    } catch (e) {
      if (mounted) showError(context, e);
    } finally {
      if (mounted) setState(() => _clearing = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Column(
      children: [
        PageHeader(
          title: '日志',
          count: _filtered.length,
          trailing: [
            StyledDropdown(
              key: const ValueKey('logs-source-filter'),
              value: _sourceFilter,
              options: [
                'all',
                ..._choices(_sourceSeed.toList(), (e) => e.source),
              ],
              labelOf: (o) => o == 'all' ? '全部来源' : o,
              onChanged: (v) => setState(() => _sourceFilter = v ?? 'all'),
              fitContent: true,
            ),
            const SizedBox(width: 8),
            StyledDropdown(
              key: const ValueKey('logs-upstream-filter'),
              value: _upstreamFilter,
              options: ['all', ..._choices(_knownUpstreams, _upstreamOf)],
              labelOf: (o) => o == 'all' ? '全部上游' : o,
              onChanged: (v) => setState(() => _upstreamFilter = v ?? 'all'),
              fitContent: true,
            ),
            const SizedBox(width: 8),
            StyledDropdown(
              key: const ValueKey('logs-model-filter'),
              value: _modelFilter,
              options: ['all', ..._choices(_knownModels, _modelOf)],
              labelOf: (o) => o == 'all' ? '全部模型' : o,
              onChanged: (v) => setState(() => _modelFilter = v ?? 'all'),
              fitContent: true,
            ),
            const SizedBox(width: 8),
            StyledDropdown(
              key: const ValueKey('logs-level-filter'),
              value: _level,
              options: _levelOptions,
              labelOf: (o) => _levelLabels[o] ?? o,
              onChanged: (v) => setState(() => _level = v ?? 'all'),
              fitContent: true,
            ),
            const SizedBox(width: 8),
            Tooltip(
              message: _follow ? '自动跟随：开（点击释放）' : '自动跟随：关（点击激活）',
              child: OutlinedButton(
                key: const Key('logs-follow-button'),
                style: OutlinedButton.styleFrom(
                  foregroundColor: _follow ? t.primaryInk : null,
                ),
                onPressed: () {
                  setState(() {
                    _follow = !_follow;
                    _autoPaused = false;
                  });
                  if (_follow) _followToEnd();
                },
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Icon(
                      _follow
                          ? Icons.vertical_align_bottom_rounded
                          : Icons.pause_circle_outline_rounded,
                      size: 15,
                    ),
                    const SizedBox(width: 6),
                    const Text('跟随'),
                  ],
                ),
              ),
            ),
            const SizedBox(width: 8),
            OutlinedButton(
              key: const Key('logs-clear-button'),
              onPressed: _clear,
              child: const Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Icon(Icons.delete_sweep_outlined, size: 15),
                  SizedBox(width: 6),
                  Text('清空'),
                ],
              ),
            ),
          ],
        ),
        Expanded(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(24, 0, 24, 20),
            child: _body(t),
          ),
        ),
      ],
    );
  }

  Widget _body(AppTokens t) {
    if (_loading) {
      return const Center(child: CircularProgressIndicator());
    }
    if (_error != null) {
      return ErrorPanel(
        error: _error!,
        onRetry: _reload,
        onOpenSettings: widget.onOpenSettings,
      );
    }
    final rows = _filtered;
    if (rows.isEmpty) {
      return Center(
        child: Text(
          _entries.isEmpty ? '暂无日志条目，服务产生事件后会自动出现' : '当前筛选条件下暂无日志',
          style: TextStyle(fontSize: 13, color: t.faint),
        ),
      );
    }
    return Card(
      clipBehavior: Clip.antiAlias,
      child: Column(
        children: [
          _columnHead(t),
          const Divider(height: 1),
          Expanded(
            child: ListView.separated(
              key: const Key('service-log-list'),
              controller: _scroll,
              padding: const EdgeInsets.symmetric(vertical: 6),
              itemCount: rows.length,
              separatorBuilder: (_, _) =>
                  const Divider(height: 1, indent: 16, endIndent: 16),
              itemBuilder: (_, i) => _row(t, rows[i]),
            ),
          ),
        ],
      ),
    );
  }

  Widget _columnHead(AppTokens t) {
    const head = TextStyle(fontSize: 11, fontWeight: FontWeight.w600);
    return Container(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 8),
      color: t.bg,
      child: const Row(
        children: [
          SizedBox(
            width: _colTime,
            child: Text('时间', style: head),
          ),
          SizedBox(width: _colGap),
          SizedBox(
            width: _colLevel,
            child: Text('级别', style: head),
          ),
          SizedBox(width: _colGap),
          SizedBox(
            width: _colSource,
            child: Text('来源', style: head),
          ),
          SizedBox(width: _colGap),
          Text('内容', style: head),
        ],
      ),
    );
  }

  Widget _row(AppTokens t, ServiceLogEntry e) {
    final time = e.time == null ? '--:--:--' : _formatTime(e.time!.toLocal());
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 5, 16, 5),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            width: _colTime,
            child: Text(
              time,
              style: TextStyle(
                fontSize: 11.5,
                color: t.faint,
                fontFamily: AppConst.fontMono,
              ),
            ),
          ),
          const SizedBox(width: _colGap),
          SizedBox(
            width: _colLevel,
            child: Align(
              alignment: Alignment.centerLeft,
              child: _levelChip(t, e.level),
            ),
          ),
          const SizedBox(width: _colGap),
          SizedBox(
            width: _colSource,
            child: Text(
              e.source,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                fontSize: 11.5,
                color: t.dim,
                fontFamily: AppConst.fontMono,
              ),
            ),
          ),
          const SizedBox(width: _colGap),
          Expanded(
            child: SelectableText(
              e.message,
              style: TextStyle(fontSize: 12.5, color: t.ink, height: 1.45),
            ),
          ),
        ],
      ),
    );
  }

  static String _formatTime(DateTime at) {
    String p2(int v) => v.toString().padLeft(2, '0');
    return '${p2(at.hour)}:${p2(at.minute)}:${p2(at.second)}';
  }

  Widget _levelChip(AppTokens t, String level) {
    final (bg, fg) = switch (level) {
      'warn' => (t.warn.withValues(alpha: .14), t.warn),
      'error' => (t.dangerSoft, t.danger),
      _ => (t.bg, t.dim),
    };
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
      decoration: BoxDecoration(
        color: bg,
        borderRadius: BorderRadius.circular(6),
      ),
      child: Text(
        level,
        style: TextStyle(
          fontSize: 10.5,
          fontWeight: FontWeight.w600,
          color: fg,
          fontFamily: AppConst.fontMono,
        ),
      ),
    );
  }
}
```


---

## 六、决策 3（唯一结论）：后端日志事件目录（上）——总体通道与上游调用调试事件

本节与第七、八节共同构成完整事件目录。所有精确模板中 `%s`/`%d` 参数与顺序均为强约束；单测断言按模板逐项核对，不允许多字段、漏字段或调换顺序。

### 6.1 双通道接入架构（不污染 stdout 的大 body、不破坏现有测试）

采用两条互不混淆的写入通道，都最终汇入同一个 `svclog.Ring`（`main.go:32` 创建的 `ring`，容量 `DefaultCapacity = 2000`）：

| 通道 | 机制 | 适用事件 | 为什么选这条通道 |
| --- | --- | --- | --- |
| **通道 P：注入式 `EventSink` 直推 ring** | 调用方持有 `EventSink` 接口并调 `Push(level, source, msg)`；`Ring` 存 `Entry{Message: msg, Level: level(已归一小写), Source: source, Attrs: nil}`，不经 slog | `→`、`←`、`← error`、`↻ retry`、`resolve` 成功、`policy` 选定 | 1) 消息模板由发射端 `fmt.Sprintf` 一次成型，`Message` 精确等于模板、`attrs` 为空；2) 含大段 SSE/body 的调试行**不再往 stdout 重复刷一遍 JSON**（对齐 Upstream `ringlog.Push` 语义）；3) 单测直接给 `Attempt`/`gateway.Server` 传内存 fake sink，**nil 即完全静默**，不依赖也不污染全局 `slog.SetDefault`，现有单测零干扰 |
| **通道 S：既有 slog → `svclog.Tee` → ring（同时双写 stdout）** | 调 `slog.Info/Warn/Error` 或注入的 `*slog.Logger`，带 `"component", source`；`Tee` 双写到 stdout `slog.NewJSONHandler` 与 ring（格式规则见 3.2/3.4 节） | `http` 管理面访问行、`SlogLogger` 网关终态/拒绝行、`settings` 设置应用与失败、`settings` 跨实例同步状态、`store` PG 熔断、`ratelimit` Redis 限速降级、`reqlog` 队列/清理告警、`chat` 业务层日志、进程生命周期与 `http.Server` 错误 | 1) 保留现有 stdout 结构化审计日志连续性与字段（如 `httpapi_test.go` 断言 stdout JSON 字段、`request_log_test.go` 断言 `"path"`）；2) `component` 自动成为 ring `source`，普通 attrs 由 `Tee` 排序拼成 `k=v` 尾部；3) 运维在容器 stdout 与 UI 日志页看到一致的系统事件 |

**接口与接线（全部新增，显式标注）**：
- 接口定义（结构化接口，两处各自声明互不需要引用）：
  - 在 `backend/proxy/debuglog.go`（**新文件**）声明 `type EventSink interface { Push(level, source, msg string) }`。
  - 在 `backend/gateway/debuglog.go`（**新文件**，用于集中放 `gateway` 包内的事件发射小 helper 与常量，避免把 `gateway.go` 撑得过长）声明 `type EventSink interface { Push(level, source, msg string) }`。
- `*svclog.Ring` 因实现了 `Push(level, source, msg string)`（见 3.3 节新增方法），**天然实现上述两个接口**，Go 结构化类型系统自动满足，无需显式声明。
- 接线点：
  - `backend/gateway/gateway.go:56-68` `Server` 结构体新增字段 `DebugSink EventSink`（放在 `AffinityPins` 之后）。
  - `backend/cmd/server/main.go:84-89` 构造 `dataPlane := &gateway.Server{...}` 的字面量中新增一行 `DebugSink: ring,`（`ring` 是 `main.go:32` 已存在的变量）。
  - `backend/gateway/gateway.go:377` 构造 `proxy.Attempt` 时新增字段赋值：`DebugSink: s.DebugSink`（`Model`/`Policy`/`RequestID` 也在同一字面量中赋值，见 6.3 节）。
  - 测试若直接把 `*svclog.Ring` 传给 `dataPlane.DebugSink` 也能用；`proxy` 单测传 `ring` 或自写 `type sliceSink []string` 均可。

### 6.2 上游调用三件套：`→`、`←`、`↻ retry`（对齐 Upstream 颗粒度与取舍说明）

| 事件 | source | level 精确规则 | 触发时机（文件与行号） | 通道 |
| --- | --- | --- | --- | --- |
| `→` 发往上游请求调试行 | `proxy` | 固定 `info` | `backend/proxy/proxy.go` `Attempt.Execute`：`request.Host = ""`（195 行）之后、`a.Client.Do(request)`（199 行）之前；此时 `body` 已完成 `RewriteModel`（174 行）与 `ApplyUpstreamBody`（178 行）且 URL/Header/Auth 已就绪 | 通道 P（`a.DebugSink`） |
| `←` 上游响应调试行（含非流式 JSON、SSE 流式、被重试的 HTTP 错误响应） | `proxy` | `result.Status >= 400` 或 `result.FailureKind` 为 `response_interrupted`/`stream_idle_timeout` → `warn`；其余 → `info`（包括客户端主动取消 `client_canceled`、下游写失败 `client_write`、正常 2xx 完成） | `Attempt.Execute` 顶层 `defer` 中（保证每次 `Execute` 至多输出一条 `←`）：流式在流结束/中断/超时/取消出口统一落一条；非流式在读完出口落一条；`RetryStatus` 未提交响应在 `proxy.go:210` 分支有界读取 body 后于 defer 落一条 | 通道 P（`a.DebugSink`） |
| `← error` 无 HTTP 响应错误行 | `proxy` | `result.FailureKind == proxy.FailureClientCanceled` → `info`；其余（含本地参数构造失败与 `Client.Do` 传输失败）→ `warn` | `Attempt.Execute` 顶层 `defer` 中 `result.Status == 0` 分支（涵盖 `proxy.go:175-193` 本地构造失败 return 与 `proxy.go:200-207` `Client.Do` 返回错误两种路径，二者互斥只出一条） | 通道 P（`a.DebugSink`） |
| `↻ retry` 重试决策行 | `proxy` | 固定 `warn` | `backend/gateway/gateway.go:612` 分支 `case retryAllowed && conditionAllowed && !atCap && hasNext:` 内，`backoff` 最终值经 `NextBackoff` 计算完成后（626 行 `}` 之后）与 627 行 `if backoff > 0 {` 睡眠之前 | 通道 P（`s.DebugSink`） |

**与 Upstream 重试观测的取舍差异（明确写出理由）**：Upstream `handler.go:684-693` 只在响应未被重试接管时打 `←` body 行，中间被重试的上游响应只打 `↻ retry` 摘要；Relay 则**每个真实 `Attempt.Execute` 调用都打自己的 `←` 行，随后若决定重试再打 `↻ retry` 行**。理由：Relay 的故障转移核心排障场景是「第 1 个上游返回 429/401/500 → 切到第 2 个上游 200」，若不打中间那次 `←` 的上游响应体（例如上游返回的具体 quota/鉴权失败 JSON），运维在日志流里只看得到笼统的 `status_429` 而看不到上游真实报错原因。代价是每次重试多一行紧凑日志，信息收益远大于噪声。被 `HalfOpen` 探针租约抢占而 `continue` 的分支（`gateway.go:416-420`）未调用 `Attempt.Execute`，因此不会产生任何 `→`/`←`/`↻` 行（只在最终成功尝试前正常计数）。

### 6.3 `proxy.Attempt` 新增字段与循环内赋值位置

在 `backend/proxy/proxy.go:71-78` 的 `Attempt` 结构体新增以下字段（全部标注「新增」，追加在 `StreamIdleTimeout` 之后、`now` 之前）：

| 新增字段 | 类型 | 含义与默认值规则 |
| --- | --- | --- |
| `DebugSink` | `EventSink` | 事件接收器；`nil` 时不构造也不推送任何调试日志字符串（快路径零开销），也不启用响应体旁路写入 `debugCap` |
| `Model` | `string` | 公开模型名（客户端请求的对外模型名，如 `chat-main`），不是上游私有 `nativeModel` |
| `Policy` | `string` | 命中的策略分组名称（`route.Policy.Policy.Name`） |
| `RequestID` | `string` | 网关请求 ID（`domain.NewID()` 生成） |
| `AttemptNum` | `int` | 当前尝试序号（从 1 开始）；若外部未赋值（`<= 0`），内部通过 `attemptNum()` helper 归一为 `1` |

赋值位置（在 `backend/gateway/gateway.go`）：
- 第 377 行 `attempt := proxy.Attempt{Client: s.Client, Adapter: adapter, RetryPolicy: retryPolicy}` 扩展为：
  ```go
  attempt := proxy.Attempt{
      Client: s.Client, Adapter: adapter, RetryPolicy: retryPolicy,
      DebugSink: s.DebugSink, Model: route.Downstream.Name,
      Policy: route.Policy.Policy.Name, RequestID: requestID,
  }
  ```
  此处 `route`（261 行解析成功）、`requestID`（151 行生成）均已就绪。`Model`/`Policy`/`RequestID` 在同一客户端请求的重试循环内恒定不变，因此只在循环外创建时设置一次。
- 第 426 行 `entry.UpstreamID = upstream.ID` 之后、444 行 `result := func() proxy.Result {` 之前（真实 `attempt.Execute` 调用点在 447 行），新增一行 `attempt.AttemptNum = entry.Attempts`（`attempt` 是循环外创建的结构体变量，每次真实尝试前把最新序号写进去即可；`Execute` 本身是值接收器 `func (a Attempt) Execute(...)`，入口拿到的是副本，不跨 goroutine 共享）。
- `Attempt` 字段新增对全部存量测试的安全性：已 grep 全仓所有 `Attempt{...}` 字面量（`proxy/proxy_test.go`、`proxy/stream_idle_test.go` 共 19 处），**全部使用字段名键控初始化**（无位置初始化），且都没设 `DebugSink`（默认 nil），所以存量测试零编译改动、零行为变化、零额外输出。

### 6.4 `→` / `←` / `← error` / `↻ retry` 精确消息模板与参数表

模板中的公共编码约定：
- `name := upstream.Name`；若 `name == ""` 则 `name = upstream.ID`（兜底防空名）。`modelStr` = `svclog.QuoteToken(a.Model)`，`upStr` = `svclog.QuoteToken(name)`，`nativeStr` = `svclog.QuoteToken(upstream.NativeModel)`，`policyStr` = `svclog.QuoteToken(a.Policy)`。
- `request_id` 位置统一直接调用 `svclog.QuoteToken(a.RequestID)`：空串归一为 `"-"`；`requestID` 是 `domain.NewID()` 生成的无空白 UUID 风格字符串，原样输出不加引号（不另设别名函数，保持各模板一致）。
- `protoStr` = `string(a.Adapter.Protocol())`（真实取值来自 `domain/domain.go`：`openai_chat`、`openai_responses`、`anthropic`）。
- `attemptNo` = `attemptNum(a.AttemptNum)`（`<= 0` 归 1；`attemptNum` 为 `proxy/debuglog.go` 内新增的 3 行私有 helper）。

**模板 1：`→` 请求行**（level `info`，source `proxy`）

格式串：
```
→ %s %s model=%s upstream=%s native=%s protocol=%s policy=%s attempt=%d request_id=%s body=%s
```
参数依次（严格 10 个参数）：

| 占位顺序 | 参数 | 取值规则 |
| --- | --- | --- |
| 1（method） | `request.Method` | 恒为 `"POST"`（`proxy.go:186` `http.NewRequestWithContext(ctx, http.MethodPost, ...)`） |
| 2（url） | `safeEndpoint(endpoint)` | `endpoint` 是 `a.Adapter.Endpoint(upstream.BaseURL)` 返回值（`protocol/adapter.go:106` 已强制拒绝 userinfo、query、fragment）；`safeEndpoint` 再做双保险：用 `net/url.Parse` 解析成功则清空 `u.RawQuery` 和 `u.Fragment` 后 `u.String()`，解析失败则截断 `strings.IndexByte(s, '?')` 前部分，且剔除 `\r`/`\n` |
| 3（model） | `modelStr` | 公开模型名经 `QuoteToken` |
| 4（upstream） | `upStr` | 上游名称经 `QuoteToken` |
| 5（native） | `nativeStr` | 上游 native 模型名经 `QuoteToken` |
| 6（protocol） | `protoStr` | 协议枚举字符串 |
| 7（policy） | `policyStr` | 策略分组名称经 `QuoteToken` |
| 8（attempt） | `attemptNo` | `%d` 整数 |
| 9（request_id） | `svclog.QuoteToken(a.RequestID)` | `QuoteToken` 对空串返回 `-`，对正常无空白 ID 原样输出 |
| 10（body） | `requestDebugBody(body)` | 见第九节决策 4 的请求体调试视图函数 |

该格式串共 **10 个占位动词**（`%s %s` 后接 `model/upstream/native/protocol/policy` 5 个 `%s`、`attempt=%d` 一个 `%d`、`request_id` 一个 `%s`、`body` 一个 `%s`，即 9 个 `%s` + 1 个 `%d`），`fmt.Sprintf` 实参严格按上表第 1 至第 10 行顺序传入共 10 个实参。

实例（单行；字段顺序照模板）：
```
→ POST https://api.openai.com/v1/responses model=chat-main upstream=openai-prod-01 native=gpt-5.2 protocol=openai_responses policy=主力分组 attempt=1 request_id=019b8f2c-7a10-7c11-9a3e-112233445566 body={"input":"(12 items omitted)","model":"gpt-5.2","reasoning":{"effort":"medium"},"stream":true}
```
（`QuoteToken` 对无空格中文 `主力分组` 不加引号；若策略名是 `主力 分组` 含空格则自动输出 `policy="主力 分组"`，前端 `model=` 提取不受影响。）

**模板 2：`←` 收到 HTTP 响应行**（source `proxy`；level 按 6.2 节公式）

格式串：
```
← %d %s model=%s upstream=%s native=%s attempt=%d duration_ms=%d ttfb_ms=%s request_id=%s (%d bytes) body=%s
```
参数依次（共 11 个 `%s`/`%d` 动词，11 个实参）：

| 动词序 | 占位名 | 取值规则 |
| --- | --- | --- |
| 1 `%d` | `status` | `result.Status` |
| 2 `%s` | `contentType` | `mediaTypeOf(response.Header.Get("Content-Type"))`：用标准库 `mime.ParseMediaType` 取第一个返回值（如 `text/event-stream`、`application/json`）；若解析报错但 header 非空，取 `strings.Fields(ct)[0]`；若 header 为空或 fields 为空则返回 `"-"`（该值在 `Client.Do` 成功返回后存入局部变量 `responseContentType`） |
| 3 `%s` | `model` | `svclog.QuoteToken(a.Model)` |
| 4 `%s` | `upstream` | `upStr` |
| 5 `%s` | `native` | `nativeStr` |
| 6 `%d` | `attempt` | `attemptNo` |
| 7 `%d` | `duration_ms` | `a.currentTime().Sub(startedAt).Milliseconds()`（`startedAt` 上移至 `Execute` 入口记录，复用给 `metrics` 计时；测试注入 `a.now` 假时钟时 duration 同样可精确断言） |
| 8 `%s` | `ttfb_ms` | 若 `result.Metrics.FirstByte` 为 true 则 `strconv.FormatInt(result.Metrics.TTFT.Milliseconds(), 10)`，否则 `"-"`（可重试未提交响应与未出首字节即失败的响应 `FirstByte` 均为 false → 显示 `ttfb_ms=-`） |
| 9 `%s` | `request_id` | `svclog.QuoteToken(a.RequestID)` |
| 10 `%d` | `bytes` | `totalBytes`：若本次命中 `RetryStatus` 早退分支（局部 `retryDrained` 布尔为 true），用该分支 `captureRetryBody` 返回的总读取字节数 `drainTotal`；否则用 `result.Metrics.ResponseBytes`（committed 主循环在 `proxy.go:325` 已对收到的每个 chunk 累加，所有 committed return 分支均带 `Metrics: metrics` 返回，已逐行核实） |
| 11 `%s` | `body` | 先取局部变量 `bodyBytes := debugCap.bufBytes()`；若 `retryDrained` 为 true 则改用 `bodyBytes = drainData`（见 6.5 节局部变量传递规则）；然后调用 `responseDebugBody(bodyBytes, totalBytes, upstream.APIKey)`（规则见第九节 9.3：SSE/多行非单 JSON 文本在 4000 runes 内完整保留换行，`upstream.APIKey` 作为兜底脱敏串用于替换 body 中意外回显的上游密钥） |

非流式 JSON 实例（`info`，正常 200，完整单行 JSON，不加人为省略号）：
```
← 200 application/json model=chat-main upstream=openai-prod-01 native=gpt-5.2 attempt=1 duration_ms=842 ttfb_ms=310 request_id=019b8f2c-7a10-7c11-9a3e-112233445566 (168 bytes) body={"id":"resp_abc","model":"gpt-5.2","output_text":"你好","usage":{"input_tokens":12,"output_tokens":8,"total_tokens":20}}
```

SSE 流式多行实例（**1 条 `Entry`**，`seq` 只有一个，`level="info"`，`source="proxy"`，`message` 内嵌真实 `\n` 换行，前端原样多行展开；本例总字符数约 318 字节远小于 4000 runes 阈值，完整保留、不加任何省略号）：
```
← 200 text/event-stream model=chat-main upstream=kimi-main native=k3.2-flash attempt=1 duration_ms=1240 ttfb_ms=286 request_id=019b8f2c-7a10-7c11-9a3e-112233445566 (318 bytes) body=event: message_start
data: {"type":"message_start","message":{"id":"msg_01","model":"k3.2-flash","usage":{"input_tokens":42,"output_tokens":1}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"你好"}}

event: message_stop
data: {"type":"message_stop"}
```

**模板 3：`← error` 无 HTTP 响应行**（source `proxy`；`result.Status == 0`）

格式串：
```
← error model=%s upstream=%s native=%s attempt=%d duration_ms=%d request_id=%s error=%s
```
参数：`model`=`svclog.QuoteToken(a.Model)`、`upstream`=`upStr`、`native`=`nativeStr`、`attempt`=`attemptNo`、`duration_ms`=`a.currentTime().Sub(startedAt).Milliseconds()`、`request_id`=`svclog.QuoteToken(a.RequestID)`、`error` 按以下**三选一固定枚举码**输出（绝不 `%v` 打印底层 `err.Error()`，杜绝网络错误里夹带 URL query 或内部细节）：

| 优先级 | 判定条件 | `error=%s` 输出值（固定无空白短码，不加引号） | `level` |
| --- | --- | --- | --- |
| 1（最高） | `result.FailureKind == FailureClientCanceled`（含 `ctx.Err() != nil` 被取消路径） | `client_canceled` | `info`（`svclog.LevelInfo`） |
| 2 | 不满足 1，且 `!sentToUpstream`（未走到 `Client.Do`，在 `proxy.go:174-194` 本地构造阶段提前 return） | `stage` 局部变量当前值（严格属于 `"rewrite_model"`、`"apply_body"`、`"endpoint"`、`"new_request"`、`"apply_auth"` 五个固定英文短码之一） | `warn`（`svclog.LevelWarn`） |
| 3（兜底） | 不满足 1、2（即 `sentToUpstream == true` 已执行 `Client.Do` 但返回 err，`proxy.go:200-207`） | `transport_failure` | `warn`（`svclog.LevelWarn`） |

局部变量 `stage string` 与 `sentToUpstream bool` 的精确赋值位置（在 `Execute` 函数体内按执行顺序维护）：

| 代码位置（`proxy.go` 现有语句行号） | 赋值语句（插在该行语句**之前**） |
| --- | --- |
| 函数入口局部变量声明区（174 行 `RewriteModel` 之前） | `stage := "rewrite_model"`、`sentToUpstream := false` |
| 178 行 `ApplyUpstreamBody` 调用之前 | `stage = "apply_body"` |
| 182 行 `a.Adapter.Endpoint(upstream.BaseURL)` 之前 | `stage = "endpoint"` |
| 186 行 `http.NewRequestWithContext` 之前 | `stage = "new_request"` |
| 192 行 `ApplyAuth` 之前 | `stage = "apply_auth"` |
| 199 行 `response, err := a.Client.Do(request)` 之前 | `stage = "transport"; sentToUpstream = true` |
| 208 行 `defer response.Body.Close()` 之后（确保 `RetryStatus` 早退分支也已执行） | `responseContentType = mediaTypeOf(response.Header.Get("Content-Type"))`、`stage = ""` |

注意 `proxy.go:200-207` `Client.Do` 返回 err 且 `ctx.Err() != nil` 时代码原已设 `result.FailureKind = FailureClientCanceled`，正好命中优先级 1 输出 `info` + `client_canceled`。

实例（两条不同失败原因，均为单行完整 ID）：
```
← error model=chat-main upstream=openai-prod-01 native=gpt-5.2 attempt=1 duration_ms=0 request_id=019b8f2c-7a10-7c11-9a3e-112233445566 error=apply_body
← error model=chat-main upstream=kimi-main native=k3.2-flash attempt=2 duration_ms=3010 request_id=019b8f2c-7a10-7c11-9a3e-112233445566 error=transport_failure
```

**模板 4：`↻ retry` 重试行**（source `proxy`，level `warn`；`s.DebugSink != nil` 时发射）

格式串按 `responded`（`gateway.go:578` 局部布尔 `responded := result.Status != 0`）二选一：

- `responded == true`（上游返回了 HTTP 状态码触发重试）：
  ```
  ↻ retry model=%s upstream=%s policy=%s attempt=%d/%s after=%s status=%d reason=%s request_id=%s
  ```
- `responded == false`（传输层失败未拿到 HTTP 状态码）：
  ```
  ↻ retry model=%s upstream=%s policy=%s attempt=%d/%s after=%s transport_error=true reason=%s request_id=%s
  ```

参数依次：
- `model` = `svclog.QuoteToken(route.Downstream.Name)`
- `upstream` = `svclog.QuoteToken(upstream.Name)`（为空时回退 `upstream.ID` 同 `proxy` 规则）
- `policy` = `svclog.QuoteToken(policy.Name)`（`policy` 变量在 `gateway.go:306` 已定义为 `route.Policy.Policy`）
- `attempt` 分子 = `entry.Attempts + 1`（**即将发起的下一次尝试序号**，与 Upstream `retry.go` 的 `attempt+1` 一致：当前刚失败的是第 1 次，日志写 `attempt=2/3` 表示准备做第 2/3 次）；分母 = `maxAttempts`（`gateway.go:318` 现存局部变量，`maxAttemptsFor(policy)` 已算出）若 `maxAttempts > 0` 用 `strconv.Itoa(maxAttempts)`，否则字符串 `"unlimited"`（`maxAttempts <= 0` 在 `maxAttemptsFor` 中表示不限次数，见 `gateway.go:592` 判断 `maxAttempts > 0`）。
- `after` = `backoff.Round(time.Millisecond).String()`（`backoff` 在 `gateway.go:622-625` 已计算完成，包括 `NextBackoff` 的 `Retry-After`/抖动处理；0 时 `Duration.String()` 输出 `"0s"`，250ms 时输出 `"250ms"`）。
- `status=%d` = `result.Status`（如 `429`、`503`）。
- `reason=%s` = `failureReason`（`gateway.go:600-605` 局部 string 变量，真实值只有 `transport`、`status_5xx`、`status_<数字>`，均不含空白字符，直接 `%s` 输出不加引号）。
- `request_id=%s` = `svclog.QuoteToken(requestID)`（`requestID` 局部 string，无空白时原样输出，空则 `-`）。

完整实例（第一次 429 失败后准备第 2 次尝试）：
```
↻ retry model=chat-main upstream=kimi-main policy=主力分组 attempt=2/3 after=500ms status=429 reason=status_429 request_id=019b8f2c-7a10-7c11-9a3e-112233445566
```

**`backend/gateway/debuglog.go` 新文件完整代码**（含 `EventSink` 接口、`pushResolveSelected`、`pushPolicyChosen`、`pushRetryDecision` 四个定义，逐字复制即可与上述模板 1–4 及 7.1 节完全对齐；其中 `pushRetryDecision` 的 `after` 必须用 `backoff.Round(time.Millisecond).String()` 消除 `NextBackoff` 抖动带来的亚毫秒小数位）：

```go
package gateway

import (
	"fmt"
	"strconv"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

// EventSink receives preformatted debug lines (implemented by *svclog.Ring).
type EventSink interface {
	Push(level, source, msg string)
}

func (s *Server) pushResolveSelected(route domain.Route, model string, stream bool, proto domain.Protocol, requestID string) {
	if s.DebugSink == nil {
		return
	}
	msg := fmt.Sprintf(
		"model=%s → policy=%s mode=%s protocol=%s stream=%t upstreams=%d request_id=%s",
		svclog.QuoteToken(route.Downstream.Name), svclog.QuoteToken(route.Policy.Policy.Name),
		string(route.Policy.Policy.Mode), string(proto), stream, len(route.Policy.Upstreams),
		svclog.QuoteToken(requestID),
	)
	s.DebugSink.Push(svclog.LevelInfo, "resolve", msg)
}

func (s *Server) pushPolicyChosen(model, upName, native, policyName, mode string, attempt, candidates, excluded int, requestID string) {
	if s.DebugSink == nil {
		return
	}
	msg := fmt.Sprintf(
		"model=%s upstream=%s native=%s policy=%s mode=%s attempt=%d candidates=%d excluded=%d request_id=%s",
		svclog.QuoteToken(model), svclog.QuoteToken(upName), svclog.QuoteToken(native),
		svclog.QuoteToken(policyName), mode, attempt, candidates, excluded, svclog.QuoteToken(requestID),
	)
	s.DebugSink.Push(svclog.LevelInfo, "policy", msg)
}

func (s *Server) pushRetryDecision(model, upName, policyName string, nextAttempt, maxAttempts int, backoff time.Duration, responded bool, status int, reason, requestID string) {
	if s.DebugSink == nil {
		return
	}
	maxText := "unlimited"
	if maxAttempts > 0 {
		maxText = strconv.Itoa(maxAttempts)
	}
	after := backoff.Round(time.Millisecond).String()
	var msg string
	if responded {
		msg = fmt.Sprintf(
			"↻ retry model=%s upstream=%s policy=%s attempt=%d/%s after=%s status=%d reason=%s request_id=%s",
			svclog.QuoteToken(model), svclog.QuoteToken(upName), svclog.QuoteToken(policyName),
			nextAttempt, maxText, after, status, reason, svclog.QuoteToken(requestID),
		)
	} else {
		msg = fmt.Sprintf(
			"↻ retry model=%s upstream=%s policy=%s attempt=%d/%s after=%s transport_error=true reason=%s request_id=%s",
			svclog.QuoteToken(model), svclog.QuoteToken(upName), svclog.QuoteToken(policyName),
			nextAttempt, maxText, after, reason, svclog.QuoteToken(requestID),
		)
	}
	s.DebugSink.Push(svclog.LevelWarn, "proxy", msg)
}
```


### 6.5 `Execute` 内部捕获实现细节（保证不泄漏 goroutine、不改 `Metrics`、不破坏重试与流式行为）

`proxy/debuglog.go`（**新文件**）与 `proxy/proxy.go` 共置 `package proxy`，共享包内私有标识符；`debuglog.go` 的完整 import 块严格按第九节 9.3 给出的 import 块原样书写（15 个导入项，含 `captureRetryBody` 使用的 `"context"`，全部在 6.5 节与 9.3 节代码中真实用到，零多余 import）。

1. `Execute` 签名（`proxy.go:173`）保持原有形参列表与形参名**一字不动**，只把返回类型 `Result` 改为命名返回值 `(result Result)`（即 `func (a Attempt) Execute(ctx context.Context, w http.ResponseWriter, inbound *http.Request, upstream domain.Upstream, raw []byte, stream bool) (result Result)`）。函数体内除 210-217 行 `RetryStatus` 分支按第 4 点改写外，现存其余 `return Result{...}` **一行都不用改**（Go 先赋值给命名返回值 `result` 再执行 defer）。`proxy.go` 内不直接引用 `svclog` 或 `fmt`，所有字符串格式化都在 `debuglog.go` 的 `pushRequestLine`/`pushAttemptExitLine` 方法里完成，因此 `proxy.go` 无需新增任何 import。
2. 函数入口局部变量声明（放在第一条可执行语句 `RewriteModel` 之前，紧接着 `defer` 注册）：
   ```go
   startedAt := a.currentTime()
   var debugCap debugCappedBuffer
   var (
       sentToUpstream    bool
       retryDrained      bool
       drainData         []byte
       drainTotal        int64
       responseContentType = "-"
       stage             = "rewrite_model"
   )
   if a.DebugSink != nil {
       defer func() {
           a.pushAttemptExitLine(upstream, result, startedAt, responseContentType, debugCap.bufBytes(), drainData, drainTotal, retryDrained, sentToUpstream, stage)
       }()
   }
   ```
   - **defer 在函数顶部注册的原因**：覆盖 174-194 行本地构造失败的早退 return；`defer` 闭包里**绝不直接解引用 `response` 局部变量**（本地失败时 `response` 尚未声明或为 nil），只读上面声明的 `responseContentType` 与 buffer 快照，并在闭包**执行时**（函数 return 后）现场读取它们的最新值。`responseContentType` 在 208 行 `defer response.Body.Close()` 之后按第 8 点 `mediaTypeOf` 规则更新，因此后续所有 return 与 `RetryStatus` 早退分支都能拿到真实 Content-Type。
   - 删除原 198 行重复声明的 `startedAt := a.currentTime()`（复用顶部声明的 `startedAt`），保留 197 行 `metrics := domain.AttemptMetrics{RawBytes: int64(len(body))}` 原位置不动。
   - `debugCap.bufBytes()` 返回 `debugCap.buf.Bytes()`（若空则返回 `nil`，由 `responseDebugBody` 判 `len(captured) == 0` 输出 `"(empty)"`）。defer 闭包体内调用 `a.pushAttemptExitLine(...)`，参数表达式在闭包**执行时**（`return` 语句给命名返回值 `result` 赋值完成之后）现场读取 `result`、`debugCap` 等变量的最新值。
3. `defer response.Body.Close()`（`proxy.go:208` 现存）保留不动。
4. `RetryStatus` 分支（`proxy.go:210-217`，原代码为 `if a.RetryPolicy.RetryStatus(response.StatusCode) { return Result{...} }` 无名结构体字面量直接返回）整块替换为以下等价代码（字段值与原字面量完全一致，仅先赋给局部 `retryResult` 以便命名返回值 `result` 在 defer 执行前拿到它）：
   ```go
   if a.RetryPolicy.RetryStatus(response.StatusCode) {
       retryResult := Result{
           Status:     response.StatusCode,
           RetryAfter: retryAfter,
           Metrics:    metrics,
           Err:        errors.New("retryable upstream status"),
       }
       if a.DebugSink != nil {
           res := captureRetryBody(ctx, response.Body)
           retryDrained = true
           drainData = res.data
           drainTotal = res.total
       }
       return retryResult
   }
   ```
   - 仅当 `a.DebugSink != nil` 时才 drain；`nil` sink 时一行额外代码都不跑，保持原样零额外读取。`errors` 包 `proxy.go` 现存已 import，无需新增。
   - **严禁**把 `drainTotal` 写进 `result.Metrics.ResponseBytes` 或修改 `Metrics.FirstByte`/`Metrics.TTFT`——`proxy/proxy_test.go:293`、`:448`、`:491` **三处**明确断言可重试未提交响应的 `result.Metrics.ResponseBytes == 0` 且 `FirstByte == false`、`TTFT == 0`（这些指标参与自适应吞吐统计算法）。`Metrics`、`RetryAfter`、`Status`、`Err`、`Committed=false` 全部原样不动，日志 `(N bytes)` 使用 `drainTotal` 展示。
5. `captureRetryBody`（新增于 `proxy/debuglog.go`）采用**纯 channel 传递不可变结果、零共享内存**实现，杜绝任何数据竞争：
   ```go
   const retryDrainTimeout = 2 * time.Second
   const captureLimit = 64 << 10

   type debugCappedBuffer struct {
       buf bytes.Buffer
   }

   func (w *debugCappedBuffer) Write(p []byte) (int, error) {
       if w.buf.Len() < captureLimit {
           n := captureLimit - w.buf.Len()
           if n > len(p) {
               n = len(p)
           }
           w.buf.Write(p[:n])
       }
       return len(p), nil // 始终报告完整消费，不让上层 pump 误判 short write
   }

   func (w *debugCappedBuffer) bufBytes() []byte { return w.buf.Bytes() }

   type retryCaptureResult struct {
       data  []byte
       total int64
   }

   func captureRetryBody(ctx context.Context, body io.ReadCloser) retryCaptureResult {
       ch := make(chan retryCaptureResult, 1) // 缓冲 1：超时返回后 goroutine 写完发送也绝不阻塞
       go func() {
           var capBuf debugCappedBuffer
           var total int64
           tmp := make([]byte, 32*1024)
           for {
               n, rerr := body.Read(tmp)
               if n > 0 {
                   total += int64(n)
                   _, _ = capBuf.Write(tmp[:n])
               }
               if rerr != nil {
                   break
               }
           }
           // 拷贝一份独立切片再发送，发送后 goroutine 不再触碰任何底层数组
           ch <- retryCaptureResult{data: append([]byte(nil), capBuf.buf.Bytes()...), total: total}
       }()
       timer := time.NewTimer(retryDrainTimeout)
       defer timer.Stop()
       waitAfterClose := func() retryCaptureResult {
           _ = body.Close() // Go net/http 保证 Close 解除阻塞中的 Read
           select {
           case res := <-ch:
               return res
           case <-time.After(time.Second):
               // 极端自定义 RoundTripper 的 Read 连 Close 都不响应时的最后兜底：
               // 直接放弃结果，主 goroutine 从不接触拷贝 goroutine 的局部变量，零共享零竞态。
               return retryCaptureResult{}
           }
       }
       select {
       case res := <-ch:
           return res
       case <-ctx.Done():
           return waitAfterClose()
       case <-timer.C:
           return waitAfterClose()
       }
   }
   ```
   并发安全与无泄漏保证：拷贝 goroutine 只读写自己的局部变量 `capBuf`/`total`/`tmp`，完成后向**容量为 1 的 buffered channel** `ch` 做一次发送（即便主 goroutine 已超时离开，发送也立即成功、goroutine 立即退出，绝不泄漏阻塞）。主 goroutine 收到 `res` 后把 `res.data` 存入局部 `drainData`、`res.total` 存入 `drainTotal`；`drainData`/`drainTotal`/`retryDrained`/`debugCap` **全部只在主 goroutine 读写**（committed 主循环也在当前主 goroutine 同步执行，见第 6 条），跨 goroutine 唯一通信只有这一次 `ch` 收发（建立严格 happens-before 关系），因此即便本机无 gcc 跑不了 `-race` 也绝无数据竞争。
6. Committed 分支旁路写入：`proxy.go` 第 **325** 行 `metrics.ResponseBytes += int64(len(c.data))`（位于 319 行 `if len(c.data) > 0` 块内）之后、327-329 行 `if a.Capture != nil` 块之后紧邻添加：
   ```go
   if a.DebugSink != nil {
       _, _ = debugCap.Write(c.data)
   }
   ```
   只写主 goroutine 栈上的 64KiB 上限缓冲，发生在 `w.Write(chunk)`（349 行）与 `flusher.Flush()`（358-360 行）之前、纳秒级完成；**不改动 pump goroutine、不包装 `response.Body` 为 `TeeReader`、不新增数据通路 channel**，因此上游读取节奏、首字节 TTFT 观测、SSE flush 频率、空闲超时计时与客户端断开取消行为完全不变（验收测试用慢 chunk 间隔 + 客户端中途断开专门验证）。
7. 响应体体积与内存上限说明：`debugCap`/`drainData` 最多捕获 64KiB（`captureLimit`）；超过 64KiB 的流只保留前 64KiB 字节，而 `totalBytes`（committed 取 `result.Metrics.ResponseBytes`，retry drain 取 `drainTotal`）记录真实总字节数。`responseDebugBody` 对非单 JSON 的 SSE/纯文本先跑密钥替换再按 Upstream `responseDebugText` 规则跑整段 `clampString`（rune 数超过 4000 时保留前 2000 runes 加 `…(<N> chars total)`），末尾若 `len(captured) < totalBytes` 再追加 ` …(<totalBytes> bytes total)`（完整规则与示例见第九节 9.3）。这样单条 ring message 的 body 部分最多约 2000 runes + 短尾标，避免 2000 条容量的内存 ring 被大 SSE 流撑出数 GB 内存，同时关键的首段事件与总字节规模都清晰可见。

8. 单 attempt 调试行的拼装与发射统一放在 `backend/proxy/debuglog.go` 的两个私有方法里（`proxy.go` 内只调用这两个方法并维护 `stage`/`sentToUpstream`/`responseContentType` 局部变量，因此 `proxy.go` **零新增 import**；`fmt`/`strconv`/`svclog`/`domain`/`net/http` 等全部由 `debuglog.go` 按 9.3 节给出的统一 import 块导入）：

   - `→` 行在 `proxy.go` 199 行 `a.Client.Do(request)` **之前**调用 `pushRequestLine` 立即发射（**不放 defer**），严格保证同一 attempt 内 ring 中 `policy` 选定行 → `→` 行 → `←`/`← error` 行的时间先后顺序：在 `stage = "transport"; sentToUpstream = true` 之后紧接着插入一行 `a.pushRequestLine(upstream, request, endpoint, body)`（`pushRequestLine` 内部首行判 `a.DebugSink == nil` 直接 return，因此未启用调试时连 `requestDebugBody` 都不会执行，纯零开销）。
   - 出口行由 6.5 第 2 点顶部 defer 闭包调用 `a.pushAttemptExitLine(...)`（内部同样首行判 `a.DebugSink == nil` 双保险）：`←` 与 `← error` 互斥，先看 `result.Status == 0` 走 `← error`，否则走 `←`。
   - `debuglog.go` 中以下 helper 与方法为**完整可直接落地的定稿代码**：

   ```go
   func attemptNum(n int) int {
       if n <= 0 {
           return 1
       }
       return n
   }

   func upNameOrID(u domain.Upstream) string {
       if u.Name != "" {
           return u.Name
       }
       return u.ID
   }

   func mediaTypeOf(ct string) string {
       if strings.TrimSpace(ct) == "" {
           return "-"
       }
       if mt, _, err := mime.ParseMediaType(ct); err == nil && mt != "" {
           return mt
       }
       fields := strings.Fields(ct)
       if len(fields) == 0 {
           return "-"
       }
       return fields[0]
   }

   func safeEndpoint(raw string) string {
       s := strings.NewReplacer("\r", "", "\n", "").Replace(strings.TrimSpace(raw))
       if u, err := url.Parse(s); err == nil {
           u.RawQuery = ""
           u.Fragment = ""
           u.User = nil
           return u.String()
       }
       if idx := strings.IndexByte(s, '?'); idx >= 0 {
           s = s[:idx]
       }
       if idx := strings.IndexByte(s, '#'); idx >= 0 {
           s = s[:idx]
       }
       return s
   }

   func (a Attempt) pushRequestLine(upstream domain.Upstream, request *http.Request, endpoint string, body []byte) {
       if a.DebugSink == nil {
           return
       }
       msg := fmt.Sprintf(
           "→ %s %s model=%s upstream=%s native=%s protocol=%s policy=%s attempt=%d request_id=%s body=%s",
           request.Method, safeEndpoint(endpoint), svclog.QuoteToken(a.Model),
           svclog.QuoteToken(upNameOrID(upstream)), svclog.QuoteToken(upstream.NativeModel),
           string(a.Adapter.Protocol()), svclog.QuoteToken(a.Policy), attemptNum(a.AttemptNum),
           svclog.QuoteToken(a.RequestID), requestDebugBody(body),
       )
       a.DebugSink.Push(svclog.LevelInfo, "proxy", msg)
   }

   func (a Attempt) pushAttemptExitLine(
       upstream domain.Upstream, result Result, startedAt time.Time,
       responseContentType string, capBytes, drainData []byte, drainTotal int64,
       retryDrained, sentToUpstream bool, stage string,
   ) {
       if a.DebugSink == nil {
           return
       }
       durMS := a.currentTime().Sub(startedAt).Milliseconds()
       upTok := svclog.QuoteToken(upNameOrID(upstream))
       nativeTok := svclog.QuoteToken(upstream.NativeModel)
       modelTok := svclog.QuoteToken(a.Model)
       ridTok := svclog.QuoteToken(a.RequestID)
       attemptNo := attemptNum(a.AttemptNum)

       if result.Status == 0 {
           errCode := "transport_failure"
           level := svclog.LevelWarn
           if result.FailureKind == FailureClientCanceled {
               errCode = "client_canceled"
               level = svclog.LevelInfo
           } else if !sentToUpstream && stage != "" {
               errCode = stage // rewrite_model / apply_body / endpoint / new_request / apply_auth
           }
           a.DebugSink.Push(level, "proxy", fmt.Sprintf(
               "← error model=%s upstream=%s native=%s attempt=%d duration_ms=%d request_id=%s error=%s",
               modelTok, upTok, nativeTok, attemptNo, durMS, ridTok, errCode,
           ))
           return
       }

       ttfb := "-"
       if result.Metrics.FirstByte {
           ttfb = strconv.FormatInt(result.Metrics.TTFT.Milliseconds(), 10)
       }
       totalBytes := result.Metrics.ResponseBytes
       bodyBytes := capBytes
       if retryDrained {
           totalBytes = drainTotal
           bodyBytes = drainData
       }
       level := svclog.LevelInfo
       if result.Status >= 400 || result.FailureKind == FailureResponseInterrupted || result.FailureKind == FailureStreamIdleTimeout {
           level = svclog.LevelWarn
       }
       ct := responseContentType
       if ct == "" {
           ct = "-"
       }
       msg := fmt.Sprintf(
           "← %d %s model=%s upstream=%s native=%s attempt=%d duration_ms=%d ttfb_ms=%s request_id=%s (%d bytes) body=%s",
           result.Status, ct, modelTok, upTok, nativeTok, attemptNo, durMS, ttfb, ridTok, totalBytes,
           responseDebugBody(bodyBytes, totalBytes, upstream.APIKey),
       )
       a.DebugSink.Push(level, "proxy", msg)
   }
   ```

   说明：`Client.Do` 网络失败路径（`proxy.go:200-207`）返回的 `Result` 只设 `Status` 零值 0、`Transport: true`、`Metrics` 与 `Err`（`ctx.Err() != nil` 时附 `FailureKind = FailureClientCanceled`），所以 `result.Status == 0` 判断准确覆盖「本地构造失败（5 个 stage 短码）」与「传输失败（`transport_failure`）」两类。`gateway.go` 重试判定中 `result.Transport` 为 true 的那次失败在 ring 里对应 `← error ... error=transport_failure`（`warn`），若决定重试随后再出 `↻ retry ... transport_error=true reason=transport` 行，因果顺序清晰。另外 6.4 模板 2 表格中 `contentType` 的取值规则与上面 `mediaTypeOf` 代码一致（`proxy.go:208` `defer response.Body.Close()` 之后执行 `responseContentType = mediaTypeOf(response.Header.Get("Content-Type")); stage = ""`）。


---

## 七、决策 3（唯一结论）：后端日志事件目录（中）——解析、选路、终态汇总、HTTP 与生命周期

### 7.1 `resolve`（模型解析）与 `policy`（策略与上游选择）事件

这两个来源各同时具有 `info` 正向行与 `warn` 拒绝行，确保用户在「全部来源」里选 `resolve` 或 `policy` 都能看到丰富的正常流程与异常流程信息（而不是只有报错才有内容）。

| 事件 | source | level | 发射位置（`backend/gateway/gateway.go`）与通道 | 精确消息模板 |
| --- | --- | --- | --- | --- |
| 模型解析成功 | `resolve` | `info` | `serveWithSource` 中 `route, err = s.Store.Route(...)`（261 行）成功且设置完 `entry` 基础字段后（270 行后）；**通道 P**：`if s.DebugSink != nil { s.DebugSink.Push(LevelInfo, "resolve", msg) }`（`LevelInfo` 用 `svclog.LevelInfo`，下同） | `model=%s → policy=%s mode=%s protocol=%s stream=%t upstreams=%d request_id=%s` |
| 模型解析失败（公开模型不存在） | `resolve` | `warn` | `gateway.go:261-265` `Store.Route` 返回 err：设 `entry.RejectSource = "resolve"`（在此分支新增一行赋值）后调原 `writeError(...)`，由 defer 里 `SlogLogger` Branch A 统一发射（**通道 S**，不再另发 `DebugSink` 行以免一条失败打两行） | 见 7.3 Branch A：`← reject model=- status=404 reason=not_found protocol=%s attempts=0 duration_ms=%d request_id=%s` |
| 选定上游进入一次真实尝试 | `policy` | `info` | `serveWithSource` 选路循环中 `tried[upstream.ID] = true; entry.Attempts++`（424-425 行）、`entry.UpstreamID = upstream.ID`（426 行）与 `attempt.AttemptNum = entry.Attempts`（新增行）之后、444 行 `result := func() proxy.Result {` 之前（真实 `attempt.Execute` 调用在 447 行闭包内）；**通道 P**：`s.DebugSink` 非空时 `Push(svclog.LevelInfo, "policy", msg)`（level 参数统一传 `svclog.LevelInfo`） | `model=%s upstream=%s native=%s policy=%s mode=%s attempt=%d candidates=%d excluded=%d request_id=%s` |
| 策略与准入拒绝（下游禁用、下游限速、能力无候选） | `policy` | `warn` | 由 `gateway.go` 对应分支设置 `entry.RejectSource = "policy"`，defer 里 `SlogLogger` Branch A 统一发射（**通道 S**；注意未发起尝试即 `no_available_upstream` 503 不在此列，按本节末段归 Branch B `error`/`proxy`） | 见 7.3 Branch A 模板 |

参数取值明细（`resolve` 成功行）：
- `model` = `svclog.QuoteToken(route.Downstream.Name)`
- `policy` = `svclog.QuoteToken(route.Policy.Policy.Name)`
- `mode` = `string(route.Policy.Policy.Mode)`。真实 mode 枚举共 12 个（`backend/domain/domain.go:58-69` 常量 `OrderFailover` 至 `OrderStickyFailover`）：`failover`、`round_robin`、`random`、`weighted_random`、`weighted_round_robin`、`least_inflight`、`adaptive`、`quota_aware`、`cost_first`、`session_affinity`、`rule_based`、`sticky_failover`。`SelectionOrder` 底层为 `string`（类型定义在 `domain.go:55`），`string(...)` 转换合法。
- `protocol` = `string(adapter.Protocol())`（`openai_chat` / `openai_responses` / `anthropic`）
- `stream` = `stream`（256 行 `model, stream, err := adapter.ParseRequest(raw)` 返回的局部 bool，`%t` 格式化为 `true`/`false`）
- `upstreams` = `len(route.Policy.Upstreams)`（`%d`，`domain.RoutePolicy.Upstreams` 定义在 `domain/domain.go:721`，表示策略成员上游总数）
- `request_id` = `svclog.QuoteToken(requestID)`

参数取值明细（`policy` 选定上游行）：
- `model` = `svclog.QuoteToken(route.Downstream.Name)`
- `upstream` = `svclog.QuoteToken(upName)`（`upName` 为 `upstream.Name` 非空否则 `upstream.ID`；同时此处给 `entry.UpstreamName = upstream.Name` 赋值）
- `native` = `svclog.QuoteToken(upstream.NativeModel)`
- `policy` = `svclog.QuoteToken(policy.Name)`（`policy := route.Policy.Policy` 已在 `gateway.go:306` 定义）
- `mode` = `string(policy.Mode)`
- `attempt` = `entry.Attempts`（`%d`，当前真实尝试序号，从 1 递增；HalfOpen 探针被其他实例抢占 `continue` 的分支不递增也不打此行）
- `candidates` = `len(selected.Candidates)`（`%d`，`selected` 是 395 行 `router.Select(route, states, adapter.Protocol(), mergedExcluded, options)` 返回值，`Candidates` 与 `Excluded` 字段在 396/400 行已被代码迭代使用，真实存在）
- `excluded` = `len(selected.Excluded)`（`%d`）
- `request_id` = `svclog.QuoteToken(requestID)`（`requestID` 本身无空白，直接输出）

实现代码载体：`gateway/debuglog.go` 新文件的完整代码（含 `pushResolveSelected`、`pushPolicyChosen`、`pushRetryDecision` 三个方法与 `EventSink` 接口）已在 6.4 节末尾完整给出，逐字复制即可，本节各参数取值与其中 `fmt.Sprintf` 参数一一对应。

顺序保证：同一次尝试里，`policy` 选定行在调用 `attempt.Execute` **之前** Push 到 `Ring`，`→` 行在 `Execute` 内 `Client.Do` 之前 Push 到 `Ring` → 两者在同一个串行 goroutine 内先后调用 `Ring.Append`（内部 `sequence++`），`seq` 严格相邻递增，前端按 `seq` 升序展示必然呈现 `policy` 选定行 → `proxy →` 行 → `proxy ←` 行的自然阅读顺序。

真实示例：
```
model=chat-main → policy=主力分组 mode=weighted_round_robin protocol=openai_chat stream=true upstreams=3 request_id=019b8f2c-7a10-7c11-9a3e-112233445566
model=chat-main upstream=kimi-main native=k3.2-flash policy=主力分组 mode=weighted_round_robin attempt=1 candidates=3 excluded=0 request_id=019b8f2c-7a10-7c11-9a3e-112233445566
```

关于 `no_available_upstream`（503 无可用上游）的归属（重要一致性决定）：
- **不放进 Branch A `← reject` warn**，而是统一走 Branch B（`error` 级）输出 `gateway request failed ... error=no_available_upstream`（`source = proxy`，`level = error`）。
- 理由：1) `httpapi/httpapi_test.go:101-104` 直接构造 `LogEntry{RequestID: "request-id", Status: 503, Error: "no_available_upstream"}`（`Attempts` 默认为 0）调用 `SlogLogger` 并断言 stdout 含 `"level":"ERROR"` 与 `"no_available_upstream"`——把 `no_available_upstream` 归 `warn` 会导致该现存测试失败；2) `no_available_upstream` 代表服务侧没有可用上游容量，打 `error` 级别便于运维按 `error` 级别筛出系统性风险。若因重试耗尽触发，前面已有每次 attempt 的 `←` warn 行、`↻ retry` warn 行与 `policy` 选择行完整还原过程，不缺上下文。

### 7.2 `LogEntry` 新增字段与 `gateway.go` 填充位置

`backend/gateway/gateway.go:36-46` 的 `LogEntry` 结构体在现有字段（`RequestID, Model string`、`Protocol domain.Protocol`、`PolicyID, UpstreamID string`、`Attempts int`、`Status int`、`Duration time.Duration`、`Error string`）之后追加以下字段（**全部新增**，键控初始化已核实全仓仅 4 处构造字面量——`gateway.go:123`、`:159`、`httpapi_test.go:81`、`:101`，全部键控，追加字段不会破坏编译）：

| 新增字段 | 类型 | 赋值位置与取值 |
| --- | --- | --- |
| `Source` | `string` | 入口来源字符串 `"gateway"` 或 `"chat"`：`serveWithSource` 159 行 `entry` 初始化时加 `Source: source`；`requireGatewayKey` 123 行 `LogEntry` 字面量加 `Source: "gateway"` |
| `RejectSource` | `string` | 拒绝子来源（`"proxy"`/`"resolve"`/`"policy"`，空表示未特指）：赋值点见下表 |
| `PolicyName` | `string` | `gateway.go:270` `entry.PolicyID = ...` 旁加 `entry.PolicyName = route.Policy.Policy.Name` |
| `Mode` | `string` | 同一位置加 `entry.Mode = string(route.Policy.Policy.Mode)` |
| `UpstreamName` | `string` | `gateway.go:426` `entry.UpstreamID = upstream.ID` 旁加：`entry.UpstreamName = upstream.Name; if entry.UpstreamName == "" { entry.UpstreamName = upstream.ID }`（保证无名称上游也有可读值） |
| `Stream` | `bool` | defer 内 `decision := recorder.Finish(...)`（`gateway.go:169`）之后、170 行 `if s.Logs != nil {` 块**之外**加 `entry.Stream = decision.Facts.Stream`（`decision.Facts.Stream` 在同文件 175 行组装 `reqlog` 处已被使用，字段真实存在） |
| `TTFBMS` | `*int64` | defer 内与 `Stream` 相邻位置（`s.Logs != nil` 判断**之外**，保证 PG 日志关闭时仍准确）加：`if len(decision.Attempts) > 0 { last := decision.Attempts[len(decision.Attempts)-1]; if last.Outcome != nil { entry.TTFBMS = last.Outcome.TTFBMS } }`（与组装 `reqlog` 的 201-202 行 `outcome := attempt.Outcome; ... outcome.TTFBMS` 完全同源；类型为 `trace.Outcome.TTFBMS`，定义在 `backend/trace/trace.go:174`，`Outcome` 类型在 `trace.go:173`） |
| `InputTokens` | `int64` | defer 内同一位置加 `entry.InputTokens = totalUsage.InputTokens`（`totalUsage` 是 162 行变量，`domain.Usage.InputTokens` 类型 `int64` 已在 `domain.go:784` 核实） |
| `OutputTokens` | `int64` | 同位置 `entry.OutputTokens = totalUsage.OutputTokens` |
| `CacheReadTokens` | `int64` | 同位置 `entry.CacheReadTokens = totalUsage.CacheReadTokens` |

`entry` 初始化（`gateway.go:159`）：把 `entry := LogEntry{RequestID: requestID, Protocol: adapter.Protocol(), Status: http.StatusInternalServerError}` 改为 `entry := LogEntry{RequestID: requestID, Protocol: adapter.Protocol(), Status: http.StatusInternalServerError, Source: source}`（`source` 是 `serveWithSource` 形参，取值 `"gateway"` 或 `"chat"`）。`entry.PolicyName` 与 `entry.Mode` 在 **270 行** `entry.PolicyID = route.Policy.Policy.ID` 之后紧接两行赋值。

`RejectSource` 在 `gateway.go` 各拒绝分支的具体赋值点（行号均按基点 `bdc6c9b` 逐一核对）：

| 代码位置（精确行号） | 场景 | `entry.RejectSource` 新值 | 补充说明（`entry.Status`/`entry.Error` 现有逻辑） |
| --- | --- | --- | --- |
| `requireGatewayKey` **123-124 行** `logger.GatewayRequest(LogEntry{...})` 内联字面量 | 下游网关密钥校验失败 | 字面量内直接加 `Source: "gateway", RejectSource: "proxy"`（此路径无 `entry` 变量） | `Status: http.StatusUnauthorized, Error: string(apperr.Unauthorized)`（`"unauthorized"`）原样保留 |
| `serveWithSource` **249** 行 `io.ReadAll(r.Body)`（失败块为 **250-255** 行） | 请求体读取失败或客户端读取中断 | 块内第一行 `entry.RejectSource = "proxy"` | 250-255 整块替换为下面给出的精确代码（客户端取消时 `Status=0, Error="client_canceled"` 走 Branch C info；否则 `Status=400, Error="invalid_request"` 走 Branch A） |
| `serveWithSource` **256** 行 `adapter.ParseRequest(raw)`（`if err != nil` 在 257 行） | 请求 JSON 解析失败 | `if err != nil` 块内第一行加 `entry.RejectSource = "proxy"` | 原 `writeError(http.StatusBadRequest, string(apperr.InvalidRequest), err.Error())` 不动（`err.Error()` 只回给 HTTP 响应体，不进 ring） |
| `serveWithSource` **261** 行 `s.Store.Route`（`if err != nil` 在 262 行） | 公开模型未找到（或 DB 内部查询失败） | `if err != nil` 块内第一行加 `entry.RejectSource = "resolve"` | `entry.Model` 保持 `""` 不改。模型不存在时 `e.Code` 为 `not_found`（404）走 Branch A 落 `resolve`；若 DB 故障导致 `e.Code` 为 `internal`（500）不在 Branch A 6 码白名单内，自动落 Branch B（`source=proxy`, `error`）输出 `status=500 error=internal`，这是预期的合理区分 |
| `serveWithSource` **276** 行 `!route.Downstream.Enabled`（`writeError` 在 277 行） | 下游模型被禁用 | `if` 块内第一行加 `entry.RejectSource = "policy"` | `Status=403, Error="disabled"` 走 Branch A，`component` 取 `entry.RejectSource` 即 `"policy"` |
| `serveWithSource` **289** 行 `if !allowed {` 限速拒绝块（295 行 `writeError` 429） | 下游 RPM 限速 | **289 块内第一行**加 `entry.RejectSource = "policy"`（不能放在 289 的 `if` 外，否则正常放行也会被打上 RejectSource） | `Status=429, Error="rate_limit_exceeded"` 走 Branch A，落 `policy` |
| `serveWithSource` **311** 行 `BuildRequestFactsChecked`（`if err != nil` 在 312 行） | 能力参数不合法 | `if err != nil` 块内第一行加 `entry.RejectSource = "proxy"` | `Status=400, Error="invalid_request"` 走 Branch A，落 `proxy` |
| `serveWithSource` **323-329** 行 `capableIDs` 为空分支（注意条件是 `ProtocolEligibleCount(...) > 0 && len(capableIDs) == 0`） | 有协议候选但请求能力无上游支持 | 325 行 `entry.Error = string(apperr.CapabilityUnsupported)` 后加一行 `entry.RejectSource = "policy"` | `Status=400, Error="capability_unsupported"` 直接 `adapter.WriteError` 未经 `writeError` 也已设好字段，走 Branch A 落 `policy`（若 `ProtocolEligibleCount == 0` 不满足此 if，会落入 402 行 `selected.Candidates` 为空的 503 `no_available_upstream` 分支，走 Branch B error，同属预期） |

`io.ReadAll` 失败块（`gateway.go:250-255`）精确替换代码：

```go
if err != nil {
    entry.RejectSource = "proxy"
    if r.Context().Err() != nil {
        entry.Status = 0
        entry.Error = "client_canceled"
    } else {
        writeError(http.StatusBadRequest, string(apperr.InvalidRequest), "read request body")
    }
    return
}
```

`requireGatewayKey` 401 日志字面量（`gateway.go:123-124`）精确替换为：

```go
logger.GatewayRequest(LogEntry{RequestID: requestID, Protocol: adapter.Protocol(),
    Status: http.StatusUnauthorized, Duration: time.Since(started), Error: string(apperr.Unauthorized),
    Source: "gateway", RejectSource: "proxy"})
```

注意：`requireGatewayKey` 这条路径只调了 `logger.GatewayRequest(...)`，没有走 `serveWithSource` 的 `trace.Start`/`recorder.Finish`；Branch A 的 ring `source` 由 `component` = `rejectSourceOf(entry)` 决定（这里即 `"proxy"`）。`entry.Source` 仅作为 `LogEntry` 结构化字段供单测与内部核对使用，**不加入 `SlogLogger` 的 `baseAttrs`**，从而保证 stdout JSON 的键集合与下面第 7.3 节严格一致。

**安全红线（来自 `gateway/gateway_test.go:659-671` `TestUnknownModelCannotInjectSecretsIntoLogs`）**：
- 未知模型时 `entry.Model` **必须保持空字符串 `""`**（不许为了日志好看把用户原始 `model` 参数写进 `LogEntry.Model` 或任何 slog attr / `DebugSink` 消息）。
- 模板里的 `model=` 位置一律取 `entry.Model`（空时经 helper 输出 `model=-`）。`resolve` 成功行只在 `Store.Route` 成功后才发射，此时 `route.Downstream.Name` 来自数据库已登记的公开模型名（可信）；`Store.Route` 失败行只输出 `model=-` + 枚举码 `reason=not_found`，不输出 `err.Error()`（`apperr.Error.Error()` 会拼接 `e.Message`），因此攻击者传入的 `admin-secret`、`CLIENT-BODY` 或换行符绝不可能进入 `capture.entries` 或 ring！

### 7.3 `SlogLogger.GatewayRequest` 改造（`backend/httpapi/logger.go`）

函数签名与 `SlogLogger` 结构体保持不变（`main.go:77` 的 `httpapi.SlogLogger{Log: log}` 不需改）。内部逻辑替换为按下面 **优先级从高到低** 的四分支判定表（`logger` 为 `l.Log` 为空时回退 `slog.Default()`，与现存 `logger.go:15-18` 一致）。

完整定稿替换代码（整个 `backend/httpapi/logger.go` 逐字替换为以下文件内容，含 6 个 import `"fmt"`、`"log/slog"`、`"strconv"`、`domain`、`gateway`、`svclog`——标准库 `"fmt"`、`"strconv"` 与 `"github.com/aceaura/model-surge-relay/backend/svclog"` 均需新增；已在临时模块中配合真实 `svclog.Tee` + `Ring` 编译并跑通全部断言；`baseLogAttrs` 返回的切片即各分支的 `baseAttrs`，固定 8 个现存业务 key 一个不少，另附 `"component"` 与 `"_svclog_raw"`）：

```go
package httpapi

import (
	"fmt"
	"log/slog"
	"strconv"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

// SlogLogger consumes a deliberately secret-free gateway log DTO.
type SlogLogger struct {
	Log *slog.Logger
}

func (l SlogLogger) GatewayRequest(entry gateway.LogEntry) {
	logger := l.Log
	if logger == nil {
		logger = slog.Default()
	}
	durationMS := entry.Duration.Milliseconds()

	if entry.Error == "client_canceled" || entry.Error == "client_write" {
		attrs := baseLogAttrs(entry, "proxy", durationMS)
		msg := fmt.Sprintf(
			"gateway request canceled model=%s upstream=%s policy=%s attempts=%d duration_ms=%d request_id=%s reason=%s",
			tokenOrDash(entry.Model), tokenOrDash(entry.UpstreamName), tokenOrDash(entry.PolicyName),
			entry.Attempts, durationMS, tokenOrDash(entry.RequestID), entry.Error,
		)
		logger.Info(msg, attrs...)
		return
	}

	if entry.Attempts == 0 && isEarlyRejectCode(entry.Error) {
		attrs := baseLogAttrs(entry, rejectSourceOf(entry), durationMS)
		msg := fmt.Sprintf(
			"← reject model=%s status=%d reason=%s protocol=%s attempts=%d duration_ms=%d request_id=%s",
			tokenOrDash(entry.Model), entry.Status, entry.Error, protocolOrDash(entry.Protocol),
			entry.Attempts, durationMS, tokenOrDash(entry.RequestID),
		)
		logger.Warn(msg, attrs...)
		return
	}

	if entry.Error != "" || entry.Status >= 500 {
		reasonCode := entry.Error
		if reasonCode == "" {
			reasonCode = "status_" + strconv.Itoa(entry.Status)
		}
		attrs := baseLogAttrs(entry, "proxy", durationMS)
		attrs = append(attrs, "error", reasonCode)
		msg := fmt.Sprintf(
			"gateway request failed model=%s upstream=%s policy=%s status=%d error=%s attempts=%d duration_ms=%d request_id=%s",
			tokenOrDash(entry.Model), tokenOrDash(entry.UpstreamName), tokenOrDash(entry.PolicyName),
			entry.Status, tokenOrDash(reasonCode), entry.Attempts, durationMS, tokenOrDash(entry.RequestID),
		)
		logger.Error(msg, attrs...)
		return
	}

	attrs := baseLogAttrs(entry, "proxy", durationMS)
	msg := fmt.Sprintf(
		"gateway request completed model=%s upstream=%s policy=%s mode=%s protocol=%s status=%d stream=%t attempts=%d ttfb_ms=%s duration_ms=%d input_tokens=%d output_tokens=%d cache_read_tokens=%d request_id=%s",
		tokenOrDash(entry.Model), tokenOrDash(entry.UpstreamName), tokenOrDash(entry.PolicyName),
		tokenOrDash(entry.Mode), protocolOrDash(entry.Protocol), entry.Status, entry.Stream,
		entry.Attempts, ttfbText(entry.TTFBMS), durationMS, entry.InputTokens, entry.OutputTokens,
		entry.CacheReadTokens, tokenOrDash(entry.RequestID),
	)
	if entry.Status >= 400 {
		logger.Warn(msg, attrs...)
		return
	}
	logger.Info(msg, attrs...)
}

func baseLogAttrs(entry gateway.LogEntry, component string, durationMS int64) []any {
	return []any{
		"request_id", entry.RequestID,
		"model", entry.Model,
		"protocol", entry.Protocol,
		"policy_id", entry.PolicyID,
		"upstream_id", entry.UpstreamID,
		"attempts", entry.Attempts,
		"status", entry.Status,
		"duration_ms", durationMS,
		"component", component,
		"_svclog_raw", true,
	}
}

func isEarlyRejectCode(code string) bool {
	switch code {
	case "unauthorized", "not_found", "invalid_request", "capability_unsupported", "disabled", "rate_limit_exceeded":
		return true
	default:
		return false
	}
}

func rejectSourceOf(entry gateway.LogEntry) string {
	if entry.RejectSource != "" {
		return entry.RejectSource
	}
	switch entry.Error {
	case "not_found":
		return "resolve"
	case "capability_unsupported", "disabled", "rate_limit_exceeded":
		return "policy"
	default:
		return "proxy"
	}
}

func tokenOrDash(s string) string { return svclog.QuoteToken(s) }

func protocolOrDash(p domain.Protocol) string {
	if p == "" {
		return "-"
	}
	return string(p)
}

func ttfbText(v *int64) string {
	if v == nil {
		return "-"
	}
	return strconv.FormatInt(*v, 10)
}
```

- 说明：`fmt.Sprintf` 先在本地把模板渲染成 `msg` 再传给 `logger.Info/Warn/Error(msg, attrs...)`，**严禁把含 `%s` 的模板字符串直接传给 `logger.Info`**（否则配合 `_svclog_raw` 会把字面 `%s` 原样写进 ring `Message`）。
- `_svclog_raw` 被 `Tee` 剥离后不会出现在 stdout JSON；ring 的 `Attrs` 里保留 `request_id`/`model` 等结构化键（不含 `component` 和 `_svclog_raw`；注意 `baseLogAttrs` 写入 `Attrs["model"]` 的是原始 `entry.Model`，空值时 `Attrs["model"]` 为空串 `""`，只有 `message` 模板参数经 `tokenOrDash` 变成 `-`），`Message` 精确等于上面模板渲染结果。
- **严禁**在 `baseLogAttrs` 中添加 `"upstream_url"` key 或其值——`httpapi_test.go:95` 把 `"upstream_url"` 字符串列入禁词列表。URL 已经由 `proxy` 的 `→` 行负责展示（`proxy` 走 `DebugSink` 直推 ring，不进 stdout JSON，二者互补）。
- `tokenOrDash(s)` 直接调 `svclog.QuoteToken(s)`（空串/`"-"`→`"-"`，无空白无引号原样，含空白或引号 `strconv.Quote`）；`protocolOrDash(p)` 空串返回 `"-"` 否则 `string(p)`；`ttfbText(v)` 为 nil 返回 `"-"` 否则 `strconv.FormatInt(*v, 10)`。`protocol` 业务 attr 在 `baseLogAttrs` 里传 `entry.Protocol`（`domain.Protocol` 底层 string，`slog` 序列化为 `"openai_chat"` 等）。

四个分支定义（从上到下第一个命中即执行并 return）：

| 分支 | 命中条件 | slog 方法（决定 ring `level`） | `component`（决定 ring `source`） | 精确 `msg` 模板（作为 `record.Message` 传入 slog） |
| --- | --- | --- | --- | --- |
| **Branch C：客户端取消/写入中断** | `entry.Error == "client_canceled"` 或 `entry.Error == "client_write"` | `logger.Info` → ring `info` | `"proxy"` | `gateway request canceled model=%s upstream=%s policy=%s attempts=%d duration_ms=%d request_id=%s reason=%s` |
| **Branch A：早期请求/策略拒绝（未发起真实上游尝试）** | `entry.Attempts == 0` 且 `entry.Error` 在 6 个白名单码内：`unauthorized`、`not_found`、`invalid_request`、`capability_unsupported`、`disabled`、`rate_limit_exceeded` | `logger.Warn` → ring `warn` | `rejectSourceOf(entry)`：`entry.RejectSource` 非空用之，否则 `not_found`→`"resolve"`，`capability_unsupported`/`disabled`/`rate_limit_exceeded`→`"policy"`，其余→`"proxy"` | `← reject model=%s status=%d reason=%s protocol=%s attempts=%d duration_ms=%d request_id=%s` |
| **Branch B：上游/内部失败终态** | `entry.Error != ""` 或 `entry.Status >= 500`（且不命中 C、A） | `logger.Error` → ring `error` | `"proxy"` | `gateway request failed model=%s upstream=%s policy=%s status=%d error=%s attempts=%d duration_ms=%d request_id=%s` |
| **Branch E：网关转发完成（正常 2xx 或普通 4xx 透传）** | 其余全部（`entry.Error == ""` 且 `entry.Status < 500`，含 2xx 成功与上游 4xx 原样透传） | `entry.Status >= 400` 用 `logger.Warn`（ring `warn`），否则 `logger.Info`（ring `info`） | `"proxy"` | `gateway request completed model=%s upstream=%s policy=%s mode=%s protocol=%s status=%d stream=%t attempts=%d ttfb_ms=%s duration_ms=%d input_tokens=%d output_tokens=%d cache_read_tokens=%d request_id=%s` |

各分支 `msg` 模板参数与 `baseAttrs` 补充项（上方完整代码已落地；以下逐项参数说明供核对，其中 `baseAttrs` 即 `baseLogAttrs(entry, component, durationMS)` 返回值）：

- **Branch C**：`model`=`tokenOrDash(entry.Model)`、`upstream`=`tokenOrDash(entry.UpstreamName)`、`policy`=`tokenOrDash(entry.PolicyName)`、`attempts`=`entry.Attempts`、`duration_ms`=`entry.Duration.Milliseconds()`、`request_id`=`tokenOrDash(entry.RequestID)`、`reason`=`entry.Error`（仅 `client_canceled` 或 `client_write` 枚举码）。`attrs` 直接传 `baseAttrs`（不追加 `"error"` attr），stdout 为 `"level":"INFO"`。
- **Branch A**：`model`=`tokenOrDash(entry.Model)`、`status`=`entry.Status`、`reason`=`entry.Error`（Branch A 白名单内 6 个安全枚举码之一）、`protocol`=`protocolOrDash(entry.Protocol)`、`attempts`=`entry.Attempts`（恒 0）、`duration_ms`=`entry.Duration.Milliseconds()`、`request_id`=`tokenOrDash(entry.RequestID)`。`attrs` 直接传 `baseAttrs`（其中 `component` 用 `rejectSourceOf(entry)`）。
- **Branch B**：`reasonCode` 计算规则：`entry.Error != ""` 时取 `entry.Error`，为空时取 `"status_" + strconv.Itoa(entry.Status)`。模板实参依次为：`model`=`tokenOrDash(entry.Model)`、`upstream`=`tokenOrDash(entry.UpstreamName)`、`policy`=`tokenOrDash(entry.PolicyName)`、`status`=`entry.Status`、`error`=`tokenOrDash(reasonCode)`（无空白的枚举码原样输出，含空白的异常值自动加双引号保护格式）、`attempts`=`entry.Attempts`、`duration_ms`=`entry.Duration.Milliseconds()`、`request_id`=`tokenOrDash(entry.RequestID)`。`attrs` 在 `baseAttrs` 末尾追加 `"error", reasonCode`（保证 stdout 的 `"error"` 字段非空）。`logger.Error(msg, attrs...)` 自动输出 `"level":"ERROR"`，满足 `httpapi_test.go:102`。
- **Branch E**：`model`=`tokenOrDash(entry.Model)`、`upstream`=`tokenOrDash(entry.UpstreamName)`、`policy`=`tokenOrDash(entry.PolicyName)`、`mode`=`tokenOrDash(entry.Mode)`（无空格 mode 原样，空则 `-`）、`protocol`=`protocolOrDash(entry.Protocol)`、`status`=`entry.Status`、`stream`=`entry.Stream`、`attempts`=`entry.Attempts`、`ttfb_ms`=`ttfbText(entry.TTFBMS)`、`duration_ms`=`entry.Duration.Milliseconds()`、`input_tokens`=`entry.InputTokens`、`output_tokens`=`entry.OutputTokens`、`cache_read_tokens`=`entry.CacheReadTokens`、`request_id`=`tokenOrDash(entry.RequestID)`。共 **14 个动词、14 个实参**（`%s`×7 依次为 `model`/`upstream`/`policy`/`mode`/`protocol`/`ttfb_ms`/`request_id`，`%d`×6 依次为 `status`/`attempts`/`duration_ms`/`input_tokens`/`output_tokens`/`cache_read_tokens`，`%t`×1 为 `stream`），实现时严格按上面列出的 14 个参数先后顺序传入，并在单测里断言 `!strings.Contains(msg, "%!")` 兜底抓漏参或错序。

完整真实示例：
- 正常 200 完成（`level="info"`, `source="proxy"`）：
  ```
  gateway request completed model=chat-main upstream=kimi-main policy=主力分组 mode=weighted_round_robin protocol=openai_chat status=200 stream=true attempts=1 ttfb_ms=286 duration_ms=1240 input_tokens=42 output_tokens=118 cache_read_tokens=0 request_id=019b8f2c-7a10-7c11-9a3e-112233445566
  ```
- 下游密钥错误（`level="warn"`, `source="proxy"`）：
  ```
  ← reject model=- status=401 reason=unauthorized protocol=openai_chat attempts=0 duration_ms=0 request_id=019b8f2c-7a10-7c11-9a3e-112233445566
  ```
- 模型不存在（`level="warn"`, `source="resolve"`）：
  ```
  ← reject model=- status=404 reason=not_found protocol=anthropic attempts=0 duration_ms=1 request_id=019b8f2c-7a10-7c11-9a3e-112233445566
  ```
- 无可用上游重试耗尽（`level="error"`, `source="proxy"`）：
  ```
  gateway request failed model=chat-main upstream=kimi-main policy=主力分组 status=503 error=no_available_upstream attempts=3 duration_ms=1520 request_id=019b8f2c-7a10-7c11-9a3e-112233445566
  ```
- 客户端主动取消流式响应（`level="info"`, `source="proxy"`）：
  ```
  gateway request canceled model=chat-main upstream=kimi-main policy=主力分组 attempts=1 duration_ms=530 request_id=019b8f2c-7a10-7c11-9a3e-112233445566 reason=client_canceled
  ```

**为什么这样不会刷屏或重复**：一次请求只有一条 `SlogLogger` 终态行（Branch A/B/C/E 四选一）；中间每次上游尝试各有 `policy` 选定行、`→` 行、`←` 行，若重试额外有 `↻ retry` 行。这与 Upstream「正向 `resolve` + `→` + `←`」的节奏一致，只是把 Relay 的 token/TTFT/请求级汇总附加为一行紧凑终态记录（也是 `reqlog` PG 落库对应的信息浓缩，方便运维在单流内一眼核对 `status`、`attempts`、`ttfb_ms` 与 tokens）。

### 7.4 `http` 来源：管理面访问日志（`backend/httpapi/request_log.go`）

改造现存 `RequestLogger(log *slog.Logger, next http.Handler)`（`request_log.go:10-27`），**函数签名不变**（`main.go:94` 已用 `httpapi.RequestLogger(log, management.Handler())` 包住管理面 handler，自动覆盖所有 `/admin/*` 包括 CRUD、鉴权 401（`adminapi/admin.go:92-102` `requireBearer` 在 `RequestLogger` 内层，401 返回后由 `RequestLogger` 捕获状态码并打 warn））。

1. **跳过路径（精确相等比较 `r.URL.Path`，不含 query 字符串）**：`r.URL.Path` 等于以下 4 个之一时直接 `next.ServeHTTP(w, r); return`，不打日志：
   - `/healthz`
   - `/livez`
   - `/metrics`
   - `/admin/logs/service`（**核心防自刷屏规则**：日志页每 1.5s 轮询一次 `GET /admin/logs/service`，若记录这条请求就会「拉日志→产生拉日志的日志→再拉→无限自增刷屏」！管理面 `GET /admin/logs/requests`（PG 请求日志查询）**不跳过**，只有它低频由用户点按钮触发；服务日志轮询是唯一高频自反馈源）
   - 同时 `svclog/tee.go` 的 `skippedPath` 也包含同样 4 个路径（见 3.4 节第 6 条）作为**第二层防线**：即使将来有别处 slog 带 `path` 属性打日志，`Tee` 也会拦截这 4 个路径进 ring。
2. **消息模板与字段顺序**：`fmt.Sprintf("%s %s → %d (%s)", r.Method, cleanPath, writer.status, elapsed.Round(time.Millisecond))`（与 Upstream `main.go` 管理面日志格式逐字一致）。
   - `cleanPath`：`strings.NewReplacer("\r", "", "\n", "").Replace(r.URL.Path)`。Go 标准库 `r.URL.Path` 本身不含 `?` 后的 `RawQuery`（`request_log_test.go` 请求 `"/admin/upstreams?secret=value"` 已验证 `r.URL.Path` 为 `"/admin/upstreams"`），因此天然不含 query 中的 token/key 参数；去掉 `\r`/`\n` 可防 `%0a` 解码后的换行注入。`elapsed` 的 `Duration.String()` 自动选合适单位（`0s`、`2ms`、`1.235s`）。
3. **level 规则**：`writer.status >= 400` → `slog.LevelWarn`（ring `level="warn"`）；`writer.status < 400`（含 200/201/204/304）→ `slog.LevelInfo`（ring `level="info"`）。修正现存 `request_log.go` 固定 `slog.LevelInfo` 导致管理端 401/500 也记为 info 的偏差。
4. **import 与完整替换代码**：`backend/httpapi/request_log.go` 在现有 import（`"log/slog"`、`"net/http"`、`"time"`）基础上新增 `"fmt"` 与 `"strings"`。`RequestLogger` 与 `statusWriter` 完整替换为：

   ```go
   func RequestLogger(log *slog.Logger, next http.Handler) http.Handler {
   	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
   		logger := log
   		if logger == nil {
   			logger = slog.Default()
   		}
   		switch r.URL.Path {
   		case "/healthz", "/livez", "/metrics", "/admin/logs/service":
   			next.ServeHTTP(w, r)
   			return
   		}
   		started := time.Now()
   		writer := &statusWriter{ResponseWriter: w, status: http.StatusOK}
   		next.ServeHTTP(writer, r)
   		level := slog.LevelInfo
   		if writer.status >= http.StatusBadRequest {
   			level = slog.LevelWarn
   		}
   		cleanPath := strings.NewReplacer("\r", "", "\n", "").Replace(r.URL.Path)
   		elapsed := time.Since(started)
   		msg := fmt.Sprintf("%s %s → %d (%s)", r.Method, cleanPath, writer.status, elapsed.Round(time.Millisecond))
   		logger.LogAttrs(r.Context(), level, msg,
   			slog.String("component", "http"),
   			slog.Bool("_svclog_raw", true),
   			slog.String("method", r.Method),
   			slog.String("path", r.URL.Path),
   			slog.Int("status", writer.status),
   			slog.Int64("duration_ms", elapsed.Milliseconds()),
   		)
   	})
   }

   type statusWriter struct {
   	http.ResponseWriter
   	status      int
   	wroteHeader bool
   }

   func (w *statusWriter) WriteHeader(status int) {
   	if w.wroteHeader {
   		return
   	}
   	w.wroteHeader = true
   	w.status = status
   	w.ResponseWriter.WriteHeader(status)
   }
   ```
   - 保留 `"method"`、`"path"`、`"status"`、`"duration_ms"` 结构化 attr：满足 `request_log_test.go:25` 对 stdout JSON 中 `"path":"/admin/upstreams"` 的断言（同时满足该测试对 `/healthz`、`/admin/logs/service` 零输出断言）。
   - nil 日志器防御（定死写法，与上面完整代码块同步）：上面完整代码块已内置 `logger := log; if logger == nil { logger = slog.Default() }` 与 `logger.LogAttrs(...)`，逐字复制即包含该防御（`main.go` 传入非空 `log`，测试传 `nil` 时回退默认 logger 不 panic）。
   - `"component"` 设 `"http"` → ring `source = "http"`；`_svclog_raw` 使 ring `Message` 精确等于 `msg`（不带 `method=... path=...` 重复尾），而 stdout JSON 保留全部结构化字段（只剥离 `_svclog_raw`；`component` 会留在 stdout JSON 里，现有测试对多余 key 不做禁止，无影响）。

实例：
```
GET /admin/upstreams → 200 (2ms)          （level=info, source=http）
POST /admin/policies/dry-run → 200 (4ms)   （level=info, source=http）
GET /admin/policies → 401 (1ms)            （level=warn, source=http）
```

### 7.5 `server` 来源：服务器生命周期与运行时内部事件

| 事件 | source | level | 位置与方式（`backend/cmd/server/main.go`） | ring 中 `message` 实际形态 |
| --- | --- | --- | --- | --- |
| 进程监听启动 | `server` | `info` | `main.go:101` 现存 `log.Info("listening", "plane", plane, "addr", server.Addr)` 原样保留（无 `component` attr → `Tee` 默认 source `"server"`；`attrs` 非空走 `Tee` 的 `formatAttrsMessage` 字典序拼尾） | `listening addr=0.0.0.0:8080 plane=admin`（key 按字母序 `addr` 在 `plane` 前）与 `listening addr=0.0.0.0:8081 plane=gateway`（端口以实际配置为准） |
| 优雅关闭开始 | `server` | `info` | `main.go:118` 现存 `log.Info("shutting down")` 原样保留（无 attrs → `Message` 原样） | `shutting down` |
| 服务异常退出 | `server` | `error` | `main.go:36` 现存 `log.Error("server exited", "error", err)` 原样保留（`error` 为 `error` 接口值，`Tee` 新 `applyAttr` 规则将其字符串化为 `err.Error()` 而非 `{}`，再经 `strconv.Quote` 包含有空格的文本） | `server exited error="listen tcp :8080: bind: address already in use"`（具体错误以运行时为准） |
| `net/http` 服务器内部错误与 panic 恢复栈 | `server` | `error` | **新增（改 `main.go:96-97`）**：给 `adminServer` 与 `gatewayServer` 两个字面量各加字段 `ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelError),`（`log` 是 `main.go:33` 的 `*slog.Logger`，`log.Handler()` 是 `*slog.Logger` 现存方法；标准库 `slog.NewLogLogger(h slog.Handler, level slog.Level) *log.Logger` 真实存在） | 无 `component` → `source="server"`，`level="error"`。若消息带调用栈含 `\n` 换行且无额外 attrs，`Message` 原样保留多行栈信息在单流展开（Go `net/http` panic 栈只含源码函数名/文件行号/寄存器地址，不含 HTTP Header 或 API Key） |
| 跨实例设置同步失败（PG 暂时不可用）与恢复 | `server` | `warn` / `info` | `backend/settings/service.go` `SyncOnce` 状态迁移式节流（见 8.2 节，明确设 `"component", "server"`） | `settings sync deferred error="..."`（warn）与 `settings sync recovered`（info，无 attrs 时纯文本） |

关于 std `log` 接管（Upstream `CaptureStdLog`）：Relay 全仓非测试 `.go` 文件中没有任何文件 import 标准库 `"log"`（已 grep `'"log"'` 零命中，只 import `"log/slog"`），设置 `slog.SetDefault(log)`（`main.go:34` 现存）已覆盖全部 slog 日志。不再引入 `log.SetOutput` 接管，避免把 `slog` 双写一遍造成 ring 重复条目。这是与 Upstream 的差异点，属于有依据的适配而非遗漏。


---

## 八、决策 3（唯一结论）：后端日志事件目录（下）——设置、DB/Redis、chat、策略工具与防刷屏

### 8.1 设置应用与参数变更（`source="proxy"`，对齐 Upstream `applied settings`）

代码位置：`backend/settings/service.go`（已 import `"log/slog"`、`"sync/atomic"`、`"time"`、`"context"`，只需在 stdlib import 块新增 `"strings"`，无第三方依赖）。参照 Upstream `main.go:276/283`：上游运行参数变更归 `proxy` source，成功 `info`、失败 `warn`，正文展示当前生效的非敏感参数状态。

| 触发场景 | 精确代码位置 | slog 调用（均带 `"component", "proxy"`） | ring `level` | ring `message`（预拼固定 8 键字典序字符串，经 `_svclog_raw` 原样入 ring） |
| --- | --- | --- | --- | --- |
| 参数校验失败 | `Apply`（`service.go:61-78`）中 `if err := Validate(in, s.managementKey); err != nil` 块内 `return` 前 | `slog.Warn("apply settings failed", "component", "proxy", "error", safeLogText(err), "stage", "validate")` | `warn` | `apply settings failed error="..." stage=validate`（`error` 值含空格由 `Tee` 自动加双引号并去换行） |
| 持久化失败已回滚内存快照 | `Apply` 中 `if err != nil`（`s.repo.Update` 失败）块内、`s.current.Store(&previous)` 回滚之后 `return` 前 | `slog.Warn("apply settings failed", "component", "proxy", "error", safeLogText(err), "stage", "persist")` | `warn` | `apply settings failed error="..." stage=persist` |
| 本地管理 API 保存并应用成功 | `Apply` 末尾 `s.current.Store(&next)`（76-77 行）之后、`return next, nil` 之前 | 调下述统一的 `logAppliedSettings("local", previous, next)`（新增私有函数，内部预拼 `msg` 并以 `_svclog_raw` 调 `slog.Info(msg, ...)`） | `info` | `applied settings capture_bodies=<bool> cooldown_duration_seconds=<int> cooldown_threshold=<int> gateway_key=<unchanged或changed> log_retention_days=<int> origin=local response_header_timeout_seconds=<int> stream_idle_timeout_seconds=<int>` |
| 其他实例写入 DB，本实例后台 `SyncOnce` 拉到新时间戳变更 | `SyncOnce` 中 `if next.UpdatedAt.After(current.UpdatedAt)`（`service.go:92-94`）块内、`s.current.Store(&next)` 之后 | 调 `logAppliedSettings("sync", current, next)`（`current := s.Current()` 在 91 行已存在） | `info` | 同上模板，仅 `origin=sync`（且 `gateway_key` 对比 `next.GatewayKey == current.GatewayKey` 输出 `unchanged`/`changed`） |

`logAppliedSettings` 完整新增代码（放在 `service.go` 文件末尾；包级私有函数、不挂 `Service` 接收器，内部直接用包级 `slog` 走默认 logger，使单测可用 `slog.SetDefault` 捕获；另需给 `service.go` 新增 `"fmt"` import）。**为什么这里必须用 `_svclog_raw` 预拼消息**（已在沙盒副本实测踩坑验证）：`"gateway_key"` 在 9.2 节 20 个敏感键精确集合内，`Tee` 的 `applyAttr` 会把名为 `"gateway_key"` 的普通 attr 的值替换成 `"***"`（尽管这里传的值只是 `"changed"`/`"unchanged"` 状态字面量），若直接让 `formatAttrsMessage` 拼尾就会把消息变成 `gateway_key=***` 而失去可读性。因此改为先用 `fmt.Sprintf` 按固定字典序拼好 8 段 `k=v` 得到 `msg`（`gateway_key` 段填 `changed`/`unchanged` 字面量，绝不填真实密钥），再以 `_svclog_raw: true` 发射。效果（已实测验证）：ring `Message` 与 stdout `"msg"` 均为上面精确模板（含 `gateway_key=changed`/`unchanged`）；ring `Attrs` 中的 `"gateway_key"` 键仍被脱敏为 `"***"`，stdout 结构化字段里的 `"gateway_key"` 在第三轮前曾为字面量 `"changed"`/`"unchanged"`（当时 `h.next` 收未脱敏 `record`；现已按 §14.1 同为 `"***"`，而这两个值本身只是状态枚举字面量、绝非密钥）。第三轮收尾后（§14.1），ring `Attrs` 与 stdout 结构化字段 `"gateway_key"` 均为 `"***"`，ring `Message` 与 stdout `msg` 保留 `gateway_key=changed`/`unchanged` 状态字面量，既保留正文状态可读性又绝不泄漏密钥。完整代码：

```go
func logAppliedSettings(origin string, prev, next Settings) {
	gwKeyState := "unchanged"
	if next.GatewayKey != prev.GatewayKey {
		gwKeyState = "changed"
	}
	cooldownSec := int(next.CooldownDuration / time.Second)
	headerSec := int(next.ResponseHeaderTimeout / time.Second)
	idleSec := streamIdleSeconds(next.StreamIdleTimeout)
	msg := fmt.Sprintf(
		"applied settings capture_bodies=%t cooldown_duration_seconds=%d cooldown_threshold=%d gateway_key=%s log_retention_days=%d origin=%s response_header_timeout_seconds=%d stream_idle_timeout_seconds=%d",
		next.CaptureBodies, cooldownSec, next.CooldownThreshold, gwKeyState, next.LogRetentionDays, origin, headerSec, idleSec,
	)
	slog.Info(msg,
		"component", "proxy",
		"capture_bodies", next.CaptureBodies,
		"cooldown_duration_seconds", cooldownSec,
		"cooldown_threshold", next.CooldownThreshold,
		"gateway_key", gwKeyState,
		"log_retention_days", next.LogRetentionDays,
		"origin", origin,
		"response_header_timeout_seconds", headerSec,
		"stream_idle_timeout_seconds", idleSec,
		"_svclog_raw", true,
	)
}
```

注：`"component", "proxy"` 会被 `Tee` 提取为 ring `Source="proxy"` 且不进 `Attrs`；`"_svclog_raw", true` 在 stdout 前被剥离、在 ring 中触发 `metadata.raw=true` 且不留在 `Attrs`；其余 8 个业务 attr 键名与 `settings.Input` 的 JSON 字段 `settings.go:30-36` 一致（其中 `"gateway_key"` 在 ring `Attrs` 与 stdout 结构化字段里现均为 `"***"`（§14.1），断言 `Attrs`/stdout 字段为 `"***"` 且 ring `Message` 与 stdout `msg` 里的 `gateway_key=changed` 保留即可）。各 attr 含义核对：
- `"capture_bodies", next.CaptureBodies`（`bool`）
- `"cooldown_duration_seconds", int(next.CooldownDuration / time.Second)`（`CooldownDuration` 为 `time.Duration`，`settings.go:20` 已核实）
- `"cooldown_threshold", next.CooldownThreshold`（`int`，`settings.go:19`）
- `"gateway_key", gwKeyState`（字符串常量 `"unchanged"` 或 `"changed"`，`gwKeyState` 在 `next.GatewayKey != prev.GatewayKey` 时取 `"changed"`，否则 `"unchanged"`）
- `"log_retention_days", next.LogRetentionDays`（`int`，`settings.go:23`）
- `"origin", origin`（`"local"` 或 `"sync"`）
- `"response_header_timeout_seconds", int(next.ResponseHeaderTimeout / time.Second)`（`settings.go:21` `time.Duration`）
- `"stream_idle_timeout_seconds", streamIdleSeconds(next.StreamIdleTimeout)`（`streamIdleSeconds` 是 `backend/settings/settings.go` 内现存私有函数，`settings.go:55` 已核实 `DefaultStreamIdleTimeout` 回退逻辑，用它可使日志显示值与 UI 看到的生效秒数一致）

`safeLogText` 完整新增代码（放在 `service.go` 文件末尾；`strings` 需加入 `service.go` import 块，并新增 `"strings"`）：

```go
func safeLogText(err error) string {
	if err == nil {
		return ""
	}
	s := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(err.Error())
	runes := []rune(s)
	if len(runes) > 200 {
		runes = runes[:200]
	}
	return string(runes)
}
```

红线：**绝不**把 `in`（`settings.Input`）、`next`（`Settings`）整体或 `next.GatewayKey` 字段值传给 slog（`Settings.GatewayKey` 在 `settings.go:18` 含明文网关密钥，`json:"gateway_key"` 标签不阻止 slog 默认反射打印结构体字段！只能用上述显式逐字段白名单方式打标量）。同时绝不在管理 API 的 `PUT /admin/settings` handler 层重复打第二条设置日志（`adminapi/system.go` 的 `putSettings` 只调 `Settings.Apply` 不加日志，避免一次 PUT 出现两行设置变更）。

### 8.2 DB 异常/熔断恢复与 Redis 限速降级/恢复（`source` 以 `misc` 为主，跨实例设置同步异常在 `server`）

#### A. `server` source：跨实例设置同步故障与恢复（顺带修复原先 `slog.Debug` 被丢弃问题）

在 `settings.Service` 结构体（`service.go:14`）新增字段（「新增」）：`syncFailing atomic.Bool`（`sync/atomic` 已在 `service.go:7` 导入）。

- 修改 `SyncOnce`（`service.go:82-96`）：
  ```go
  func (s *Service) SyncOnce(ctx context.Context) error {
      next, err := s.repo.Get(ctx)
      if err != nil {
          if s.syncFailing.CompareAndSwap(false, true) {
              slog.Warn("settings sync deferred", "component", "server", "error", safeLogText(err))
          }
          return err
      }
      if s.syncFailing.CompareAndSwap(true, false) {
          slog.Info("settings sync recovered", "component", "server")
      }
      s.applyMu.Lock()
      defer s.applyMu.Unlock()
      current := s.Current()
      if next.UpdatedAt.After(current.UpdatedAt) {
          s.current.Store(&next)
          logAppliedSettings("sync", current, next) // 包级私有函数，签名见 8.1 节
      }
      return nil
  }
  ```
  `logAppliedSettings` 与 `safeLogText` 均为 8.1 节定义的包级私有函数；`Apply` 与 `SyncOnce` 内的所有 `slog.Warn`/`slog.Info` 一律直接用包级 `slog`（`main.go:34` 已 `slog.SetDefault(log)`，运行期包级 `slog` 与注入的 `log` 共用同一个 `Tee` handler，且单测 `slog.SetDefault` 能直接捕获）。`logAppliedSettings` 的 `Message` 由函数内 `fmt.Sprintf` 预拼（固定 8 键字典序，`_svclog_raw` 使 `Tee` 原样写入 `record.Message` 不再二次拼尾），`component` 被提取为 `Source="proxy"` 不进入正文。
- 修改 `StartSync`：把 `service.go:111-116` 整块（含 `pollCtx, cancel := ...` 到 `if err != nil { ... }` 共 6 行）原样替换为以下 3 行（必须保留 `cancel()` 防止 context 泄漏，并避免 `err` 声明后未使用导致编译失败）：

  ```go
			pollCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_ = s.SyncOnce(pollCtx)
			cancel()
  ```

  失败日志已移入 `SyncOnce` 的状态迁移分支（原 `slog.Debug("settings sync deferred", ...)` 不再保留：默认 level 为 info 时 debug 本就被过滤，且保留会与迁移 `warn` 重复）。效果：DB 断连第一次失败打一条 `settings sync deferred`（`warn`），持续断连期间即使每 3s 重试失败也**不再重复打**，恢复时打一条 `settings sync recovered`（`info`，除 `component` 外无业务 attrs，`Message` 为纯文本 `settings sync recovered`）。DB 连接池驱动内部日志不接管。

#### B. `misc` source：PG 熔断开合（`backend/store/store.go:67-87`）

现状核实：`NotePGFailure`/`NotePGSuccess` 被 `store/cursor.go`、`store/policy.go`、`store/routes.go`、`runtime/hotpath.go` 等多处真实调用，**不是死代码**，但函数体里目前**没有任何日志**。在这两处加日志即自动覆盖所有真实 PG 故障路径，无需逐个调用点改：

- 在 `store/store.go` import 块新增 `"log/slog"`。
- 新增包内私有 helper `pgLogError(err error) string`（去 `\r`/`\n` 为空格，截断 200 rune；忽略 `nil`）。
- `NotePGFailure`（`store.go:67-82`）：在 CAS 成功分支 `if s.pgCircuitUntil.CompareAndSwap(cur, until) {` 内的 `return` 之前添加：
  ```go
  slog.Warn("pg circuit open; using local snapshots", "component", "misc", "cooldown_ms", int64(pgCircuitCooldown/time.Millisecond), "error", pgLogError(err))
  ```
  - ring `source="misc"`、`level="warn"`；`pgCircuitCooldown` 常量为 `2 * time.Second`（`store.go:56`），`cooldown_ms` 恒输出 `2000`。
  - 节流由现有 CAS 保证：同一个 2s 熔断冷却窗口内多次并发失败 `CompareAndSwap(cur, until)` 因 `now < cur` 直接 return（`store.go:74-76`），**只有熔断真正从闭合切到开启的那一次**才输出 warn，天然不会刷屏。
  - ring `message` 形态：`pg circuit open; using local snapshots cooldown_ms=2000 error="..."`（`cooldown_ms` 字母序在 `error` 前）。
- `NotePGSuccess`（`store.go:85-87`）：把原单行 `s.pgCircuitUntil.Store(0)` 改为：
  ```go
  if s.pgCircuitUntil.Swap(0) != 0 {
      slog.Info("pg circuit closed; primary store recovered", "component", "misc")
  }
  ```
  - `atomic.Int64.Swap(0)` 是标准库原子方法（Go 1.25）；只有熔断之前确实开启（值非 0）时才打一条恢复日志，平时海量正常 PG 查询每次调 `NotePGSuccess` **一条日志都不打**。ring `source="misc"`、`level="info"`、`message="pg circuit closed; primary store recovered"`。

#### C. `misc` source：Redis 限速后端降级与恢复（`backend/ratelimit/limiter.go`）

现状核实：`Limiter`（`limiter.go:45-48`）字段为 `backend cache.Backend` 与 `shards`；`Acquire` 在 **136** 行 `count, allowed, ok := l.redisCount(...)` 后在 137 行 `if !ok {` 回退 `localAcquire`（138 行），原先完全无日志；`redisCount` 在 `l.backend == nil` 时返回 `ok=false`（`redisCount` 函数体 151-153 行）。另外 `cache.Eval`（`cache/eval.go:7-11`）只识别未导出的具体类型 `*redisBackend`，对其他 `cache.Backend` 实现一律返回 `cache.ErrMiss`（所以 `limiter_test.go:17` 的 `nonRedisBackend` 在 `Acquire` 中必然走 `ok=false` 降级分支，这一点在第十一节单测设计中直接使用）。

改造步骤：
1. `limiter.go` import 块新增 `"log/slog"` 与 `"sync/atomic"`（`"sync"` 已有）。
2. `Limiter` 结构体新增字段（「新增」）：`redisFallback atomic.Bool`。
3. 在 `limiter.go` 新增私有方法（「新增」，抽成方法便于纯内存单测直接驱动成功/失败状态迁移，无需真实 Redis）：
   ```go
   func (l *Limiter) noteRedisResult(ok bool) {
       if l.backend == nil {
           return
       }
       if !ok && l.redisFallback.CompareAndSwap(false, true) {
           slog.Warn("redis rate limit unavailable; falling back to local rpm", "component", "misc")
       } else if ok && l.redisFallback.CompareAndSwap(true, false) {
           slog.Info("redis rate limit recovered; using redis rpm", "component", "misc")
       }
   }
   ```
   并在 `Acquire` 的 136 行 `count, allowed, ok := l.redisCount(ctx, downstreamID, minute, rpm)` 与 137 行 `if !ok {` 之间插入一行调用：`l.noteRedisResult(ok)`。
   - **必须先判 `l.backend != nil`（即 `noteRedisResult` 首行 guard）**：未配置 Redis 的纯本地部署（`backend == nil`）属于正常架构而非故障，绝不打降级告警。
   - 状态迁移 CAS 节流：降级持续期间成千上万次请求只打第一条 `redis rate limit unavailable; falling back to local rpm`（`warn`），Redis 恢复第一次成功探测打一条 `redis rate limit recovered; using redis rpm`（`info`）。两条均不带 `downstreamID` attr（全局状态描述，避免多下游同时降级刷多条不同 id 的消息），`Message` 原样为上述固定短语（无 attrs → `Tee` 不拼尾）。
4. 不改动 `Acquire` 返回值与 `localAcquire` 降级逻辑。

#### D. `misc` source：`reqlog` 写库与清理告警（现有 slog 保留并统一归类）

现状：`reqlog` 是全仓唯一已有 `Warn` 落 ring 的包，但因没传 `component`，落 ring 后 `source` 全是默认 `"server"`，且 `error` 为 `error` 接口在旧 `Tee` 下序列化成 `{}`。本次保留原有调用与级别，只统一补 `"component", "misc"`，并借 3.4 节 `Tee` 的 `error` 接口字符串化与 `k=v` 拼尾规则使其在 ring 中可读：

| 文件与行号（现存） | 改造后的 `Warn` 调用 | ring `level` / `source` | ring `message` 形态示例 |
| --- | --- | --- | --- |
| `reqlog/writer.go:119` | `w.logger.Warn("request log queue full; dropping new logs", "component", "misc", "dropped", dropped)` | `warn` / `misc` | `request log queue full; dropping new logs dropped=3`（`dropped` 本身有现成节流，原节流逻辑不动） |
| `reqlog/writer.go:201` | `w.logger.Warn("request log batch failed", "component", "misc", "error", "repository is nil", "requests", len(batch))` | `warn` / `misc` | `request log batch failed error="repository is nil" requests=10` |
| `reqlog/writer.go:206` | `w.logger.Warn("request log batch failed", "component", "misc", "error", err, "requests", len(batch))` | `warn` / `misc` | `request log batch failed error="..." requests=10`（`error` 自动字符串化，`requests` 字母序排在其后） |
| `reqlog/writer.go:246` 与 `:251` | `w.logger.Warn("request log close timed out", "component", "misc", "queued", len(w.ch))` | `warn` / `misc` | `request log close timed out queued=2` |
| `reqlog/janitor.go:73` | `j.logger.Warn("request log retention cleanup failed", "component", "misc", "error", err)` | `warn` / `misc` | `request log retention cleanup failed error="..."` |

兼容性验证：`reqlog/writer_test.go:90` 使用纯 `slog.NewTextHandler` 直接作为 `w.logger`（不经 `Tee`），断言 `strings.Count(logs.String(), "queue full") == 2`——上面只多加了 `"component", "misc"` 键值，`msg` 未变，计数仍精确为 2，测试原样通过。

#### E. 其他存储/缓存包说明

`backend/cache`、`backend/affinitypin` 当前非测试代码中均无 slog 调用（已 grep 核实）。它们的 Redis 读失败会回源 PG 或退化本地行为，**不额外为每次缓存 miss 打日志**（否则每次请求都会刷缓存行冲垮 2000 容量）。Redis 侧可观测面统一由上面的「限速后端降级/恢复」+「设置同步异常/恢复」（PG）承担，覆盖面完整且频率受控。

### 8.3 `chat` 来源：对话页/chat 业务事件（`backend/chat/service.go`）

`chat` 请求内部经由 `ServeChat`（`gateway.go:690` 调 `s.serveWithSource(writer, request, protocol.For(proto), "chat")`）会完整走 `gateway` 与 `proxy` 流程，因此它已经有 `policy` 选路行、`proxy` 的 `→`/`←` body 行和 `SlogLogger` 网关终态行（这些 source 分别为 `policy`/`proxy`）。`chat` source 专门补充**对话页业务层视角**的事件，用同一个 `request_id` 即可互相关联。

**import 变更**：`chat/service.go` 现存 import（`context`、`encoding/json`、`errors`、`fmt`、`strings`、`time`、`unicode/utf8` 及若干内部包）里**没有** `"log/slog"` 和 `"strconv"`，需新增这两个标准库 import；**不需要**引入 `svclog`。

**通道 S 普通 slog 铁律（再强调）**：以下 4 个事件全部是普通 slog（不带 `_svclog_raw`），attr 字符串值**一律直接传原始字符串**（`route.Downstream.Name`、`upstreamName`、`id`、`requestID` 等），**严禁调用 `svclog.QuoteToken` 或 `strconv.Quote` 预加引号**！因为 `Tee.formatAttrValue` 已内置完整规则：空串输出 `-`、含空白或双引号的字符串自动 `strconv.Quote`、纯 token 原样输出。预加引号会被二次转义导致前端 `model=`/`upstream=` 下拉提取值带引号而筛不中。

只需新增 **1 个私有文本清洗函数**与 **1 个私有方法**（均标注「新增」，放在 `chat/service.go` 底部）：

```go
func chatLogText(s string) string {
    s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
    r := []rune(s)
    if len(r) > 200 {
        r = r[:200]
    }
    return string(r)
}

func (s *Service) logChatTurnFailed(model, upstream, sessionID, proto string, status int, durationMS int64, requestID, cause string) {
    slog.Warn("chat turn failed",
        "component", "chat",
        "model", model,
        "upstream", upstream,
        "session_id", sessionID,
        "protocol", proto,
        "status", status,
        "duration_ms", durationMS,
        "request_id", requestID,
        "error", cause,
    )
}
```

四个精确事件（行号基于基点 `bdc6c9b` 的 `chat/service.go` `Send` 方法，已逐行核对局部变量声明位置）：

| 事件与 ring `source` / `level` | 触发位置与插入点 | 精确 slog 调用 / 方法调用 |
| --- | --- | --- |
| `chat route rejected`；`source=chat`，`level=warn` | `route, err := s.validateRoute(ctx, downstreamID, proto)`（110 行）的 `if err != nil`（111-113 行）块内、`return` 前 | `slog.Warn("chat route rejected", "component", "chat", "session_id", id, "protocol", string(proto), "error", chatLogText(err.Error()))` |
| `chat capability rejected`；`source=chat`，`level=warn` | `if err := checkRequestCapabilities(route, proto, body); err != nil`（131-133 行）块内、`return` 前 | `slog.Warn("chat capability rejected", "component", "chat", "model", route.Downstream.Name, "session_id", id, "protocol", string(proto), "error", chatLogText(err.Error()))`（注意此处 `model` 同样直接传原始字符串不加引号） |
| `chat turn failed`；`source=chat`，`level=warn`（4 个调用点都插在各自 `return s.persistError(...)` **之前**） | ① 158 行 `if s.gateway == nil`（此处在 162 行 `status, response, requestID, gatewayErr := ...` **之前**，`status`/`requestID`/`upstreamName`/`durationMS` 局部变量**尚未声明**，必须显式传字面量初值）；② 170 行 `if gatewayErr != nil`（162-164 行局部变量均已声明可用）；③ 173 行 `if status < 200 \|\| status >= 300`（局部变量均可用）；④ 178 行 `if err != nil`（`parseAssistantResponse` 失败分支，局部变量均可用） | ① `s.logChatTurnFailed(route.Downstream.Name, "", id, string(proto), 0, 0, "", "gateway_not_configured")`<br>② `s.logChatTurnFailed(route.Downstream.Name, upstreamName, id, string(proto), status, durationMS, requestID, "upstream_gateway_error")`<br>③ `s.logChatTurnFailed(route.Downstream.Name, upstreamName, id, string(proto), status, durationMS, requestID, "upstream_status_"+strconv.Itoa(status))`<br>④ `s.logChatTurnFailed(route.Downstream.Name, upstreamName, id, string(proto), status, durationMS, requestID, "unparseable_response")` |
| `chat turn completed`；`source=chat`，`level=info` | `Send` 末尾 **194 行** `return []Message{user, assistant}, nil` **之前**（此时 `meta.InputTokens`/`meta.OutputTokens` 已在 181-182 行从 `usage` 填入，`upstreamName`/`requestID`/`durationMS`/`status` 均在作用域内） | `slog.Info("chat turn completed", "component", "chat", "model", route.Downstream.Name, "upstream", upstreamName, "session_id", id, "protocol", string(proto), "status", status, "duration_ms", durationMS, "input_tokens", meta.InputTokens, "output_tokens", meta.OutputTokens, "request_id", requestID)`（`meta.InputTokens`/`OutputTokens` 为 `int64`，`chat/types.go:63-64` 已核实） |

**不打印上游错误响应原文**：`chat turn failed` 的 `error` attr 只传 4 个受控原因枚举之一（`gateway_not_configured`、`upstream_gateway_error`、`upstream_status_<数字>`、`unparseable_response`），绝不传 `gatewayErrorMessage(status, response)` 或 `gatewayErr.Error()`（前者截取了上游错误响应正文，已在 `proxy` 的 `←` 行里完整脱敏展示；后者可能包含底层 URL 或请求片段）。

经 `Tee` 按 key 字典序 `sort.Strings` 排序拼尾后的**确定 ring `message` 形态**（`model=` 和 `upstream=` 均在正文中，可被「全部模型」「全部上游」下拉直接提取过滤）：

- `chat turn completed` 排序键序为 `duration_ms`、`input_tokens`、`model`、`output_tokens`、`protocol`、`request_id`、`session_id`、`status`、`upstream`：
  ```
  chat turn completed duration_ms=1240 input_tokens=42 model=chat-main output_tokens=118 protocol=openai_chat request_id=019b8f2c-7a10-7c11-9a3e-112233445566 session_id=sess-01 status=200 upstream=kimi-main
  ```
- `chat turn failed` 排序键序为 `duration_ms`、`error`、`model`、`protocol`、`request_id`、`session_id`、`status`、`upstream`（**不含** `input_tokens`/`output_tokens`，严格与上面的 attr 集合一致）：
  ```
  chat turn failed duration_ms=215 error=upstream_status_401 model=chat-main protocol=openai_chat request_id=019b8f2c-7a10-7c11-9a3e-112233445566 session_id=sess-01 status=401 upstream=kimi-main
  ```
- `chat capability rejected` 排序键序为 `error`、`model`、`protocol`、`session_id`：
  ```
  chat capability rejected error="capability vision is not supported" model=chat-main protocol=openai_chat session_id=sess-01
  ```
  （示例中 `error` 值仅作展示形态说明，实际文本取决于 `checkRequestCapabilities` 返回的错误字符串；测试断言用 `strings.HasPrefix(msg, "chat capability rejected ")`、`strings.Contains(msg, "model=chat-main")` 与 `strings.Contains(msg, "session_id=")` 而不写死错误文案。）
- `chat route rejected` 排序键序为 `error`、`protocol`、`session_id`（无 `model=`，因为路由尚未解析成功）。

### 8.4 dry-run（策略干跑/回放）取舍（唯一结论）

- 核实路由（`adminapi/admin.go`）：`POST /admin/policies/dry-run`（69 行）、`POST /admin/policies/dry-run-compare`（70 行）、`POST /admin/policies/dry-run-replay`（71 行）、`POST /admin/downstreams/{id}/dry-run`（84 行）。实现位于 `adminapi/policy_tools.go`（头部注释明确「strictly read-only... never reserves cursors」）与 `adminapi/policy_replay.go`。
- Upstream 侧没有 dry-run 对应 ring 推送（`ringlog.Push` 全仓 24 个调用点无一处属于 dry-run）。
- **唯一取舍**：dry-run **不写入** `resolve`/`policy`/`proxy` 任何业务事件到 ring，也不触发 `proxy.Attempt.Execute`，也不写入 PG `reqlog`——严格保持「干跑不伪造真实流量、不预占游标、不污染真实调用观测」的原则。dry-run 结果照旧通过管理 API 响应返回给前端 dry-run 面板展示。同时 dry-run 的 HTTP 调用本身**会**被外层 `RequestLogger` 作为一条 `http` source 记录（如 `POST /admin/policies/dry-run → 200 (3ms)`，info；失败 4xx/5xx 时 warn），使管理员在单流里能看到「有人在什么时候执行了一次 dry-run 以及耗时和成败状态」——可见性与纯净度兼得。

### 8.5 全量事件与 source 对照速查表（实现自检与测试矩阵依据）

| source（前端下拉值） | 覆盖事件 | 出现级别 | 是否含 `model=` | 是否含 `upstream=` | 主要入口通道 |
| --- | --- | --- | --- | --- | --- |
| `proxy` | `→` 请求体行、`←` 响应体行（含 SSE 原文）、`← error` 行、`↻ retry` 行、`gateway request completed`、`gateway request failed`、`gateway request canceled`、早期 body/参数/401 拒绝 `← reject`、`applied settings`、`apply settings failed` | info / warn / error 全有 | 业务行与终态行都有（早期未解析 `← reject` 为 `model=-`）；`applied settings` 无 `model=` | 上游相关行与终态行有；早期 `← reject` 与 `applied settings` 无 | 通道 P + 通道 S |
| `resolve` | 模型解析成功行；模型不存在 `← reject` | info / warn | 成功行有真实 `model=`；失败行 `model=-` | 无（此阶段未选上游） | 通道 P + 通道 S |
| `policy` | 选定上游行；下游禁用/限速/能力不支持 `← reject` | info / warn | 选定行有；拒绝行有（已解析公开模型名） | 选定行有；拒绝行无 | 通道 P + 通道 S |
| `chat` | `chat route rejected`、`chat capability rejected`、`chat turn completed`、`chat turn failed` | info / warn | `capability rejected`/`turn completed`/`turn failed` 有；`route rejected` 无（路由未成功） | `turn completed`/`turn failed` 有（失败且未选上游时为 `upstream=-`） | 通道 S |
| `http` | 管理面 HTTP 请求行 `METHOD PATH → STATUS (DUR)` | info（<400）/ warn（≥400） | 无 | 无 | 通道 S（`RequestLogger`） |
| `server` | `listening`、`shutting down`、`server exited`、`http.Server` 内部错误/恢复栈、`settings sync deferred`、`settings sync recovered` | info / warn / error 全有 | 无 | 无 | 通道 S |
| `misc` | PG 熔断开启/恢复、Redis 限速降级/恢复、`reqlog` 队列满/批次失败/关闭超时/保留清理失败 | info / warn | 无 | 无 | 通道 S |

### 8.6 跳过规则与防自刷屏全集（硬性约束清单）

| 规则类别 | 必须跳过的内容 | 实施机制与位置 |
| --- | --- | --- |
| 日志轮询自反馈（最高危） | `GET /admin/logs/service`（每 1.5s 一次） | ① `httpapi/request_log.go` `RequestLogger` 第 1 行跳过；② `svclog/tee.go` `skippedPath` 精确匹配跳过（双保险） |
| 健康检查探针 | `/healthz`、`/livez`（K8s/compose 高频探针，可能 5-10s 一次） | 同上双层跳过（注意 `AdminHandler` 外层直接挂的 `/livez`、`/metrics` 本就不经 `RequestLogger`，`Tee.skippedPath` 兜底其他带 path 的 slog） |
| Prometheus 指标抓取 | `/metrics`（抓取间隔高频） | 同上双层跳过 |
| URL query 敏感参数 | 任何 `?api_key=...&token=...&secret=...` | `RequestLogger` 只打 `r.URL.Path`（不含 RawQuery）；`proxy` `safeEndpoint` 强制剥离 query/fragment/userinfo；**任何代码禁止打印 `r.RequestURI`** |
| 请求头与 Cookie | `Authorization`、`x-api-key`、`Cookie`、`Set-Cookie`、`Proxy-Authorization`、管理端 Bearer token | 日志代码不遍历 `r.Header`/`request.Header`；body 视图按决策 4 做 20 键名脱敏 |
| 攻击者控制的未知模型名 | 未命中 `Store.Route` 的原始 `model` 字段文本 | `entry.Model` 留空（`gateway.go:267` 注释红线），模板输出 `model=-`；不打印 `Store.Route` 的 `e.Message` |
| 本机前置构造失败 | `RewriteModel`/`ApplyUpstreamBody`/`Endpoint`/`NewRequest`/`ApplyAuth` 失败 | 不发 `→`（请求根本没发出去），只在 defer 发一条 `← error ... error=<固定阶段枚举>` |
| 未抢到 HalfOpen 探针租约 | `gateway.go:416-420` `continue` 重选分支 | 尚未调 `Attempt.Execute`，不发 `→`/`←`/`policy` 行 |
| 正常高频成功路径（刻意不打日志防冲刷） | 每次 PG 查询成功、每次 Redis 计数成功、每次缓存读取、每次配置同步无变更轮询、PG 落库批次正常写入、dry-run 内部模拟选路 | 这些代码路径**一律不加 slog/Push 调用**（`NotePGSuccess` 仅在熔断开启→关闭沿打一条，`SyncOnce` 仅在时间戳变化或故障恢复时打）；保证 ring 的 2000 条容量能覆盖足够长时间的运维事件，不被心跳/SQL 冲掉 |


---

## 九、决策 4（唯一结论）：密钥与敏感信息脱敏红线（含 Upstream 是否脱敏照实核查）

### 9.1 Upstream 是否做密钥脱敏（照实核查结论）

对照 Upstream 基点 `cfebb96` 的 `W:\github.com\aceaura\model-surge-upstream\backend\proxyplane\debuglog.go`（共 167 行，全文逐行读完）：

**Upstream 完全没有 secret 键名脱敏函数，也不做密钥值正则替换。** 它只有「长文本省略 + 单字符串长度截断 + 捕获字节上限」三层体积控制：

| 机制 | 精确位置（Upstream `backend/proxyplane/debuglog.go`） | 真实规则（照实描述） |
| --- | --- | --- |
| `longTextKeys` 长文本占位 | 注释 14-15、定义 **16-24**（7 个键）；使用点 **41-43** | 7 个键为 `messages`、`input`、`instructions`、`contents`、`system`、`system_instruction`、`prompt`。仅按**原始 key 精确大小写匹配**、仅匹配请求体**顶层** map。命中后整体换成 `omittedNote(v)`（55-62：`[]any` → `"(N items omitted)"`、`string` → `"(N chars omitted)"`（按 rune 计）、其余含 `nil` → `"(omitted)"`） |
| `tools` 工具清单压名 | 分支 **45-47**；函数 `toolsNote` **69-91** | `tools`（原始 key 精确相等）若为数组 → 压成字符串 `"(N tools: name1, name2)"`（名字取元素 map 的 `name` 字符串或 `function.name` 字符串，取不到名字的元素不占名但仍计入 `N`）；非数组 → 直接走 `clampStrings(v)` |
| 其余字段字符串截断 `clampStrings` / `clampString` | 分支 **49**；函数 **94-108**、**110-120** | 递归遍历 map（`[]any` 元素递归时不传 key）和数组；`string` 的 rune 数 `<= stringClamp`（**28** 行，值 `4000`）原样保留，超过则输出前 `stringHead`（**29** 行，值 `2000`）个 rune 加 `…(%d chars total)`（`…` 是单个 U+2026 字符，`(N chars total)` 的 `N` 是原始 rune 总数） |
| 请求体视图组装 `requestDebugView` / 序列化 `marshalDebug` | **38-52**、**125-130** | 返回新 `map[string]any`；`json.Marshal` 紧凑序列化（Go 标准库对 map key 自动按字典序排序，默认转义 `<`、`>`、`&` 为 `\u003c` 等）。失败返回 `"(marshal failed: ...)"` |
| 响应体视图 `responseDebugText` | **136-149**；捕获上限 `captureLimit = 64 << 10`（64KiB）在 **33** 行 | `len(captured)==0` 返回 `"(empty)"`；`json.Unmarshal` 整段成功 → `marshalDebug(clampStrings(v))`（**不套 `longTextKeys` 省略、不压 `tools`**，保留模型回答全文，仅超长字符串截断）；`json.Unmarshal` 失败（SSE 多事件、纯文本等）→ `clampString(string(captured))`（**保留原文内部真实换行**，整段超 4000 runes 才截头）；末尾若 `int64(len(captured)) < total` 追加 `" …(%d bytes total)"`（带前导空格） |
| 密钥为什么不外泄（Upstream 仅有的间接防线） | 调用方只传 body map（`handler.go` 传给 `requestDebugView` 的是解析后的 JSON body，不含 `http.Header`） | 因为视图输入只有 JSON body，HTTP 头里的 `Authorization`/`x-api-key` 天然不在输入里；捕获上限 64KiB 由 `cappedWriter`（152-167）实现，与 Relay 6.5 的 `debugCappedBuffer` 同源 |

**关键事实**：如果上游响应 JSON 或客户端请求 JSON 的非 7 个长文本键里出现 `"api_key":"sk-..."`、`"password":"..."`、`"token":"..."`（或请求/响应正文文本里回显了上游 `APIKey`），**Upstream 会原样写进 ring**——`clampStrings` 只截超过 4000 字符的长字符串，对 `sk-live-abcdef` 这种几十字符的密钥原样保留。

**Relay 的取舍结论（唯一方案）**：**形态规则严格对齐 Upstream（7 长文本键占位、`tools` 压名、`stringClamp=4000`/`stringHead=2000`、响应不省略长文本、SSE 保留换行、`(empty)` 与 `…(N bytes total)` 尾标），密钥红线严于 Upstream**——在 Upstream 体积规则之上叠加三层脱敏机制：① 结构化 JSON 递归按 `svclog.IsSensitiveKey` 判定敏感键（小写去 `-`/`_` 规范化匹配 20 键集合；含 `.` 的键同时检查全串去 `.` 规范化值与 `.` 分段规范化值），命中置 `"***"`，并保留 `data:image/` 图片 base64 占位；② 非 JSON（SSE/纯文本）路径先跑 `Bearer`/`Basic` token 正则替换（`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+` → `${1}***`、`(?i)(basic\s+)[A-Za-z0-9+/=]+` → `${1}***`），再跑覆盖 20 键族（分隔符允许 `-`/`_`/`.`）的 `key[:=]value` 赋值正则替换；③ `replaceKnownSecrets` 用 `extraSecrets`（上游 `APIKey` 与 `upstream.Headers` 中 `IsSensitiveKey` 命中的非空 header value，过滤空值与 `<3` rune 短值）对原文与 JSON 转义形做字面值替换。理由：Relay 是下游多客户端共用的独立网关，工具 env、MCP 配置、自定义 JSON 参数里可能夹带 `apiKey`/`token`，且本规格把上游 `→`/`←` body 推进 `svclog.Ring` 供所有能访问管理面的会话查看，须以上述三层机制把已知敏感键与已知密钥值挡在 ring 之外。**明示边界与例外（非绝对零泄漏承诺）**：`prompt_cache_key` 与裸 `key` 不脱敏；合法 JSON 字符串值内部若内嵌文本 `api_key=abc123` 不二次跑非 JSON 赋值正则；`extraSecrets` 不替换长度 `<3` rune 的短密钥；RetryStatus 命中重试时零 drain 不读响应体，`←` 行 body 固定为占位 `body=(not captured)`（不出现 `(0 bytes)`/`(empty)`）。HTTP 头仍不作为 body 入参直接传给 `requestDebugBody`/`responseDebugBody`，但自定义敏感请求头 value 已通过 `extraSecrets` 纳入字面值兜底替换。

### 9.2 20 个密钥规范化键名全集与统一掩码（两处私有实现同源对照）

**规范化算法**（与 `backend/reqlog/redact.go:165-170` `normalizedKey` 逐字符一致）：
1. `strings.ToLower(strings.TrimSpace(key))`；
2. `strings.ReplaceAll(key, "-", "")`；
3. `strings.ReplaceAll(key, "_", "")`。
规范化后精确匹配下表 20 个字符串（不子串匹配、不含通配）：

| 序号 | 规范化后的键名 | 覆盖的常见原始写法示例（非穷举） | 序号 | 规范化后的键名 | 覆盖的常见原始写法示例（非穷举） |
| --- | --- | --- | --- | --- | --- |
| 1 | `authorization` | `Authorization`、`authorization` | 11 | `authtoken` | `auth_token`、`authToken` |
| 2 | `proxyauthorization` | `Proxy-Authorization` | 12 | `token` | `token`、`Token` |
| 3 | `xapikey` | `x-api-key`、`X-Api-Key` | 13 | `secret` | `secret`、`Secret` |
| 4 | `apikey` | `api_key`、`api-key`、`apiKey`、`APIKey` | 14 | `clientsecret` | `client_secret`、`clientSecret` |
| 5 | `gatewaykey` | `gateway_key`、`gatewayKey` | 15 | `password` | `password`、`Password` |
| 6 | `adminkey` | `admin_key`、`adminKey` | 16 | `credential` | `credential` |
| 7 | `managementkey` | `management_key`、`managementKey` | 17 | `credentials` | `credentials` |
| 8 | `accesstoken` | `access_token`、`accessToken` | 18 | `privatekey` | `private_key`、`privateKey` |
| 9 | `refreshtoken` | `refresh_token`、`refreshToken` | 19 | `cookie` | `Cookie`、`cookie` |
| 10 | `xauthtoken` | `x-auth-token`、`X-Auth-Token` | 20 | `setcookie` | `Set-Cookie`、`set_cookie` |

**明确不含裸 `"key"`**（`reqlog/redact.go:172-182` 同样不含）：因此 `"prompt_cache_key"`（规范化后 `"promptcachekey"`）、`"key"`、`"monkey"`、`"api_version"`、`"tokens"`（复数，规范化后 `"tokens"` 不等于 `"token"`）**不会被误遮蔽**。

**统一掩码方式**：命中 20 键时**保留原键名，把值替换为字符串 `"***"`**（嵌套任意层级 map 内的同名键同样处理；数组元素本身没有键名，传空键名 `""` 不命中，数组内若是 map 则递归处理 map 内的键）。

两处落地位置（各自私有实现、单测用同一张 20 键表驱动对照防漂移）：

- 位置 A：`backend/svclog/tee.go` 新增私有函数 `isSensitiveAttrKey`（保护所有走普通 slog 的 `Attrs` 与拼尾 `k=v`；`tee.go` 已 import `"strings"`，零新增 import）：
  ```go
  func isSensitiveAttrKey(key string) bool {
      key = strings.ToLower(strings.TrimSpace(key))
      key = strings.ReplaceAll(key, "-", "")
      key = strings.ReplaceAll(key, "_", "")
      switch key {
      case "authorization", "proxyauthorization", "xapikey", "apikey",
          "gatewaykey", "adminkey", "managementkey", "accesstoken", "refreshtoken",
          "xauthtoken", "authtoken", "token", "secret", "clientsecret", "password",
          "credential", "credentials", "privatekey", "cookie", "setcookie":
          return true
      default:
          return false
      }
  }
  ```
- 位置 B：`backend/proxy/debuglog.go` 新增私有函数 `isSecretDebugKey`（保护请求体/响应体 JSON 视图，完整代码见 9.3，内部调 `normalizeDebugKey` 做完全相同的去空白/小写/去 `-` 去 `_` 规范化）。

**为什么不直接复用 `reqlog.RedactRequest` / `reqlog.RedactResponse`**（已读 `backend/reqlog/redact.go` 核实）：
- `RedactRequest` 会把 `messages`/`input`/`system`/`contents` 改成 `"[N items]"`（丢掉 `(N items omitted)` / `(N chars omitted)` 的数组与字符数区分）、把 `tools` 改成工具名 JSON 数组（而非 `"(N tools: ...)"` 字符串）、对密钥字段做**删键或置 `nil`**（而非保留键名置 `"***"`），且超过 `MaxBodyBytes = 64*1024` 会包一层 `{"truncated":true,...}` 包装结构，破坏 Upstream 视图形态；同时它不处理 `instructions`/`system_instruction`/`prompt` 三个 Upstream 长文本键。
- `RedactResponse` **不做任何密钥脱敏**（只截 64KiB 与 `longStringThreshold` 4000 字符的字符串头 2000，不含 `data:image/` 与已知密钥替换）。
- 结论：PG `reqlog` 持久化继续走原有 `RedactRequest`/`RedactResponse` 一字不改（详情抽屉数据完全不受影响），仅 ring 调试视图使用本节新建的 `requestDebugBody`/`responseDebugBody`。

### 9.3 body 调试视图完整代码、`proxy/debuglog.go` 组装与真实示例

`backend/proxy/debuglog.go`（**新文件**，`package proxy`）承载两部分代码：
1. 第六节 6.5 已给出的部分（直接照抄 6.5 代码块，不重复粘贴）：`EventSink` 接口（6.1）、`attemptNum`、`upNameOrID`、`mediaTypeOf`、`safeEndpoint`、`pushRequestLine`、`pushAttemptExitLine`（6.5 第 8 点）、`captureLimit`、`retryDrainTimeout` 常量、`debugCappedBuffer` 及其 `Write`/`bufBytes`、`retryCaptureResult`、`captureRetryBody`（6.5 第 5 点）。已 grep 整个 `backend/proxy` 包确认这些标识符均无同名冲突。
2. 本节下方代码块给出的脱敏与 body 视图函数。

**整个 `debuglog.go` 的统一 import 块（15 个导入项，覆盖上述两部分全部代码，零多余零遗漏；照此原样书写）**：

```go
package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)
```

**本节新增到 `debuglog.go` 的完整代码**（全部私有，标注「新增」；与 6.5 部分合并后即为完整文件，无重复声明）：

```go
const (
	stringClamp = 4000
	stringHead  = 2000
)

// debugLongTextKeys 与 Upstream longTextKeys 完全一致的 7 个顶层原始键（大小写敏感，不规范化）。
var debugLongTextKeys = map[string]bool{
	"messages":           true,
	"input":              true,
	"instructions":       true,
	"contents":           true,
	"system":             true,
	"system_instruction": true,
	"prompt":             true,
}

// plainSecretRe 处理非 JSON 纯文本/SSE 中常见的 key=value 或 key: value 形态密钥赋值。（**已实测核实的边界，照 Upstream 原样保留不改**：组 3 是 `[^\s"',}]+` 只匹配到第一个非空白 token，因此非 JSON 纯文本里若出现带空格的 `Authorization: Bearer <token>`，只会把 `Bearer` 换成 `***` 而留下后面的 `<token>`；之所以不构成泄漏面：①`→` 行从不输出任何 HTTP 请求头，只输出 method/URL/model/.../body；②若 `<token>` 恰好是上游真实 `APIKey`，响应非 JSON/SSE 路径的 `replaceKnownSecrets(..., extraSecrets)` 仍会把该密钥字面量全局替换为 `***`；③严禁在任何新增代码里把 `Authorization` 头内容拼进 body 或文本日志）
// 捕获组 1 为键名、组 2 为分隔符（含可选引号与空白），替换时保留组 1/2 只把值换为 ***。
var plainSecretRe = regexp.MustCompile(`(?i)(authorization|x-api-key|api[-_]?key|token|secret|password)("?\s*[:=]\s*"?)([^\s"',}]+)`)

func sanitizePlainSecretText(s string) string {
	return plainSecretRe.ReplaceAllString(s, "${1}${2}***")
}

func normalizeDebugKey(key string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	key = strings.ReplaceAll(key, "-", "")
	key = strings.ReplaceAll(key, "_", "")
	return key
}

func isSecretDebugKey(key string) bool {
	if key == "" {
		return false
	}
	switch normalizeDebugKey(key) {
	case "authorization", "proxyauthorization", "xapikey", "apikey",
		"gatewaykey", "adminkey", "managementkey", "accesstoken", "refreshtoken",
		"xauthtoken", "authtoken", "token", "secret", "clientsecret", "password",
		"credential", "credentials", "privatekey", "cookie", "setcookie":
		return true
	default:
		return false
	}
}

func requestDebugBody(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "(empty)"
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return replaceKnownSecrets(clampString(sanitizePlainSecretText(string(trimmed))), nil)
	}
	var out any
	if m, ok := v.(map[string]any); ok {
		view := make(map[string]any, len(m))
		for k, val := range m {
			switch {
			case debugLongTextKeys[k]:
				view[k] = omittedNote(val)
			case k == "tools":
				view[k] = toolsNote(val)
			default:
				view[k] = debugRedactAndClamp(val, k)
			}
		}
		out = view
	} else {
		out = debugRedactAndClamp(v, "")
	}
	return replaceKnownSecrets(marshalDebug(out), nil)
}

func responseDebugBody(captured []byte, total int64, extraSecrets ...string) string {
	if len(captured) == 0 {
		return "(empty)"
	}
	var text string
	var v any
	if err := json.Unmarshal(captured, &v); err == nil {
		text = replaceKnownSecrets(marshalDebug(debugRedactAndClamp(v, "")), extraSecrets)
	} else {
		// 先按已知密钥字面值（含 JSON 转义形）替换，再跑通用赋值正则，最后截断；保留内部真实换行。
		text = clampString(sanitizePlainSecretText(replaceKnownSecrets(string(captured), extraSecrets)))
	}
	if int64(len(captured)) < total {
		text += fmt.Sprintf(" …(%d bytes total)", total)
	}
	return text
}

func debugRedactAndClamp(v any, key string) any {
	if isSecretDebugKey(key) {
		return "***"
	}
	switch t := v.(type) {
	case string:
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(t)), "data:image/") {
			return "[image data]"
		}
		return clampString(t)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, child := range t {
			out[k] = debugRedactAndClamp(child, k)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, child := range t {
			out[i] = debugRedactAndClamp(child, "")
		}
		return out
	default:
		return v
	}
}

func omittedNote(v any) string {
	switch t := v.(type) {
	case []any:
		return fmt.Sprintf("(%d items omitted)", len(t))
	case string:
		return fmt.Sprintf("(%d chars omitted)", len([]rune(t)))
	default:
		return "(omitted)"
	}
}

func toolsNote(v any) any {
	items, ok := v.([]any)
	if !ok {
		return debugRedactAndClamp(v, "")
	}
	names := make([]string, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if name, ok := m["name"].(string); ok {
			names = append(names, name)
			continue
		}
		if fn, ok := m["function"].(map[string]any); ok {
			if name, ok := fn["name"].(string); ok {
				names = append(names, name)
			}
		}
	}
	return fmt.Sprintf("(%d tools: %s)", len(items), strings.Join(names, ", "))
}

func clampString(s string) string {
	r := []rune(s)
	if len(r) <= stringClamp {
		return s
	}
	return fmt.Sprintf("%s…(%d chars total)", string(r[:stringHead]), len(r))
}

func marshalDebug(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("(marshal failed: %v)", err)
	}
	return string(b)
}

func replaceKnownSecrets(s string, extra []string) string {
	secrets := make([]string, 0, len(extra))
	seen := make(map[string]bool, len(extra))
	for _, sec := range extra {
		sec = strings.TrimSpace(sec)
		if sec == "" || seen[sec] {
			continue
		}
		seen[sec] = true
		secrets = append(secrets, sec)
	}
	// 长的密钥先替换，防止某个短密钥恰好是长密钥的子串而先切坏长密钥。
	sort.Slice(secrets, func(i, j int) bool {
		return len(secrets[i]) > len(secrets[j])
	})
	for _, sec := range secrets {
		s = strings.ReplaceAll(s, sec, "***")
		quoted := strconv.Quote(sec)
		if len(quoted) >= 2 {
			inner := quoted[1 : len(quoted)-1]
			if inner != sec {
				s = strings.ReplaceAll(s, inner, "***")
			}
		}
	}
	return s
}
```

**规则要点与边界说明（每条与上面代码严格对应）**：
1. `requestDebugBody` 用 `json.NewDecoder` + `UseNumber()`：整数与浮点数保留原始数字字面量（`json.Number` 经 `json.Marshal` 原样输出数字，不会把大整数转成 `1.234e+06` 科学计数法，也不会把 `1.0` 变成 `1`）。
2. 请求体非 JSON（`dec.Decode` 失败）：只可能是上游转发前的原始兜底文本（正常经 `RewriteModel` 后必为合法 JSON），仍执行 `sanitizePlainSecretText` + `clampString`，输出紧凑单行（若原文有换行会被截断长度但保留换行——非 JSON 请求体极少见，不做额外去换行改写以免掩盖原始结构；`→` 入参严格只有 `body` 字节，绝不传 `request.Header` 或 `inbound.Header`）。
3. `responseDebugBody` 第三参是可变参数 `extraSecrets ...string`，与第六节 `responseDebugBody(bodyBytes, totalBytes, upstream.APIKey)` 三参调用完全兼容；传 `nil` 切片或不传额外密钥（如测试直接两参调用）同样合法。
4. `plainSecretRe` 使用 `${1}${2}***` 而不是 `$1$2***`：Go 的 `regexp.ReplaceAllString` 中 `$name` 会贪婪解析变量名，`${1}` 花括号明确界定捕获组编号，避免与后续字符粘连产生歧义。字符类 `[^\s"',}]+` 表示值在空白、双引号、单引号、逗号或 `}` 处停止（不会把 JSON 结束引号或逗号吃掉）。
5. JSON 分支用 `json.Unmarshal` 而不是 `json.NewDecoder`：确保 `captured` **整段**是单个合法 JSON 值才走 JSON 分支；多段拼接 JSON、SSE（`data: ...\n\n`）必然 `Unmarshal` 报错从而走原文分支，不会出现「只解析了第一个 JSON 值就丢掉后续 SSE 事件」的静默截断。
6. 图片 base64 处理：`data:image/` 判断（不区分大小写、允许前导空白）放在**所有字符串分支**（含嵌套 map、数组元素、`tools` 非数组值与响应 JSON 字符串），统一替换为短占位 `"[image data]"`，避免一张 1MB 图片的前 2000 rune base64 占满整条日志。非 `image_url` 字段名如果其值是 `data:image/...` 字符串同样生效。

**真实前后对照示例（以下示例均已用 Go 1.25 实际编译运行上面函数核对输出逐字一致）**：

示例 A：请求体含密钥、`prompt_cache_key`、长对话、`tools`、图片与嵌套密码（调用 `requestDebugBody`）：
- 输入 JSON（单行排版仅为阅读，函数对空白不敏感）：
  `{"model":"k3.2-flash","messages":[{"role":"user","content":"hi"},{"role":"user","content":"hi2"}],"system":"You are helpful","tools":[{"type":"function","function":{"name":"get_weather","description":"..."}},{"name":"search"}],"apiKey":"sk-live-abcdef123456","prompt_cache_key":"pc-123","nested":{"password":"p@ss","timeout_ms":30},"image_url":"data:image/png;base64,iVBORw0KGgoAAA"}`
- 输出字符串（键按字典序）：
  `{"apiKey":"***","image_url":"[image data]","messages":"(2 items omitted)","model":"k3.2-flash","nested":{"password":"***","timeout_ms":30},"prompt_cache_key":"pc-123","system":"(15 chars omitted)","tools":"(2 tools: get_weather, search)"}`

示例 B：非流式 JSON 响应（保留模型正文，不省略长文本，只遮密钥与图片，调用 `responseDebugBody(captured, int64(len(captured)), "sk-upstream-999")`）：
- 输入 JSON：`{"id":"chatcmpl_1","choices":[{"message":{"role":"assistant","content":"你的密钥 sk-upstream-999 和 api_key=abc123 都不应外泄"}}],"token":"tok-secret-value","usage":{"prompt_tokens":10}}`
- 说明：`"token"` 是 20 密钥键之一 → 值变 `"***"`；正文 `content` 不是密钥键故保留文字，但其中的已知上游密钥 `sk-upstream-999`（来自 `extraSecrets`）被 `replaceKnownSecrets` 替换为 `***`；正文里的 `api_key=abc123` 在 JSON 分支内**不会**被 `plainSecretRe` 二次改写（JSON 分支只调 `replaceKnownSecrets` 不调 `sanitizePlainSecretText`），因为 JSON 结构内的键值已由 `debugRedactAndClamp` 按键名处理，正文文本原样保留供排障阅读。
- 输出字符串：
  `{"choices":[{"message":{"content":"你的密钥 *** 和 api_key=abc123 都不应外泄","role":"assistant"}}],"id":"chatcmpl_1","token":"***","usage":{"prompt_tokens":10}}`
  （括号内 byte 数由模板 `(%d bytes)` 按真实 `total` 给出；`len(captured) == total` 时无 `…(bytes total)` 尾标。）

示例 C：SSE 多事件流式响应（1 条 `Entry` 的 `body=` 部分，保留内部换行；已知密钥 `sk-ant-api03-REALKEY` 在正文里意外回显被替换）：
- 输入（`total` 等于实际字节数 `int64(len(captured))`；末尾 `message_stop` 行后**不带**额外换行符）：
  ```
  event: content_block_delta
  data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"收到 key=sk-ant-api03-REALKEY"}}

  event: message_stop
  data: {"type":"message_stop"}
  ```
- 输出（`body=` 之后部分；`sk-ant-api03-REALKEY` 被 `replaceKnownSecrets` 换成 `***`，即使它出现在任意位置都不泄漏）：
  ```
  event: content_block_delta
  data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"收到 key=***"}}

  event: message_stop
  data: {"type":"message_stop"}
  ```

示例 D：超长 SSE 与 64KiB 捕获上限双尾标（设 `captured` 为 64KiB 无换行纯文本且非 JSON，`total` 为真实响应总字节数 `150000`）：
- 先过密钥替换与正则 → 再过 `clampString`：rune 总数 `65536 > 4000`，输出前 `2000` 个 rune + `…(65536 chars total)`；
- 因 `65536 < 150000` 再追加 ` …(150000 bytes total)`；
- 末尾精确形如：`…（前 2000 runes）…(65536 chars total) …(150000 bytes total)`（前一个 `…` 后接 `(chars total)` 无空格，后一个 `" …"` 前有一个空格，均与 Upstream `responseDebugText` 格式一致）。

示例 E：空 body（0 字节捕获或空白请求体）→ 精确字符串 `"(empty)"`（不加引号写入 `body=(empty)`）。

### 9.4 `svclog` 级别常量/归一化与 `QuoteToken` 完整代码（消除跨文件归属歧义）

1. **新文件 `backend/svclog/level.go`**（完整内容如下；3.2 节的 4 个常量、`normalizeStringLevel`、`normalizeSlogLevel` 统一定死写在此文件，`ring.go` 与 `tee.go` 只调用同包函数、**都不新增 import**）：

   ```go
   package svclog

   import (
       "log/slog"
       "strings"
   )

   const (
       LevelInfo  = "info"
       LevelWarn  = "warn"
       LevelError = "error"
       LevelDebug = "debug"
   )

   func normalizeStringLevel(level string) string {
       switch strings.ToLower(strings.TrimSpace(level)) {
       case "warn", "warning":
           return LevelWarn
       case "error":
           return LevelError
       case "debug":
           return LevelDebug
       default:
           return LevelInfo
       }
   }

   func normalizeSlogLevel(level slog.Level) string {
       switch {
       case level < slog.LevelInfo:
           return LevelDebug
       case level < slog.LevelWarn:
           return LevelInfo
       case level < slog.LevelError:
           return LevelWarn
       default:
           return LevelError
       }
   }
   ```

2. **新文件 `backend/svclog/quote.go`**（完整内容如下，实现 4.3 节 `QuoteToken` 契约，供 `proxy`、`gateway`、`httpapi` 及 `svclog` 内部统一调用）：

   ```go
   package svclog

   import (
       "strconv"
       "strings"
       "unicode"
   )

   // QuoteToken encodes a k=v value: bare tokens without spaces/quotes stay bare,
   // names with spaces or quotes use Go/JSON-compatible double-quoted strings,
   // and empty or dash-only tokens normalize to "-".
   func QuoteToken(s string) string {
       trimmed := strings.TrimSpace(s)
       if trimmed == "" || trimmed == "-" {
           return "-"
       }
       if strings.IndexFunc(trimmed, unicode.IsSpace) < 0 && !strings.Contains(trimmed, `"`) {
           return trimmed
       }
       return strconv.Quote(trimmed)
   }
   ```
   编码与前端 4.3 节 `_quoted...Re` + `jsonDecode('"$inner"')` 解码的往返一致性已核对：`strconv.Quote` 对含空格中文（如 `"Kimi 官方 01"`）输出 `"\"Kimi 官方 01\""`（内层中文不转义），前端剥掉外层引号后 `jsonDecode` 精确还原 `Kimi 官方 01`；内嵌 `"` 编码为 `\"` 经 `jsonDecode` 还原 `"`；正常无空白无引号的 UUID/模型名/`sk` 值原样不加引号。

### 9.5 其他敏感信息红线汇总与 stdout / ring 边界

| 敏感面 | 唯一红线规则（实现必须逐条遵守） | 源码依据与防护位置 |
| --- | --- | --- |
| 请求/响应 HTTP 头（含 `Authorization`、`x-api-key`、`Cookie`、`Set-Cookie`、`Proxy-Authorization`、下游 `X-Api-Key`） | **任何日志模板、attrs、`requestDebugBody` 入参一律不传 `http.Header` / `HeaderMap`**。尤其注意 `proxy.go:191` `applyUpstreamHeaders(request.Header, upstream.Headers)` 会把管理面配置的自定义上游头（可能含私有 token）合进 `request.Header`，因此 `→` 行即使持有 `request` 对象也只准读 `request.Method` 与 `endpoint`，**禁止读 `request.Header`** | `proxy/debuglog.go` `pushRequestLine` 签名虽收 `*http.Request` 但只访问 `.Method`；第九节审查 grep `debuglog.go` 不得出现 `.Header.Get(` 打印进消息（仅 `responseContentType = mediaTypeOf(response.Header.Get("Content-Type"))` 在 `proxy.go` 主体内取值且只产出 `mime` 短类型串） |
| 上游 URL（`BaseURL`、`endpoint`、`request.URL`） | 只允许经 `safeEndpoint` 清洗（去 userinfo `u.User=nil`、去 `RawQuery`、去 `Fragment`、去 `\r`/`\n`）后输出；**禁止打印 `inbound.RequestURI`、`r.URL.RawQuery`**（下游 URL 可能带 `?key=...`）。`http` 访问行只打 `r.URL.Path` 且经 `cleanPath` 去 `\r\n` | `proxy/debuglog.go` `safeEndpoint`（6.5）；`httpapi/request_log.go` `cleanPath`（7.4）；`Endpoint` 适配器本身已拒 query/userinfo |
| 设置 `gateway_key` 与任何 `Settings`/`Input` 结构体 | 设置变更只打 8 个固定标量 attr（8.1 节）；`gateway_key` 只输出 `changed` 或 `unchanged` 字符串。**严禁**把 `Settings`/`Input`/`store.Settings` 结构体作为 slog attr 传入——Go `slog` 对非基本类型会反射打印导出字段（`json:"gateway_key"` 的 JSON tag **不会**被 slog 尊重，明文会直出） | `settings`（8.1 节）；code review 红线：新增日志调用禁止出现 `slog.Any` 或直接传配置 struct |
| 网关 `SlogLogger` 终态行（含 401/403/404/429/500） | `baseAttrs` 固定 8 个业务键 + `component` + `_svclog_raw`（7.3 节），**绝不加 `"upstream_url"`**；`model` 用 `entry.Model`（公开模型名，未知模型保持 `""` → 模板里 `model=-`），**绝不打未解析的原始请求体 `model` 字段或 body 片段** | `httpapi/logger.go`（7.3）；`gateway_test.go:656` `TestUnknownModelCannotInjectSecretsIntoLogs` 防护延续 |
| `chat` 业务失败日志（`chat turn failed`） | `error` attr 只传经 `chatLogText` 清洗（去换行截 200 rune）的本地安全原因或网关错误码文本，**不传**上游原始响应 body 摘要（`response` 字节），也不拼含内部 URL 的未清洗 `%+v` | `chat/service.go`（8.3 节） |
| `← error` 无 HTTP 响应行 | `error=` 严格三选一固定短码（`client_canceled` / 5 个 `stage` 码 / `transport_failure`），**严禁 `%v` 打印 `result.Err.Error()`**（`net/http` 的 `url.Error` 字符串含完整请求 URL） | `proxy/debuglog.go` `pushAttemptExitLine`（6.5 第 8 点） |
| `reqlog` 既有 PG 持久化与详情抽屉 | `CaptureBodies`、`RedactRequest`、`RedactResponse`、PG 写入器、`janitor`、详情接口与 `RequestLogDetailDrawer` **全部原样不动**，不因其已有脱敏而改动它的键值结构；ring 与 PG 两套存储职责分离 | `backend/reqlog/`、`frontend/lib/pages/request_log_detail.dart` |
| 非 JSON 错误文本进 stdout 的风险 | 通道 P（`→`/`←`/`← error`/`↻ retry`/`resolve`/`policy` 选择）**只进 ring 不进 stdout**（`Ring.Push` 不经过 slog）；`SlogLogger` 与 `RequestLogger` 的 `_svclog_raw` 行 stdout JSON 只含固定结构化标量键（`message` 内虽含模板文本但全部参数已受控：`model`/`upstream`/`policy` 来自配置名，URL 不在模板里，body 不在 `SlogLogger`/`RequestLogger` 的 `Message` 里），body 从不写入任何 slog `record.Message` 或 `attrs` | 双通道分工（6.1 节）：含大 body 与上游原文的行 100% 走通道 P；含密钥风险的 `Attrs` 在 `Tee` 内也已遮蔽为 `"***"` 后才拼入 `Message`（但注意 `h.next.Handle` stdout 拿的是原始 record——所以全代码库任何新增 slog 调用本身就不准传密钥原文，`isSensitiveAttrKey` 只是 ring 侧的第二道防线） |


---

## 十、决策 5 与决策 6（唯一结论）：外部跳转与详情抽屉兼容、旧组件与死代码连根清理

### 10.1 `LogsPage` 最终构造参数与外部调用方逐一查证结论

重写后的 `LogsPage`（`frontend/lib/pages/logs_page.dart`）构造签名固定为：

| 参数名 | 类型 | 是否必填 / 默认值 | 说明 |
| --- | --- | --- | --- |
| `client` | `ApiClient` | `required` | 拉取 `listServiceLogs` / `clearServiceLogs` / `listUpstreams` / `listDownstreams` |
| `onOpenSettings` | `VoidCallback?` | 可选，默认 `null` | 传给 `ErrorPanel.onOpenSettings` |
| `active` | `bool` | 默认 `true` | 只控制 1.5s 轮询 `Timer` 的启停；`initState` 首载 1 次不受 `active:false` 影响（见 5.2 节） |

**删除参数**：`seed`（`ValueNotifier<LogFilter?>?`）与 `initialFilter`（`LogFilter`）**连同类型引用一起从 `LogsPage` 移除**。新 `LogsPage` 不 import 也不引用 `LogFilter` 类型本身（`LogFilter` 仅被 PG 请求日志浏览器使用）。

四个被任务书点名的文件查证结论（已逐一打开源文件核对行号，避免误改无关调用方）：

| 文件 | 与日志跳转相关的真实代码（已核实） | 改动结论 |
| --- | --- | --- |
| `frontend/lib/pages/chat_page.dart` | `:26` `final ValueChanged<LogFilter>? onOpenLog;`；`:1455-1463` 在 `message.requestId?.isNotEmpty == true` 时渲染 `InkWell(key: Key('chat-view-log-${message.id}'), onTap: () => onOpenLog!(LogFilter(requestId: message.requestId)))` | **零改动**。回调类型仍是 `ValueChanged<LogFilter>`，`main.dart` 的 `_openLogs` 签名保持 `Future<void> Function(LogFilter)` 可直接赋给 `void Function(LogFilter)?` |
| `frontend/lib/pages/usage_page.dart` | `:32` `final ValueChanged<LogFilter> onOpenLogs;`；`:213-221` `_openLogs(String dimension, BreakdownRow row)` 按维度 `_filter.copyWith(downstreamId/upstreamId/policyId: row.id)` 后调 `widget.onOpenLogs(filter)`（`:220`） | **零改动**。继续由 `_openLogs` 接收，只是弹窗内展示过滤后的 PG 请求列表而不再切页 |
| `frontend/lib/pages/policy_tuning_card.dart` | 全文 grep 不 import `logs_page.dart`，没有 `onOpenLog`/`onOpenLogs`/`LogsPage`；仅在 `:113` `final filter = LogFilter(range: '', from: from, to: to);` 与 `:182-188` `baseFilter.copyWith(policyId: policyId)` 调 `usageBreakdown` / `usagePolicyComparison` 做用量聚合 | **零改动（查证结论）**。它只用 `models.dart` 里的 `LogFilter` 数据类做查询入参，`LogFilter` 保留在 `models.dart` 即完全不受影响 |
| `frontend/lib/main.dart` | 持有 `_logSeed`、向 `LogsPage` 传 `seed`、`_openLogs` 切页、两处回调 `onOpenLog`/`onOpenLogs` | 按下节 **10.2** 精确改法修改（仅 `main.dart` 一个外部接线文件改动） |

### 10.2 `main.dart` 逐处精确改法（行号按基点 `bdc6c9b` 实测）

| 位置（`frontend/lib/main.dart`） | 现有内容 | 精确改法 |
| --- | --- | --- |
| 第 **9–10** 行之间（imports） | 第 9 行 `import 'pages/policies_page.dart';`、第 10 行 `import 'pages/settings_page.dart';` | 在第 9 行之后、第 10 行之前按字母序插入两行：`import 'pages/request_log_detail.dart';` 与 `import 'pages/request_logs_browser.dart';`（字典序 `policies_page` < `request_log_detail` < `request_logs_browser` < `settings_page`） |
| 第 **70** 行 | `final ValueNotifier<LogFilter?> _logSeed = ValueNotifier(null);` | **整行删除** |
| 第 **163** 行（`dispose`） | `_logSeed.dispose();` | **整行删除** |
| 第 **92–102** 行 `_apply` | 内只有 `_runtimeSeed.value = null;`（97 行）与 `_policyDraftSeed.value = null;`（98 行） | **不动**（原本就没引用 `_logSeed`） |
| 第 **68** 行 `_draftGuards` 与第 **15** 行 `import 'ui/draft_guard.dart';` | `DraftGuardRegistry` 与 import | **保留不动**（`_onNav` 110、`_openRuntime` 116、`_openPolicyDraftSeed` 148、`_confirmConnectionChange` 155-157 仍在用） |
| 第 **122–127** 行 `_openLogs` | 原实现先 `confirmLeave(_page, '查看请求日志')`，再 `_logSeed.value = filter; setState(() => _page = 'logs');` | **整体替换**为下方完整代码块 |
| 第 **246–250** 行 `ChatPage` | `onOpenLog: _openLogs,`（249 行） | **不动** |
| 第 **254–261** 行 `UsagePage` | `onOpenLogs: _openLogs,`（257 行）与 `seed: _runtimeSeed,`（259 行） | **全部不动**（尤其 `seed: _runtimeSeed` 是运行态种子，严禁误删） |
| 第 **265–270** 行 `LogsPage` | 含第 269 行 `seed: _logSeed,` | **只删第 269 行** `seed: _logSeed,`；保留 `client: client`、`onOpenSettings: _openSettings`、`active: current.id == 'logs'` |

`_openLogs`（`main.dart` 内 `_AdminShellState` 方法，签名保持 `Future<void> _openLogs(LogFilter filter) async`）**完整替换代码**（无 `dart:math` 依赖、无需新增任何 import）：

```dart
Future<void> _openLogs(LogFilter filter) async {
  final client = _client;
  if (client == null || !mounted) return;
  final requestId = filter.requestId?.trim() ?? '';
  if (requestId.isNotEmpty) {
    // 与 RequestLogsBrowser._openDetail 完全一致的右贴详情抽屉样式
    await showDialog<void>(
      context: context,
      barrierColor: Colors.black26,
      builder: (dialogContext) => Align(
        alignment: Alignment.centerRight,
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 560),
          child: SizedBox(
            width: MediaQuery.sizeOf(dialogContext).width,
            height: double.infinity,
            child: Material(
              elevation: 16,
              child: RequestLogDetailDrawer(
                client: client,
                requestId: requestId,
                onClose: () => Navigator.of(dialogContext).pop(),
              ),
            ),
          ),
        ),
      ),
    );
    return;
  }

  await showDialog<void>(
    context: context,
    builder: (dialogContext) {
      final size = MediaQuery.sizeOf(dialogContext);
      final dialogWidth = size.width * 0.92 > 1280
          ? 1280.0
          : size.width * 0.92;
      final dialogHeight = size.height * 0.88;
      final tokens = context.tokens;
      return Dialog(
        clipBehavior: Clip.antiAlias,
        insetPadding: const EdgeInsets.all(24),
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(12),
        ),
        child: SizedBox(
          width: dialogWidth,
          height: dialogHeight,
          child: Column(
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(20, 14, 12, 12),
                child: Row(
                  children: [
                    Text(
                      '请求日志',
                      style: TextStyle(
                        fontSize: 16,
                        fontWeight: FontWeight.w600,
                        color: tokens.ink,
                      ),
                    ),
                    const SizedBox(width: 8),
                    Text(
                      '不切换当前页面，关闭后回到原视图',
                      style: TextStyle(fontSize: 12, color: tokens.faint),
                    ),
                    const Spacer(),
                    IconButton(
                      key: const Key('request-logs-dialog-close'),
                      tooltip: '关闭',
                      onPressed: () => Navigator.of(dialogContext).pop(),
                      icon: const Icon(Icons.close, size: 18),
                    ),
                  ],
                ),
              ),
              const Divider(height: 1),
              Expanded(
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(20, 12, 20, 16),
                  child: RequestLogsBrowser(
                    client: client,
                    active: true,
                    initialFilter: filter,
                    onOpenSettings: () {
                      Navigator.of(dialogContext).pop();
                      _openSettings();
                    },
                  ),
                ),
              ),
            ],
          ),
        ),
      );
    },
  );
}
```

`_openLogs` 行为契约说明（产品语义唯一结论）：
1. **`filter.requestId` 非空**（对话页「查看日志」点选场景）：直接右贴弹出 `RequestLogDetailDrawer` 展示该 `requestId` 的单次请求详情（trace 时间线、路由尝试、body 捕获视图等全部沿用现有抽屉能力），跳过列表页少点一次。`requestId` 用 trim 后的字符串传给抽屉。
2. **`filter.requestId` 为空或仅空白**（用量页按维度查看日志场景）：弹出大尺寸模态 `Dialog`（宽 `min(屏宽×0.92, 1280)`、高 `屏高×0.88`），内嵌 `RequestLogsBrowser(initialFilter: filter)`。`SizedBox` 给紧约束宽高 + `Column` 内 `Expanded` 包裹浏览器，保证其内部 `Column`/`Expanded` 有确定高度约束，在任意窗口尺寸下不溢出；`Dialog` 自带模态 barrier 点击外部可关，右上角另有 `Key('request-logs-dialog-close')` 关闭按钮。
3. **不离开原页、不做草稿确认打断**：原实现会 `confirmLeave(_page, '查看请求日志')` 并 `setState(() => _page = 'logs')` 切走页面。新实现不修改 `_page`，底层 `IndexedStack` 原页面保持挂载与全部状态（草稿、输入框、会话滚动位置原样保留），因此**刻意不调用 `confirmLeave`**（页面根本没离开，弹草稿丢失确认属于误报）。关闭弹窗后用户原地继续操作。
4. **错误兜底跳转 `onOpenSettings`**：弹窗内 `RequestLogsBrowser` 首载失败出现 `ErrorPanel` 时，点「打开设置」先关闭弹窗再调 `_openSettings()` 切到设置页（与原 `_RequestLogsTab` 在日志页里点设置的行为一致）。
5. 详情抽屉内部自带路由尝试行点击与标签切换（`request_log_detail.dart` 内 `SegmentedTabs` 等），不依赖 `LogsPage`。

### 10.3 `RequestLogsBrowser` 抽取边界与逐行映射

> **落地方式二选一（推荐直接用全文替换）**：可按本节的行号与替换表做机械抽取；推荐直接使用 **10.6 节完整定稿源码**整体写入新文件 `frontend/lib/pages/request_logs_browser.dart`。两者产物完全等价；10.6 全文已在沙盒实测编译通过并跑完全部 PG 测试。

**新文件 `frontend/lib/pages/request_logs_browser.dart`**（公开类 `RequestLogsBrowser`、私有 State `_RequestLogsBrowserState`；State 保持私有，现有测试均通过 widget key 交互无需公开 State）。

构造参数与字段（全部在类中显式声明）：

| 参数 | 类型与默认值 | 作用与迁移来源 |
| --- | --- | --- |
| `client` | `required this.client`（`ApiClient`） | 对应原 `_RequestLogsTab.client` |
| `active` | `this.active = true`（`bool`） | 对应原 `active`：控制 `initState` 是否首载、`AutoRefresh` 是否启用、`_setFilter` 后是否立即 `_load()`。在 `_openLogs` 弹窗内固定传 `true`（弹窗打开即活跃，关闭即销毁） |
| `initialFilter` | `this.initialFilter = const LogFilter()`（`LogFilter`） | 替代原外部传入的 `widget.filter`：仅作为初始筛选值（`initState` 与 `late` 初始化读取一次）；挂载后筛选完全由内部 `_filter` 自管，外部后续改 `initialFilter` 不会重置内部筛选（避免轮询/父组件重建冲掉用户刚点的筛选） |
| `onFilterChanged` | `this.onFilterChanged`（`ValueChanged<LogFilter>?`，可选） | 内部筛选变化时同步通知外部（便于测试观测或宿主扩展），纯可选回调 |
| `onOpenSettings` | `this.onOpenSettings`（`VoidCallback?`，可选） | 原样透传给 `ErrorPanel.onOpenSettings` |

**代码搬迁范围**：`logs_page.dart:134-670` 整个 `_RequestLogsTab` 类与 `_RequestLogsTabState` 全部成员（含 `_load`、`_loadOptions`、`_clear` PG 清空、`_openDetail` 详情抽屉、`_empty`、`_table`、`_cell`、`_nameCell`、`_status` 等），以及顶层函数 `_stamp`（672-677）与 `_sourceLabel`（679-683）一并搬入新文件（搬走后 `logs_page.dart` 不再保留这些符号的副本）。

**新文件完整 import 块（8 个，已逐一核对每个符号的定义文件，无多余 import）**：

```dart
import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/auto_refresh.dart';
import '../ui/feedback.dart';
import '../ui/log_filter_bar.dart';
import '../ui/policy_reason_labels.dart';
import 'request_log_detail.dart';
```

各 import 的符号归属依据（均经源码核实）：`AutoRefresh` 在 `ui/auto_refresh.dart`；`confirm`/`describeError`/`ErrorPanel`/`showError`/`showInfo` 均在 `ui/feedback.dart`；`LogFilterField` 与 `compactToolbarButtonStyle` 均在 `ui/log_filter_bar.dart`（`compactToolbarButtonStyle` 定义于该文件第 8 行）；`statusClassLabelZh`/`isClientPassthroughStatus`/`clientErrorSemanticLabelZh`/`clientErrorExplanationZh` 均在 `ui/policy_reason_labels.dart`（134/143/152/172 行）；`RequestLogDetailDrawer` 在 `request_log_detail.dart`。**不 import** `segmented_tabs.dart`、`service_log_tab.dart`、`page_header.dart`。

**内部状态自控的四处代码替换（完整代码，直接替换原对应片段）**：

1. State 字段区最前面新增一行 `late` 字段（放在 `final _requestIdController` 之前）：
   ```dart
   late LogFilter _filter = widget.initialFilter;
   ```
2. `initState`（替换原 168-176 行）与 `didUpdateWidget`（替换原 178-195 行整个方法）：
   ```dart
   @override
   void initState() {
     super.initState();
     _requestIdController.text = widget.initialFilter.requestId ?? '';
     if (widget.active) {
       _load();
       _loadOptions();
     }
   }

   @override
   void didUpdateWidget(RequestLogsBrowser oldWidget) {
     super.didUpdateWidget(oldWidget);
     if (!oldWidget.active && widget.active) {
       _load();
       _loadOptions();
     }
   }
   ```
   注意：原 `didUpdateWidget` 的 `if (oldWidget.filter != widget.filter) { ... }` 分支（原 181-190 行）**整体删除**（筛选变化统一由下面的 `_setFilter` 处理，不再依赖父组件回传）。
   同时把原 `_RequestLogsTab` 的字段声明 `final ValueChanged<LogFilter> onFilterChanged;`（原 147 行）改为可空类型 `final ValueChanged<LogFilter>? onFilterChanged;`（构造形参同步改为可选 `this.onFilterChanged`），并把原构造器 `required this.filter,` 移除（`filter` 字段与 `required this.filter` 都不再存在，替换为 `this.initialFilter = const LogFilter()`）。
3. 新增 `_setFilter` 方法（紧邻 `_lookupRequestId` 之前）并替换 `_lookupRequestId`（替换原 284-294 行）：
   ```dart
   void _setFilter(LogFilter next) {
     final requestId = next.requestId ?? '';
     setState(() {
       _filter = next;
       if (_requestIdController.text != requestId) {
         _requestIdController.value = TextEditingValue(
           text: requestId,
           selection: TextSelection.collapsed(offset: requestId.length),
         );
       }
     });
     widget.onFilterChanged?.call(next);
     if (widget.active) _load();
   }

   void _lookupRequestId() {
     final value = _requestIdController.text.trim();
     final next = _filter.copyWith(
       requestId: value.isEmpty ? null : value,
     );
     if (next == _filter) {
       _load();
     } else {
       _setFilter(next);
     }
   }
   ```
   `_setFilter` 一次点击只触发一次 `_load()`（不经过 `didUpdateWidget` 二次触发，也不发重复请求）；同步 `_requestIdController` 保证外部回调或未来扩展更新筛选时搜索框文字与光标位置一致（光标用 `offset: requestId.length`）。

**逐行机械替换对照表（除上面三块已整体替换的代码外，对剩余方法体执行以下替换）**：

| 原代码位置（`logs_page.dart` 行号） | 原表达式 | 替换为 |
| --- | --- | --- |
| 第 **239** 行 `_load` 内 `listRequestLogs` 第 1 实参 | `widget.filter` | `_filter` |
| 第 **336、341、347、353、359、364** 行 共 6 处 `LogFilterField` | `filter: widget.filter,` | `filter: _filter,` |
| 第 **337、342、348、354、360、365** 行 共 6 处 `LogFilterField` | `onChanged: widget.onFilterChanged,` | `onChanged: _setFilter,`（`LogFilterField.onChanged` 实参类型兼容 `void Function(LogFilter)`，与原 `widget.onFilterChanged` 类型完全相同） |
| 第 **537** 行 `_empty` | `if (widget.filter.requestId?.isNotEmpty ?? false) ...[` | `if (_filter.requestId?.isNotEmpty ?? false) ...[` |
| 第 **409** 行（`AutoRefresh`）、第 **473** 行（`ErrorPanel`）以及新 `didUpdateWidget` 中的判断 | `widget.active`、`widget.onOpenSettings` | 保持写 `widget.active` / `widget.onOpenSettings` 不变（它们是 `RequestLogsBrowser` 的真实字段，不走 `_filter`） |

其余保持不变的部分：PG 清空 `_clear`（原 262-282 行）原样保留 `confirm(context, title: '清空全部请求日志？', message: '将永久删除全部请求日志及其路由尝试记录，不影响服务日志。此操作无法撤销。', confirmLabel: '确认清空')`、成功后 `_load()` 与 `showInfo(context, '请求日志已清空')`、按钮 `key: const Key('clear-request-logs')` 与文案 `'清空'`（421-433 行）；`refresh-request-logs`、`load-more-request-logs`、`request-id-search`、`request-id-search-submit` 等所有 key 一个不改。新 `RequestLogsBrowser.build` 返回原 `_RequestLogsTabState.build` 的 `Column(...)` 本体（原 `logs_page.dart:107-127` 外层给它的 `Padding(fromLTRB(24,0,24,20))` 属于页面级布局，不搬进 `RequestLogsBrowser`；在 `_openLogs` 弹窗内已由 `EdgeInsets.fromLTRB(20, 12, 20, 16)` 提供边距，避免双重内边距）。

### 10.4 重写后 `logs_page.dart` 的精确 import 清单

重写后 `frontend/lib/pages/logs_page.dart` 顶部 import 块**恰好**为以下 10 项（与第五节全部代码片段一一对应，无 unused_import、无 missing import）：

```dart
import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/confirm_dialog.dart';
import '../ui/feedback.dart';
import '../ui/page_header.dart';
import '../ui/styled_dropdown.dart';
```

归属核对：`Timer`/`Timer.periodic` ← `dart:async`；`jsonDecode` ← `dart:convert`（仅 `_unquoteGroup` 用）；`StatefulWidget`/`Timer` 无关组件与 `Key` ← `material.dart`；`ApiClient` ← `api_client.dart`；`ServiceLogEntry` ← `models.dart`；`context.tokens` 与 `AppConst.fontMono`（`theme.dart:10`）← `theme.dart`；`ConfirmDialog`/`ConfirmSeverity` ← `ui/confirm_dialog.dart`；`ErrorPanel`/`showError` ← `ui/feedback.dart`；`PageHeader` ← `ui/page_header.dart`；`StyledDropdown`（定义在 `ui/styled_dropdown.dart:9`）← `ui/styled_dropdown.dart`。

### 10.5 决策 6：死代码与旧组件连根清理（删除清单 + 保留理由清单）

**A. 连根删除清单（文件、类、方法、字段、import、后端死函数全含）**：

| 类别 | 删除目标（精确位置） | 删除依据与连带清理要求（同轮完成，不留半截引用） |
| --- | --- | --- |
| 整文件删除 | `frontend/lib/pages/service_log_tab.dart` | 全仓 grep `ServiceLogTab`/`service_log_tab` 仅被 `logs_page.dart:13,120` 和 `test/service_log_tab_test.dart` 引用；这两处清理后零引用（已实测 grep） |
| 整测试文件删除 | `frontend/test/service_log_tab_test.dart` | 专测已删除的 `ServiceLogTab`（含 `tester.state<ServiceLogTabState>` 直接访问 State 类型），不可保留；其中仍有效的「增量游标合并 / reset 替换 / 轮询」行为断言由新 `logs_page_test.dart` 对 `LogsPage` 重写覆盖（见第十一节 11.3） |
| `LogsPage` 内部死代码 | 原 `logs_page.dart:14-132` 旧 `LogsPage` 全部实现（含 `seed`、`initialFilter` 字段与构造形参、`SingleTickerProviderStateMixin`、`_tabController`、`_tabIndex`、`_adoptSeed`、`_filter`（`LogFilter` 类型）、`didUpdateWidget` 旧 seed 监听逻辑、旧 `build` 双 Tab `SegmentedTabs` + `IndexedStack`） | 按第五节新实现整体替换；`mixin SingleTickerProviderStateMixin` 一并去掉（新 `LogsPage` 无 `TabController` 等 ticker 持有者，`State` 不再 `with SingleTickerProviderStateMixin`） |
| 被抽走的旧类残留 | 原 `logs_page.dart:134-683` 的 `_RequestLogsTab`、`_RequestLogsTabState`、`_stamp`、`_sourceLabel` | 只存在于新文件 `request_logs_browser.dart`（改名为公开 `RequestLogsBrowser`），`logs_page.dart` 内**零残留**，防止同名私有函数 `_stamp` 在同一库内冲突或双份维护 |
| `logs_page.dart` 失效 imports | 原第 5–13 行中的 `../ui/auto_refresh.dart`、`../ui/log_filter_bar.dart`、`../ui/policy_reason_labels.dart`、`../ui/segmented_tabs.dart`、`request_log_detail.dart`、`service_log_tab.dart` | 重写后按 10.4 节 10 行 import 清单整体替换；注意 `request_log_detail.dart` 也不再被新 `logs_page.dart` 直接 import（详情抽屉由 `main.dart` 与 `request_logs_browser.dart` 各自 import） |
| `main.dart` seed 链 | 第 70 行 `_logSeed` 声明、第 163 行 `_logSeed.dispose()`、原 125 行 `_logSeed.value = filter;`（在 `_openLogs` 替换块内）、第 269 行 `seed: _logSeed,` | 四处全部删净；同时 `_openLogs` 内原 `_draftGuards.confirmLeave(_page, '查看请求日志')`（123 行）一并随 `_openLogs` 方法体替换删除（`_draftGuards` 本身保留） |
| 后端死函数 `run` | `backend/cmd/server/main.go:41-43` 的 `func run(log *slog.Logger) error { return runWithRing(log, svclog.NewRing(svclog.DefaultCapacity)); }` | 已 grep 全 `backend/cmd` 只有定义无任何调用（`cmd/server` 目录下仅有 `main.go` 无测试文件）；且 `main` 第 35 行调用的是 `runWithRing(log, ring)`。`run` 每次自建新 ring 传给 `runWithRing`，若被误调会导致 `management.ServiceLogs` 与 `Tee` 写入的 `main.go:32` ring 分裂成两个实例（`adminapi` 读一个空 ring、`Tee` 写另一个 ring 的静默丢日志陷阱）。删除后 `main.go` 的 `svclog` import 仍被第 32、33 行使用，**`main.go` import 块零变化**，`runWithRing` 签名不变 |
| 死参数与无调用契约（核查后结论） | 后端 `GET /admin/logs/service` 是否支持 `level`/`source` query | 后端 `adminapi/system.go` 本来就只解析 `since`/`limit`，**不存在死参数需要删**；前端 `ApiClient.listServiceLogs` 的可选 `level`/`source` 形参因 `system_console_api_client_test.dart:147-152` 在用而**保留**（见下方 B 表） |

**B. 保留的通用组件与契约（保留理由与现存使用证据，均已核实）**：

| 保留对象 | 位置 | 保留理由与现存使用者（证据） |
| --- | --- | --- |
| `SegmentedTabs` 组件文件 | `frontend/lib/ui/segmented_tabs.dart` | 只是从 `logs_page.dart` 移除；仍被 `frontend/lib/pages/request_log_detail.dart`（详情抽屉内部标签）和 `frontend/lib/pages/usage_page.dart`（用量页分段切换）真实使用（grep `segmented_tabs.dart` 实测命中这两个文件）。删它会导致详情抽屉与用量页编译失败 |
| `AutoRefresh` 组件文件 | `frontend/lib/ui/auto_refresh.dart` | 新 `LogsPage` 主页面不用它（用 1.5s 固定轮询与「跟随」开关对齐 Upstream），但 **`RequestLogsBrowser` 继续用它**（原 `logs_page.dart:407-413` 的 `AutoRefresh(seconds: _autoRefreshSeconds, active: widget.active, ...)` 原样搬入 `request_logs_browser.dart` 的 `build` 内），且 `test/auto_refresh_test.dart` 专测它 |
| `LogFilterBar` / `LogFilterField` / `compactToolbarButtonStyle` 文件 | `frontend/lib/ui/log_filter_bar.dart`（`compactToolbarButtonStyle` 在该文件第 8 行） | 虽然类名带 `LogFilterBar`，但 `LogFilterField` 与 `compactToolbarButtonStyle` 是 PG 请求日志筛选栏的核心组件，`RequestLogsBrowser` 全部 6 个筛选下拉 + 刷新/清空按钮都在用；`test/log_filter_bar_test.dart` 也在测它。只从 `logs_page.dart` 移除引用，文件完整保留 |
| `policy_reason_labels.dart` 标签 helper | `frontend/lib/ui/policy_reason_labels.dart` | `RequestLogsBrowser._status` 与 `RequestLogDetailDrawer` 都在使用；`policy` 拒绝原因中文映射与其他页面共用 |
| `LogFilter` 数据模型与 `toQuery` | `frontend/lib/models.dart` | PG `/admin/logs/requests` 查询、`usage_page.dart`、`chat_page.dart`、`policy_tuning_card.dart`、`request_logs_browser.dart` 与 `main.dart` `_openLogs` 全部依赖；它是 **PG 请求日志筛选模型**，与服务日志流筛选完全无关，一字不改 |
| `ServiceLogEntry` / `ServiceLogBatch` 与 `attrs` 字段 | `frontend/lib/models.dart:3542-3604` | `LogsPage` 直接消费；`attrs` 字段保留在模型与 JSON 契约里（测试 `system_console_models_test.dart:253` 等覆盖模型解析），只是 UI 行组件不展示 `attrs` |
| `ApiClient.listServiceLogs` 的 `level`/`source` 可选形参 | `frontend/lib/api_client.dart:382-399` | `frontend/test/system_console_api_client_test.dart:147-152` 明确断言 `listServiceLogs(since: 3, limit: 200, level: 'ERROR', source: 'gateway')` 的 query 透传；保留参数不破坏 API 契约，新 `LogsPage` 调用时不传即可（见 3.1 节） |
| `adminapi` 服务日志两个 handler 与路由 | `backend/adminapi/system.go`（`listServiceLogs`/`clearServiceLogs`，路由注册于 `system.go:21-22`） | `GET`/`DELETE /admin/logs/service` 是新单流唯一数据源；`Server.ServiceLogs` 字段继续指向 `main.go` 同一个 `ring`（`main.go:92`），完全不动 |
| PG `reqlog` 全套（表结构、repo、writer、janitor、`RedactRequest`/`RedactResponse`、`CaptureBodies`） | `backend/reqlog/`、`backend/adminapi` 请求日志接口 | PG 持久化与详情抽屉、用量统计、keyset 分页、成本与 token 统计是系统记账主干，与服务日志 ring 互不替代，**一字不改**（`RequestLogger` 中间件改造仅限 7.4 节的 slog 输出格式与跳过路径） |
| `test/log_filter_bar_test.dart`、`test/auto_refresh_test.dart`、`test/styled_dropdown_test.dart`、`test/feedback_test.dart` | `frontend/test/` | 对应被保留的通用组件，原样保留并正常通过（不删不改） |

### 10.6 `RequestLogsBrowser` 完整定稿代码（与沙盒实测逐字一致）

以下为 `frontend/lib/pages/request_logs_browser.dart`（**新文件**）的完整定稿内容，与 10.3 的抽取边界和替换规则一一对应：

- 公开类名 `RequestLogsBrowser`、私有 State 类名 `_RequestLogsBrowserState`；
- 5 个构造参数：`client`（必填）、`active`（默认 `true`）、`initialFilter`（默认 `const LogFilter()`）、`onFilterChanged`（可空 `ValueChanged<LogFilter>?`）、`onOpenSettings`；
- 内部状态 `late LogFilter _filter = widget.initialFilter;`，外部后续传入新的 `initialFilter` 不会重置内部 `_filter`（由 `didUpdateWidget` 只处理 `active` 变化）；
- 全部 8 个 import 均被使用，不含 `page_header.dart`（PG 列表的标题与按钮由 `LogFilterBar` 及自身按钮行承担；弹窗外壳标题 `'请求日志'` 由 `main.dart` 的 Dialog 提供，见 10.2）。

```dart
import 'package:flutter/material.dart';

import '../api_client.dart';
import '../models.dart';
import '../theme.dart';
import '../ui/auto_refresh.dart';
import '../ui/feedback.dart';
import '../ui/log_filter_bar.dart';
import '../ui/policy_reason_labels.dart';
import 'request_log_detail.dart';

class RequestLogsBrowser extends StatefulWidget {
  const RequestLogsBrowser({
    super.key,
    required this.client,
    this.active = true,
    this.initialFilter = const LogFilter(),
    this.onFilterChanged,
    this.onOpenSettings,
  });

  final ApiClient client;
  final bool active;
  final LogFilter initialFilter;
  final ValueChanged<LogFilter>? onFilterChanged;
  final VoidCallback? onOpenSettings;

  @override
  State<RequestLogsBrowser> createState() => _RequestLogsBrowserState();
}

class _RequestLogsBrowserState extends State<RequestLogsBrowser> {
  late LogFilter _filter = widget.initialFilter;
  final _requestIdController = TextEditingController();
  List<RequestLogSummary>? _logs;
  List<Downstream> _downstreams = const [];
  List<Policy> _policies = const [];
  List<Upstream> _upstreams = const [];
  String? _nextCursor;
  Object? _error;
  Object? _optionsError;
  bool _loading = false;
  bool _loadingMore = false;
  bool _clearing = false;
  int _generation = 0;
  int _autoRefreshSeconds = 0;

  @override
  void initState() {
    super.initState();
    _requestIdController.text = widget.initialFilter.requestId ?? '';
    if (widget.active) {
      _load();
      _loadOptions();
    }
  }

  @override
  void didUpdateWidget(RequestLogsBrowser oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!oldWidget.active && widget.active) {
      _load();
      _loadOptions();
    }
  }

  @override
  void dispose() {
    _requestIdController.dispose();
    super.dispose();
  }

  Future<void> _loadOptions() async {
    final downstreamsFuture = widget.client.listDownstreams();
    final policiesFuture = widget.client.listPolicies();
    final upstreamsFuture = widget.client.listUpstreams();
    try {
      final downstreams = await downstreamsFuture;
      final policies = await policiesFuture;
      final upstreams = await upstreamsFuture;
      if (!mounted) return;
      setState(() {
        _downstreams = downstreams;
        _policies = policies;
        _upstreams = upstreams;
        _optionsError = null;
      });
    } catch (error) {
      if (mounted) setState(() => _optionsError = error);
    }
  }

  Future<void> _load({bool loadMore = false}) async {
    if (loadMore) {
      if (_loading || _loadingMore || _nextCursor == null) return;
    }
    final generation = loadMore ? _generation : ++_generation;
    setState(() {
      if (loadMore) {
        _loadingMore = true;
      } else {
        _loading = true;
        _loadingMore = false;
      }
      _error = null;
    });
    try {
      final page = await widget.client.listRequestLogs(
        _filter,
        cursor: loadMore ? _nextCursor : null,
        limit: 50,
      );
      if (!mounted || generation != _generation) return;
      setState(() {
        _logs = loadMore ? [...?_logs, ...page.items] : page.items;
        _nextCursor = page.nextCursor;
      });
    } catch (error) {
      if (mounted && generation == _generation) {
        setState(() => _error = error);
      }
    } finally {
      if (mounted && generation == _generation) {
        setState(() {
          _loading = false;
          _loadingMore = false;
        });
      }
    }
  }

  Future<void> _clear() async {
    if (_clearing) return;
    final confirmed = await confirm(
      context,
      title: '清空全部请求日志？',
      message: '将永久删除全部请求日志及其路由尝试记录，不影响服务日志。此操作无法撤销。',
      confirmLabel: '确认清空',
    );
    if (!confirmed || !mounted) return;
    setState(() => _clearing = true);
    try {
      await widget.client.clearRequestLogs();
      if (!mounted) return;
      await _load();
      if (mounted) showInfo(context, '请求日志已清空');
    } catch (error) {
      if (mounted) showError(context, error);
    } finally {
      if (mounted) setState(() => _clearing = false);
    }
  }

  void _setFilter(LogFilter next) {
    final requestId = next.requestId ?? '';
    setState(() {
      _filter = next;
      if (_requestIdController.text != requestId) {
        _requestIdController.value = TextEditingValue(
          text: requestId,
          selection: TextSelection.collapsed(offset: requestId.length),
        );
      }
    });
    widget.onFilterChanged?.call(next);
    if (widget.active) _load();
  }

  void _lookupRequestId() {
    final value = _requestIdController.text.trim();
    final next = _filter.copyWith(requestId: value.isEmpty ? null : value);
    if (next == _filter) {
      _load();
    } else {
      _setFilter(next);
    }
  }

  Future<void> _openDetail(RequestLogSummary log) async {
    await showDialog<void>(
      context: context,
      barrierColor: Colors.black26,
      builder: (dialogContext) => Align(
        alignment: Alignment.centerRight,
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 560),
          child: SizedBox(
            width: MediaQuery.sizeOf(dialogContext).width,
            height: double.infinity,
            child: Material(
              elevation: 16,
              child: RequestLogDetailDrawer(
                client: widget.client,
                requestId: log.id,
                onClose: () => Navigator.of(dialogContext).pop(),
              ),
            ),
          ),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final logs = _logs;
    return Column(
      children: [
        Align(
          alignment: Alignment.centerLeft,
          child: Wrap(
            spacing: 8,
            runSpacing: 8,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              LogFilterField(
                field: 'range',
                filter: _filter,
                onChanged: _setFilter,
              ),
              LogFilterField(
                field: 'downstream',
                filter: _filter,
                onChanged: _setFilter,
                downstreams: _downstreams,
              ),
              LogFilterField(
                field: 'policy',
                filter: _filter,
                onChanged: _setFilter,
                policies: _policies,
              ),
              LogFilterField(
                field: 'upstream',
                filter: _filter,
                onChanged: _setFilter,
                upstreams: _upstreams,
              ),
              LogFilterField(
                field: 'status',
                filter: _filter,
                onChanged: _setFilter,
              ),
              LogFilterField(
                field: 'retried',
                filter: _filter,
                onChanged: _setFilter,
              ),
              SizedBox(
                width: 220,
                child: TextField(
                  key: const Key('request-id-search'),
                  controller: _requestIdController,
                  onSubmitted: (_) => _lookupRequestId(),
                  decoration: InputDecoration(
                    hintText: 'request_id 精确查找',
                    isDense: true,
                    constraints: const BoxConstraints(
                      minHeight: 34,
                      maxHeight: 34,
                    ),
                    contentPadding: const EdgeInsets.symmetric(
                      horizontal: 10,
                      vertical: 0,
                    ),
                    border: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(8),
                    ),
                    prefixIcon: const Icon(Icons.search, size: 16),
                    prefixIconConstraints: const BoxConstraints(
                      minWidth: 30,
                      minHeight: 34,
                    ),
                    suffixIcon: IconButton(
                      key: const Key('request-id-search-submit'),
                      tooltip: '查找',
                      onPressed: _lookupRequestId,
                      visualDensity: VisualDensity.compact,
                      padding: EdgeInsets.zero,
                      constraints: const BoxConstraints(
                        minWidth: 30,
                        minHeight: 34,
                      ),
                      icon: const Icon(Icons.arrow_forward, size: 15),
                    ),
                  ),
                ),
              ),
              AutoRefresh(
                seconds: _autoRefreshSeconds,
                active: widget.active,
                onChanged: (seconds) =>
                    setState(() => _autoRefreshSeconds = seconds),
                onRefresh: _load,
              ),
              OutlinedButton.icon(
                key: const Key('refresh-request-logs'),
                onPressed: _loading ? null : () => _load(),
                style: compactToolbarButtonStyle(),
                icon: const Icon(Icons.refresh, size: 14),
                label: const Text('刷新'),
              ),
              OutlinedButton.icon(
                key: const Key('clear-request-logs'),
                onPressed: _clearing ? null : _clear,
                style: compactToolbarButtonStyle(),
                icon: _clearing
                    ? const SizedBox(
                        width: 14,
                        height: 14,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : const Icon(Icons.delete_sweep_outlined, size: 14),
                label: const Text('清空'),
              ),
              if (_loading && logs != null)
                const SizedBox(
                  width: 17,
                  height: 17,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
            ],
          ),
        ),
        if (_optionsError != null)
          Align(
            alignment: Alignment.centerLeft,
            child: TextButton.icon(
              onPressed: _loadOptions,
              icon: const Icon(Icons.warning_amber_rounded, size: 15),
              label: Text('筛选选项加载失败：${describeError(_optionsError!)}'),
            ),
          ),
        if (_error != null && logs != null)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    describeError(_error!),
                    style: TextStyle(color: t.danger, fontSize: 12),
                  ),
                ),
                TextButton(onPressed: () => _load(), child: const Text('重试')),
              ],
            ),
          ),
        const SizedBox(height: 10),
        Expanded(
          child: logs == null && _error != null
              ? ErrorPanel(
                  error: _error!,
                  onRetry: () => _load(),
                  onOpenSettings: widget.onOpenSettings,
                )
              : logs == null
              ? const Center(child: CircularProgressIndicator())
              : logs.isEmpty
              ? _empty()
              : Container(
                  decoration: BoxDecoration(
                    color: t.surface,
                    border: Border.all(color: t.border),
                    borderRadius: BorderRadius.circular(12),
                  ),
                  clipBehavior: Clip.antiAlias,
                  child: Column(
                    children: [
                      Expanded(
                        child: SingleChildScrollView(
                          child: SingleChildScrollView(
                            scrollDirection: Axis.horizontal,
                            child: _table(logs),
                          ),
                        ),
                      ),
                      if (_nextCursor != null)
                        Container(
                          width: double.infinity,
                          padding: const EdgeInsets.all(10),
                          decoration: BoxDecoration(
                            border: Border(top: BorderSide(color: t.border)),
                          ),
                          child: Center(
                            child: OutlinedButton.icon(
                              key: const Key('load-more-request-logs'),
                              onPressed: _loadingMore
                                  ? null
                                  : () => _load(loadMore: true),
                              icon: _loadingMore
                                  ? const SizedBox(
                                      width: 15,
                                      height: 15,
                                      child: CircularProgressIndicator(
                                        strokeWidth: 2,
                                      ),
                                    )
                                  : const Icon(Icons.expand_more, size: 15),
                              label: Text(_loadingMore ? '加载中…' : '加载更多'),
                            ),
                          ),
                        ),
                    ],
                  ),
                ),
        ),
      ],
    );
  }

  Widget _empty() {
    final t = context.tokens;
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Text('该区间暂无请求', style: TextStyle(fontSize: 13, color: t.faint)),
          if (_filter.requestId?.isNotEmpty ?? false) ...[
            const SizedBox(height: 6),
            Text(
              '请核对完整 request_id 或调整其他筛选条件',
              style: TextStyle(color: t.faint, fontSize: 12),
            ),
          ],
        ],
      ),
    );
  }

  Widget _table(List<RequestLogSummary> logs) {
    final t = context.tokens;
    return DataTable(
      headingRowColor: WidgetStatePropertyAll(t.bg),
      headingTextStyle: TextStyle(
        fontSize: 12,
        fontWeight: FontWeight.w600,
        color: t.faint,
      ),
      dataTextStyle: TextStyle(fontSize: 12, color: t.ink),
      headingRowHeight: 40,
      dataRowMinHeight: 42,
      dataRowMaxHeight: 48,
      dividerThickness: 1,
      border: TableBorder(horizontalInside: BorderSide(color: t.border)),
      columnSpacing: 20,
      horizontalMargin: 16,
      columns: const [
        DataColumn(label: Text('时间')),
        DataColumn(label: Text('来源')),
        DataColumn(label: Text('下游')),
        DataColumn(label: Text('分组')),
        DataColumn(label: Text('最终上游')),
        DataColumn(label: Text('尝试'), numeric: true),
        DataColumn(label: Text('状态')),
        DataColumn(label: Text('首字节'), numeric: true),
        DataColumn(label: Text('总耗时'), numeric: true),
        DataColumn(label: Text('输入 / 输出 tokens'), numeric: true),
      ],
      rows: [
        for (final log in logs)
          DataRow(
            key: ValueKey('request-log-row-${log.id}'),
            cells: [
              _cell(log, Text(_stamp(log.createdAt))),
              _cell(log, Text(_sourceLabel(log.source))),
              _cell(log, _nameCell(log.downstreamName, log.downstreamId)),
              _cell(log, _nameCell(log.policyName, log.policyId)),
              _cell(log, _nameCell(log.upstreamName, log.upstreamId)),
              _cell(log, Text('${log.attempts}')),
              _cell(log, _status(log)),
              _cell(log, Text(log.ttfbMs == null ? '—' : '${log.ttfbMs} ms')),
              _cell(log, Text('${log.durationMs} ms')),
              _cell(
                log,
                Tooltip(
                  message: '缓存读取 ${log.cacheReadTokens} tokens',
                  child: Text('${log.inputTokens} / ${log.outputTokens}'),
                ),
              ),
            ],
          ),
      ],
    );
  }

  DataCell _cell(RequestLogSummary log, Widget child) =>
      DataCell(child, onTap: () => _openDetail(log));

  Widget _nameCell(String? name, String? id) {
    final label = name?.isNotEmpty == true ? name! : id;
    return ConstrainedBox(
      constraints: const BoxConstraints(maxWidth: 180),
      child: Text(
        label?.isNotEmpty == true ? label! : '—',
        overflow: TextOverflow.ellipsis,
      ),
    );
  }

  Widget _status(RequestLogSummary log) {
    final t = context.tokens;
    final errorColor = Theme.of(context).colorScheme.error;
    final passthrough =
        isClientPassthroughStatus(log.status, log.statusClass) ||
        log.statusClass == 'client_error';
    final clientLabel = clientErrorSemanticLabelZh(
      log.status,
      errorCode: log.errorCode,
    );
    final (label, color) = switch (log.statusClass) {
      'success' => (statusClassLabelZh('success'), t.success),
      'client_error' => (clientLabel, t.warnInk),
      'rejected' => (statusClassLabelZh('rejected'), t.warnInk),
      'canceled' => (statusClassLabelZh('canceled'), t.dim),
      'upstream_error' => (statusClassLabelZh('upstream_error'), errorColor),
      _ when log.statusClass.isNotEmpty => (log.statusClass, errorColor),
      _ when log.status >= 200 && log.status < 300 => ('成功', t.success),
      _
          when log.status >= 400 &&
              log.status < 500 &&
              log.status != 401 &&
              log.status != 403 &&
              log.status != 429 =>
        (clientLabel, t.warnInk),
      _ when log.status >= 400 && log.status < 500 => (
        statusClassLabelZh('rejected'),
        t.warnInk,
      ),
      _ => (statusClassLabelZh('upstream_error'), errorColor),
    };
    final errorMessage = log.errorMessage?.trim() ?? '';
    final tooltipMessage = passthrough
        ? (errorMessage.isEmpty
              ? clientErrorExplanationZh(log.status, errorCode: log.errorCode)
              : '${clientErrorExplanationZh(log.status, errorCode: log.errorCode)}\n上游返回信息：$errorMessage')
        : (log.errorMessage ?? log.errorCode ?? 'HTTP ${log.status}');
    return Tooltip(
      message: tooltipMessage,
      child: Text(
        log.statusClass == 'upstream_error'
            ? '$label (${log.status})'
            : '$label ${log.status}',
        style: TextStyle(
          color: color,
          fontSize: 12,
          fontWeight: FontWeight.w500,
        ),
      ),
    );
  }
}

String _stamp(DateTime? value) {
  if (value == null) return '—';
  final local = value.toLocal();
  String two(int number) => number.toString().padLeft(2, '0');
  return '${local.month}-${two(local.day)} ${two(local.hour)}:${two(local.minute)}:${two(local.second)}';
}

String _sourceLabel(String source) => switch (source) {
  'gateway' => '网关',
  'chat' => '对话',
  _ => source.isEmpty ? '—' : source,
};
```


---

## 十一、决策 7（唯一结论）：逐文件测试改造清单（Go 与 Flutter）
本节给出可以直接落地的全部测试文件改动与新增完整源码。**所有代码块均已从仓库外完整副本的实测文件中直接读取嵌入（已分别经过 `gofmt` 与 `dart format` 格式化）**，不是在文档里手工默写的示意代码。

### 11.1 沙盒实测结论、统计口径与测试编写铁律

#### 11.1.1 验证边界与标记口径

- **仓库外验证，原仓代码零改动**：全部生产代码与测试改动先在仓库外完整副本 `W:\QoderCN\verify_backend_full`（对应原仓 `backend/`，Go module 根目录，module 名 `github.com/aceaura/model-surge-relay/backend`）和 `W:\QoderCN\verify_frontend_full`（对应原仓 `frontend/`，pub 包名 `msr_admin`）实施并实测。目标仓库 `W:\github.com\aceaura\model-surge-relay` 现有业务与测试代码**未因本规格的验证而被改动**，参照仓库 `W:\github.com\aceaura\model-surge-upstream` 全程**一字节未动**。本节下方代码块与实测副本文件逐字节一致（含末尾换行前的全部内容；Go/Dart 文件本身均以单个换行结尾）。
- **文件变更标记**：下表中的「新文件」即 1.3 节「新增」约定的文件级标记（仓库当前不存在，实施时新建）；「修改现有文件」按给出的替换范围或整文件定稿修改；「零改动」表示原仓该测试文件一个字节都不用改，且在沙盒实测通过。
- **真实文件差集核对**：用逐文件 SHA-256 对比原仓与沙盒副本，实际差集与本节清单**完全相等**（脚本断言相等，非估算）：
  - Go：修改生产文件 **13** 个、新增生产 `.go` 文件（新文件）**4** 个；修改测试文件 **1** 个（`svclog/tee_test.go`）、新增测试文件（新文件）**9** 个；删除 `.go` 文件 **0** 个。生产 17 个 + 测试 10 个 = 本次共涉及 **27** 个 `.go` 文件。
  - 前端 `lib/`：修改 `main.dart`、整文件重写 `logs_page.dart`、新建 `request_logs_browser.dart`（新文件）、删除 `service_log_tab.dart`，共 **4** 个文件变动；其余 `lib/` 下 `.dart` 文件全部零改动。
  - 前端 `test/`：原仓有 **37** 个 `*_test.dart` 测试文件（另有非测试辅助文件 `test_support.dart`，保持零改动）。其中 **33** 个零改动、**1** 个整文件重写（`logs_page_test.dart`）、**2** 个小改（`policy_cost_and_client_error_test.dart`、`policy_hardening_ui_test.dart`）、**1** 个删除（`service_log_tab_test.dart`）；新增 2 个测试文件（新文件：`request_logs_browser_test.dart`、`logs_navigation_test.dart`）。改造后共 `37 - 1 + 2 = 38` 个 `*_test.dart` 文件。

#### 11.1.2 环境硬约束与统计口径（防假绿）

1. **本机禁止 `-race`**：本机 Go 环境无 gcc（无 cgo），任何 `go test` **严禁加 `-race`**。
2. **逐包串行、禁止跨进程并发共用 DSN**：每个 `go test` 命令固定带 `-count=1 -p 1`（禁用测试结果缓存并限制包内并行编译/执行），且**严禁同时启动两个 `go test` 进程连同一个 `TEST_PG_DSN`**。原因：`backend/internal/testenv` 的 PG schema 名按测试二进制 basename（如 `gateway.test.exe`）哈希生成——两个不同目录的副本（例如仓库 `backend/` 与沙盒 `verify_backend_full/`）跑 `./gateway/` 时 basename 相同，会共享同一个 PG schema 并互相 `TRUNCATE`；并且同一实例上不同包并发跑也会相互干扰 `store`/`settings` 的全局表或连接。
3. **显式测试环境变量**：沙盒实测使用 `TEST_PG_DSN=postgres://msr:msr@127.0.0.1:55441/msr_test?sslmode=disable` 与 `TEST_REDIS_ADDR=127.0.0.1:56391`（验收时可换为一次性新起容器的连接串，见 12.2）。如果漏配这两个变量，`testenv` 会让依赖 PG/Redis 的测试直接 `SKIP`——因此验收**必须核对 `-v` 日志的 PASS 数与 `SKIP=0`**，不能只看 `go test` 退出码（全 SKIP 也会 exit 0）。
4. **退出码与日志解析纪律**：先把 stdout/stderr 重定向到文件并**立刻保存 `$?` 真实退出码**，再做文本统计；不要用 `go test ... | tail` 的退出码（管道退出码是最后一个命令的）。统计口径（均按整行正则匹配）：
   - `top_pass`：正则 `^--- PASS:` 匹配行数（**无缩进**，即顶层测试函数通过数）。
   - `sub_pass`：正则 `^\s+--- PASS:` 匹配行数（**有缩进**，即子测试通过数）。Go 的 `-v` 输出会分别打印顶层与子测试的 `--- PASS:` 行，因此 `top_pass` 与 `sub_pass` 是两个独立口径，**不能相加当成测试函数数**。
   - `fail`：正则 `^\s*--- FAIL:` 匹配行数；`skip`：正则 `^\s*--- SKIP:` 匹配行数。合格判据：exit=0、`fail=0`、`skip=0`。
   - 另外所有沙盒测试文件内部没有用例调用 `t.Skip` 来跳过本规格的新测试（`Test...` 数量与上方 `top_pass`/`sub_pass` 完全对应，未靠 SKIP 凑绿）。

#### 11.1.3 后端静态门禁与测试实测结果

后端静态门禁（cwd 为 `verify_backend_full`，即原仓 `backend/` 目录）：

| 门禁命令 | 实测退出码 | 实测输出 | 判定 |
| --- | --- | --- | --- |
| `go build ./...` | 0 | 空输出 | 通过（生产代码全量可编译） |
| `go vet ./...` | 0 | 空输出 | 通过（含全部测试文件的 vet 静态检查） |
| `gofmt -l` 检查本次 27 个变更/新增 `.go` 文件 | 0 | 空输出（0 行） | 通过，27 个文件全部已格式化 |
| `gofmt -l .`（全目录对照） | 0 | 仅 1 行：`domain/retry_policy.go` | **预存现象**：`domain/retry_policy.go` 在原仓基点 `bdc6c9b` 上即未被 `gofmt` 对齐（结构体 tag 前空格）。本规格**不修改该无关文件**（已在沙盒还原为原字节后复测 `build`/`vet`/`gofmt`），故 12.1 验收门禁按「本次 27 个变更文件」检查 `gofmt -l` 为空，避免要求顺手改无关文件 |

9 个改动/新增覆盖包逐包串行实测汇总（口径见 11.1.2）：

| 包路径（`backend/` 下执行） | 最终 exit | `top_pass`（顶层 PASS） | `sub_pass`（子测试 PASS） | FAIL | SKIP | 说明 |
| --- | --- | --- | --- | --- | --- | --- |
| `./svclog/` | 0 | 16 | 0 | 0 | 0 | 首轮即全绿；含 `tee_test.go` 改造与 `quote_test.go` 新增、`ring_test.go` 零改动 |
| `./httpapi/` | 0 | 7 | 4 | 0 | 0 | 首轮即全绿；含 `logger_test.go` 新文件 2 个测试，存量 `httpapi_test.go` 与 `request_log_test.go` 零改动通过 |
| `./proxy/` | 0 | 42 | 20 | 0 | 0 | 首轮即全绿；含 `debuglog_test.go` 新文件 8 个测试，存量测试零改动通过 |
| `./gateway/` | 0 | 52 | 36 | 0 | 0 | 首轮 exit=1（唯一失败为预存 `TRUNCATE` 死锁，详见 11.1.4）；严格死锁限定整包重跑第 2 次 exit=0 全绿（表中为最终全绿轮数据） |
| `./settings/` | 0 | 10 | 10 | 0 | 0 | 首轮即全绿；含 `service_log_test.go` 新文件 3 个测试 |
| `./store/` | 0 | 40 | 45 | 0 | 0 | 首轮即全绿；含 `circuit_log_test.go` 新文件 2 个测试 |
| `./ratelimit/` | 0 | 12 | 2 | 0 | 0 | 首轮即全绿；含 `limiter_log_test.go` 新文件 2 个测试 |
| `./reqlog/` | 0 | 25 | 10 | 0 | 0 | 首轮即全绿；含 `component_log_test.go` 新文件 1 个测试 |
| `./chat/` | 0 | 25 | 47 | 0 | 0 | 首轮即全绿；含 `service_log_test.go` 新文件 3 个测试 |
| **9 包最终合计** | **全部 0** | **229** | **174** | **0** | **0** | 所有包在 `backend/` 目录下逐包串行执行 `go test -count=1 -p 1 -v <包路径>` |

**全模块 25 个测试包完整串行回归（同一最终生产代码状态加跑）**：在还原 `domain/retry_policy.go` 无关空白后，对 `backend/` 下所有含 `*_test.go` 的 **25** 个包逐包串行执行 `go test -count=1 -p 1 -v <pkg>`：结果 **25/25 全部首轮一次通过、零重跑**，`top_pass` 合计 **536**、`sub_pass` 合计 **572**、`FAIL=0`、`SKIP=0`（每包 exit 均为 0）。除上表 9 包外，其余 **16** 个未新增测试的包全部兼容通过（下面列出其中 12 个代表性包，其余 `apperr`、`cache`、`config` 等也在 25 包全过清单内）：

| 其余加跑包路径 | exit | `top_pass` | `sub_pass` | FAIL | SKIP | 说明 |
| --- | --- | --- | --- | --- | --- | --- |
| `./adminapi/` | 0 | 37 | 22 | 0 | 0 | 管理 API（PG 请求日志、详情、清空、用量统计、设置、服务日志 handler）回归首轮即全绿 |
| `./e2e/` | 0 | 10 | 6 | 0 | 0 | 端到端栈回归（含三协议重启与安全日志、热加载与 log writer 关闭、dry-run 鉴权）首轮全过 |
| `./runtime/` | 0 | 46 | 8 | 0 | 0 | 运行时状态/亲和/熔断与 `upstream_usage_windows` 计量回归 |
| `./router/` | 0 | 26 | 46 | 0 | 0 | 选路器候选与排除原因回归 |
| `./selection/` | 0 | 76 | 105 | 0 | 0 | 12 类策略选择算法与能力/成本/配额过滤回归 |
| `./domain/` | 0 | 19 | 113 | 0 | 0 | 领域模型/重试策略/协议路径回归（同时证实还原 `retry_policy.go` 后行为不变） |
| `./protocol/` | 0 | 16 | 43 | 0 | 0 | 三协议适配器请求/响应/SSE 编解码回归 |
| `./capability/` | 0 | 21 | 6 | 0 | 0 | 能力矩阵与拒绝原因回归 |
| `./effort/` | 0 | 22 | 27 | 0 | 0 | 推理档位映射回归 |
| `./affinitypin/` | 0 | 4 | 0 | 0 | 0 | 会话亲和 pin Redis 读写回归 |
| `./metrics/` | 0 | 5 | 0 | 0 | 0 | 指标与用量窗口读取回归 |
| `./trace/` | 0 | 6 | 14 | 0 | 0 | 请求轨迹记录与详情序列化回归 |

（完整 25 包逐包 `-v` 日志与汇总 JSON 在沙盒 `W:\QoderCN\all_go_pkgs\all_pkgs_summary.json` 留存。）

#### 11.1.4 预存 `TRUNCATE ... SQLSTATE 40P01` 死锁：基线对照证据与严格豁免规则（唯一结论）

**结论**：本规格新增/改造的测试本身 100% 通过。在 `gateway` 包整包跑时偶发出现的唯一失败，是**原仓预存的测试夹具死锁竞态**，签名固定为：

```text
    affinity_pin_test.go:257: truncate policy test tables: ERROR: deadlock detected (SQLSTATE 40P01)
```

（另一处同签名位置为 `retry_policy_test.go:124`，错误文本完全相同，均出自 `gateway/gateway_test.go:35` 的 `t.Fatalf("truncate policy test tables: %v", err)`。）

**根因（读源码核实）**：
1. `gateway/gateway_test.go:33-37` 的 `newTestStore` 每次新建 fixture 都执行 `TRUNCATE system_settings, upstream_runtime, policy_cursors, policy_upstreams, downstreams, upstreams, policies CASCADE`。`CASCADE` 连带 `upstream_usage_windows` 等外键引用表，需要获取 `ACCESS EXCLUSIVE` 锁。
2. 上一段请求 HTTP 响应返回后，`runtime` 异步用量落库事务（向 `upstream_usage_windows` 执行 `INSERT ... ON CONFLICT` 并持有对 `upstreams` 父表行的外键引用锁）可能尚未提交。`TRUNCATE` 与在途外键写入互相等待，PG 在 `deadlock_timeout`（默认 1s，失败用例耗时均约 1.5s）后报 `SQLSTATE 40P01` 死锁。日志中常伴随 `insert or update on table "upstream_usage_windows" violates foreign key constraint "upstream_usage_windows_upstream_id_fkey" (SQLSTATE 23503)` 或 `WARN pg circuit open; using local snapshots component=misc ... error="closed pool"`（后续测试关闭旧 pool 后后台 goroutine 退出时的提示），这些 WARN 日志不是测试失败原因。
3. 甚至**单个测试函数内部**也会自触发：`TestGatewayAffinityPinNeverWrittenOnFailureNon2xxOrDefaultConfig` 在函数体内顺序调用了三次 `newFixture`（`f`、`f2`、`f3`），`f3 := newFixture(t, 5)` 正好位于 `gateway/affinity_pin_test.go:257`。因此只重跑该用例、不并发跑其他测试，也有约五分之一到三分之一的概率再撞上一次。

**未改基线对照实测**（在从未修改过的原仓后端纯复制件 `W:\QoderCN\verify_backend_baseline` 上运行，同一套隔离 PG/Redis 实例）：

| 基线运行命令（cwd 为基线 `backend/`） | 实测 exit | 实测结果 |
| --- | --- | --- |
| `go test -count=5 -p 1 -v -run '^TestGatewayAffinityPinNeverWrittenOnFailureNon2xxOrDefaultConfig$' ./gateway/` | 1 | 5 次中 **4 次 PASS、1 次 FAIL**，唯一失败行即 `affinity_pin_test.go:257: truncate policy test tables: ERROR: deadlock detected (SQLSTATE 40P01)` |
| `go test -count=1 -p 1 -v ./gateway/` | 1 | 顶层 PASS **48**、子测试 PASS **31**、FAIL **1**，唯一失败同样是 `affinity_pin_test.go:257` 同一 `SQLSTATE 40P01`（基线共 49 个顶层测试） |

与本规格沙盒 `verify_backend_full` 对照：沙盒 `gateway` 共 **52** 个顶层测试（49 + 新增的 3 个测试函数），子测试 **36** 个（31 + `TestGatewayDebugRejectSourcesMatrix` 新增的 5 个子用例）。首轮出现 1 次预存死锁失败时 `top_pass=51, sub_pass=36, fail=1`；整包重跑全绿时 `top_pass=52, sub_pass=36, fail=0`——**新增测试与其余存量测试在所有轮次中从未失败过一次**。

**验收时的严格豁免与有限重跑规则（实现者必须原样写进验收脚本）**：
1. **本规格不改这些预存测试文件**：`gateway/gateway_test.go`、`gateway/affinity_pin_test.go`、`gateway/retry_policy_test.go` 一律保持原样，不为了让日志好看而篡改测试或 `TRUNCATE` 逻辑（`gateway/` 下唯一测试改动是新增 `gateway/debug_events_test.go` 新文件）。根治该预存竞态（例如 `TRUNCATE` 前先停止该 fixture 的后台用量写入 goroutine，或改用单 fixture + 定向删行）属于独立的测试基建改造，不在本需求范围内。
2. 首轮 `go test -count=1 -p 1 -v <pkg>` 若 exit=0 且 `fail=0`、`skip=0`，直接判通过，不重跑。
3. 首轮若 exit≠0，先从日志提取所有形如 `^\s*\S+_test\.go:\d+:` 的失败明细行 `test_fail_lines`。**仅当 `test_fail_lines` 非空，且每一行都同时包含子串 `truncate`（转小写比较）、`deadlock detected` 与 `SQLSTATE 40P01` 时，才允许重跑**。只要有一行是业务断言失败（如 `expected`、`got`）、panic、编译失败或其他错误，立即判硬失败并停止，**禁止重跑掩盖真实缺陷**。
4. 满足上述严格条件时，对该**整个包**重跑 `go test -count=1 -p 1 -v <pkg>`（整包重跑而非只 `-run` 单测，避免漏掉包内其他测试并减少进程启动开销），**最多重跑 3 次**，一旦某轮 exit=0 且 `fail=0`、`skip=0` 立即停止并判该包通过；若 3 次重跑后仍未通过，判硬失败。验收报告中**必须如实记录首轮失败行原文、重跑次数与最终全绿轮计数**，不得只写「一次通过」。
5. **沙盒实测重跑实录**（与上述规则第 2–4 步完全一致的过程）：首轮 `./gateway/` 在 `TestGatewayAffinityPinNeverWrittenOnFailureNon2xxOrDefaultConfig` 撞 1 次死锁（exit 1）；先做了一次单测 `-run` 重跑又撞 1 次同签名死锁（exit 1，进一步证实单次重跑不保证收敛）；随后按**整包重跑**执行：第 1 次整包重跑有 2 处失败（`affinity_pin_test.go:257` 与 `retry_policy_test.go:124`，经脚本断言全部 `_test.go` 失败行均为 `truncate policy test tables ... deadlock detected ... SQLSTATE 40P01` 签名，无一条断言失败），**第 2 次整包重跑 exit=0、52 个顶层测试与 36 个子测试全部 PASS、FAIL=0、SKIP=0**（12.2 给出了开箱即用的 Python 严格门禁执行脚本）。

#### 11.1.5 后端日志契约断言要点（写断言前必看）

- **stdout level 大写、ring level 小写**：`svclog.Tee` 传给下游 handler（stdout `slog.NewJSONHandler`）的 record 保留原始 `slog.Level`，因此 stdout JSON 的 `"level"` 是 `"DEBUG"`/`"INFO"`/`"WARN"`/`"ERROR"`；写入 `Ring` 的 `Entry.Level` 由 `normalizeSlogLevel` 归一为小写 `"debug"`/`"info"`/`"warn"`/`"error"`。测试断言 stdout 用大写，断言 `ring.Since` 返回的 `Entry.Level` 用小写。
- **`_svclog_raw` 必须作为当次调用的 attr 传入，严禁放进 `logger.With(...)`**：`Tee.Handle` 在 `record.Attrs` 里扫描 `bool` 值为 `true` 的 `_svclog_raw`（常量 `rawMessageAttrKey`）。命中后：① 复制一份去掉该 attr 的 record 交给 stdout（所以 stdout JSON **不含** `_svclog_raw` 键）；② ring 的 `Message` 原样等于 `record.Message`（多行换行原样保留，不拼 `key=value` 后缀）。若用 `logger.With("_svclog_raw", true)`，attr 存在 `teeHandler.attrs` 而不在 `record` 里，预扫描看不到 `hasRaw`，结果 ring `Message` 虽因 `metadata.raw` 保持原文，但 **stdout JSON 会多出 `"_svclog_raw":true` 字段**——全规格统一禁止这种写法。
- **敏感 attr 在 ring 与 stdout 同步掩码（第三轮更新，原「只遮 ring」作废）**：`Tee` 写入 ring 时（`Attrs` map 与 `formatAttrsMessage` 的 `k=v` 文本）会把 `IsSensitiveKey` 命中的敏感键值替换为 `"***"`；第三轮起传给 `next` 的结构化 attr 也经 `sanitizeSlogAttrs`（§14.1）同步把敏感键值替换为 `"***"`（`record.Message` 与非敏感标量保持原样）。这带来两条测试断言规则：
  1. `logAppliedSettings` 给 slog 传的 `"gateway_key"` 参数本身只能是状态字面量 `"changed"` 或 `"unchanged"`（真实网关密钥绝不作为 attr 值传入），所以测试应断言 **ring `Attrs["gateway_key"] == "***"`** 且 **stdout 结构化 `"gateway_key":"***"`**，同时 **ring `Message` 与 stdout `"msg"` 含 `gateway_key=unchanged`**。
  2. 任何业务 slog 调用**都不得把密钥原文作为 attr 值或 message 片段传入**（尤其 `record.Message` 在两侧均原样保留，不会自动脱敏）——这正是 9.5 节红线与各 `NeverLeak` 测试同时 grep ring JSON 与 stdout 文本的原因。
- **`component` 与 `attrs` JSON 形态**：`"component"` attr 决定 ring `Source` 且不写入 ring `Attrs`（stdout JSON 保留 `"component"` 字段，现有 `request_log_test.go` 允许它存在）。`Attrs` 为空时 ring 条目存 `nil`，`LogEntry` 的 JSON tag 是 `json:"attrs,omitempty"`，序列化到前端时没有 `attrs` 键——所以前端测试辅助函数用可空 `'attrs': ?attrs` 构造（Dart 3 null-aware map entry 语法）。
- **普通 slog 非 raw 模式拼尾格式**：未命中 `_svclog_raw` 且 `len(Attrs) > 0` 时，ring `Message = record.Message + " " + formatAttrsMessage`，key 经 `sort.Strings` 字典序排列（如 `addr` 在 `plane` 前、`attempts` 在 `duration_ms` 前），value 为字符串且含空白或双引号时用 `strconv.Quote` 加引号转义。普通 slog 的 string attr 传原始字符串即可，**不要预先套 `svclog.QuoteToken`**（会双重加引号）；只有通道 P 模板与 `_svclog_raw` 预拼 `msg` 内部才调 `svclog.QuoteToken`。
- **`settings/service.go` 用全局 `slog` 的前提与测试隔离**：`settings/service.go` 的 `logAppliedSettings`（`slog.Info`）与 `apply settings failed`/`settings sync deferred`/`settings sync recovered`（`slog.Warn`/`slog.Info`）都走 `slog.Default()`。生产 `cmd/server/main.go` 第 32–34 行固定执行 `log := slog.New(svclog.Tee(slog.NewJSONHandler(os.Stdout, nil), ring))` 与 `slog.SetDefault(log)`，因此生产进程里 `slog.Default()` 就是 Tee JSON logger——进 ring、stdout 去 `_svclog_raw`、level 大写。反之，如果某个测试没有调用 `slog.SetDefault(Tee logger)`（例如未设置全局 logger 的集成测试进程直接走 Go 默认 text handler），`logAppliedSettings` 会打到该默认 text handler 上且行尾带原始 ` _svclog_raw=true`——这是**非 Tee 默认 logger 环境下的预期表现**，不是泄漏。因此 `settings/service_log_test.go` 用 `withCapturedDefaultSlog` 显式安装 Tee 到 `slog.Default()` 并在用例结束恢复。所有会改 `slog.SetDefault` 的新测试（`httpapi/logger_test.go`、`settings/service_log_test.go`、`chat/service_log_test.go`）**均不调用 `t.Parallel()`**，`svclog/tee_test.go` 里原有的 4 个 `t.Parallel()` 只用各自局部 `slog.New(Tee(...))` logger、不改全局默认 logger，故进程内串行执行无全局状态竞争。
- **通道 P 只进 ring 不进 stdout**：`→`、`←`、`← error`、`↻ retry`、`resolve` 成功行、`policy` 选定行都通过 `DebugSink.Push` 直接进 `Ring`，stdout JSON 日志中**不应出现**这些 body/SSE 行（`httpapi` 与 `proxy` 测试分别断言了这一点）。零改动继续通过的现有测试包括 `httpapi/httpapi_test.go` 的 `TestStructuredGatewayLogIsCompleteAndSecretFree`、`httpapi/request_log_test.go` 的 `TestRequestLoggerSkipsHealthAndServiceLogs`、`svclog/ring_test.go` 全部用例（均已实测 PASS）。

#### 11.1.6 前端测试铁律与实测结果（全部经实测验证）

前端沙盒 `W:\QoderCN\verify_frontend_full` 实测汇总：

| 门禁/测试项 | 执行命令（cwd 为 `frontend/` 副本根） | 实测退出码 | 实测结果 |
| --- | --- | --- | --- |
| 依赖准备 | `flutter pub get --offline` | 0 | 成功（未修改 `pubspec.yaml` / `pubspec.lock`） |
| 静态分析 | `flutter analyze` | 0 | `No issues found! (ran in 2.7s)`，生产与测试代码合计 **0** 条 issue（含 `unused_import` 零告警） |
| 全量测试 | `flutter test`（不带路径参数，跑全部 38 个 `*_test.dart` 文件） | 0 | 最后一行 `00:42 +325: All tests passed!`：Flutter 测试运行器口径共 **325** 个用例通过（包含全部 `test` 与 `testWidgets` 用例总数），失败 0、跳过 0 |
| 死代码残留 grep | 在 `lib` 与 `test` 下搜索 `ServiceLogTab`、`service_log_tab`、`_RequestLogsTab`、`_logSeed` | 0（无匹配行） | 四个标识符全部零命中 |

**Flutter 测试编写与排坑铁律**（新写或修改测试时必须遵守）：

1. **单流 `LogsPage` 严禁 `pumpAndSettle`**：当 `active: true` 时新 `LogsPage` 持有 1.5s `Timer.periodic`，`pumpAndSettle` 会因为永远有未到期周期定时器而卡死或超时。统一使用 11.3 源码内置的固定帧 helper：
   - `pumpLogs`：设置 `tester.view.physicalSize = const Size(1500, 1000)` 与 `tester.view.devicePixelRatio = 1`，并 `addTearDown(tester.view.reset)`。**视口尺寸必须设**：默认测试视口是 800×600，`PageHeader` 标题加右侧 6 个紧凑控件的总宽度会超出约 750px 的内容宽度导致 Row 溢出 41px 报 layout overflow。组件树为 `MaterialApp(theme: buildAppTheme(), home: Scaffold(body: child))`，随后 `pump()` + `pump(50ms)`。
   - `pumpRoute`：专用于 `ConfirmDialog` 等路由弹窗的打开与关闭（`pump()` + `pump(350ms)` + `pump(50ms)`）。弹窗退出过渡动画约 200ms，若只推进 160ms（例如 10 帧 × 16ms），弹窗仍在树中会导致后续断言误判。
   - 每个用例主体放在 `try { ... } finally { await unmountLogs(tester); }` 中，`unmountLogs` 执行 `pumpWidget(const SizedBox.shrink())` + `pump()`，主动销毁 `LogsPage` 以取消周期 Timer 以及 `showError` 底层 `TopToast` 的自动消失 Timer，防止测试结束时触发 `A Timer is still pending even after the widget tree was disposed`。
   - **不要嵌套两层 `MaterialApp`**：传给 `pumpLogs` 的 `child` 直接是 `LogsPage(...)`（或返回 `LogsPage(...)` 的 builder 闭包），不要再在外层已有 `MaterialApp` 的情况下给 `child` 包一层 `MaterialApp` 再拆掉——外层 widget 类型树形变化会把 `LogsPage` 的 Element 卸载重建，导致 `initState` 二次执行多发一次 `since=0` 的 `_reload`（本规格 `active=false` 用例初稿就踩过这个坑并修正为 `host` 直接返回 `LogsPage`）。
2. **`RequestLogsBrowser` 可沿用 `test_support.dart` 的 `pumpPage`**：PG 浏览器内部 `AutoRefresh(seconds: _autoRefreshSeconds, ...)` 默认 `_autoRefreshSeconds = 0`（`Duration.zero`），`AutoRefreshController` 只在 `interval > Duration.zero` 时创建 `Timer.periodic`，因此 `RequestLogsBrowser` 默认不建周期 Timer，迁移测试沿用原有 `pumpPage`（及原有用例已有的 `pumpAndSettle`）实测全部通过。
3. **底部接近阈值用 `< 40.0` 而非 `< 1.0`**：`ListView.separated` 未指定 `itemExtent` 时，`maxScrollExtent` 是按已布局 item 外推的估算值，第一次 `jumpTo(maxScrollExtent)` 后尾部行完成布局，估算值可能再增长约 26px。测试断言「已跟随到底部」写 `position.maxScrollExtent - position.pixels` 小于 `40.0`（与 `_onUserScroll` 的 40px 判定阈值一致）；而「未回到底部」断言仍用 `_follow` 图标/状态与离底距离共同验证。
4. **`SelectableText` 查找与属性**：`find.text(message)` 会同时匹配到 `SelectableText` 内部 `EditableText` 包裹的 `Text` widget，直接 `tester.widget<SelectableText>(find.text(...))` 会抛类型转换异常。必须写 `find.widgetWithText(SelectableText, msg)`。另外本机 Flutter SDK 的 `SelectableText` 没有公开 `softWrap` getter，不要写 `expect(st.softWrap, ...)`（本规格用 `fontSize == 12.5` 筛出内容列 `SelectableText` 来收集可见消息）。
5. **`AdminShell` / `IndexedStack` 导航测试要点**：
   - `AdminShell` 的 `IndexedStack` 同时挂载全部 7 个页签，非当前页处于 offstage 状态。查找离屏页必须用 `find.byType(ChatPage, skipOffstage: false)`（`LogsPage` 同理）；`tester.widget<IndexedStack>(...).index` 静态类型是 `int?`；`RequestLogDetailDrawer.onClose` 类型是 `VoidCallback?`，调用写 `drawer.onClose!()`。
   - 必须给 `MethodChannel('flutter_timezone')` 注册 mock handler 返回 `'Asia/Shanghai'`，并在 `tearDown` 清除；`AdminShell` 相关测试全程用固定帧 `pump`（如 `pumpShellFrames` 每次 100ms），不用 `pumpAndSettle`。
   - 因为 `IndexedStack` 同时挂载 7 个子页，新 `LogsPage` 在日志页签未激活时也会以 `active: false` 挂载一次：`initState` 会发一次 `GET /admin/logs/service`、`GET /admin/upstreams`、`GET /admin/downstreams`（内部各有 `try/catch` 兜底），但不创建 1.5s 周期 Timer。所以 `admin_shell_test.dart`、`policy_tuning_test.dart` 等原有 mock 即便没有专门路由这些路径也不会抛未捕获异步异常（fallback 返回默认 JSON 或内部捕获），实测**零改动全过**。
6. **请求计数断言注意代际守卫**：`_reload` 与 `_clear` 成功会递增 `_pollGeneration`。测试「清空期间慢 `_poll` 返回被丢弃」用 `Completer<http.Response>` 挂起一次 `since` 请求、完成 `DELETE` 后再 `complete` 旧响应，断言旧响应既未写回列表也未覆盖 `_since=0`。这类测试每个步骤之间用固定帧推进，确保 `async` 续体已执行到挂起点再触发下一步。

---

### 11.2 Go 逐文件测试清单与定稿代码

**总原则**：Go 侧测试改动只有 **1 个现有文件修改 + 9 个新文件新增**，其余所有存量 `*_test.go` 文件**零改动**。为彻底避免「补丁行号偏移导致贴错位置」，下面 **10 个文件全部给出格式化后的整文件完整定稿源码**——实施时逐文件新建或整体覆盖即可，落盘后执行 `gofmt -l` 必然输出为空。

各文件包级私有 helper 均带专属命名（或放在互不相同的 package 内），已在对应包整包编译与 `go vet ./...` 实测通过，不存在与存量测试文件的重名冲突。例如 `proxy/debuglog_test.go` 复用存量 `proxy_test.go` 中的 `testUpstream`、`inbound`、`roundTripFunc`（均已核实存在且签名匹配），不重复定义；`gateway/debug_events_test.go` 使用 `package gateway`（内部测试包，**不要 import `httpapi`**，因为 `httpapi` 依赖 `gateway`，同包测试再反向 import 会构成循环依赖——日志断言通过自写的内存 `Logger` 捕获器 `dbgEventCaptureLogger` 与 `Ring` 完成）。

#### 11.2.0 文件与测试函数总表

| 仓库内路径（相对仓库根） | 变更性质 | 测试函数清单（未标「原有」者均为本次新增测试） | 主要覆盖规格节 |
| --- | --- | --- | --- |
| `backend/svclog/tee_test.go` | 修改现有文件（整文件定稿替换） | `TestTeeForwardsAndCapturesWithAttrsAndGroups`（原有）、`TestTeeSkippedPathsOnlyBypassRing`（原有）、`TestTeeConcurrentWrites`（原有）、`TestTeeForwardsHandlerErrorAndStillCaptures`（原有）、`TestTeeLevelsAndSourceDefaults`（新增）、`TestNormalizeSlogLevelBoundaries`（新增）、`TestTeeRawMessageStripsMarkerAndAttrsPreserved`（新增）、`TestTeeSensitiveAttrsAndErrorStringified`（新增）、`TestTeeSkippedPathsExpandedAndExact`（新增）、`TestTeeFormatAttrValueVariants`（新增）、`TestRingPushNormalizesAndKeepsMultiline`（新增） | 3.2、3.4、9.2、9.4 |
| `backend/svclog/quote_test.go` | 新文件（新增） | `TestQuoteTokenFormats`（新增）、`TestSensitiveAttrKeyExactSet`（新增） | 3.4、9.4 |
| `backend/httpapi/logger_test.go` | 新文件（新增；原仓不存在此文件） | `TestSlogLoggerBranchesRingAndStdout`（新增）、`TestRequestLoggerRingSourceAndSkip`（新增） | 7.3、7.4、9.5 |
| `backend/proxy/debuglog_test.go` | 新文件（新增） | `TestDebugBodyExamplesAndRedaction`（新增）、`TestDebugQuoteTokenMediaTypeAndSafeEndpoint`（新增）、`TestAttemptDebugJSONSuccessExactLinesAndSecretFree`（新增）、`TestAttemptDebugSSEMultilineSingleEntryAndPassthrough`（新增）、`TestAttemptDebugRetryStatusDrainsBodyWithoutChangingMetrics`（新增）、`TestAttemptDebugStageErrorsAndTransportAndCancel`（新增）、`TestAttemptDebugLargeBodyCappedAndNilSinkSilent`（新增）、`TestCaptureRetryBodyReturnsOnContextCancelAndCloses`（新增） | 6.2–6.5、9.2、9.3 |
| `backend/gateway/debug_events_test.go` | 新文件（新增；`package gateway` 内部测试） | `TestGatewayDebugHappyPathSingleStreamSequence`（新增）、`TestGatewayDebugFailoverEmitsEachAttemptAndRetryLine`（新增）、`TestGatewayDebugRejectSourcesMatrix`（新增） | 6.4、7.1、7.2、7.3 |
| `backend/settings/service_log_test.go` | 新文件（新增） | `TestSettingsApplyValidateFailureLogsWithoutKeyLeak`（新增）、`TestSettingsApplyPersistFailureRollsBackAndLogs`（新增）、`TestSettingsSyncOnceDeferredRecoveredAndAppliedOrdering`（新增） | 8.1、8.2 A |
| `backend/store/circuit_log_test.go` | 新文件（新增） | `TestCircuitBreakerTransitionLogsThrottledAndSanitized`（新增）、`TestPGLogErrorTrimsNewlinesAndLimitsRunes`（新增） | 8.2 B |
| `backend/ratelimit/limiter_log_test.go` | 新文件（新增） | `TestNoteRedisResultCASAndNilBackendGuard`（新增）、`TestAcquireRedisOutageFallsBackLocallyAndLogsOnce`（新增） | 8.2 C |
| `backend/reqlog/component_log_test.go` | 新文件（新增） | `TestReqlogWarnsCarryMiscComponentAndErrorNotBracketed`（新增） | 8.2 D |
| `backend/chat/service_log_test.go` | 新文件（新增） | `TestChatTurnCompletedLogSortedAndQuoted`（新增）、`TestChatRouteAndCapabilityRejectLogs`（新增）、`TestChatTurnFailedFourCausesNeverLeakUpstreamErrorText`（新增） | 8.3 |

零改动并已在沙盒包测试中实测通过的存量测试代表（路径均相对 `backend/`）：

| 存量测试文件 | 关键原样通过用例 | 验证结论 |
| --- | --- | --- |
| `svclog/ring_test.go` | 该文件全部测试 | `Ring.Append`/`Since`/`Clear`/游标与容量语义未被破坏（`Push` 复用 `Append`） |
| `httpapi/httpapi_test.go` | `TestStructuredGatewayLogIsCompleteAndSecretFree` 及该文件其余用例 | 既有结构化网关日志 stdout JSON 断言继续通过（分支与字段保持兼容） |
| `httpapi/request_log_test.go` | `TestRequestLoggerSkipsHealthAndServiceLogs` | 健康检查与服务日志轮询跳过、stdout JSON 保留 `"path"` 等结构化字段断言通过 |
| `gateway/`、`proxy/`、`store/`、`reqlog/`、`settings/`、`ratelimit/`、`chat/` 其余全部存量 `*_test.go` | 各自包内既有用例 | 除 11.1.4 已证实的预存 `TRUNCATE` `SQLSTATE 40P01` 偶发死锁外，全部通过（`FAIL=0`、`SKIP=0`） |

以下 11.2.1～11.2.10 为上述 10 个文件的完整定稿代码。

#### 11.2.1 `backend/svclog/tee_test.go`（修改现有文件（整文件定稿替换））
- 变更性质：**修改现有文件（整文件定稿替换）**；测试函数共 **11** 个。- 覆盖要点：Tee 级别/source 映射、level 边界、`_svclog_raw` 处理与敏感键、跳过路径扩展、格式化值类型变体、多行 `Ring.Push`（新增 7 个顶层测试）。- 覆盖要点：原有 4 个测试中 3 个断言零改动；仅 `TestTeeForwardsAndCapturesWithAttrsAndGroups` 第 28 行断言按新契约更新（小写 level 与排序拼接 `message`）。- 相对基线原文件的精确差异（仅 3 处，其余逐字节相同）：
  1. import 块新增 `"encoding/json"` 与 `"errors"` 两行（均用于文件末尾新增测试，原有 import 不动）。
  2. 原第 28 行断言单行替换（`Tee` 归一 ring level 为小写并按 key 排序拼接非敏感 attr）：

     ```go
     // 改前（原文件第 28 行）：
     if entry.Source != "gateway" || entry.Level != "INFO" || entry.Message != "request completed" {
     // 改后（定稿文件第 30 行）：
     if entry.Source != "gateway" || entry.Level != "info" || entry.Message != "request completed duration_ms=12 http.path=/v1/messages http.status=200 request_id=r1" {
     ```

  3. 原文件末尾 `handlerError.Error` 测试结束之后（定稿第 117 行起）追加 7 个新增测试函数 `TestTeeLevelsAndSourceDefaults`、`TestNormalizeSlogLevelBoundaries`、`TestTeeRawMessageStripsMarkerAndAttrsPreserved`、`TestTeeSensitiveAttrsAndErrorStringified`、`TestTeeSkippedPathsExpandedAndExact`、`TestTeeFormatAttrValueVariants`、`TestRingPushNormalizesAndKeepsMultiline`。原有 4 个测试函数名与其中 3 个函数体完全未动。直接复制下方全文替换最稳妥。

```go
package svclog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

func TestTeeForwardsAndCapturesWithAttrsAndGroups(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	logger.With("component", "gateway", "request_id", "r1").WithGroup("http").With("path", "/v1/messages", "status", 200).
		Info("request completed", "duration_ms", 12)
	if output := stdout.String(); !strings.Contains(output, "request completed") || !strings.Contains(output, "request_id") ||
		!strings.Contains(output, `"http"`) || !strings.Contains(output, "duration_ms") {
		t.Fatalf("next handler output = %s", output)
	}
	entries, next, reset := ring.Since(0, 10)
	if reset || next != 1 || len(entries) != 1 {
		t.Fatalf("Since = %#v next=%d reset=%v", entries, next, reset)
	}
	entry := entries[0]
	if entry.Source != "gateway" || entry.Level != "info" || entry.Message != "request completed duration_ms=12 http.path=/v1/messages http.status=200 request_id=r1" {
		t.Fatalf("entry = %#v", entry)
	}
	if entry.Attrs["request_id"] != "r1" {
		t.Fatalf("entry attrs = %#v", entry.Attrs)
	}
	httpAttrs, ok := entry.Attrs["http"].(map[string]any)
	if !ok || httpAttrs["path"] != "/v1/messages" || httpAttrs["status"] != int64(200) || httpAttrs["duration_ms"] != int64(12) {
		t.Fatalf("group attrs = %#v", entry.Attrs)
	}
	if _, duplicate := entry.Attrs["component"]; duplicate {
		t.Fatal("component duplicated in attrs")
	}
}

func TestTeeSkippedPathsOnlyBypassRing(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	for _, path := range []string{"/healthz", "/admin/logs/service", "/admin/logs/service?since=10"} {
		logger.Info("http request", "path", path)
	}
	entries, _, _ := ring.Since(0, 10)
	if len(entries) != 0 {
		t.Fatalf("skipped paths entered ring: %#v", entries)
	}
	if count := strings.Count(stdout.String(), "http request"); count != 3 {
		t.Fatalf("next handler received %d records", count)
	}
	logger.Info("http request", "path", "/v1/models")
	entries, _, _ = ring.Since(0, 10)
	if len(entries) != 1 {
		t.Fatalf("normal path missing from ring: %#v", entries)
	}
}

func TestTeeConcurrentWrites(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	ring := NewRing(100)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	var wait sync.WaitGroup
	for worker := 0; worker < 10; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for index := 0; index < 10; index++ {
				logger.Info("concurrent", "component", "test")
			}
		}()
	}
	wait.Wait()
	entries, next, reset := ring.Since(0, 100)
	if reset || next != 100 || len(entries) != 100 {
		t.Fatalf("entries=%d next=%d reset=%v", len(entries), next, reset)
	}
	if count := strings.Count(stdout.String(), "concurrent"); count != 100 {
		t.Fatalf("stdout records = %d", count)
	}
}

func TestTeeForwardsHandlerErrorAndStillCaptures(t *testing.T) {
	t.Parallel()
	ring := NewRing(1)
	handler := Tee(errorHandler{}, ring)
	if err := handler.Handle(context.Background(), slog.Record{Message: "failure"}); err == nil {
		t.Fatal("next handler error was not returned")
	}
	entries, _, _ := ring.Since(0, 1)
	if len(entries) != 1 || entries[0].Message != "failure" {
		t.Fatalf("entries = %#v", entries)
	}
}

type errorHandler struct{}

func (errorHandler) Enabled(context.Context, slog.Level) bool  { return true }
func (errorHandler) Handle(context.Context, slog.Record) error { return errTestHandler }
func (h errorHandler) WithAttrs([]slog.Attr) slog.Handler      { return h }
func (h errorHandler) WithGroup(string) slog.Handler           { return h }

var errTestHandler = &handlerError{}

type handlerError struct{}

func (*handlerError) Error() string { return "handler error" }

func TestTeeLevelsAndSourceDefaults(t *testing.T) {
	var stdout bytes.Buffer
	ring := NewRing(20)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, &slog.HandlerOptions{Level: slog.LevelDebug}), ring))
	logger.Debug("d", "component", "misc")
	logger.Info("i")
	logger.Warn("w", "component", "proxy")
	logger.Error("e", "component", "http")
	logger.Log(context.Background(), slog.Level(12), "ve")
	entries, _, _ := ring.Since(0, 20)
	if len(entries) != 5 {
		t.Fatalf("entries = %d", len(entries))
	}
	wantLevels := []string{"debug", "info", "warn", "error", "error"}
	wantSources := []string{"misc", "server", "proxy", "http", "server"}
	for i, entry := range entries {
		if entry.Level != wantLevels[i] || entry.Source != wantSources[i] {
			t.Fatalf("entry %d = %+v", i, entry)
		}
	}
	for _, upper := range []string{`"level":"DEBUG"`, `"level":"INFO"`, `"level":"WARN"`, `"level":"ERROR"`} {
		if !strings.Contains(stdout.String(), upper) {
			t.Fatalf("stdout missing %s: %s", upper, stdout.String())
		}
	}
}

func TestNormalizeSlogLevelBoundaries(t *testing.T) {
	cases := []struct {
		in   slog.Level
		want string
	}{
		{-100, "debug"}, {-4, "debug"}, {-1, "debug"}, {0, "info"}, {3, "info"},
		{4, "warn"}, {7, "warn"}, {8, "error"}, {100, "error"},
	}
	for _, c := range cases {
		if got := normalizeSlogLevel(c.in); got != c.want {
			t.Fatalf("normalizeSlogLevel(%d) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestTeeRawMessageStripsMarkerAndAttrsPreserved(t *testing.T) {
	var stdout bytes.Buffer
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	logger.Warn("← reject model=- status=401", "component", "proxy", "_svclog_raw", true, "status", 401)
	logger.Info("no attrs message", "_svclog_raw", true)
	entries, _, _ := ring.Since(0, 10)
	if len(entries) != 2 {
		t.Fatalf("entries = %#v", entries)
	}
	if entries[0].Message != "← reject model=- status=401" || entries[0].Source != "proxy" || entries[0].Level != "warn" {
		t.Fatalf("entry0 = %+v", entries[0])
	}
	if entries[0].Attrs["status"] != int64(401) || entries[0].Attrs["_svclog_raw"] != nil {
		t.Fatalf("entry0 attrs = %#v", entries[0].Attrs)
	}
	if _, ok := entries[0].Attrs["component"]; ok {
		t.Fatalf("component leaked: %#v", entries[0].Attrs)
	}
	if entries[1].Message != "no attrs message" || entries[1].Attrs != nil {
		t.Fatalf("entry1 = %+v", entries[1])
	}
	if strings.Contains(stdout.String(), "_svclog_raw") {
		t.Fatalf("raw marker leaked to stdout: %s", stdout.String())
	}
}

func TestTeeSensitiveAttrsAndErrorStringified(t *testing.T) {
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&bytes.Buffer{}, nil), ring))
	logger.Warn("db failed",
		"api_key", "sk-live-secret", "password", "p@ss", "Authorization", "Bearer secret",
		"prompt_cache_key", "pc-123", "key", "plain-key", "tokens", 3,
		"error", errors.New("connection refused: timeout"),
		slog.Group("auth", "apiKey", "nested-secret", "duration_ms", 12),
	)
	entries, _, _ := ring.Since(0, 10)
	e := entries[0]
	if e.Attrs["api_key"] != "***" || e.Attrs["password"] != "***" || e.Attrs["Authorization"] != "***" {
		t.Fatalf("secrets not masked: %#v", e.Attrs)
	}
	if e.Attrs["prompt_cache_key"] != "pc-123" || e.Attrs["key"] != "plain-key" || e.Attrs["tokens"] != int64(3) {
		t.Fatalf("non-secrets wrongly masked: %#v", e.Attrs)
	}
	if e.Attrs["error"] != "connection refused: timeout" {
		t.Fatalf("error not stringified: %#v", e.Attrs["error"])
	}
	auth := e.Attrs["auth"].(map[string]any)
	if auth["apiKey"] != "***" || e.Attrs["duration_ms"] != int64(12) {
		t.Fatalf("group promotion/masking wrong: %#v", e.Attrs)
	}
	want := `db failed Authorization=*** api_key=*** auth.apiKey=*** duration_ms=12 error="connection refused: timeout" key=plain-key password=*** prompt_cache_key=pc-123 tokens=3`
	if e.Message != want {
		t.Fatalf("message = %q, want %q", e.Message, want)
	}
	raw, err := json.Marshal(e)
	if err != nil || strings.Contains(string(raw), `"error":{}`) || strings.Contains(string(raw), "sk-live-secret") {
		t.Fatalf("marshal = %s err=%v", raw, err)
	}
}

func TestTeeSkippedPathsExpandedAndExact(t *testing.T) {
	var stdout bytes.Buffer
	ring := NewRing(20)
	logger := slog.New(Tee(slog.NewJSONHandler(&stdout, nil), ring))
	for _, p := range []string{"/healthz", "/livez", "/metrics", "/admin/logs/service", "/livez?x=1"} {
		logger.Info("probe", "path", p)
	}
	logger.Info("keep1", "path", "/livez/extra")
	logger.Info("drop-dotted-http-path", "http.path", "/metrics")
	logger.Info("keep2", slog.Group("http", slog.String("path", "/admin/logs")))
	entries, _, _ := ring.Since(0, 20)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d: %#v", len(entries), entries)
	}
	if entries[0].Message != "keep1 path=/livez/extra" || entries[1].Message != "keep2 http.path=/admin/logs" {
		t.Fatalf("unexpected messages: %q / %q", entries[0].Message, entries[1].Message)
	}
	if strings.Count(stdout.String(), "probe") != 5 || strings.Count(stdout.String(), "drop-dotted") != 1 {
		t.Fatalf("stdout did not receive all skipped records")
	}
}

type namedProto string

func TestTeeFormatAttrValueVariants(t *testing.T) {
	ring := NewRing(10)
	logger := slog.New(Tee(slog.NewJSONHandler(&bytes.Buffer{}, nil), ring))
	logger.Info("m", "p", namedProto("open chat"), "empty", "", "nil", nil, "b", true, "q", `a"b`)
	e, _, _ := ring.Since(0, 10)
	want := `m b=true empty=- nil=- p="open chat" q="a\"b"`
	if e[0].Message != want {
		t.Fatalf("got %q want %q", e[0].Message, want)
	}
}

func TestRingPushNormalizesAndKeepsMultiline(t *testing.T) {
	ring := NewRing(10)
	ring.Push("INFO", "proxy", "line1\nline2")
	ring.Push("Warning", "", "w")
	ring.Push(" ERROR ", "policy", "e")
	ring.Push("debug", "resolve", "d")
	ring.Push("", "chat", "default")
	entries, _, _ := ring.Since(0, 10)
	wantLevels := []string{"info", "warn", "error", "debug", "info"}
	wantSources := []string{"proxy", "server", "policy", "resolve", "chat"}
	for i := range entries {
		if entries[i].Level != wantLevels[i] || entries[i].Source != wantSources[i] || entries[i].Attrs != nil {
			t.Fatalf("push %d = %+v", i, entries[i])
		}
	}
	if entries[0].Message != "line1\nline2" || entries[4].Seq != 5 {
		t.Fatalf("multiline or seq broken: %+v", entries[0])
	}
}
```

#### 11.2.2 `backend/svclog/quote_test.go`（新文件（新增））
- 变更性质：**新文件（新增）**；测试函数共 **2** 个。- 覆盖要点：`QuoteToken` 空串/横线/空白/引号转义与 `isSensitiveAttrKey` 精确键集。
```go
package svclog

import (
	"testing"
)

func TestQuoteTokenFormats(t *testing.T) {
	cases := map[string]string{
		"":           "-",
		"   ":        "-",
		"-":          "-",
		"kimi-1":     "kimi-1",
		"Kimi 官方 01": `"Kimi 官方 01"`,
		`a"b`:        `"a\"b"`,
		" 主力 分组 ":    `"主力 分组"`,
	}
	for in, want := range cases {
		if got := QuoteToken(in); got != want {
			t.Fatalf("QuoteToken(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestSensitiveAttrKeyExactSet(t *testing.T) {
	keys := []string{"authorization", "proxyauthorization", "xapikey", "apikey",
		"gatewaykey", "adminkey", "managementkey", "accesstoken", "refreshtoken",
		"xauthtoken", "authtoken", "token", "secret", "clientsecret", "password",
		"credential", "credentials", "privatekey", "cookie", "setcookie"}
	for _, k := range keys {
		if !isSensitiveAttrKey(k) || !isSensitiveAttrKey(" "+k[:len(k)/2]+"-"+k[len(k)/2:]+"_ ") {
			// note: inserting '-' or '_' anywhere keeps normalized form equal
			t.Fatalf("expected sensitive: %s", k)
		}
	}
	for _, k := range []string{"key", "prompt_cache_key", "monkey", "tokens", "api_version", "keys"} {
		if isSensitiveAttrKey(k) {
			t.Fatalf("false positive sensitive: %s", k)
		}
	}
}
```

#### 11.2.3 `backend/httpapi/logger_test.go`（新文件（新增；原仓不存在此文件））
- 变更性质：**新文件（新增；原仓不存在此文件）**；测试函数共 **2** 个。- 覆盖要点：`SlogLogger.GatewayRequest` 四分支与 401/403/404/429/400 拒绝 `RejectSource` 归属、`QuoteToken` 空格引号、stdout JSON 契约与 ring `Attrs` 脱敏。- 覆盖要点：`RequestLogger` 跳过 4 路径、query 不进 Message 只进 Attrs、401 记 warn、`nil` logger 回退 `slog.Default()`。
```go
package httpapi

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/gateway"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

func TestSlogLoggerBranchesRingAndStdout(t *testing.T) {
	var stdout bytes.Buffer
	ring := svclog.NewRing(20)
	logger := slog.New(svclog.Tee(slog.NewJSONHandler(&stdout, nil), ring))
	l := SlogLogger{Log: logger}
	ttfb := int64(286)
	cases := []struct {
		entry gateway.LogEntry
		level string
		src   string
		msg   string
	}{
		{
			gateway.LogEntry{RequestID: "r1", Model: "chat-main", Protocol: domain.OpenAIChat, PolicyName: "主力分组", Mode: "weighted_round_robin", UpstreamName: "kimi-main", Status: 200, Stream: true, Attempts: 1, TTFBMS: &ttfb, Duration: 1240 * time.Millisecond, InputTokens: 42, OutputTokens: 118},
			"info", "proxy",
			"gateway request completed model=chat-main upstream=kimi-main policy=主力分组 mode=weighted_round_robin protocol=openai_chat status=200 stream=true attempts=1 ttfb_ms=286 duration_ms=1240 input_tokens=42 output_tokens=118 cache_read_tokens=0 request_id=r1",
		},
		{
			gateway.LogEntry{RequestID: "r2", Model: "chat-main", Status: 404, UpstreamName: "up", PolicyName: "p", Mode: "failover", Protocol: domain.OpenAIChat, Attempts: 1, Duration: 5 * time.Millisecond},
			"warn", "proxy",
			"gateway request completed model=chat-main upstream=up policy=p mode=failover protocol=openai_chat status=404 stream=false attempts=1 ttfb_ms=- duration_ms=5 input_tokens=0 output_tokens=0 cache_read_tokens=0 request_id=r2",
		},
		{
			gateway.LogEntry{RequestID: "r3", Status: 401, Error: "unauthorized", Protocol: domain.OpenAIChat, RejectSource: "proxy", Duration: time.Millisecond},
			"warn", "proxy",
			"← reject model=- status=401 reason=unauthorized protocol=openai_chat attempts=0 duration_ms=1 request_id=r3",
		},
		{
			gateway.LogEntry{RequestID: "r4", Status: 404, Error: "not_found", Protocol: "anthropic", Duration: time.Millisecond},
			"warn", "resolve",
			"← reject model=- status=404 reason=not_found protocol=anthropic attempts=0 duration_ms=1 request_id=r4",
		},
		{
			gateway.LogEntry{RequestID: "r5", Model: "m", Status: 403, Error: "disabled", Protocol: domain.OpenAIChat},
			"warn", "policy",
			"← reject model=m status=403 reason=disabled protocol=openai_chat attempts=0 duration_ms=0 request_id=r5",
		},
		{
			gateway.LogEntry{RequestID: "r6", Model: "chat-main", UpstreamName: "kimi-main", PolicyName: "主力分组", Status: 503, Error: "no_available_upstream", Attempts: 3, Duration: 1520 * time.Millisecond},
			"error", "proxy",
			"gateway request failed model=chat-main upstream=kimi-main policy=主力分组 status=503 error=no_available_upstream attempts=3 duration_ms=1520 request_id=r6",
		},
		{
			gateway.LogEntry{RequestID: "r7", Status: 502},
			"error", "proxy",
			"gateway request failed model=- upstream=- policy=- status=502 error=status_502 attempts=0 duration_ms=0 request_id=r7",
		},
		{
			gateway.LogEntry{RequestID: "r8", Model: "chat-main", UpstreamName: "kimi-main", PolicyName: "主力分组", Attempts: 1, Status: 499, Error: "client_canceled", Duration: 530 * time.Millisecond},
			"info", "proxy",
			"gateway request canceled model=chat-main upstream=kimi-main policy=主力分组 attempts=1 duration_ms=530 request_id=r8 reason=client_canceled",
		},
		{
			gateway.LogEntry{RequestID: "r9", Model: "Kimi 模型", UpstreamName: `up "a"`, Status: 200, Protocol: domain.OpenAIChat},
			"info", "proxy",
			`gateway request completed model="Kimi 模型" upstream="up \"a\"" policy=- mode=- protocol=openai_chat status=200 stream=false attempts=0 ttfb_ms=- duration_ms=0 input_tokens=0 output_tokens=0 cache_read_tokens=0 request_id=r9`,
		},
	}
	for _, c := range cases {
		l.GatewayRequest(c.entry)
	}
	entries, _, _ := ring.Since(0, 20)
	if len(entries) != len(cases) {
		t.Fatalf("ring len = %d, want %d", len(entries), len(cases))
	}
	for i, e := range entries {
		c := cases[i]
		if e.Level != c.level || e.Source != c.src || e.Message != c.msg {
			t.Errorf("case %d mismatch:\n got level=%s src=%s msg=%s\nwant level=%s src=%s msg=%s", i, e.Level, e.Source, e.Message, c.level, c.src, c.msg)
		}
		if strings.Contains(e.Message, "%!") || strings.Contains(e.Message, "_svclog_raw") {
			t.Errorf("case %d bad format/markers: %s", i, e.Message)
		}
	}
	if strings.Contains(stdout.String(), "_svclog_raw") || strings.Contains(stdout.String(), `"level":"info"`) {
		t.Fatalf("stdout leaked raw marker or lowercase level: %s", stdout.String())
	}
	for _, key := range []string{`"request_id"`, `"model"`, `"protocol"`, `"policy_id"`, `"upstream_id"`, `"attempts"`, `"status"`, `"duration_ms"`} {
		if !strings.Contains(stdout.String(), key) {
			t.Fatalf("stdout missing %s", key)
		}
	}
}

func TestRequestLoggerRingSourceAndSkip(t *testing.T) {
	var stdout bytes.Buffer
	ring := svclog.NewRing(20)
	logger := slog.New(svclog.Tee(slog.NewJSONHandler(&stdout, nil), ring))
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/admin/policies" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	handler := RequestLogger(logger, next)
	for _, p := range []string{"/healthz", "/livez", "/metrics", "/admin/logs/service"} {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p+"?since=1", nil))
	}
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/admin/upstreams?secret=value", nil))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/admin/policies", nil))
	entries, _, _ := ring.Since(0, 20)
	if len(entries) != 2 {
		t.Fatalf("expected 2 ring entries, got %d: %#v", len(entries), entries)
	}
	e0, e1 := entries[0], entries[1]
	if e0.Source != "http" || e0.Level != "info" || e1.Level != "warn" {
		t.Fatalf("levels/sources wrong: %+v %+v", e0, e1)
	}
	if !strings.HasPrefix(e0.Message, "GET /admin/upstreams → 200 (") || !strings.HasSuffix(e0.Message, ")") {
		t.Fatalf("e0 message = %q", e0.Message)
	}
	if strings.Contains(e0.Message, "secret=value") || strings.Contains(e0.Message, "method=") || strings.Contains(e0.Message, "path=") {
		t.Fatalf("e0 leaked query or suffix attrs: %q", e0.Message)
	}
	if e0.Attrs["path"] != "/admin/upstreams" || e0.Attrs["status"] != int64(200) || e0.Attrs["method"] != "GET" {
		t.Fatalf("e0 structured attrs wrong: %#v", e0.Attrs)
	}
	if !strings.HasPrefix(e1.Message, "GET /admin/policies → 401 (") {
		t.Fatalf("e1 message = %q", e1.Message)
	}
	if strings.Contains(stdout.String(), "_svclog_raw") || !strings.Contains(stdout.String(), `"path":"/admin/upstreams"`) {
		t.Fatalf("stdout wrong: %s", stdout.String())
	}

	slog.SetDefault(logger)
	defer slog.SetDefault(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	RequestLogger(nil, next).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/admin/policies", nil))
}
```

#### 11.2.4 `backend/proxy/debuglog_test.go`（新文件（新增））
- 变更性质：**新文件（新增）**；测试函数共 **8** 个。- 覆盖要点：7 个长文本省略键、`tools` 计数、20 个 body 密钥键、`data:image/`、4000 rune 截断与 64KiB 捕获、响应 JSON `message.role` 保留。- 覆盖要点：正常 JSON 200 两条精确行、SSE 多行单条 `←`、重试状态 body 抓取不改客户端与 Metrics、5 类本地 stage 与传输失败/取消优先级、`nil` sink 零副作用、取消时 `captureRetryBody` 退出并关闭流。
```go
package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/protocol"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

type dbgAuthFailAdapter struct {
	protocol.Adapter
}

func (dbgAuthFailAdapter) ApplyAuth(http.Header, domain.Upstream) error {
	return errors.New("auth signer failure with secret-token")
}

func dbgNewAttempt(sink EventSink) Attempt {
	return Attempt{
		Client:      NewClient(2 * time.Second),
		Adapter:     protocol.For(domain.OpenAIChat),
		RetryPolicy: DefaultRetryPolicy(),
		DebugSink:   sink,
		Model:       "chat-main",
		Policy:      "主力分组",
		RequestID:   "req-123",
		AttemptNum:  1,
	}
}

func TestDebugBodyExamplesAndRedaction(t *testing.T) {
	inA := `{"model":"k3.2-flash","messages":[{"role":"user","content":"hi"},{"role":"user","content":"hi2"}],"system":"You are helpful","tools":[{"type":"function","function":{"name":"get_weather","description":"..."}},{"name":"search"}],"apiKey":"sk-live-abcdef123456","prompt_cache_key":"pc-123","nested":{"password":"p@ss","timeout_ms":30},"image_url":"data:image/png;base64,iVBORw0KGgoAAA"}`
	wantA := `{"apiKey":"***","image_url":"[image data]","messages":"(2 items omitted)","model":"k3.2-flash","nested":{"password":"***","timeout_ms":30},"prompt_cache_key":"pc-123","system":"(15 chars omitted)","tools":"(2 tools: get_weather, search)"}`
	if got := requestDebugBody([]byte(inA)); got != wantA {
		t.Fatalf("example A mismatch:\n got %s\nwant %s", got, wantA)
	}

	inB := `{"id":"chatcmpl_1","choices":[{"message":{"role":"assistant","content":"你的密钥 sk-upstream-999 和 api_key=abc123 都不应外泄"}}],"token":"tok-secret-value","usage":{"prompt_tokens":10}}`
	wantB := `{"choices":[{"message":{"content":"你的密钥 *** 和 api_key=abc123 都不应外泄","role":"assistant"}}],"id":"chatcmpl_1","token":"***","usage":{"prompt_tokens":10}}`
	if got := responseDebugBody([]byte(inB), int64(len(inB)), "sk-upstream-999"); got != wantB {
		t.Fatalf("example B mismatch:\n got %s\nwant %s", got, wantB)
	}

	inC := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"收到 key=sk-ant-api03-REALKEY\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}"
	wantC := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"收到 key=***\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}"
	if got := responseDebugBody([]byte(inC), int64(len(inC)), "sk-ant-api03-REALKEY"); got != wantC {
		t.Fatalf("example C mismatch:\n got %q\nwant %q", got, wantC)
	}

	longRaw := strings.Repeat("x", 65536)
	gotD := responseDebugBody([]byte(longRaw), 150000)
	wantD := strings.Repeat("x", 2000) + "…(65536 chars total) …(150000 bytes total)"
	if gotD != wantD {
		t.Fatalf("example D mismatch: got len=%d tail=%q", len(gotD), gotD[len(gotD)-80:])
	}

	if got := responseDebugBody(nil, 0); got != "(empty)" {
		t.Fatalf("example E empty = %q", got)
	}
	if got := requestDebugBody([]byte("   ")); got != "(empty)" {
		t.Fatalf("blank request body = %q", got)
	}

	// Non-JSON request bodies run plainSecretRe; JSON bodies preserve in-text key=value by key-name rule only.
	plain := requestDebugBody([]byte("token=abc123 password=xyz789 api_key=sk-xyz"))
	if strings.Contains(plain, "abc123") || strings.Contains(plain, "xyz789") || strings.Contains(plain, "sk-xyz") {
		t.Fatalf("plain secret leak: %s", plain)
	}
	// Upstream-parity regex boundary: Authorization: Bearer <tok> matches group3=Bearer (first non-space token).
	// Response path still masks known upstream APIKey via replaceKnownSecrets even after "Bearer ".
	respBearer := responseDebugBody([]byte("Authorization: Bearer upstream-secret"), int64(len("Authorization: Bearer upstream-secret")), "upstream-secret")
	if strings.Contains(respBearer, "upstream-secret") || strings.Contains(respBearer, "Bearer") {
		t.Fatalf("response bearer known-secret masking failed: %q", respBearer)
	}
	if strings.Contains(plain, "\\n") {
		t.Fatalf("escaped newline leaked: %s", plain)
	}

	// Remaining long-text keys, case sensitivity, non-secret lookalike keys, and image prefix trimming/casing.
	extra := requestDebugBody([]byte(`{"instructions":"hello world","system_instruction":"abc","prompt":"p","contents":[1,2],"input":"in","Messages":"kept-case","key":"keep-key","monkey":"keep-monkey","img":"  DATA:IMAGE/png;base64,xyz"}`))
	for _, want := range []string{
		`"instructions":"(11 chars omitted)"`, `"system_instruction":"(3 chars omitted)"`,
		`"prompt":"(1 chars omitted)"`, `"contents":"(2 items omitted)"`, `"input":"(2 chars omitted)"`,
		`"Messages":"kept-case"`, `"key":"keep-key"`, `"monkey":"keep-monkey"`, `"img":"[image data]"`,
	} {
		if !strings.Contains(extra, want) {
			t.Errorf("extra request missing %s in %s", want, extra)
		}
	}

	respSecrets := responseDebugBody([]byte(`{"api_key":"a","api-key":"b","client_secret":"c","password":"d","authorization":"e","access_token":"f"}`), 100)
	for _, leaked := range []string{`"a"`, `"b"`, `"c"`, `"d"`, `"e"`, `"f"`} {
		if strings.Contains(respSecrets, leaked) {
			t.Errorf("response secret leaked %s: %s", leaked, respSecrets)
		}
	}
}

func TestDebugQuoteTokenMediaTypeAndSafeEndpoint(t *testing.T) {
	cases := map[string]string{
		"":        "-",
		"  ":      "-",
		"-":       "-",
		"plain":   "plain",
		"主力分组":    "主力分组",
		"Kimi 01": `"Kimi 01"`,
		`up "a"`:  `"up \"a\""`,
		"has\nnl": `"has\nnl"`,
	}
	for in, want := range cases {
		if got := svclog.QuoteToken(in); got != want {
			t.Errorf("QuoteToken(%q) = %q, want %q", in, got, want)
		}
	}
	if got := safeEndpoint("https://api.example.com/v1/chat?api_key=supersecret#frag"); got != "https://api.example.com/v1/chat" {
		t.Fatalf("safeEndpoint query strip = %q", got)
	}
	if got := safeEndpoint("https://api.example.com/v1?x=1\r\nInjected: yes"); strings.ContainsAny(got, "\r\n") || strings.Contains(got, "x=1") {
		t.Fatalf("safeEndpoint crlf/query = %q", got)
	}
	if got := mediaTypeOf(""); got != "-" {
		t.Fatalf("mediaTypeOf empty = %q", got)
	}
	if got := mediaTypeOf("Application/JSON; charset=utf-8"); got != "application/json" {
		t.Fatalf("mediaTypeOf json = %q", got)
	}
}

func TestAttemptDebugJSONSuccessExactLinesAndSecretFree(t *testing.T) {
	ring := svclog.NewRing(100)
	a := dbgNewAttempt(ring)
	respBody := `{"id":"c1","choices":[{"message":{"role":"assistant","content":"echo upstream-secret"}}]}`
	a.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer upstream-secret" {
			t.Errorf("upstream auth header = %q", r.Header.Get("Authorization"))
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json; charset=utf-8"}},
			Body:       io.NopCloser(strings.NewReader(respBody)),
		}, nil
	})}
	up := testUpstream("http://upstream.test")
	w := httptest.NewRecorder()
	res := a.Execute(context.Background(), w, inbound(`{"model":"chat-main","messages":[{"role":"user","content":"ping"}]}`),
		up, []byte(`{"model":"chat-main","messages":[{"role":"user","content":"ping"}]}`), false)
	if res.Status != 200 || res.Err != nil || res.Metrics.ResponseBytes != int64(len(respBody)) {
		t.Fatalf("result = %+v", res)
	}
	if w.Body.String() != respBody {
		t.Fatalf("client body changed by debug capture: %q", w.Body.String())
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 2 {
		t.Fatalf("ring len = %d, want 2: %#v", len(entries), entries)
	}
	e0, e1 := entries[0], entries[1]
	endpoint, _ := a.Adapter.Endpoint(up.BaseURL)
	wantPrefix0 := "→ POST " + endpoint + " model=chat-main upstream=upstream native=native protocol=openai_chat policy=主力分组 attempt=1 request_id=req-123 body="
	if e0.Level != "info" || e0.Source != "proxy" || !strings.HasPrefix(e0.Message, wantPrefix0) ||
		!strings.HasSuffix(e0.Message, `body={"messages":"(1 items omitted)","model":"native"}`) {
		t.Fatalf("e0 mismatch: level=%s src=%s msg=%s", e0.Level, e0.Source, e0.Message)
	}
	if e1.Level != "info" || e1.Source != "proxy" ||
		!strings.HasPrefix(e1.Message, "← 200 application/json model=chat-main upstream=upstream native=native attempt=1 duration_ms=") ||
		!strings.Contains(e1.Message, " ttfb_ms=") || !strings.HasSuffix(e1.Message, `request_id=req-123 (`+strconv.Itoa(len(respBody))+` bytes) body={"choices":[{"message":{"content":"echo ***","role":"assistant"}}],"id":"c1"}`) {
		t.Fatalf("e1 mismatch: level=%s src=%s msg=%s", e1.Level, e1.Source, e1.Message)
	}
	for _, e := range entries {
		for _, secret := range []string{"upstream-secret", "client-secret", "Bearer ", "%!"} {
			if strings.Contains(e.Message, secret) {
				t.Fatalf("secret/format leak %q in %s", secret, e.Message)
			}
		}
	}
	if e1.Seq <= e0.Seq {
		t.Fatalf("seq order wrong: %d then %d", e0.Seq, e1.Seq)
	}
}

func TestAttemptDebugSSEMultilineSingleEntryAndPassthrough(t *testing.T) {
	ring := svclog.NewRing(100)
	a := dbgNewAttempt(ring)
	sseBody := "data: {\"id\":\"c\",\"choices\":[{\"delta\":{\"content\":\"hi upstream-secret\"}}]}\n\n" +
		"data: {\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n"
	a.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream; charset=utf-8"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}, nil
	})}
	w := httptest.NewRecorder()
	res := a.Execute(context.Background(), w, inbound(`{"model":"chat-main","stream":true}`),
		testUpstream("http://upstream.test"), []byte(`{"model":"chat-main","stream":true}`), true)
	if res.Err != nil || !res.Complete || !res.Metrics.FirstByte {
		t.Fatalf("SSE result = %+v", res)
	}
	if w.Body.String() != sseBody {
		t.Fatalf("SSE client passthrough changed: %q", w.Body.String())
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 2 {
		t.Fatalf("SSE must produce exactly 1 request + 1 response entry, got %d", len(entries))
	}
	e1 := entries[1]
	if e1.Level != "info" || e1.Source != "proxy" || !strings.HasPrefix(e1.Message, "← 200 text/event-stream ") {
		t.Fatalf("SSE e1 meta wrong: %+v", e1)
	}
	if !strings.Contains(e1.Message, "body=data: {\"id\":\"c\"") || !strings.Contains(e1.Message, "\n\ndata:") {
		t.Fatalf("SSE multiline body not preserved: %q", e1.Message)
	}
	if strings.Contains(e1.Message, "upstream-secret") || !strings.Contains(e1.Message, "hi ***") {
		t.Fatalf("SSE secret redaction failed: %q", e1.Message)
	}
}

func TestAttemptDebugRetryStatusDrainsBodyWithoutChangingMetrics(t *testing.T) {
	ring := svclog.NewRing(100)
	a := dbgNewAttempt(ring)
	body429 := `{"error":"quota for upstream-secret exceeded"}`
	a.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body429)),
		}, nil
	})}
	w := httptest.NewRecorder()
	res := a.Execute(context.Background(), w, inbound(`{"model":"chat-main"}`),
		testUpstream("http://upstream.test"), []byte(`{"model":"chat-main"}`), false)
	if res.Status != 429 || res.Committed || res.Metrics.ResponseBytes != 0 || res.Metrics.FirstByte || res.Metrics.TTFT != 0 {
		t.Fatalf("RetryStatus invariants broken: %+v", res)
	}
	if w.Body.Len() != 0 {
		t.Fatalf("retry status leaked body to client: %q", w.Body.String())
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 2 {
		t.Fatalf("ring len = %d, want 2", len(entries))
	}
	e1 := entries[1]
	wantSuffix := "ttfb_ms=- request_id=req-123 (" + strconv.Itoa(len(body429)) + " bytes) body={\"error\":\"quota for *** exceeded\"}"
	if e1.Level != "warn" || e1.Source != "proxy" || !strings.HasPrefix(e1.Message, "← 429 application/json ") || !strings.HasSuffix(e1.Message, wantSuffix) {
		t.Fatalf("429 exit line mismatch:\n%s\nwant suffix: %s", e1.Message, wantSuffix)
	}
}

func TestAttemptDebugStageErrorsAndTransportAndCancel(t *testing.T) {
	t.Run("local stages single error line no request arrow", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*Attempt, *domain.Upstream, *[]byte)
			ctxNil bool
			stage  string
		}{
			{"rewrite_model", func(_ *Attempt, _ *domain.Upstream, raw *[]byte) { *raw = []byte("not-json") }, false, "rewrite_model"},
			{"apply_body", func(_ *Attempt, u *domain.Upstream, _ *[]byte) { u.Strip = []string{"a..b"} }, false, "apply_body"},
			{"endpoint", func(_ *Attempt, u *domain.Upstream, _ *[]byte) {
				u.BaseURL = "http://user:pass@127.0.0.1:1/v1?token=querysecret"
			}, false, "endpoint"},
			{"new_request", func(_ *Attempt, _ *domain.Upstream, _ *[]byte) {}, true, "new_request"},
			{"apply_auth", func(a *Attempt, _ *domain.Upstream, _ *[]byte) { a.Adapter = dbgAuthFailAdapter{a.Adapter} }, false, "apply_auth"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ring := svclog.NewRing(100)
				a := dbgNewAttempt(ring)
				up := testUpstream("http://upstream.test")
				raw := []byte(`{"model":"chat-main"}`)
				tc.mutate(&a, &up, &raw)
				ctx := context.Background()
				if tc.ctxNil {
					ctx = nil
				}
				res := a.Execute(ctx, httptest.NewRecorder(), inbound(`{"model":"chat-main"}`), up, raw, false)
				if res.Status != 0 || res.Err == nil {
					t.Fatalf("expected local failure, got %+v", res)
				}
				entries, _, _ := ring.Since(0, 100)
				if len(entries) != 1 {
					t.Fatalf("expected 1 ring entry (no → line), got %d", len(entries))
				}
				e := entries[0]
				if e.Level != "warn" || e.Source != "proxy" ||
					!strings.HasPrefix(e.Message, "← error model=chat-main upstream=upstream native=native attempt=1 duration_ms=") ||
					!strings.HasSuffix(e.Message, "request_id=req-123 error="+tc.stage) {
					t.Fatalf("error line = %q (level=%s)", e.Message, e.Level)
				}
				for _, forbidden := range []string{"querysecret", "user:pass", "auth signer failure", "secret-token", "\n"} {
					if strings.Contains(e.Message, forbidden) {
						t.Fatalf("sensitive detail %q leaked in %s", forbidden, e.Message)
					}
				}
			})
		}
	})

	t.Run("transport failure after request arrow", func(t *testing.T) {
		ring := svclog.NewRing(100)
		a := dbgNewAttempt(ring)
		a.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial tcp https://user:pw@host/v1?api_key=supersecret: connectex refused")
		})}
		res := a.Execute(context.Background(), httptest.NewRecorder(), inbound(`{"model":"chat-main"}`),
			testUpstream("http://upstream.test"), []byte(`{"model":"chat-main"}`), false)
		if !res.Transport || res.Status != 0 {
			t.Fatalf("transport result = %+v", res)
		}
		entries, _, _ := ring.Since(0, 100)
		if len(entries) != 2 || !strings.HasPrefix(entries[0].Message, "→ POST ") {
			t.Fatalf("expected → then ← error, got %d", len(entries))
		}
		e1 := entries[1]
		if e1.Level != "warn" || !strings.HasSuffix(e1.Message, "error=transport_failure") {
			t.Fatalf("transport exit line = %q level=%s", e1.Message, e1.Level)
		}
		if strings.Contains(e1.Message, "supersecret") || strings.Contains(e1.Message, "dial tcp") {
			t.Fatalf("transport underlying error leaked: %q", e1.Message)
		}
	})

	t.Run("client canceled is info with fixed code", func(t *testing.T) {
		ring := svclog.NewRing(100)
		a := dbgNewAttempt(ring)
		a.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if err := r.Context().Err(); err != nil {
				return nil, err
			}
			return nil, context.Canceled
		})}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		res := a.Execute(ctx, httptest.NewRecorder(), inbound(`{"model":"chat-main"}`),
			testUpstream("http://upstream.test"), []byte(`{"model":"chat-main"}`), false)
		if res.FailureKind != FailureClientCanceled {
			t.Fatalf("failure kind = %q, want client_canceled (%+v)", res.FailureKind, res)
		}
		entries, _, _ := ring.Since(0, 100)
		if len(entries) != 2 {
			t.Fatalf("ring len = %d", len(entries))
		}
		e1 := entries[1]
		if e1.Level != "info" || e1.Source != "proxy" || !strings.HasSuffix(e1.Message, "error=client_canceled") {
			t.Fatalf("cancel exit line = %q level=%s", e1.Message, e1.Level)
		}
	})
}

func TestAttemptDebugLargeBodyCappedAndNilSinkSilent(t *testing.T) {
	ring := svclog.NewRing(100)
	a := dbgNewAttempt(ring)
	big := strings.Repeat("y", 70000)
	a.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader(big)),
		}, nil
	})}
	w := httptest.NewRecorder()
	res := a.Execute(context.Background(), w, inbound(`{"model":"chat-main"}`),
		testUpstream("http://upstream.test"), []byte(`{"model":"chat-main"}`), false)
	if res.Err != nil || w.Body.String() != big {
		t.Fatalf("large body passthrough broken: err=%v len=%d", res.Err, w.Body.Len())
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 2 {
		t.Fatalf("ring len = %d", len(entries))
	}
	msg := entries[1].Message
	if !strings.Contains(msg, "…(65536 chars total) …(70000 bytes total)") || len(msg) > 10000 {
		t.Fatalf("large body cap marker wrong: len(msg)=%d tail=%q", len(msg), msg[len(msg)-120:])
	}

	nilSink := dbgNewAttempt(nil)
	nilSink.Client = a.Client
	w2 := httptest.NewRecorder()
	res2 := nilSink.Execute(context.Background(), w2, inbound(`{"model":"chat-main"}`),
		testUpstream("http://upstream.test"), []byte(`{"model":"chat-main"}`), false)
	if res2.Err != nil || w2.Body.String() != big {
		t.Fatalf("nil DebugSink changed execution: %+v", res2)
	}
}

func TestCaptureRetryBodyReturnsOnContextCancelAndCloses(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	done := make(chan retryCaptureResult, 1)
	go func() { done <- captureRetryBody(ctx, pr) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("captureRetryBody did not return promptly after ctx cancel")
	}
	if _, err := pw.Write([]byte("after-close")); err == nil {
		t.Fatal("pipe reader should have been closed by captureRetryBody")
	}
}
```

#### 11.2.5 `backend/gateway/debug_events_test.go`（新文件（新增；`package gateway` 内部测试））
- 变更性质：**新文件（新增；`package gateway` 内部测试）**；测试函数共 **3** 个。- 覆盖要点：正常单流严格 4 条序列 `resolve` → `policy` → `proxy →` → `proxy ←`；503 故障切换 8 条序列含 `↻ retry` 的 `after` 毫秒精度与 `reason=status_5xx`。- 覆盖要点：5 个早拒子用例 `RejectSource` 矩阵（401 `proxy`/`unauthorized`、404 `resolve`/`not_found`、403 `policy`/`disabled`、429 `policy`/`rate_limit_exceeded`、400 `policy`/`capability_unsupported`）及 `Attempts==0` 早拒时 `DebugSink` 0 条。
```go
package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/proxy"
	"github.com/aceaura/model-surge-relay/backend/ratelimit"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

type dbgEventCaptureLogger struct {
	entries []LogEntry
}

func (c *dbgEventCaptureLogger) GatewayRequest(e LogEntry) {
	c.entries = append(c.entries, e)
}

func countPrefixMessages(entries []svclog.Entry, prefix string) int {
	n := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Message, prefix) {
			n++
		}
	}
	return n
}

func TestGatewayDebugHappyPathSingleStreamSequence(t *testing.T) {
	f := newFixture(t, 3)
	ring := svclog.NewRing(200)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chat","usage":{"prompt_tokens":11,"completion_tokens":5},"note":"member-secret"}`+"\n")
	}))
	defer up.Close()
	f.routeWithPolicy(t, domain.OrderRoundRobin, nil, draft("up-a", up.URL, domain.OpenAIChat))
	capLog := &dbgEventCaptureLogger{}
	srv := &Server{
		Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second),
		Settings: f.settingsService, Logger: capLog, DebugSink: ring,
	}
	f.handler = srv.Handler()

	res := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","messages":[{"role":"user","content":"hi"}]}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.Code, res.Body.String())
	}
	entries, _, _ := ring.Since(0, 200)
	if len(entries) != 4 {
		t.Fatalf("expected 4 channel-P debug entries, got %d: %#v", len(entries), entries)
	}
	wantSrc := []string{"resolve", "policy", "proxy", "proxy"}
	for i, src := range wantSrc {
		if entries[i].Source != src || entries[i].Level != "info" {
			t.Fatalf("entry %d source/level = %s/%s, want %s/info", i, entries[i].Source, entries[i].Level, src)
		}
	}
	if !strings.HasPrefix(entries[0].Message, "model=public → policy=internal mode=round_robin protocol=openai_chat stream=false upstreams=1 request_id=") {
		t.Fatalf("resolve message = %q", entries[0].Message)
	}
	if !strings.HasPrefix(entries[1].Message, "model=public upstream=up-a native=native-up-a policy=internal mode=round_robin attempt=1 candidates=1 excluded=0 request_id=") {
		t.Fatalf("policy message = %q", entries[1].Message)
	}
	if !strings.HasPrefix(entries[2].Message, "→ POST ") || !strings.Contains(entries[2].Message, "model=public upstream=up-a native=native-up-a") || !strings.Contains(entries[2].Message, "attempt=1") {
		t.Fatalf("request arrow message = %q", entries[2].Message)
	}
	if !strings.HasPrefix(entries[3].Message, "← 200 application/json model=public upstream=up-a native=native-up-a attempt=1") ||
		!strings.Contains(entries[3].Message, `"note":"***"`) {
		t.Fatalf("response arrow message = %q", entries[3].Message)
	}
	rid := strings.TrimPrefix(entries[0].Message[strings.Index(entries[0].Message, "request_id="):], "request_id=")
	for i, e := range entries {
		if !strings.Contains(e.Message, "request_id="+rid) {
			t.Errorf("entry %d request_id differs: %s", i, e.Message)
		}
		for _, leak := range []string{"member-secret", "gateway-secret", "%!"} {
			if strings.Contains(e.Message, leak) {
				t.Errorf("entry %d leaked %q: %s", i, leak, e.Message)
			}
		}
	}
	if len(capLog.entries) != 1 || capLog.entries[0].Status != 200 || capLog.entries[0].Attempts != 1 || capLog.entries[0].Error != "" {
		t.Fatalf("terminal LogEntry = %+v", capLog.entries)
	}
}

func TestGatewayDebugFailoverEmitsEachAttemptAndRetryLine(t *testing.T) {
	f := newFixture(t, 3)
	ring := svclog.NewRing(300)
	upBad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"message":"bad gateway member-secret"}}`)
	}))
	defer upBad.Close()
	upGood := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
	}))
	defer upGood.Close()
	f.routeWithPolicy(t, domain.OrderFailover, nil, draft("up-bad", upBad.URL, domain.OpenAIChat), draft("up-good", upGood.URL, domain.OpenAIChat))
	capLog := &dbgEventCaptureLogger{}
	srv := &Server{
		Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second),
		Settings: f.settingsService, Logger: capLog, DebugSink: ring,
	}
	f.handler = srv.Handler()

	res := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","messages":[{"role":"user","content":"hi"}]}`)
	if res.Code != http.StatusOK {
		t.Fatalf("failover status = %d body=%s", res.Code, res.Body.String())
	}
	entries, _, _ := ring.Since(0, 300)
	// Expected sequence of source + kind markers.
	type wantStep struct {
		src    string
		prefix string
		level  string
	}
	want := []wantStep{
		{"resolve", "model=public → policy=internal", "info"},
		{"policy", "model=public upstream=up-bad", "info"},
		{"proxy", "→ POST ", "info"},
		{"proxy", "← 503 ", "warn"},
		{"proxy", "↻ retry model=public upstream=up-bad policy=internal attempt=2/", "warn"},
		{"policy", "model=public upstream=up-good", "info"},
		{"proxy", "→ POST ", "info"},
		{"proxy", "← 200 ", "info"},
	}
	if len(entries) != len(want) {
		t.Fatalf("ring entries = %d, want %d:\n%s", len(entries), len(want), debugMessagesDump(entries))
	}
	for i, w := range want {
		e := entries[i]
		if e.Source != w.src || e.Level != w.level || !strings.HasPrefix(e.Message, w.prefix) {
			t.Fatalf("step %d got (%s, %s, %q), want (%s, %s, %q)", i, e.Source, e.Level, e.Message, w.src, w.level, w.prefix)
		}
	}
	if !strings.Contains(entries[3].Message, "bad gateway ***") || strings.Contains(entries[3].Message, "member-secret") {
		t.Fatalf("503 attempt body not redacted: %q", entries[3].Message)
	}
	if !strings.Contains(entries[4].Message, " status=503 reason=status_5xx request_id=") {
		t.Fatalf("retry reason = %q", entries[4].Message)
	}
	if len(capLog.entries) != 1 || capLog.entries[0].Status != 200 || capLog.entries[0].Attempts != 2 {
		t.Fatalf("terminal entry = %+v", capLog.entries)
	}
}

func debugMessagesDump(entries []svclog.Entry) string {
	var b strings.Builder
	for i, e := range entries {
		b.WriteString(strings.TrimSpace(e.Message[:minInt(len(e.Message), 90)]))
		if i < len(entries)-1 {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestGatewayDebugRejectSourcesMatrix(t *testing.T) {
	t.Run("unauthorized wrong key is proxy and emits no debug attempts", func(t *testing.T) {
		f := newFixture(t, 3)
		ring := svclog.NewRing(100)
		capLog := &dbgEventCaptureLogger{}
		srv := &Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, Logger: capLog, DebugSink: ring}
		f.handler = srv.Handler()
		req := httptest.NewRequest(http.MethodPost, domain.OpenAIChat.Path(), strings.NewReader(`{"model":"public"}`))
		req.Header.Set("Authorization", "Bearer wrong-key")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized || len(capLog.entries) != 1 {
			t.Fatalf("401 code/entries = %d/%d", rec.Code, len(capLog.entries))
		}
		e := capLog.entries[0]
		if e.RejectSource != "proxy" || e.Error != "unauthorized" || e.Attempts != 0 {
			t.Fatalf("reject entry = %+v", e)
		}
		ringEntries, _, _ := ring.Since(0, 100)
		if len(ringEntries) != 0 {
			t.Fatalf("DebugSink must be empty on unauthorized, got %d", len(ringEntries))
		}
	})

	t.Run("unknown model is resolve reject with model empty and secret free", func(t *testing.T) {
		f := newFixture(t, 3)
		ring := svclog.NewRing(100)
		capLog := &dbgEventCaptureLogger{}
		srv := &Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, Logger: capLog, DebugSink: ring}
		f.handler = srv.Handler()
		res := f.call(t, domain.OpenAIChat.Path(), `{"model":"no-such-model-please"}`)
		if res.Code != http.StatusNotFound || len(capLog.entries) != 1 {
			t.Fatalf("404 code/entries = %d/%d", res.Code, len(capLog.entries))
		}
		e := capLog.entries[0]
		if e.RejectSource != "resolve" || e.Error != "not_found" || e.Model != "" || e.Attempts != 0 {
			t.Fatalf("reject entry = %+v", e)
		}
		ringEntries, _, _ := ring.Since(0, 100)
		if len(ringEntries) != 0 {
			t.Fatalf("DebugSink must be empty on not_found route reject, got %d", len(ringEntries))
		}
	})

	t.Run("disabled downstream is policy reject", func(t *testing.T) {
		f := newFixture(t, 3)
		ring := svclog.NewRing(100)
		downstream, _ := f.routeWithPolicy(t, domain.OrderFailover, nil, draft("up-a", "http://127.0.0.1:1", domain.OpenAIChat))
		if _, err := f.store.UpdateDownstream(t.Context(), downstream.ID, downstream.Name, downstream.Note, false, downstream.PolicyID); err != nil {
			t.Fatal(err)
		}
		capLog := &dbgEventCaptureLogger{}
		srv := &Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, Logger: capLog, DebugSink: ring}
		f.handler = srv.Handler()
		res := f.call(t, domain.OpenAIChat.Path(), `{"model":"public"}`)
		if res.Code != http.StatusForbidden || len(capLog.entries) != 1 {
			t.Fatalf("403 code/entries = %d/%d body=%s", res.Code, len(capLog.entries), res.Body.String())
		}
		e := capLog.entries[0]
		if e.RejectSource != "policy" || e.Error != "disabled" || e.Attempts != 0 {
			t.Fatalf("reject entry = %+v", e)
		}
		if countPrefixMessages(mustRing(ring), "→") != 0 {
			t.Fatal("no request arrow expected for disabled downstream")
		}
	})

	t.Run("rpm rate limit is policy reject and emits no attempt lines", func(t *testing.T) {
		f := newFixture(t, 3)
		ring := svclog.NewRing(100)
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer up.Close()
		_, _ = f.routeWithPolicy(t, domain.OrderRoundRobin, nil, draft("rr-member", up.URL, domain.OpenAIChat))
		policyID := mustRoutePolicyID(t, f.store, "public")
		downstream, err := f.store.CreateDownstreamWithLimits(t.Context(), domain.DownstreamInput{
			Name: "rl-dbg", Enabled: true, PolicyID: policyID, RPM: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = downstream
		capLog := &dbgEventCaptureLogger{}
		srv := &Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, Logger: capLog, DebugSink: ring, RateLimiter: ratelimit.New(nil)}
		f.handler = srv.Handler()
		r1 := f.call(t, domain.OpenAIChat.Path(), `{"model":"rl-dbg"}`)
		r2 := f.call(t, domain.OpenAIChat.Path(), `{"model":"rl-dbg"}`)
		if r1.Code != http.StatusOK || r2.Code != http.StatusTooManyRequests {
			t.Fatalf("rpm statuses = %d/%d", r1.Code, r2.Code)
		}
		last := capLog.entries[len(capLog.entries)-1]
		if last.RejectSource != "policy" || last.Error != "rate_limit_exceeded" || last.Attempts != 0 {
			t.Fatalf("rpm reject entry = %+v", last)
		}
		// Only the 1st (allowed) request produced →/← lines; the rejected 2nd request produced 0 DebugSink lines.
		if got := countPrefixMessages(mustRing(ring), "→"); got != 1 {
			t.Fatalf("request arrow count = %d, want 1", got)
		}
	})

	t.Run("capability unsupported is policy reject", func(t *testing.T) {
		f := newFixture(t, 3)
		ring := svclog.NewRing(100)
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, nativeResponse(domain.OpenAIChat))
		}))
		defer up.Close()
		input := draft("text-only", up.URL, domain.OpenAIChat)
		input.Capabilities.Vision = domain.TriUnsupported
		_, _ = f.routeWithPolicy(t, domain.OrderRoundRobin, nil, input)
		capLog := &dbgEventCaptureLogger{}
		srv := &Server{Store: f.store, Runtime: f.runtime, Client: proxy.NewClient(2 * time.Second), Settings: f.settingsService, Logger: capLog, DebugSink: ring}
		f.handler = srv.Handler()
		res := f.call(t, domain.OpenAIChat.Path(), `{"model":"public","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://img.invalid/a.png"}}]}]}`)
		if res.Code != http.StatusBadRequest || len(capLog.entries) != 1 {
			t.Fatalf("capability status = %d body=%s", res.Code, res.Body.String())
		}
		e := capLog.entries[0]
		if e.RejectSource != "policy" || e.Error != "capability_unsupported" || e.Attempts != 0 {
			t.Fatalf("capability reject entry = %+v", e)
		}
		if got := countPrefixMessages(mustRing(ring), "→"); got != 0 {
			t.Fatalf("capability reject emitted %d request arrows", got)
		}
	})
}

func mustRing(r *svclog.Ring) []svclog.Entry {
	entries, _, _ := r.Since(0, 1000)
	return entries
}
```

#### 11.2.6 `backend/settings/service_log_test.go`（新文件（新增））
- 变更性质：**新文件（新增）**；测试函数共 **3** 个。- 覆盖要点：参数校验失败、PG 落库失败回滚日志不含密钥原文；`SyncOnce` 延迟与恢复状态迁移顺序。- 覆盖要点：`logAppliedSettings` 走 `_svclog_raw` 预拼：ring `Message` 含 `gateway_key=unchanged`，ring `Attrs["gateway_key"]` 为 `***`，stdout 结构化 `"gateway_key"` 亦为 `"***"`（§14.1 起）。
```go
package settings

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/svclog"
	"github.com/jackc/pgx/v5/pgxpool"
)

func withCapturedDefaultSlog(t *testing.T) (*svclog.Ring, *bytes.Buffer) {
	t.Helper()
	prev := slog.Default()
	var stdout bytes.Buffer
	ring := svclog.NewRing(100)
	logger := slog.New(svclog.Tee(slog.NewJSONHandler(&stdout, nil), ring))
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(prev) })
	return ring, &stdout
}

func validServiceInput(gatewayKey string) Input {
	return Input{
		GatewayKey: gatewayKey, CooldownThreshold: 3, CooldownDurationSeconds: 60,
		ResponseHeaderTimeoutSeconds: 30, StreamIdleTimeoutSeconds: 60, LogRetentionDays: 7,
	}
}

func TestSettingsApplyValidateFailureLogsWithoutKeyLeak(t *testing.T) {
	ring, stdout := withCapturedDefaultSlog(t)
	s := &Service{managementKey: "admin-secret"}
	s.current.Store(&Settings{GatewayKey: "sk-old-key"})

	secretInInput := "sk-bad key with space and secret"
	_, err := s.Apply(context.Background(), Input{GatewayKey: secretInInput})
	if err == nil {
		t.Fatal("expected validate error")
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 1 {
		t.Fatalf("ring len = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Level != "warn" || e.Source != "proxy" || !strings.HasPrefix(e.Message, "apply settings failed ") ||
		!strings.Contains(e.Message, "stage=validate") {
		t.Fatalf("entry = %+v", e)
	}
	// error must precede stage in sorted attrs and must not contain raw newlines.
	if strings.Index(e.Message, "error=") > strings.Index(e.Message, "stage=") {
		t.Fatalf("attrs not sorted alphabetically: %s", e.Message)
	}
	if s.Current().GatewayKey != "sk-old-key" {
		t.Fatalf("snapshot mutated on validate failure: %+v", s.Current())
	}
	if strings.Contains(stdout.String(), `"level":"WARN"`) == false {
		t.Fatalf("stdout should keep uppercase level: %s", stdout.String())
	}
	if strings.Contains(stdout.String(), "_svclog_raw") {
		t.Fatalf("stdout leaked _svclog_raw: %s", stdout.String())
	}
}

func TestSettingsApplyPersistFailureRollsBackAndLogs(t *testing.T) {
	ring, _ := withCapturedDefaultSlog(t)
	pool, err := pgxpool.New(context.Background(), "postgres://msr:msr@127.0.0.1:1/unused?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	s := &Service{repo: NewRepo(pool), managementKey: "admin-secret"}
	s.current.Store(&Settings{GatewayKey: "sk-original", CooldownThreshold: 3})

	_, err = s.Apply(context.Background(), validServiceInput("sk-persist-attempt-secret"))
	if err == nil {
		t.Fatal("expected persist error on closed pool")
	}
	if s.Current().GatewayKey != "sk-original" {
		t.Fatalf("rollback failed, current = %+v", s.Current())
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 1 || entries[0].Source != "proxy" || entries[0].Level != "warn" ||
		!strings.HasSuffix(entries[0].Message, "stage=persist") {
		t.Fatalf("persist failure entry = %#v", entries)
	}
	if strings.Contains(entries[0].Message, "sk-persist-attempt-secret") {
		t.Fatalf("gateway_key leaked in persist failure log: %s", entries[0].Message)
	}
}

func TestSettingsSyncOnceDeferredRecoveredAndAppliedOrdering(t *testing.T) {
	st := testenv.Store(t)
	ctx := context.Background()
	realRepo := NewRepo(st.Pool())
	seed := Settings{
		GatewayKey: "sk-seed-key-123456", CooldownThreshold: 3, CooldownDuration: 60 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, StreamIdleTimeout: 60 * time.Second, LogRetentionDays: 7,
	}
	s, err := Load(ctx, realRepo, seed, "admin-secret")
	if err != nil {
		t.Fatal(err)
	}

	ring, stdout := withCapturedDefaultSlog(t)
	closedPool, err := pgxpool.New(ctx, "postgres://msr:msr@127.0.0.1:1/unused?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	closedPool.Close()
	badRepo := NewRepo(closedPool)

	s.repo = badRepo
	for i := 0; i < 3; i++ {
		if err := s.SyncOnce(ctx); err == nil {
			t.Fatal("expected SyncOnce failure on closed pool")
		}
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 1 || entries[0].Source != "server" || entries[0].Level != "warn" ||
		!strings.HasPrefix(entries[0].Message, "settings sync deferred error=") || strings.Contains(entries[0].Message, "\n") {
		t.Fatalf("deferred CAS dedup wrong: %#v", entries)
	}

	// External DB write advances UpdatedAt while local snapshot still has old timestamp.
	nextIn := validServiceInput("sk-next-secret-key-999")
	nextIn.CooldownThreshold = 5
	nextIn.LogRetentionDays = 14
	if _, err := realRepo.Update(ctx, settingsFromInput(nextIn, time.Now())); err != nil {
		t.Fatal(err)
	}
	s.repo = realRepo
	if err := s.SyncOnce(ctx); err != nil {
		t.Fatalf("SyncOnce recovery failed: %v", err)
	}
	entries, _, _ = ring.Since(0, 100)
	if len(entries) != 3 {
		t.Fatalf("after recovery ring len = %d, want 3: %#v", len(entries), entries)
	}
	rec, applied := entries[1], entries[2]
	if rec.Level != "info" || rec.Source != "server" || rec.Message != "settings sync recovered" {
		t.Fatalf("recovered entry = %+v", rec)
	}
	wantApplied := "applied settings capture_bodies=false cooldown_duration_seconds=60 cooldown_threshold=5 gateway_key=changed log_retention_days=14 origin=sync response_header_timeout_seconds=30 stream_idle_timeout_seconds=60"
	if applied.Level != "info" || applied.Source != "proxy" || applied.Message != wantApplied {
		t.Fatalf("applied sync message =\n%q\nwant\n%q", applied.Message, wantApplied)
	}

	// Local Apply success with unchanged gateway_key, then changed gateway_key: never log raw key.
	inSameKey := validServiceInput("sk-next-secret-key-999")
	inSameKey.CooldownThreshold = 6
	if _, err := s.Apply(ctx, inSameKey); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, validServiceInput("sk-third-super-secret-777")); err != nil {
		t.Fatal(err)
	}
	entries, _, _ = ring.Since(0, 100)
	if len(entries) != 5 {
		t.Fatalf("final ring len = %d, want 5", len(entries))
	}
	if !strings.Contains(entries[3].Message, "gateway_key=unchanged") || !strings.Contains(entries[3].Message, "origin=local") {
		t.Fatalf("unchanged apply = %q", entries[3].Message)
	}
	if !strings.Contains(entries[4].Message, "gateway_key=changed") || !strings.Contains(entries[4].Message, "origin=local") {
		t.Fatalf("changed apply = %q", entries[4].Message)
	}
	// Structured attrs (ring Attrs and stdout JSON field) still apply sensitive-key masking on key name gateway_key -> "***".
	if entries[4].Attrs["gateway_key"] != "***" {
		t.Fatalf("expected Attrs gateway_key masked to ***, got %#v", entries[4].Attrs["gateway_key"])
	}
	if !strings.Contains(stdout.String(), `"gateway_key":"***"`) || strings.Contains(stdout.String(), `"gateway_key":"changed"`) {
		t.Fatalf("expected stdout structured gateway_key masked to ***: %s", stdout.String())
	}
	for _, out := range []string{stdout.String(), ringDump(entries)} {
		for _, secret := range []string{"sk-next-secret-key-999", "sk-third-super-secret-777", "sk-seed-key-123456"} {
			if strings.Contains(out, secret) {
				t.Fatalf("gateway_key secret leaked in output: %s", secret)
			}
		}
	}
	if strings.Contains(stdout.String(), "_svclog_raw") {
		t.Fatalf("stdout leaked _svclog_raw: %s", stdout.String())
	}
}

func ringDump(entries []svclog.Entry) string {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e.Message)
		b.WriteString("\n")
	}
	return b.String()
}
```

#### 11.2.7 `backend/store/circuit_log_test.go`（新文件（新增））
- 变更性质：**新文件（新增）**；测试函数共 **2** 个。- 覆盖要点：PG 熔断开合沿迁移日志节流、换行裁剪与 rune 长度上限、error 字段字符串化。
```go
package store

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/svclog"
	"github.com/jackc/pgx/v5"
)

func TestCircuitBreakerTransitionLogsThrottledAndSanitized(t *testing.T) {
	prev := slog.Default()
	var stdout bytes.Buffer
	ring := svclog.NewRing(50)
	slog.SetDefault(slog.New(svclog.Tee(slog.NewJSONHandler(&stdout, nil), ring)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	s := &Store{}
	// Benign errors and nil never open circuit or log.
	s.NotePGFailure(nil)
	s.NotePGFailure(pgx.ErrNoRows)
	s.NotePGFailure(context.Canceled)
	if entries, _, _ := ring.Since(0, 50); len(entries) != 0 {
		t.Fatalf("benign errors produced logs: %d", len(entries))
	}

	s.NotePGFailure(errors.New("conn reset\nby peer"))
	s.NotePGFailure(errors.New("second failure inside window"))
	entries, _, _ := ring.Since(0, 50)
	if len(entries) != 1 {
		t.Fatalf("expected 1 throttled open log, got %d", len(entries))
	}
	e0 := entries[0]
	wantMsg := "pg circuit open; using local snapshots cooldown_ms=" + strings.TrimSpace(strings.Split(strings.Split(e0.Message, "cooldown_ms=")[1], " ")[0]) + " error=\"conn reset by peer\""
	if e0.Level != "warn" || e0.Source != "misc" || e0.Message != wantMsg {
		t.Fatalf("open log = (%s, %s, %q), want msg %q", e0.Level, e0.Source, e0.Message, wantMsg)
	}

	s.NotePGSuccess()
	s.NotePGSuccess()
	entries, _, _ = ring.Since(0, 50)
	if len(entries) != 2 {
		t.Fatalf("expected 1 recovery log, got %d total", len(entries))
	}
	e1 := entries[1]
	if e1.Level != "info" || e1.Source != "misc" || e1.Message != "pg circuit closed; primary store recovered" {
		t.Fatalf("close log = %+v", e1)
	}

	// Reopen after recovery works (CAS reset).
	s.NotePGFailure(errors.New("second outage"))
	if entries, _, _ = ring.Since(0, 50); len(entries) != 3 {
		t.Fatalf("reopen after recovery missing: %d", len(entries))
	}
	if strings.Contains(stdout.String(), "\n") && strings.Contains(strings.Split(stdout.String(), "\n")[0], "conn reset\\nby peer") {
		t.Fatalf("raw newline leaked into JSON line: %s", stdout.String())
	}
}

func TestPGLogErrorTrimsNewlinesAndLimitsRunes(t *testing.T) {
	if pgLogError(nil) != "" {
		t.Fatal("nil error must map to empty string")
	}
	long := strings.Repeat("错", 250)
	got := pgLogError(errors.New("line1\r\nline2\n" + long))
	if strings.ContainsAny(got, "\r\n") || len([]rune(got)) != 200 {
		t.Fatalf("pgLogError runes = %d, got %q", len([]rune(got)), got)
	}
}
```

#### 11.2.8 `backend/ratelimit/limiter_log_test.go`（新文件（新增））
- 变更性质：**新文件（新增）**；测试函数共 **2** 个。- 覆盖要点：Redis CAS 状态迁移与 `nil` backend 防护；Redis 故障降级本地限速只打一次并恢复打一条。
```go
package ratelimit

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/svclog"
)

func TestNoteRedisResultCASAndNilBackendGuard(t *testing.T) {
	prev := slog.Default()
	var stdout bytes.Buffer
	ring := svclog.NewRing(50)
	slog.SetDefault(slog.New(svclog.Tee(slog.NewJSONHandler(&stdout, nil), ring)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	l := New(nonRedisBackend{})
	for i := 0; i < 4; i++ {
		l.noteRedisResult(false)
	}
	entries, _, _ := ring.Since(0, 50)
	if len(entries) != 1 || entries[0].Level != "warn" || entries[0].Source != "misc" ||
		entries[0].Message != "redis rate limit unavailable; falling back to local rpm" {
		t.Fatalf("fallback entries = %#v", entries)
	}

	l.noteRedisResult(true)
	l.noteRedisResult(true)
	entries, _, _ = ring.Since(0, 50)
	if len(entries) != 2 || entries[1].Level != "info" || entries[1].Source != "misc" ||
		entries[1].Message != "redis rate limit recovered; using redis rpm" {
		t.Fatalf("recovery entries = %#v", entries)
	}

	// Local-only limiter (nil backend) never logs Redis outage even if noteRedisResult is called.
	lNil := New(nil)
	lNil.noteRedisResult(false)
	lNil.noteRedisResult(false)
	if entries, _, _ = ring.Since(0, 50); len(entries) != 2 {
		t.Fatalf("nil backend emitted logs: %d total", len(entries))
	}
	if strings.Contains(stdout.String(), "_svclog_raw") {
		t.Fatalf("stdout leaked raw marker: %s", stdout.String())
	}
}

func TestAcquireRedisOutageFallsBackLocallyAndLogsOnce(t *testing.T) {
	prev := slog.Default()
	ring := svclog.NewRing(50)
	slog.SetDefault(slog.New(svclog.Tee(slog.NewTextHandler(&bytes.Buffer{}, nil), ring)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	l := New(nonRedisBackend{})
	ctx := context.Background()
	release, allowed, _, remaining := l.Acquire(ctx, "ds-rpm-fallback", 2, 0)
	if release == nil || !allowed || remaining != 1 {
		t.Fatalf("first Acquire = allowed=%v remaining=%d", allowed, remaining)
	}
	release2, allowed2, _, _ := l.Acquire(ctx, "ds-rpm-fallback", 2, 0)
	if !allowed2 {
		t.Fatal("second local fallback Acquire should be allowed")
	}
	release()
	release2()
	entries, _, _ := ring.Since(0, 50)
	if len(entries) != 1 || entries[0].Source != "misc" || entries[0].Level != "warn" ||
		entries[0].Message != "redis rate limit unavailable; falling back to local rpm" {
		t.Fatalf("Acquire wiring logs = %#v", entries)
	}
}
```

#### 11.2.9 `backend/reqlog/component_log_test.go`（新文件（新增））
- 变更性质：**新文件（新增）**；测试函数共 **1** 个。- 覆盖要点：`reqlog` 告警带 `component=misc`（source 为 `misc`）且 error 不经方括号包裹。
```go
package reqlog

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/svclog"
)

func TestReqlogWarnsCarryMiscComponentAndErrorNotBracketed(t *testing.T) {
	ring := svclog.NewRing(50)
	logger := slog.New(svclog.Tee(slog.NewJSONHandler(&bytes.Buffer{}, nil), ring))
	w := newWriter(nil, logger, WriterOptions{})
	w.flush(context.Background(), []RequestLog{{RequestID: "req-1"}, {RequestID: "req-2"}})

	entries, _, _ := ring.Since(0, 50)
	if len(entries) != 1 {
		t.Fatalf("ring len = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Source != "misc" || e.Level != "warn" || !strings.HasPrefix(e.Message, "request log batch failed ") {
		t.Fatalf("entry = %+v", e)
	}
	if strings.Contains(e.Message, "[map[") || !strings.Contains(e.Message, "error=") || !strings.Contains(e.Message, "requests=2") {
		t.Fatalf("message formatting wrong: %q", e.Message)
	}
}
```

#### 11.2.10 `backend/chat/service_log_test.go`（新文件（新增））
- 变更性质：**新文件（新增）**；测试函数共 **3** 个。- 覆盖要点：`chat turn completed` 按 key 字典序拼接与 `QuoteToken` 引号；路由拒绝与能力拒绝事件。- 覆盖要点：`chat turn failed` 四类原因均不把上游错误响应原文写进日志或泄漏密钥。
```go
package chat

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
	"github.com/aceaura/model-surge-relay/backend/svclog"
)

func withChatCapturedSlog(t *testing.T) *svclog.Ring {
	t.Helper()
	prev := slog.Default()
	ring := svclog.NewRing(100)
	slog.SetDefault(slog.New(svclog.Tee(slog.NewJSONHandler(&bytes.Buffer{}, nil), ring)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return ring
}

func TestChatTurnCompletedLogSortedAndQuoted(t *testing.T) {
	ring := withChatCapturedSlog(t)
	gw := &fakeGateway{status: 200, requestID: "request-1", response: []byte(`{"choices":[{"message":{"content":"answer"}}],"usage":{"prompt_tokens":12,"completion_tokens":4},"upstream_name":"upstream-a"}`)}
	service, _, _ := newUnitService(domain.OpenAIChat, gw)
	ctx := context.Background()
	session, err := service.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "hello"}); err != nil {
		t.Fatal(err)
	}
	entries, _, _ := ring.Since(0, 100)
	if len(entries) != 1 {
		t.Fatalf("ring len = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Source != "chat" || e.Level != "info" || !strings.HasPrefix(e.Message, "chat turn completed duration_ms=") {
		t.Fatalf("completed entry = %+v", e)
	}
	wantTail := " input_tokens=12 model=public-model output_tokens=4 protocol=openai_chat request_id=request-1 session_id=" + session.ID + " status=200 upstream=upstream-a"
	if !strings.HasSuffix(e.Message, wantTail) {
		t.Fatalf("completed message = %q\nwant suffix %q", e.Message, wantTail)
	}

	// Model name with whitespace must be quoted exactly once (no double quotes around already-quoted value).
	ring2 := withChatCapturedSlog(t)
	routes := &fakeRoutes{route: enabledRoute(domain.OpenAIChat)}
	routes.route.Downstream.Name = "公开 模型A"
	svc2 := newService(newMemoryRepo(), routes, &fakeGateway{status: 200, requestID: "req-2", response: []byte(`{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)})
	s2, err := svc2.CreateSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc2.Send(ctx, s2.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	es2, _, _ := ring2.Since(0, 100)
	if len(es2) != 1 || !strings.Contains(es2[0].Message, ` model="公开 模型A" `) || strings.Contains(es2[0].Message, `\"公开 模型A\"`) {
		t.Fatalf("quoted model format wrong: %#v", es2)
	}
}

func TestChatRouteAndCapabilityRejectLogs(t *testing.T) {
	t.Run("route rejected", func(t *testing.T) {
		ring := withChatCapturedSlog(t)
		service, _, routes := newUnitService(domain.OpenAIChat, &fakeGateway{})
		routes.err = apperr.New(apperr.NotFound, "missing\nline2")
		ctx := context.Background()
		session, err := service.CreateSession(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "x"}); err == nil {
			t.Fatal("expected route error")
		}
		entries, _, _ := ring.Since(0, 100)
		if len(entries) != 1 || entries[0].Source != "chat" || entries[0].Level != "warn" {
			t.Fatalf("route reject entry = %#v", entries)
		}
		msg := entries[0].Message
		if !strings.HasPrefix(msg, "chat route rejected ") || strings.Contains(msg, "\n") ||
			strings.Contains(msg, " model=") || !strings.Contains(msg, " protocol=openai_chat session_id="+session.ID) || !strings.Contains(msg, "error=") {
			t.Fatalf("route reject message = %q", msg)
		}
	})

	t.Run("capability rejected", func(t *testing.T) {
		ring := withChatCapturedSlog(t)
		service, _, routes := newUnitService(domain.OpenAIChat, &fakeGateway{})
		// Non-vision route with an image attachment passes validateRoute (protocol matches) but fails capability check.
		noVision := chatTestUpstream("up-text", domain.OpenAIChat, domain.TriUnsupported)
		routes.route = routeWithUpstreams(noVision)
		ctx := context.Background()
		session, err := service.CreateSession(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = service.Send(ctx, session.ID, SendInput{
			DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "看图", Attachments: []Attachment{testPNGAttachment(t)},
		})
		if err == nil {
			t.Fatal("expected capability error")
		}
		entries, _, _ := ring.Since(0, 100)
		if len(entries) != 1 || entries[0].Source != "chat" || entries[0].Level != "warn" ||
			!strings.HasPrefix(entries[0].Message, "chat capability rejected ") ||
			!strings.Contains(entries[0].Message, "model=public-model") || strings.Contains(entries[0].Message, "\n") {
			t.Fatalf("capability reject entry = %#v", entries)
		}
	})
}

func TestChatTurnFailedFourCausesNeverLeakUpstreamErrorText(t *testing.T) {
	cases := []struct {
		name   string
		gw     Gateway
		cause  string
		status int
		secret string
	}{
		{
			name: "gateway not configured", gw: nil, cause: "gateway_not_configured", status: 0,
		},
		{
			name: "gateway transport error", gw: &fakeGateway{err: errors.New("dial failed secret=top-secret-token\nstack")},
			cause: "upstream_gateway_error", status: 0, secret: "top-secret-token",
		},
		{
			name: "upstream non-2xx status", gw: &fakeGateway{status: 401, response: []byte(`{"error":"invalid key sk-upstream-raw-secret"}`)},
			cause: "upstream_status_401", status: 401, secret: "sk-upstream-raw-secret",
		},
		{
			name: "unparseable response", gw: &fakeGateway{status: 200, response: []byte(`not a chat json body secret-payload`)},
			cause: "unparseable_response", status: 200, secret: "secret-payload",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ring := withChatCapturedSlog(t)
			service, _, _ := newUnitService(domain.OpenAIChat, tc.gw)
			ctx := context.Background()
			session, err := service.CreateSession(ctx)
			if err != nil {
				t.Fatal(err)
			}
			msgs, err := service.Send(ctx, session.ID, SendInput{DownstreamID: "downstream-1", Protocol: domain.OpenAIChat, Content: "ping"})
			if err != nil {
				t.Fatalf("Send returned Go error instead of persisted error turn: %v", err)
			}
			if len(msgs) != 2 {
				t.Fatalf("expected user+error messages, got %d", len(msgs))
			}
			entries, _, _ := ring.Since(0, 100)
			if len(entries) != 1 {
				t.Fatalf("ring len = %d, want 1", len(entries))
			}
			e := entries[0]
			if e.Source != "chat" || e.Level != "warn" || !strings.HasPrefix(e.Message, "chat turn failed ") {
				t.Fatalf("failed entry = %+v", e)
			}
			if !strings.Contains(e.Message, " error="+tc.cause+" ") || !strings.Contains(e.Message, " status="+strconv.Itoa(tc.status)+" ") ||
				!strings.Contains(e.Message, "request_id=-") || !strings.HasSuffix(e.Message, "upstream=-") {
				t.Fatalf("failed message fields wrong: %q (want cause %s)", e.Message, tc.cause)
			}
			if strings.Contains(e.Message, "\n") || (tc.secret != "" && strings.Contains(e.Message, tc.secret)) {
				t.Fatalf("failed message leaked upstream detail/newline: %q", e.Message)
			}
		})
	}
}
```

---

### 11.3 `frontend/test/logs_page_test.dart`（整文件重写为单流 `LogsPage` 的 23 个 `testWidgets`）

- 目标路径：`frontend/test/logs_page_test.dart`；变更性质：**修改现有文件（整文件重写覆盖）**。本节兑现 10.5 节「见第十一节 11.3」的引用：原文件中测 `_RequestLogsTab` 与 PG 列表的全部用例已完整迁往 11.4.1 的 `request_logs_browser_test.dart`（原 7 个标题一个不少），本文件全部重写为专测新单流 `LogsPage` 的 **23** 个 `testWidgets` 用例（非 `test()` 用例）。
- 10.4 节与 5.1–5.6 节要求的全部行为矩阵均在此覆盖；每个用例自带独立 `http.Client` mock 与 `try/finally` 卸载，不依赖用例执行顺序。

用例分组覆盖矩阵：

| 覆盖域 | 对应用例序号（按源码出现顺序） | 验证要点 |
| --- | --- | --- |
| 页头、控件数量与无旧组件 | 1 | 单流 `PageHeader` 文案、11 项 `trailing`、无 `SegmentedTabs`/`DataTable`/PG 搜索与清空控件 |
| 四下拉契约 | 2 | 4 下拉精确 `options` 与 `labelOf`，来源 7 种子、级别严格 4 项无 `debug` |
| 四列行渲染与配色 | 3、4 | 时间/级别/来源/内容四列头、`HH:mm:ss` 与 `--:--:--`、多行 `SelectableText`、级别胶囊用 `context.tokens` 且无 Upstream 绿 |
| 空态与错误四态 | 5、6、7、8 | 缓冲空与筛选空两文案、`count` 为 `0 个`、500 重试恢复并重启轮询、401/连接不可达与 `onOpenSettings` 可空分支 |
| 来源提取与下拉选项并集 | 9、12 | 带空格/引号名称提取与 `-` 排除、`listUpstreams` 失败不影响 `listDownstreams` 基底且重激活补齐 |
| 纯客户端过滤 | 10、11 | 四下拉独立与 AND 交集、overlay 实点交互、切筛选不发请求/不改 `since`/不拼 `level` 与 `source` query |
| 轮询、合并、裁剪与并发守卫 | 13、14、15、16 | 1.5s 轮询 `seq` 合并去重与 `reset` 替换、2000 条尾部裁剪、`_polling` 防重入、轮询失败静默保留列表 |
| `active` 生命周期 | 17 | 失活首载一次不建 Timer、激活沿恢复 Timer 不立即重拉并补选项 |
| 跟随行为矩阵 | 18 | 5.5 节五场景 + 手动关闭后不自动恢复全覆盖 |
| 清空与防竞态 | 19、20、21、22、23 | 取消不发 DELETE、成功无 toast 且游标归 0、失败保留列表并提示、清空期间慢 `_poll` 被 `_pollGeneration` 丢弃、`_clearing` 防连点 |

23 个用例的完整标题清单（直接从定稿源码提取）：
| 序号 | `testWidgets` 标题（逐字） || --- | --- || 1 | 页头为单流 11 项 trailing 且无 Tab/DataTable/PG 搜索或清空按钮 || 2 | 四个下拉精确选项与 labelOf（source 7 种子、level 严格 4 项无 debug） || 3 | 四列列头、HH:mm:ss 本地时间、null 时间与多行完整内容 || 4 | 级别胶囊颜色全部取 context.tokens 且不出现 Upstream 绿 || 5 | 缓冲空与筛选后空两种空态文案精确区分且 count 为 0 个 || 6 | 首载失败 ErrorPanel：普通 500 无打开设置、重试恢复并重启轮询 || 7 | 首载 401 与连接不可达显示打开设置并触发 onOpenSettings || 8 | onOpenSettings 为空时即使 401 也不显示打开设置按钮 || 9 | 带空格与引号的 model/upstream 提取、- 排除、已知基底并集与 options 正确 || 10 | 四下拉独立与 AND 交集过滤及 overlay 实点交互 || 11 | 切换下拉纯客户端过滤：不发请求、不改 since 游标、不请求 level/source query || 12 | listUpstreams 失败不影响 listDownstreams 选项基底且失败时保留旧值 || 13 | 1.5s 增量轮询、seq 合并去重升序与 reset=true 整体替换 || 14 | 合并与替换均按 seq 去重并裁剪保留尾部 2000 条 || 15 | _polling 防重入：慢轮询未完成时后续 tick 不发请求，完成后恢复 || 16 | 轮询失败静默保留列表且不置 ErrorPanel，后续 tick 继续拉取 || 17 | active=false 首载一次不建周期 Timer；激活沿不立即重拉只补选项并恢复轮询 || 18 | 跟随五场景矩阵：初始跟随/上滚暂停/回底恢复/手动关不恢复/再开跳底 || 19 | 清空取消不发 DELETE 且列表保留 || 20 | 清空确认成功 DELETE、本地清空 count=0、无 toast、游标归 0 下轮 since=0 || 21 | 清空确认失败保留列表、提示错误并复位 _clearing 可重试 || 22 | 清空期间在途慢 _poll 返回旧数据被代际守卫丢弃且游标不被污染 || 23 | DELETE 慢响应期间重复点击清空按钮只弹一个确认框（_clearing 防连点） |
完整定稿代码（整文件覆盖 `frontend/test/logs_page_test.dart`）：
```dart
import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/pages/logs_page.dart';
import 'package:msr_admin/theme.dart';
import 'package:msr_admin/ui/confirm_dialog.dart';
import 'package:msr_admin/ui/feedback.dart';
import 'package:msr_admin/ui/page_header.dart';
import 'package:msr_admin/ui/segmented_tabs.dart';
import 'package:msr_admin/ui/styled_dropdown.dart';

import 'test_support.dart';

Map<String, dynamic> _svcEntry(
  int seq, {
  String level = 'info',
  String source = 'proxy',
  String message = '',
  String? timeIso,
  Map<String, dynamic>? attrs,
}) => {
  'seq': seq,
  'time': timeIso,
  'level': level,
  'source': source,
  'message': message.isEmpty ? 'msg-$seq' : message,
  'attrs': ?attrs,
};

Map<String, dynamic> _batch(
  List<Map<String, dynamic>> entries, {
  int next = 0,
  bool reset = false,
}) => {'entries': entries, 'next': next, 'reset': reset};

http.Response _json(Object body, [int status = 200]) => http.Response(
  jsonEncode(body),
  status,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

ApiClient _client(
  Future<http.Response> Function(http.Request request) onServiceLogs, {
  List<http.Request>? requests,
  List<String> upstreamNames = const ['up-a'],
  List<String> downstreamNames = const ['public-model'],
  bool failUpstreams = false,
}) {
  return fakeClient((request) async {
    requests?.add(request);
    switch (request.url.path) {
      case '/admin/logs/service':
        return onServiceLogs(request);
      case '/admin/upstreams':
        if (failUpstreams) {
          return _json({
            'error': {'code': 'internal', 'message': 'upstreams down'},
          }, 500);
        }
        return _json({
          'upstreams': [
            for (var i = 0; i < upstreamNames.length; i++)
              upstreamJson(id: 'u$i', name: upstreamNames[i]),
          ],
        });
      case '/admin/downstreams':
        return _json({
          'downstreams': [
            for (var i = 0; i < downstreamNames.length; i++)
              downstreamJson(id: 'd$i', name: downstreamNames[i]),
          ],
        });
      default:
        return _json({});
    }
  });
}

Future<void> pumpLogs(WidgetTester tester, Widget child) async {
  tester.view.physicalSize = const Size(1500, 1000);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildAppTheme(),
      home: Scaffold(body: child),
    ),
  );
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 50));
}

Future<void> unmountLogs(WidgetTester tester) async {
  await tester.pumpWidget(const SizedBox.shrink());
  await tester.pump();
}

Future<void> pumpFrames(WidgetTester tester, [int frames = 4]) async {
  for (var i = 0; i < frames; i++) {
    await tester.pump(const Duration(milliseconds: 16));
  }
}

Future<void> pumpRoute(WidgetTester tester) async {
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 350));
  await tester.pump(const Duration(milliseconds: 50));
}

Future<void> pumpSeconds(WidgetTester tester, int ms) async {
  await tester.pump(Duration(milliseconds: ms));
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 16));
}

StyledDropdown dropdownOf(WidgetTester tester, String key) =>
    tester.widget<StyledDropdown>(find.byKey(Key(key)));

Future<void> selectOption(WidgetTester tester, String key, String value) async {
  dropdownOf(tester, key).onChanged(value);
  await pumpFrames(tester, 2);
}

List<String> visibleMessages(WidgetTester tester) => [
  for (final w in tester.widgetList<SelectableText>(
    find.byType(SelectableText),
  ))
    if (w.style?.fontSize == 12.5 && w.data != null) w.data!,
];

PageHeader pageHeader(WidgetTester tester) =>
    tester.widget<PageHeader>(find.byType(PageHeader));

void expectFollowIcon(WidgetTester tester, IconData icon) {
  expect(
    find.descendant(
      of: find.byKey(const Key('logs-follow-button')),
      matching: find.byIcon(icon),
    ),
    findsOneWidget,
  );
}

void main() {
  testWidgets('页头为单流 11 项 trailing 且无 Tab/DataTable/PG 搜索或清空按钮', (
    tester,
  ) async {
    final client = _client(
      (_) async => _json(
        _batch([
          _svcEntry(1, message: 'hello-1'),
          _svcEntry(2, level: 'warn', source: 'http', message: 'hello-2'),
          _svcEntry(3, level: 'error', source: 'policy', message: 'hello-3'),
        ], next: 3),
      ),
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      final header = pageHeader(tester);
      expect(header.title, '日志');
      expect(header.count, 3);
      expect(header.expandedTrailing, isFalse);
      expect(header.subtitle, isNull);
      expect(header.crumb, isNull);
      expect(find.text('日志'), findsOneWidget);
      expect(find.text('3 个'), findsOneWidget);

      expect(header.trailing, hasLength(11));
      for (final i in const [1, 3, 5, 7, 9]) {
        final box = header.trailing[i] as SizedBox;
        expect(box.width, 8.0);
      }
      for (final entry in const [
        (0, 'logs-source-filter', '全部来源'),
        (2, 'logs-upstream-filter', '全部上游'),
        (4, 'logs-model-filter', '全部模型'),
        (6, 'logs-level-filter', '全部级别'),
      ]) {
        final dd = header.trailing[entry.$1] as StyledDropdown;
        expect(dd.key, ValueKey(entry.$2));
        expect(dd.value, 'all');
        expect(dd.labelOf!(dd.value!), entry.$3);
        expect(find.text(entry.$3), findsOneWidget);
        expect(dd.fitContent, isTrue);
        expect(dd.showValue, isTrue);
        expect(dd.toolbar, isFalse);
      }
      expect(header.trailing[8], isA<Tooltip>());
      expect(find.byKey(const Key('logs-follow-button')), findsOneWidget);
      expect(find.text('跟随'), findsOneWidget);
      expect(find.byKey(const Key('logs-clear-button')), findsOneWidget);
      expect(find.text('清空'), findsOneWidget);

      expect(find.byType(StyledDropdown), findsNWidgets(4));
      expect(find.byType(SegmentedTabs), findsNothing);
      expect(find.byType(DataTable), findsNothing);
      expect(find.text('服务日志'), findsNothing);
      expect(find.text('请求日志'), findsNothing);
      expect(find.byKey(const Key('request-id-search')), findsNothing);
      expect(find.byKey(const Key('clear-request-logs')), findsNothing);
      expect(find.byKey(const Key('auto-refresh-interval')), findsNothing);
      expect(find.text('上游异常'), findsNothing);
      expect(tester.takeException(), isNull);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('四个下拉精确选项与 labelOf（source 7 种子、level 严格 4 项无 debug）', (
    tester,
  ) async {
    final client = _client(
      (_) async => _json(_batch(const [], next: 0)),
      upstreamNames: const ['up-1', 'up-2'],
      downstreamNames: const ['m-1', 'm-2'],
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      final source = dropdownOf(tester, 'logs-source-filter');
      expect(source.options, const [
        'all',
        'proxy',
        'resolve',
        'policy',
        'chat',
        'http',
        'server',
        'misc',
      ]);
      expect(source.labelOf!('all'), '全部来源');
      expect(source.labelOf!('proxy'), 'proxy');

      expect(dropdownOf(tester, 'logs-upstream-filter').options, const [
        'all',
        'up-1',
        'up-2',
      ]);
      expect(dropdownOf(tester, 'logs-model-filter').options, const [
        'all',
        'm-1',
        'm-2',
      ]);

      final level = dropdownOf(tester, 'logs-level-filter');
      expect(level.options, const ['all', 'info', 'warn', 'error']);
      expect(level.labelOf!('all'), '全部级别');
      expect(level.labelOf!('info'), 'info');
      expect(level.labelOf!('warn'), 'warn');
      expect(level.labelOf!('error'), 'error');
      expect(level.options, isNot(contains('debug')));
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('四列列头、HH:mm:ss 本地时间、null 时间与多行完整内容', (tester) async {
    final localTime = DateTime(2026, 12, 26, 9, 5, 7);
    final multiline = '→ POST /v1/messages model=m1\nline2: 中文与\n\n尾行';
    final client = _client(
      (_) async => _json(
        _batch([
          _svcEntry(
            1,
            timeIso: localTime.toIso8601String(),
            message: multiline,
          ),
          _svcEntry(2, source: 'server', message: 'no time row'),
        ], next: 2),
      ),
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      for (final h in ['时间', '级别', '来源', '内容']) {
        expect(find.text(h), findsOneWidget);
      }
      expect(find.text('09:05:07'), findsOneWidget);
      expect(find.text('--:--:--'), findsOneWidget);
      final st = tester.widget<SelectableText>(
        find.widgetWithText(SelectableText, multiline),
      );
      expect(st.data, multiline);
      expect(st.maxLines, isNull);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('级别胶囊颜色全部取 context.tokens 且不出现 Upstream 绿', (tester) async {
    final client = _client(
      (_) async => _json(
        _batch([
          _svcEntry(1, level: 'info', message: 'info row'),
          _svcEntry(2, level: 'warn', message: 'warn row'),
          _svcEntry(3, level: 'error', message: 'error row'),
        ], next: 3),
      ),
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      final ctx = tester.element(find.byKey(const Key('service-log-list')));
      final t = ctx.tokens;
      expect(t.primary, const Color(0xFF4F5AFB));
      expect(tester.widget<Text>(find.text('info').first).style?.color, t.dim);
      expect(tester.widget<Text>(find.text('warn').first).style?.color, t.warn);
      expect(
        tester.widget<Text>(find.text('error').first).style?.color,
        t.danger,
      );
      for (final w in tester.widgetList<Text>(find.byType(Text))) {
        final c = w.style?.color;
        expect(c, isNot(const Color(0xFF16A34A)));
        expect(c, isNot(const Color(0xFF15803D)));
      }
      final followBtn = tester.widget<OutlinedButton>(
        find.byKey(const Key('logs-follow-button')),
      );
      expect(followBtn.style?.foregroundColor?.resolve({}), t.primaryInk);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('缓冲空与筛选后空两种空态文案精确区分且 count 为 0 个', (tester) async {
    final client = _client((_) async => _json(_batch(const [], next: 0)));
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      expect(find.text('暂无日志条目，服务产生事件后会自动出现'), findsOneWidget);
      expect(find.text('当前筛选条件下暂无日志'), findsNothing);
      expect(find.text('0 个'), findsOneWidget);
      expect(pageHeader(tester).count, 0);
    } finally {
      await unmountLogs(tester);
    }

    final client2 = _client(
      (_) async => _json(
        _batch([_svcEntry(1, source: 'proxy', message: 'only proxy')], next: 1),
      ),
    );
    await pumpLogs(tester, LogsPage(client: client2, active: false));
    try {
      await selectOption(tester, 'logs-source-filter', 'resolve');
      expect(find.text('当前筛选条件下暂无日志'), findsOneWidget);
      expect(find.text('暂无日志条目，服务产生事件后会自动出现'), findsNothing);
      expect(find.text('0 个'), findsOneWidget);
      expect(pageHeader(tester).count, 0);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('首载失败 ErrorPanel：普通 500 无打开设置、重试恢复并重启轮询', (tester) async {
    var fail = true;
    final serviceReqs = <http.Request>[];
    final client = _client((req) async {
      serviceReqs.add(req);
      if (fail) {
        return _json({
          'error': {'code': 'internal', 'message': 'db down'},
        }, 500);
      }
      return _json(_batch([_svcEntry(7, message: 'after retry ok')], next: 42));
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      expect(find.text('请求失败'), findsOneWidget);
      expect(find.textContaining('db down'), findsOneWidget);
      expect(find.widgetWithText(FilledButton, '重试'), findsOneWidget);
      expect(find.widgetWithText(OutlinedButton, '打开设置'), findsNothing);

      await tester.pump(const Duration(seconds: 5));
      expect(serviceReqs, hasLength(1));

      fail = false;
      await tester.tap(find.widgetWithText(FilledButton, '重试'));
      await pumpFrames(tester, 3);
      expect(find.text('请求失败'), findsNothing);
      expect(visibleMessages(tester), ['after retry ok']);
      expect(serviceReqs, hasLength(2));

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(serviceReqs, hasLength(3));
      expect(serviceReqs.last.url.queryParameters['since'], '42');
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('首载 401 与连接不可达显示打开设置并触发 onOpenSettings', (tester) async {
    var mode = '401';
    final client = _client((req) async {
      if (mode == '401') {
        return _json({
          'error': {'code': 'unauthorized', 'message': 'bad key'},
        }, 401);
      }
      throw StateError('socket closed');
    });
    var openSettings = 0;
    await pumpLogs(
      tester,
      LogsPage(
        client: client,
        active: false,
        onOpenSettings: () => openSettings++,
      ),
    );
    try {
      expect(find.text('请求失败'), findsOneWidget);
      expect(find.widgetWithText(OutlinedButton, '打开设置'), findsOneWidget);
      await tester.tap(find.widgetWithText(OutlinedButton, '打开设置'));
      await pumpFrames(tester, 1);
      expect(openSettings, 1);

      mode = 'unreachable';
      // 通过重试触发第二次加载：401 后 _loading=false、_error!=null，点重试重新请求
      await tester.tap(find.widgetWithText(FilledButton, '重试'));
      await pumpFrames(tester, 3);
      expect(find.text('请求失败'), findsOneWidget);
      expect(find.widgetWithText(OutlinedButton, '打开设置'), findsOneWidget);
      await tester.tap(find.widgetWithText(OutlinedButton, '打开设置'));
      await pumpFrames(tester, 1);
      expect(openSettings, 2);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('onOpenSettings 为空时即使 401 也不显示打开设置按钮', (tester) async {
    final client = _client(
      (_) async => _json({
        'error': {'code': 'unauthorized', 'message': 'bad key'},
      }, 401),
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      expect(find.text('请求失败'), findsOneWidget);
      expect(find.widgetWithText(OutlinedButton, '打开设置'), findsNothing);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('带空格与引号的 model/upstream 提取、- 排除、已知基底并集与 options 正确', (
    tester,
  ) async {
    final client = _client(
      (_) async => _json(
        _batch([
          _svcEntry(
            1,
            message:
                '→ POST /v1/messages model=model-alpha upstream="Kimi 官方 01" native=n1 protocol=anthropic policy=p attempt=1 request_id=r1 body={}',
          ),
          _svcEntry(
            2,
            level: 'warn',
            message:
                '← 200 model="Kimi 官方 01" upstream="Kimi \\"Pro\\" 02" native=n2 attempt=1 duration_ms=12 ttfb_ms=3 request_id=r2 (10 bytes) body={}',
          ),
          _svcEntry(
            3,
            source: 'http',
            message: 'GET /admin/upstreams → 200 (2ms)',
          ),
          _svcEntry(
            4,
            level: 'error',
            source: 'resolve',
            message:
                'resolve failed model=ghost-model upstream=- error=not_found',
          ),
          _svcEntry(
            5,
            source: 'policy',
            message:
                'model="model-alpha" upstream=up-bare mode=order protocol=openai_chat',
          ),
          _svcEntry(
            6,
            source: 'brand-new-source',
            message: 'model=- upstream=- custom event',
          ),
        ], next: 6),
      ),
      upstreamNames: const ['上游甲', 'Kimi 官方 01', 'up-bare'],
      downstreamNames: const ['model-alpha', 'Kimi 官方 01'],
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      final upOptions = dropdownOf(tester, 'logs-upstream-filter').options;
      expect(upOptions.first, 'all');
      expect(upOptions.sublist(1, 4), const ['上游甲', 'Kimi 官方 01', 'up-bare']);
      expect(upOptions, contains('Kimi "Pro" 02'));
      expect(upOptions, isNot(contains('-')));

      final modelOptions = dropdownOf(tester, 'logs-model-filter').options;
      expect(modelOptions.first, 'all');
      expect(modelOptions.sublist(1, 3), const ['model-alpha', 'Kimi 官方 01']);
      expect(modelOptions, contains('ghost-model'));
      expect(modelOptions, isNot(contains('-')));

      final srcOptions = dropdownOf(tester, 'logs-source-filter').options;
      expect(srcOptions.last, 'brand-new-source');
      expect(srcOptions, hasLength(9));
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('四下拉独立与 AND 交集过滤及 overlay 实点交互', (tester) async {
    final allMessages = [
      '→ POST /v1/messages model=model-alpha upstream="Kimi 官方 01" native=n1',
      '← 200 model="Kimi 官方 01" upstream="Kimi \\"Pro\\" 02" native=n2',
      'GET /admin/upstreams → 200 (2ms)',
      'resolve failed model=ghost-model upstream=- error=not_found',
      'model="model-alpha" upstream=up-bare mode=order',
    ];
    final client = _client(
      (_) async => _json(
        _batch([
          _svcEntry(1, message: allMessages[0]),
          _svcEntry(2, level: 'warn', message: allMessages[1]),
          _svcEntry(3, source: 'http', message: allMessages[2]),
          _svcEntry(
            4,
            level: 'error',
            source: 'resolve',
            message: allMessages[3],
          ),
          _svcEntry(5, source: 'policy', message: allMessages[4]),
        ], next: 5),
      ),
      upstreamNames: const ['Kimi 官方 01', 'up-bare'],
      downstreamNames: const ['model-alpha', 'Kimi 官方 01'],
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      // 上游 = Kimi 官方 01 -> 仅 seq 1
      await selectOption(tester, 'logs-upstream-filter', 'Kimi 官方 01');
      expect(visibleMessages(tester), [allMessages[0]]);
      expect(pageHeader(tester).count, 1);

      // 再叠加 model = Kimi 官方 01 -> AND 交集为 0
      await selectOption(tester, 'logs-model-filter', 'Kimi 官方 01');
      expect(visibleMessages(tester), isEmpty);
      expect(find.text('当前筛选条件下暂无日志'), findsOneWidget);

      // model 改回 all，upstream Kimi 官方 01 下选 source=http（无 upstream）-> 隐藏 http 行
      await selectOption(tester, 'logs-model-filter', 'all');
      await selectOption(tester, 'logs-source-filter', 'http');
      expect(find.text('当前筛选条件下暂无日志'), findsOneWidget);

      // source=http + upstream=all -> 只显示无 model 的 http 行
      await selectOption(tester, 'logs-upstream-filter', 'all');
      expect(visibleMessages(tester), [allMessages[2]]);

      // 再选 model=model-alpha -> http 行无 model 被隐藏
      await selectOption(tester, 'logs-model-filter', 'model-alpha');
      expect(find.text('当前筛选条件下暂无日志'), findsOneWidget);

      // 通过真实 overlay 点击把 level 选为 warn（当前仍被 model/source 过滤为 0）
      await selectOption(tester, 'logs-model-filter', 'all');
      await selectOption(tester, 'logs-source-filter', 'all');
      await tester.tap(find.byKey(const Key('logs-level-filter')));
      await pumpFrames(tester, 4);
      expect(find.text('warn'), findsWidgets);
      await tester.tap(find.text('warn').last);
      await pumpFrames(tester, 4);
      expect(dropdownOf(tester, 'logs-level-filter').value, 'warn');
      expect(visibleMessages(tester), [allMessages[1]]);

      // 精确相等而非子串：选上游 up-bare 只命中 seq 5（也含 model-alpha AND 验证）
      await selectOption(tester, 'logs-level-filter', 'all');
      await selectOption(tester, 'logs-upstream-filter', 'up-bare');
      await selectOption(tester, 'logs-model-filter', 'model-alpha');
      expect(visibleMessages(tester), [allMessages[4]]);

      // 全部归位后完整恢复 5 条，证明未清空 _entries
      await selectOption(tester, 'logs-upstream-filter', 'all');
      await selectOption(tester, 'logs-model-filter', 'all');
      expect(visibleMessages(tester), hasLength(5));
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('切换下拉纯客户端过滤：不发请求、不改 since 游标、不请求 level/source query', (
    tester,
  ) async {
    final requests = <http.Request>[];
    final client = _client(
      (_) async => _json(
        _batch([
          _svcEntry(1, source: 'proxy', message: 'model=m1 upstream=u1 line1'),
          _svcEntry(2, level: 'warn', source: 'http', message: 'http line2'),
        ], next: 77),
      ),
      requests: requests,
      upstreamNames: const ['u1'],
      downstreamNames: const ['m1'],
    );
    await pumpLogs(tester, LogsPage(client: client));
    try {
      int serviceGetCount() => requests
          .where(
            (r) => r.url.path == '/admin/logs/service' && r.method == 'GET',
          )
          .length;
      expect(serviceGetCount(), 1);

      await selectOption(tester, 'logs-source-filter', 'http');
      expect(visibleMessages(tester), ['http line2']);
      await selectOption(tester, 'logs-level-filter', 'warn');
      expect(visibleMessages(tester), ['http line2']);
      await selectOption(tester, 'logs-model-filter', 'all');
      await selectOption(tester, 'logs-upstream-filter', 'all');
      expect(serviceGetCount(), 1);

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(serviceGetCount(), 2);
      final lastGet = requests.lastWhere(
        (r) => r.url.path == '/admin/logs/service' && r.method == 'GET',
      );
      expect(lastGet.url.queryParameters['since'], '77');
      for (final r in requests.where(
        (r) => r.url.path == '/admin/logs/service',
      )) {
        expect(r.url.queryParameters.containsKey('level'), isFalse);
        expect(r.url.queryParameters.containsKey('source'), isFalse);
      }
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('listUpstreams 失败不影响 listDownstreams 选项基底且失败时保留旧值', (
    tester,
  ) async {
    var failUp = true;
    final client = fakeClient((request) async {
      switch (request.url.path) {
        case '/admin/logs/service':
          return _json(
            _batch([
              _svcEntry(1, message: 'model=m-known upstream=log-up body=1'),
            ], next: 1),
          );
        case '/admin/upstreams':
          if (failUp) {
            return _json({
              'error': {'code': 'internal', 'message': 'up list fail'},
            }, 500);
          }
          return _json({
            'upstreams': [upstreamJson(id: 'u9', name: 'up-recovered')],
          });
        case '/admin/downstreams':
          return _json({
            'downstreams': [downstreamJson(id: 'd9', name: 'm-known')],
          });
        default:
          return _json({});
      }
    });
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      expect(find.text('请求失败'), findsNothing);
      expect(dropdownOf(tester, 'logs-model-filter').options, const [
        'all',
        'm-known',
      ]);
      expect(dropdownOf(tester, 'logs-upstream-filter').options, const [
        'all',
        'log-up',
      ]);

      // 改为成功并 false->true 激活 -> _loadFilterChoices 重拉补齐
      failUp = false;
      await tester.pumpWidget(
        MaterialApp(
          theme: buildAppTheme(),
          home: Scaffold(body: LogsPage(client: client, active: true)),
        ),
      );
      await pumpFrames(tester, 4);
      expect(dropdownOf(tester, 'logs-upstream-filter').options, const [
        'all',
        'up-recovered',
        'log-up',
      ]);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('1.5s 增量轮询、seq 合并去重升序与 reset=true 整体替换', (tester) async {
    var pollStep = 0;
    final sinceSeen = <String?>[];
    final client = _client((req) async {
      final since = req.url.queryParameters['since'];
      sinceSeen.add(since);
      if (since == '0') {
        return _json(
          _batch([
            _svcEntry(1, message: 'msg-s1'),
            _svcEntry(2, message: 'msg-s2-v1', source: 'proxy'),
          ], next: 10),
        );
      }
      pollStep++;
      if (pollStep == 1) {
        return _json(
          _batch([
            _svcEntry(2, message: 'msg-s2-v2', source: 'proxy'),
            _svcEntry(3, message: 'msg-s3', source: 'chat'),
          ], next: 12),
        );
      }
      return _json(
        _batch(
          [_svcEntry(20, message: 'after-reset-20', source: 'server')],
          next: 20,
          reset: true,
        ),
      );
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      expect(visibleMessages(tester), ['msg-s1', 'msg-s2-v1']);

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(sinceSeen, ['0', '10']);
      // _follow 默认 true 已滚到底部，可见尾部包含更新后的 s2/s3/s4
      expect(visibleMessages(tester), contains('msg-s2-v2'));
      expect(visibleMessages(tester), contains('msg-s3'));
      expect(visibleMessages(tester), isNot(contains('msg-s2-v1')));
      expect(visibleMessages(tester), contains('msg-s1'));
      expect(pageHeader(tester).count, 3);

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(sinceSeen, ['0', '10', '12']);
      expect(pageHeader(tester).count, 1);
      expect(visibleMessages(tester), ['after-reset-20']);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('合并与替换均按 seq 去重并裁剪保留尾部 2000 条', (tester) async {
    var step = 0;
    final client = _client((req) async {
      final since = int.parse(req.url.queryParameters['since'] ?? '0');
      if (since == 0 && step == 0) {
        step = 1;
        final list = <Map<String, dynamic>>[];
        for (var i = 1; i <= 2000; i++) {
          list.add(
            _svcEntry(
              i,
              message: 'row-$i',
              source: i == 1
                  ? 'cap-first-src'
                  : (i == 2000 ? 'cap-last-src' : 'proxy'),
            ),
          );
        }
        return _json(_batch(list, next: 2000));
      }
      return _json(
        _batch([
          _svcEntry(2001, message: 'row-2001', source: 'cap-new-src'),
          _svcEntry(2000, message: 'row-2000-dup', source: 'cap-last-src'),
        ], next: 2001),
      );
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      expect(pageHeader(tester).count, 2000);
      final src0 = dropdownOf(tester, 'logs-source-filter').options;
      expect(src0, contains('cap-first-src'));
      expect(src0, contains('cap-last-src'));

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 4);
      expect(pageHeader(tester).count, 2000);
      final src1 = dropdownOf(tester, 'logs-source-filter').options;
      expect(src1, isNot(contains('cap-first-src')));
      expect(src1, contains('cap-last-src'));
      expect(src1, contains('cap-new-src'));
      expect(visibleMessages(tester).last, 'row-2001');
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('_polling 防重入：慢轮询未完成时后续 tick 不发请求，完成后恢复', (tester) async {
    var call = 0;
    final completers = <Completer<http.Response>>[];
    final client = _client((req) async {
      call++;
      if (call == 1) {
        return _json(_batch([_svcEntry(1, message: 'init')], next: 1));
      }
      final c = Completer<http.Response>();
      completers.add(c);
      return c.future;
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      expect(call, 1);
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 2);
      expect(call, 2);
      expect(completers, hasLength(1));

      // 推进 3 个周期仍未完成 -> 不发新请求
      await tester.pump(const Duration(milliseconds: 4600));
      await pumpFrames(tester, 2);
      expect(call, 2);

      completers.single.complete(
        _json(_batch([_svcEntry(2, message: 'slow-done')], next: 2)),
      );
      await pumpFrames(tester, 3);
      expect(visibleMessages(tester), contains('slow-done'));

      // 下一个周期恢复轮询
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 2);
      expect(call, 3);
      completers[1].complete(_json(_batch(const [], next: 2)));
      await pumpFrames(tester, 2);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('轮询失败静默保留列表且不置 ErrorPanel，后续 tick 继续拉取', (tester) async {
    var calls = 0;
    final client = _client((req) async {
      calls++;
      if (calls == 1) {
        return _json(_batch([_svcEntry(1, message: 'keep-me')], next: 1));
      }
      if (calls == 2) {
        return _json({
          'error': {'code': 'internal', 'message': 'temp fail'},
        }, 500);
      }
      return _json(
        _batch([_svcEntry(2, message: 'after-fail-recover')], next: 2),
      );
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(find.text('请求失败'), findsNothing);
      expect(find.byType(ErrorPanel), findsNothing);
      expect(visibleMessages(tester), contains('keep-me'));

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(calls, 3);
      expect(visibleMessages(tester), contains('keep-me'));
      expect(visibleMessages(tester), contains('after-fail-recover'));
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('active=false 首载一次不建周期 Timer；激活沿不立即重拉只补选项并恢复轮询', (tester) async {
    final serviceReqs = <http.Request>[];
    var upCalls = 0;
    final client = fakeClient((request) async {
      if (request.url.path == '/admin/logs/service') {
        serviceReqs.add(request);
        final since = int.parse(request.url.queryParameters['since'] ?? '0');
        return _json(
          _batch([
            _svcEntry(since + 1, message: 'm-${since + 1}'),
          ], next: since + 10),
        );
      }
      if (request.url.path == '/admin/upstreams') {
        upCalls++;
        return _json({
          'upstreams': [upstreamJson(id: 'u1')],
        });
      }
      if (request.url.path == '/admin/downstreams') {
        return _json({
          'downstreams': [downstreamJson()],
        });
      }
      return _json({});
    });

    Widget host(bool active) => LogsPage(client: client, active: active);

    await pumpLogs(tester, host(false));
    await pumpFrames(tester, 4);
    try {
      expect(serviceReqs, hasLength(1));
      expect(upCalls, 1);
      await tester.pump(const Duration(seconds: 5));
      await pumpFrames(tester, 2);
      expect(serviceReqs, hasLength(1));

      await pumpLogs(tester, host(true));
      await pumpFrames(tester, 4);
      // 激活沿不立即 _reload，只重拉 filter choices
      expect(serviceReqs, hasLength(1));
      expect(upCalls, 2);

      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(serviceReqs, hasLength(2));
      expect(serviceReqs.last.url.queryParameters['since'], '10');

      await pumpLogs(tester, host(false));
      await tester.pump(const Duration(seconds: 5));
      expect(serviceReqs, hasLength(2));
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('跟随五场景矩阵：初始跟随/上滚暂停/回底恢复/手动关不恢复/再开跳底', (tester) async {
    var pollAdded = 0;
    final client = _client((req) async {
      final since = int.parse(req.url.queryParameters['since'] ?? '0');
      if (since == 0) {
        return _json(
          _batch([
            for (var i = 1; i <= 60; i++)
              _svcEntry(i, message: 'row $i — 固定短消息内容用于撑出滚动区域'),
          ], next: 60),
        );
      }
      pollAdded++;
      return _json(
        _batch([
          _svcEntry(60 + pollAdded, message: 'new-poll-$pollAdded'),
        ], next: 60 + pollAdded),
      );
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      final lv = tester.widget<ListView>(
        find.byKey(const Key('service-log-list')),
      );
      final sc = lv.controller!;
      await pumpFrames(tester, 3);

      // 场景 1：初始跟随且在底部
      expectFollowIcon(tester, Icons.vertical_align_bottom_rounded);
      expect(sc.position.maxScrollExtent, greaterThan(300));
      expect(
        (sc.position.pixels - sc.position.maxScrollExtent).abs(),
        lessThan(40.0),
      );

      // 场景 2：用户向上滚动超过 40px -> 自动暂停，新日志不拽回底部
      sc.jumpTo(sc.position.maxScrollExtent - 300);
      await pumpFrames(tester, 2);
      expectFollowIcon(tester, Icons.pause_circle_outline_rounded);
      final pausedPixels = sc.position.pixels;
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 3);
      expect(pollAdded, 1);
      expect(sc.position.pixels, closeTo(pausedPixels, 0.5));

      // 场景 3：自动暂停后手动滚回距底 <=40px -> 自动恢复跟随
      sc.jumpTo(sc.position.maxScrollExtent - 10);
      await pumpFrames(tester, 2);
      expectFollowIcon(tester, Icons.vertical_align_bottom_rounded);

      // 场景 4：手动点「跟随」关闭 -> 滚回底部也不自动恢复
      await tester.tap(find.byKey(const Key('logs-follow-button')));
      await pumpFrames(tester, 2);
      expectFollowIcon(tester, Icons.pause_circle_outline_rounded);
      sc.jumpTo(sc.position.maxScrollExtent - 150);
      await pumpFrames(tester, 1);
      sc.jumpTo(sc.position.maxScrollExtent);
      await pumpFrames(tester, 2);
      expectFollowIcon(tester, Icons.pause_circle_outline_rounded);

      // 场景 5：手动关闭后上滚再点开「跟随」-> 立即跳回底部
      sc.jumpTo(sc.position.maxScrollExtent - 300);
      await pumpFrames(tester, 2);
      await tester.tap(find.byKey(const Key('logs-follow-button')));
      await pumpFrames(tester, 3);
      expectFollowIcon(tester, Icons.vertical_align_bottom_rounded);
      expect(
        (sc.position.pixels - sc.position.maxScrollExtent).abs(),
        lessThan(40.0),
      );
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('清空取消不发 DELETE 且列表保留', (tester) async {
    final requests = <http.Request>[];
    final client = _client(
      (req) async =>
          _json(_batch([_svcEntry(1, message: 'keep-on-cancel')], next: 5)),
      requests: requests,
    );
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      final dialog = tester.widget<ConfirmDialog>(find.byType(ConfirmDialog));
      expect(dialog.severity, ConfirmSeverity.warning);
      expect(dialog.title, '清空日志');
      expect(dialog.message, '将清空服务端缓冲中本次运行的日志，界面上已展示的内容一并消失。');
      expect(dialog.confirmLabel, '清空');
      expect(find.text('清空全部请求日志？'), findsNothing);

      await tester.tap(
        find.descendant(
          of: find.byType(ConfirmDialog),
          matching: find.widgetWithText(OutlinedButton, '取消'),
        ),
      );
      await pumpRoute(tester);
      expect(find.byType(ConfirmDialog), findsNothing);
      expect(requests.where((r) => r.method == 'DELETE'), isEmpty);
      expect(visibleMessages(tester), ['keep-on-cancel']);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('清空确认成功 DELETE、本地清空 count=0、无 toast、游标归 0 下轮 since=0', (
    tester,
  ) async {
    final requests = <http.Request>[];
    var deleted = false;
    final client = _client((req) async {
      requests.add(req);
      if (req.method == 'DELETE') {
        deleted = true;
        return http.Response('', 204);
      }
      if (deleted || req.url.queryParameters['since'] != '0') {
        return _json(_batch(const [], next: 0));
      }
      return _json(
        _batch([
          _svcEntry(1, message: 'before-clear'),
          _svcEntry(2, message: 'before-clear-2'),
        ], next: 50),
      );
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      expect(pageHeader(tester).count, 2);
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      await tester.tap(
        find.descendant(
          of: find.byType(ConfirmDialog),
          matching: find.widgetWithText(FilledButton, '清空'),
        ),
      );
      await pumpRoute(tester);
      expect(requests.where((r) => r.method == 'DELETE').length, 1);
      expect(
        requests.firstWhere((r) => r.method == 'DELETE').url.path,
        '/admin/logs/service',
      );
      expect(pageHeader(tester).count, 0);
      expect(find.text('暂无日志条目，服务产生事件后会自动出现'), findsOneWidget);
      expect(find.byType(SnackBar), findsNothing);
      expect(find.text('请求日志已清空'), findsNothing);
      expect(find.text('日志已清空'), findsNothing);
      expect(find.textContaining('已清空'), findsNothing);

      // 下一轮轮询游标已归 0
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 4);
      final gets = requests
          .where(
            (r) => r.method == 'GET' && r.url.path == '/admin/logs/service',
          )
          .toList();
      expect(gets.last.url.queryParameters['since'], '0');
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('清空确认失败保留列表、提示错误并复位 _clearing 可重试', (tester) async {
    var deleteFails = true;
    var deleteCalls = 0;
    final client = _client((req) async {
      if (req.method == 'DELETE') {
        deleteCalls++;
        if (deleteFails) {
          return _json({
            'error': {'code': 'internal', 'message': 'clear failed reason'},
          }, 500);
        }
        return http.Response('', 204);
      }
      return _json(_batch([_svcEntry(1, message: 'still-here')], next: 3));
    });
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      await tester.tap(
        find.descendant(
          of: find.byType(ConfirmDialog),
          matching: find.widgetWithText(FilledButton, '清空'),
        ),
      );
      await pumpRoute(tester);
      expect(deleteCalls, 1);
      expect(find.textContaining('clear failed reason'), findsOneWidget);
      expect(visibleMessages(tester), ['still-here']);
      expect(find.text('暂无日志条目，服务产生事件后会自动出现'), findsNothing);

      // _clearing 已复位，可再次打开确认框并成功清空
      deleteFails = false;
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      expect(find.byType(ConfirmDialog), findsOneWidget);
      await tester.tap(
        find.descendant(
          of: find.byType(ConfirmDialog),
          matching: find.widgetWithText(FilledButton, '清空'),
        ),
      );
      await pumpRoute(tester);
      expect(deleteCalls, 2);
      expect(pageHeader(tester).count, 0);
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('清空期间在途慢 _poll 返回旧数据被代际守卫丢弃且游标不被污染', (tester) async {
    Completer<http.Response>? slowPoll;
    final sinceList = <String?>[];
    final client = _client((req) async {
      if (req.method == 'DELETE') return http.Response('', 204);
      final since = req.url.queryParameters['since']!;
      sinceList.add(since);
      if (since == '0' && slowPoll == null) {
        return _json(_batch([_svcEntry(1, message: 'initial-row')], next: 10));
      }
      if (since == '10' && slowPoll == null) {
        slowPoll = Completer<http.Response>();
        return slowPoll!.future;
      }
      return _json(
        _batch([_svcEntry(50, message: 'fresh-after-clear')], next: 50),
      );
    });
    await pumpLogs(tester, LogsPage(client: client));
    try {
      expect(visibleMessages(tester), ['initial-row']);

      // 触发 1.5s 慢轮询（挂起在 since=10）
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 2);
      expect(slowPoll, isNotNull);
      expect(sinceList, ['0', '10']);

      // 慢轮询未完成时执行清空成功
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      await tester.tap(
        find.descendant(
          of: find.byType(ConfirmDialog),
          matching: find.widgetWithText(FilledButton, '清空'),
        ),
      );
      await pumpRoute(tester);
      expect(pageHeader(tester).count, 0);

      // 慢轮询此刻才返回旧数据：必须被丢弃
      slowPoll!.complete(
        _json(_batch([_svcEntry(2, message: 'stale-must-drop')], next: 99)),
      );
      await pumpFrames(tester, 6);
      expect(pageHeader(tester).count, 0);
      expect(visibleMessages(tester), isNot(contains('stale-must-drop')));

      // 下一轮游标是 0 而非 99
      await tester.pump(const Duration(milliseconds: 1500));
      await pumpFrames(tester, 4);
      expect(sinceList.last, '0');
      expect(visibleMessages(tester), contains('fresh-after-clear'));
    } finally {
      await unmountLogs(tester);
    }
  });

  testWidgets('DELETE 慢响应期间重复点击清空按钮只弹一个确认框（_clearing 防连点）', (tester) async {
    var deleteCalls = 0;
    final deleteCompleter = Completer<http.Response>();
    final client = _client((req) async {
      if (req.method == 'DELETE') {
        deleteCalls++;
        return deleteCompleter.future;
      }
      return _json(_batch([_svcEntry(1, message: 'row-a')], next: 1));
    });
    await pumpLogs(tester, LogsPage(client: client, active: false));
    try {
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      await tester.tap(
        find.descendant(
          of: find.byType(ConfirmDialog),
          matching: find.widgetWithText(FilledButton, '清空'),
        ),
      );
      await pumpRoute(tester);
      expect(deleteCalls, 1);
      expect(find.byType(ConfirmDialog), findsNothing);

      // DELETE 仍在途：再点清空按钮，_clearing 为 true 直接返回，不再弹框
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      expect(find.byType(ConfirmDialog), findsNothing);
      expect(deleteCalls, 1);

      deleteCompleter.complete(http.Response('', 204));
      await pumpFrames(tester, 6);
      expect(pageHeader(tester).count, 0);

      // 复位后可正常再打开
      await tester.tap(find.byKey(const Key('logs-clear-button')));
      await pumpRoute(tester);
      expect(find.byType(ConfirmDialog), findsOneWidget);
    } finally {
      await unmountLogs(tester);
    }
  });
}
```

---

### 11.4 Flutter 其余测试文件：迁移新文件、导航新文件与旧文件删除

#### 11.4.1 `frontend/test/request_logs_browser_test.dart`（新文件，承接全部 PG 浏览器原测试）

- 变更性质：**新文件（新增）**。用途：完整承接从 `logs_page.dart` 抽离到 `RequestLogsBrowser` 的 PG 请求日志浏览器行为，兑现 1.2 节「PG `reqlog` 持久化、详情抽屉与列表可用性不破坏」。
- 迁移来源与精确映射：原仓 `frontend/test/logs_page_test.dart`（基线版本）**全部 7 个 `testWidgets` 用例**迁入本文件，**7 个测试标题与原文件逐字相同、顺序一致**。对原文的改动严格只有：
  1. import 由 `package:msr_admin/pages/logs_page.dart` 改为 `package:msr_admin/pages/request_logs_browser.dart`（字母序插在原 `request_log_detail.dart` 之后）；
  2. 原文中 **5 处** `LogsPage(` 构造全部替换为 `RequestLogsBrowser(`（脚本断言原文件 `LogsPage(` 计数恰为 5）；
  3. 其中带 `seed` 的那 1 个用例把 `seed: seed` 改为 `initialFilter: seed.value!` 与 `onFilterChanged: (next) => seed.value = next`，并在原有查找断言之后追加 5 行断言验证外部回调同步更新了 `seed.value`（`requestId`、`source`、`downstreamId`、`policyId`、`upstreamId`），证明 `_setFilter` 既更新内部 `_filter` 也回调外部 `ValueChanged<LogFilter>`；
  4. 其余 2 个直接测试详情/时间线 widget 的用例（下表「构造参数改动点」标为「代码原样」的 2 行）源码完全未动；全部 `pumpPage` 调用方式不变。

5 个构造替换中（不含纯详情用例的 2 个），有 4 个只是把 `LogsPage(client: ...)` 换成 `RequestLogsBrowser(client: ...)`，另外 1 个即上述 seed 用例。

迁移用例标题对照表（7 对 7，程序校验两边列表完全相等）：

| 原 `logs_page_test.dart` 用例序号 | 迁移到 `request_logs_browser_test.dart` 的标题（不变） | 构造参数改动点 |
| --- | --- | --- |
| 1 | 请求日志展示全部列并使用 keyset 游标加载更多 | `LogsPage(client: ...)` → `RequestLogsBrowser(client: ...)`，其余断言不动 |
| 2 | 跨页筛选完整传递且 request_id 精确查找保留组合条件 | 改为 `initialFilter` + `onFilterChanged`，并追加 5 个外部状态同步断言 |
| 3 | 加载失败显示错误面板，重试后展示区间空状态 | `LogsPage(client: ...)` → `RequestLogsBrowser(client: ...)`，其余断言不动 |
| 4 | 详情时间线包含候选解释排除原因重试与结果并复制完整 JSON | `LogsPage(client: ...)` → `RequestLogsBrowser(client: ...)`，其余断言不动 |
| 5 | 窄抽屉中的多段轨迹不产生布局溢出 | 纯详情/时间线 widget 断言，无需构造列表页，代码原样 |
| 6 | 高版本轨迹降级为原始 JSON 并明确提示版本不匹配 | `LogsPage(client: ...)` → `RequestLogsBrowser(client: ...)`，其余断言不动 |
| 7 | 清空请求日志必须确认，确认后 DELETE 并刷新为空 | `LogsPage(client: ...)` → `RequestLogsBrowser(client: ...)`，其余断言不动 |

完整定稿代码（新建 `frontend/test/request_logs_browser_test.dart`）：
```dart
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/request_log_detail.dart';
import 'package:msr_admin/pages/request_logs_browser.dart';

import 'test_support.dart';

Map<String, dynamic> _summary({
  String id = 'req-1',
  String downstream = 'sonnet',
  String policy = 'primary',
  String upstream = 'upstream-a',
  int status = 200,
  String statusClass = 'success',
}) => {
  'id': id,
  'created_at': '2026-12-19T10:20:00Z',
  'source': 'gateway',
  'protocol': 'anthropic',
  'downstream_id': 'd1',
  'downstream_name': downstream,
  'policy_id': 'p1',
  'policy_name': policy,
  'mode': 'weighted_round_robin',
  'upstream_id': 'u1',
  'upstream_name': upstream,
  'attempts': 2,
  'status': status,
  'status_class': statusClass,
  'stream': true,
  'ttfb_ms': 120,
  'duration_ms': 860,
  'input_tokens': 1200,
  'output_tokens': 340,
  'cache_read_tokens': 80,
};

Map<String, dynamic> _detail({int schema = 1, bool bodies = true}) => {
  ..._summary(),
  'trace': {
    'schema': schema,
    'truncated': false,
    'route': {
      'downstream': {'id': 'd1', 'name': 'sonnet'},
      'policy': {'id': 'p1', 'name': 'primary', 'mode': 'weighted_round_robin'},
      'retry': {
        'transport': true,
        'statuses': [429],
        'status_5xx': true,
      },
      'max_attempts': 3,
    },
    'facts': {
      'protocol': 'anthropic',
      'stream': true,
      'raw_bytes': 18234,
      'estimated_input_tokens': 4100,
      'declared_output_tokens': 8192,
      'session_key_found': true,
      'session_key_hash': '3f9a1c0b7e21',
    },
    'context': {
      'offset': 1287,
      'offset_used': true,
      'seed': 884211,
      'active_upstream_id': null,
    },
    'attempts': [
      {
        'seq': 1,
        'selection': {
          'matched_rule': null,
          'rule_index': null,
          'fallback': {'used': false, 'order': null, 'reason': null},
          'session_hit': false,
          'candidates': [
            {
              'rank': 1,
              'upstream_id': 'u1',
              'name': 'upstream-a',
              'position': 0,
              'weight': 3,
              'inflight': 2,
              'explain': {
                'weight_share': 0.6,
                'note': 'offset 1287 mod 5 = 2 → A',
              },
            },
          ],
          'excluded': [
            {
              'upstream_id': 'u3',
              'name': 'upstream-c',
              'reason': 'cooling',
              'cooling_until': '2026-12-19T10:21:00Z',
            },
          ],
        },
        'chosen': 'u1',
        'outcome': {
          'started_at': '2026-12-19T10:20:00Z',
          'ttfb_ms': 420,
          'duration_ms': 9100,
          'status': 529,
          'error_kind': 'upstream_status',
          'committed': false,
          'cooled': true,
          'retry': {'decision': 'retry', 'reason': 'status_5xx'},
        },
      },
    ],
    'terminal': {'reason': 'completed', 'status': 200, 'error_code': null},
    if (schema > 1) 'future_field': {'preserved': true},
  },
  'attempts': const [],
  'request_body': bodies ? {'messages': '[2 items]', 'model': 'sonnet'} : null,
  'response_body': bodies ? '{"content":"redacted summary"}' : null,
};

http.Response _json(Object body, [int status = 200]) => http.Response(
  jsonEncode(body),
  status,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

ApiClient _client(
  Future<http.Response> Function(http.Request request) onLogs, {
  List<http.Request>? requests,
}) {
  return fakeClient((request) async {
    requests?.add(request);
    switch (request.url.path) {
      case '/admin/downstreams':
        return _json({
          'downstreams': [downstreamJson()],
        });
      case '/admin/policies':
        return _json({
          'policies': [policyJson()],
        });
      case '/admin/upstreams':
        return _json({
          'upstreams': [upstreamJson(id: 'u1')],
        });
      default:
        return onLogs(request);
    }
  });
}

void main() {
  testWidgets('请求日志展示全部列并使用 keyset 游标加载更多', (tester) async {
    final requests = <http.Request>[];
    final client = _client((request) async {
      if (request.url.queryParameters['cursor'] == 'next-page') {
        return _json({
          'items': [_summary(id: 'req-2', downstream: 'second-model')],
          'next_cursor': null,
        });
      }
      return _json({
        'items': [_summary()],
        'next_cursor': 'next-page',
      });
    }, requests: requests);

    await pumpPage(tester, RequestLogsBrowser(client: client));

    for (final label in [
      '时间',
      '来源',
      '下游',
      '分组',
      '最终上游',
      '尝试',
      '状态',
      '首字节',
      '总耗时',
      '输入 / 输出 tokens',
    ]) {
      expect(find.text(label), findsWidgets);
    }
    expect(find.text('sonnet'), findsOneWidget);
    expect(find.text('1200 / 340'), findsOneWidget);
    expect(find.text('120 ms'), findsOneWidget);
    expect(find.text('860 ms'), findsOneWidget);

    await tester.tap(find.byKey(const Key('load-more-request-logs')));
    await tester.pumpAndSettle();

    expect(find.text('second-model'), findsOneWidget);
    final logRequests = requests
        .where((request) => request.url.path == '/admin/logs/requests')
        .toList();
    expect(logRequests, hasLength(2));
    expect(logRequests[0].url.queryParameters['limit'], '50');
    expect(logRequests[1].url.queryParameters['cursor'], 'next-page');
    expect(logRequests[1].url.queryParameters['limit'], '50');
    expect(find.byKey(const Key('load-more-request-logs')), findsNothing);
  });

  testWidgets('跨页筛选完整传递且 request_id 精确查找保留组合条件', (tester) async {
    final requests = <http.Request>[];
    final seed = ValueNotifier<LogFilter?>(
      const LogFilter(
        range: '30d',
        source: 'chat',
        downstreamId: 'd1',
        policyId: 'p1',
        upstreamId: 'u1',
        statusClass: 'success',
        retried: true,
      ),
    );
    addTearDown(seed.dispose);
    final client = _client(
      (_) async => _json({'items': const [], 'next_cursor': null}),
      requests: requests,
    );
    await pumpPage(
      tester,
      RequestLogsBrowser(
        client: client,
        initialFilter: seed.value!,
        onFilterChanged: (next) => seed.value = next,
      ),
    );

    Iterable<http.Request> logRequests() =>
        requests.where((request) => request.url.path == '/admin/logs/requests');
    expect(logRequests().single.url.queryParameters, {
      'range': '30d',
      'source': 'chat',
      'downstream_id': 'd1',
      'policy_id': 'p1',
      'upstream_id': 'u1',
      'status_class': 'success',
      'retried': 'true',
      'limit': '50',
    });

    await tester.enterText(
      find.byKey(const Key('request-id-search')),
      '  req-exact-123  ',
    );
    await tester.tap(find.byKey(const Key('request-id-search-submit')));
    await tester.pumpAndSettle();

    final lookup = logRequests().last.url.queryParameters;
    expect(lookup['request_id'], 'req-exact-123');
    expect(lookup['source'], 'chat');
    expect(lookup['downstream_id'], 'd1');
    expect(lookup['policy_id'], 'p1');
    expect(lookup['upstream_id'], 'u1');
    expect(lookup['retried'], 'true');
    expect(seed.value?.requestId, 'req-exact-123');
    expect(seed.value?.source, 'chat');
    expect(seed.value?.downstreamId, 'd1');
    expect(seed.value?.policyId, 'p1');
    expect(seed.value?.upstreamId, 'u1');
  });

  testWidgets('加载失败显示错误面板，重试后展示区间空状态', (tester) async {
    var fail = true;
    final client = _client((_) async {
      if (fail) {
        return _json({
          'error': {'code': 'internal', 'message': 'database unavailable'},
        }, 500);
      }
      return _json({'items': const [], 'next_cursor': null});
    });
    await pumpPage(tester, RequestLogsBrowser(client: client));

    expect(find.text('请求失败'), findsOneWidget);
    expect(find.textContaining('database unavailable'), findsOneWidget);
    fail = false;
    await tester.tap(find.widgetWithText(FilledButton, '重试'));
    await tester.pumpAndSettle();

    expect(find.text('该区间暂无请求'), findsOneWidget);
    expect(find.text('请求失败'), findsNothing);
  });

  testWidgets('详情时间线包含候选解释排除原因重试与结果并复制完整 JSON', (tester) async {
    String? clipboard;
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(SystemChannels.platform, (call) async {
      if (call.method == 'Clipboard.setData') {
        clipboard =
            (call.arguments as Map<Object?, Object?>)['text'] as String?;
      }
      if (call.method == 'Clipboard.getData') {
        return <String, dynamic>{'text': clipboard};
      }
      return null;
    });
    addTearDown(
      () => messenger.setMockMethodCallHandler(SystemChannels.platform, null),
    );

    final client = _client((request) async {
      if (request.url.path.endsWith('/req-1')) return _json(_detail());
      return _json({
        'items': [_summary()],
        'next_cursor': null,
      });
    });
    await pumpPage(tester, RequestLogsBrowser(client: client));
    await tester.tap(find.text('sonnet'));
    await tester.pumpAndSettle();

    expect(find.text('路由起点'), findsOneWidget);
    expect(find.text('请求事实'), findsOneWidget);
    expect(find.text('尝试 1'), findsOneWidget);
    expect(find.text('候选与判定依据'), findsOneWidget);
    expect(find.textContaining('offset 1287'), findsOneWidget);
    expect(find.text('排除列表'), findsOneWidget);
    expect(find.text('冷却中'), findsOneWidget);
    expect(find.text('尝试结果与重试判定'), findsOneWidget);
    expect(find.textContaining('切换上游 · HTTP 5xx 切换'), findsOneWidget);
    await tester.drag(
      find.byKey(const Key('request-trace-timeline')),
      const Offset(0, -600),
    );
    await tester.pumpAndSettle();
    expect(find.text('最终结果'), findsOneWidget);

    await tester.tap(find.byKey(const Key('copy-request-json')));
    await tester.pumpAndSettle();
    expect(clipboard, contains('"id": "req-1"'));
    expect(clipboard, contains('"weight_share": 0.6'));

    await tester.tap(find.text('内容摘要'));
    await tester.pumpAndSettle();
    expect(find.text('请求内容摘要'), findsOneWidget);
    expect(find.text('响应内容摘要'), findsOneWidget);
    expect(find.textContaining('"model": "sonnet"'), findsOneWidget);
  });

  testWidgets('窄抽屉中的多段轨迹不产生布局溢出', (tester) async {
    final json = _detail(bodies: false);
    final trace = json['trace'] as Map<String, dynamic>;
    final attempts = trace['attempts'] as List<dynamic>;
    final second =
        (jsonDecode(jsonEncode(attempts.single)) as Map<dynamic, dynamic>)
            .cast<String, Object>();
    second['seq'] = 2;
    second['chosen'] = 'u2';
    attempts.add(second);
    expect(RequestLogDetail.fromJson(json).attempts, 2);

    await pumpPage(
      tester,
      Align(
        alignment: Alignment.topLeft,
        child: SizedBox(
          width: 570,
          height: 700,
          child: RequestTraceTimeline(detail: RequestLogDetail.fromJson(json)),
        ),
      ),
    );
    expect(tester.takeException(), isNull);

    await tester.dragUntilVisible(
      find.text('最终结果'),
      find.byKey(const Key('request-trace-timeline')),
      const Offset(0, -200),
    );
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    expect(find.text('尝试 2'), findsOneWidget);
    expect(find.text('最终结果'), findsOneWidget);
  });

  testWidgets('高版本轨迹降级为原始 JSON 并明确提示版本不匹配', (tester) async {
    final client = _client((request) async {
      if (request.url.path.endsWith('/req-1')) {
        return _json(_detail(schema: 99, bodies: false));
      }
      return _json({
        'items': [_summary()],
        'next_cursor': null,
      });
    });
    await pumpPage(tester, RequestLogsBrowser(client: client));
    await tester.tap(find.text('sonnet'));
    await tester.pumpAndSettle();

    expect(find.textContaining('schema 99'), findsOneWidget);
    expect(find.textContaining('版本不匹配'), findsOneWidget);
    expect(find.byKey(const Key('unsupported-trace-json')), findsOneWidget);
    expect(find.textContaining('future_field'), findsOneWidget);
    expect(find.byKey(const Key('request-trace-timeline')), findsNothing);
  });

  testWidgets('清空请求日志必须确认，确认后 DELETE 并刷新为空', (tester) async {
    final requests = <http.Request>[];
    var cleared = false;
    final client = _client((request) async {
      if (request.method == 'DELETE') {
        cleared = true;
        return http.Response('', 204);
      }
      return _json({
        'items': cleared ? const [] : [_summary()],
        'next_cursor': null,
      });
    }, requests: requests);
    await pumpPage(tester, RequestLogsBrowser(client: client));

    await tester.tap(find.byKey(const Key('clear-request-logs')));
    await tester.pumpAndSettle();
    expect(find.text('清空全部请求日志？'), findsOneWidget);
    expect(requests.where((request) => request.method == 'DELETE'), isEmpty);

    await tester.tap(find.text('确认清空'));
    await tester.pumpAndSettle();
    expect(
      requests.singleWhere((request) => request.method == 'DELETE').url.path,
      '/admin/logs/requests',
    );
    expect(find.text('该区间暂无请求'), findsOneWidget);
  });
}
```

#### 11.4.2 `frontend/test/logs_navigation_test.dart`（新文件，验证决策 5 外部跳转）

- 变更性质：**新文件（新增）**。用途：在 `AdminShell` 真实外壳（7 个页签 `IndexedStack`）下验证 10.2 节 `main.dart` 改造后的三类外部跳转契约，防止只测单页而漏掉接线错误。
- 3 个 `testWidgets` 用例（全程固定帧推进、mock `flutter_timezone`）：
  1. **对话页「查看日志」带 `requestId`（含首尾空白）**：调用 `ChatPage.onOpenLog(LogFilter(requestId: '  req-1  '))`，断言打开右贴 `RequestLogDetailDrawer`（`drawer.requestId == 'req-1'` 已 trim、显示「路由起点」）、`IndexedStack.index` 不变、仍在对话页（`ChatPage.active == true`、`LogsPage.active == false`）、未弹出 `RequestLogsBrowser`；调 `drawer.onClose!()` 后抽屉关闭且不离开对话页。
  2. **用量页「查看日志」`requestId` 为纯空白**：调用 `UsagePage.onOpenLogs(LogFilter(requestId: '   ', policyId: 'p1'))`，断言打开大模态框（标题 `'请求日志'`、副文案 `'不切换当前页面，关闭后回到原视图'`、关闭键 `Key('request-logs-dialog-close')`），框内是 `RequestLogsBrowser`（`initialFilter.policyId == 'p1'`、`active == true`），发出的 `GET /admin/logs/requests` query 带 `policy_id=p1` 与 `limit=50` 且**不含** `request_id`；`UsagePage` 的 `State` 引用 `identical` 未变（不重建页面状态），点关闭按钮后弹窗消失且仍留在用量页。
  3. **弹窗内 PG 浏览器首载 401 点「打开设置」**：令 `GET /admin/logs/requests` 返回 401，从用量页打开弹窗后显示 `ErrorPanel`（`'请求失败'` 与 `OutlinedButton` 文案 `'打开设置'`），点击后断言**弹窗先关闭**（`RequestLogsBrowser` 消失）且 `IndexedStack.index` 切到设置页（`Key('settings-section-connection')` 出现），验证 10.2 节 `_openLogs` 里 `onOpenSettings` 闭包「先 `Navigator.pop` 关弹窗再 `_openSettings`」的实现顺序正确。

完整定稿代码（新建 `frontend/test/logs_navigation_test.dart`）：
```dart
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:msr_admin/api_client.dart';
import 'package:msr_admin/main.dart';
import 'package:msr_admin/models.dart';
import 'package:msr_admin/pages/chat_page.dart';
import 'package:msr_admin/pages/logs_page.dart';
import 'package:msr_admin/pages/request_log_detail.dart';
import 'package:msr_admin/pages/request_logs_browser.dart';
import 'package:msr_admin/pages/usage_page.dart';
import 'package:msr_admin/settings_store.dart';
import 'package:msr_admin/theme.dart';

import 'test_support.dart';

class _FakeStore extends SettingsStore {
  @override
  Future<Settings> load() async => const Settings(
    baseUrl: 'http://relay.test',
    adminKey: 'secret-key-123456',
  );

  @override
  Future<void> save(Settings settings) async {}
}

Map<String, dynamic> _summary({String id = 'req-1'}) => {
  'id': id,
  'created_at': '2026-12-19T10:20:00Z',
  'source': 'gateway',
  'protocol': 'anthropic',
  'downstream_id': 'd1',
  'downstream_name': 'sonnet',
  'policy_id': 'p1',
  'policy_name': 'primary',
  'mode': 'weighted_round_robin',
  'upstream_id': 'u1',
  'upstream_name': 'upstream-a',
  'attempts': 1,
  'status': 200,
  'status_class': 'success',
  'stream': true,
  'ttfb_ms': 120,
  'duration_ms': 860,
  'input_tokens': 120,
  'output_tokens': 34,
};

Map<String, dynamic> _detail(String id) => {
  ..._summary(id: id),
  'trace': {
    'schema': 1,
    'truncated': false,
    'route': {
      'downstream': {'id': 'd1', 'name': 'sonnet'},
      'policy': {'id': 'p1', 'name': 'primary', 'mode': 'weighted_round_robin'},
      'retry': {
        'transport': true,
        'statuses': [429],
        'status_5xx': true,
      },
      'max_attempts': 3,
    },
    'facts': {
      'protocol': 'anthropic',
      'stream': true,
      'raw_bytes': 100,
      'estimated_input_tokens': 20,
      'declared_output_tokens': 100,
      'session_key_found': false,
    },
    'context': {
      'offset': 0,
      'offset_used': false,
      'seed': 1,
      'active_upstream_id': null,
    },
    'attempts': const [],
    'terminal': {'reason': 'completed', 'status': 200, 'error_code': null},
  },
  'attempts': const [],
  'request_body': null,
  'response_body': null,
};

http.Response _json(Object body, [int status = 200]) => http.Response(
  jsonEncode(body),
  status,
  headers: const {'content-type': 'application/json; charset=utf-8'},
);

ApiClient _shellClient({
  required List<http.Request> requests,
  bool denyRequestList = false,
}) {
  return fakeClient((request) async {
    requests.add(request);
    final path = request.url.path;
    if (path.startsWith('/admin/logs/requests/')) {
      final id = path.substring('/admin/logs/requests/'.length);
      return _json(_detail(id));
    }
    switch (path) {
      case '/admin/upstreams':
        return _json({'upstreams': []});
      case '/admin/policies':
        return _json({'policies': []});
      case '/admin/downstreams':
        return _json({'downstreams': []});
      case '/admin/runtime':
        return _json({'runtime': []});
      case '/admin/settings':
        return _json({
          'settings': {
            'gateway_key': 'gateway-secret',
            'cooldown_threshold': 3,
            'cooldown_duration_seconds': 60,
            'response_header_timeout_seconds': 60,
            'log_retention_days': 7,
            'capture_bodies': false,
          },
          'env': [],
          'derived': {},
        });
      case '/admin/chat/sessions':
        return _json({'sessions': []});
      case '/admin/logs/requests':
        if (denyRequestList) {
          return _json({
            'error': {'code': 'unauthorized', 'message': 'invalid admin key'},
          }, 401);
        }
        return _json({
          'items': [_summary(id: 'req-usage-1')],
          'next_cursor': null,
        });
      case '/admin/logs/service':
        return _json({'entries': [], 'next': 0, 'reset': false});
      case '/admin/usage/summary':
        return _json({'requests': 0, 'total_tokens': 0});
      case '/admin/usage/trend':
        return _json({'points': []});
      case '/admin/usage/breakdown':
        return _json({'rows': []});
      case '/admin/usage/policy-comparison':
        return _json({'rows': []});
      default:
        return _json({'bindings': []});
    }
  });
}

Future<void> pumpShellFrames(WidgetTester tester, [int count = 6]) async {
  for (var i = 0; i < count; i++) {
    await tester.pump(const Duration(milliseconds: 100));
  }
}

Finder shellStackFinder(WidgetTester tester) => find
    .ancestor(
      of: find.byType(ChatPage, skipOffstage: false),
      matching: find.byType(IndexedStack),
    )
    .first;

int? shellStackIndex(WidgetTester tester) =>
    tester.widget<IndexedStack>(shellStackFinder(tester)).index;

Future<void> pumpAdminShell(WidgetTester tester, ApiClient client) async {
  tester.view.physicalSize = const Size(1500, 1000);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildAppTheme(),
      home: AdminShell(store: _FakeStore(), clientFactory: (_) => client),
    ),
  );
  await tester.pump();
  await pumpShellFrames(tester, 6);
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const timezoneChannel = MethodChannel('flutter_timezone');
  setUp(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(
          timezoneChannel,
          (call) async => 'Asia/Shanghai',
        );
  });
  tearDown(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(timezoneChannel, null);
  });

  testWidgets('对话页 onOpenLog 带 requestId（含首尾空白）右贴弹详情抽屉且不离开对话页', (tester) async {
    final requests = <http.Request>[];
    final client = _shellClient(requests: requests);
    await pumpAdminShell(tester, client);
    try {
      await tester.tap(find.text('对话').first);
      await pumpShellFrames(tester, 6);

      final chatFinder = find.byType(ChatPage, skipOffstage: false);
      expect(chatFinder, findsOneWidget);
      expect(tester.widget<ChatPage>(chatFinder).active, isTrue);
      final indexBefore = shellStackIndex(tester);

      tester.widget<ChatPage>(chatFinder).onOpenLog!(
        const LogFilter(requestId: '  req-1  '),
      );
      await pumpShellFrames(tester, 8);

      expect(find.byType(RequestLogDetailDrawer), findsOneWidget);
      final drawer = tester.widget<RequestLogDetailDrawer>(
        find.byType(RequestLogDetailDrawer),
      );
      expect(drawer.requestId, 'req-1');
      expect(find.text('路由起点'), findsOneWidget);
      expect(shellStackIndex(tester), indexBefore);
      expect(tester.widget<ChatPage>(chatFinder).active, isTrue);
      expect(
        tester
            .widget<LogsPage>(find.byType(LogsPage, skipOffstage: false))
            .active,
        isFalse,
      );
      expect(find.byType(RequestLogsBrowser), findsNothing);

      drawer.onClose!();
      await pumpShellFrames(tester, 8);
      expect(find.byType(RequestLogDetailDrawer), findsNothing);
      expect(shellStackIndex(tester), indexBefore);
      expect(tester.widget<ChatPage>(chatFinder).active, isTrue);
      expect(tester.takeException(), isNull);
    } finally {
      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pump();
    }
  });

  testWidgets('用量页 onOpenLogs（requestId 空）弹大模态框内嵌 RequestLogsBrowser 且不离开用量页', (
    tester,
  ) async {
    final requests = <http.Request>[];
    final client = _shellClient(requests: requests);
    await pumpAdminShell(tester, client);
    try {
      await tester.tap(find.text('用量').first);
      await pumpShellFrames(tester, 8);

      final usageFinder = find.byType(UsagePage, skipOffstage: false);
      expect(usageFinder, findsOneWidget);
      expect(tester.widget<UsagePage>(usageFinder).active, isTrue);
      final indexBefore = shellStackIndex(tester);
      final usageStateBefore = tester.state(usageFinder);

      tester
          .widget<UsagePage>(usageFinder)
          .onOpenLogs(const LogFilter(requestId: '   ', policyId: 'p1'));
      await pumpShellFrames(tester, 8);

      expect(find.byType(RequestLogsBrowser), findsOneWidget);
      expect(find.text('请求日志'), findsOneWidget);
      expect(find.text('不切换当前页面，关闭后回到原视图'), findsOneWidget);
      expect(
        find.byKey(const Key('request-logs-dialog-close')),
        findsOneWidget,
      );
      expect(find.byType(RequestLogDetailDrawer), findsNothing);

      final browser = tester.widget<RequestLogsBrowser>(
        find.byType(RequestLogsBrowser),
      );
      expect(browser.initialFilter.policyId, 'p1');
      expect(browser.active, isTrue);

      final pgGets = requests
          .where(
            (r) => r.url.path == '/admin/logs/requests' && r.method == 'GET',
          )
          .toList();
      expect(pgGets, isNotEmpty);
      expect(pgGets.first.url.queryParameters['policy_id'], 'p1');
      expect(pgGets.first.url.queryParameters['limit'], '50');
      expect(
        pgGets.first.url.queryParameters.containsKey('request_id'),
        isFalse,
      );

      expect(shellStackIndex(tester), indexBefore);
      expect(identical(tester.state(usageFinder), usageStateBefore), isTrue);
      expect(tester.widget<UsagePage>(usageFinder).active, isTrue);

      await tester.tap(find.byKey(const Key('request-logs-dialog-close')));
      await pumpShellFrames(tester, 8);
      expect(find.byType(RequestLogsBrowser), findsNothing);
      expect(shellStackIndex(tester), indexBefore);
      expect(identical(tester.state(usageFinder), usageStateBefore), isTrue);
      expect(tester.takeException(), isNull);
    } finally {
      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pump();
    }
  });

  testWidgets('模态框内 PG 浏览器首载 401 点「打开设置」先关弹窗再切到设置页', (tester) async {
    final requests = <http.Request>[];
    final client = _shellClient(requests: requests, denyRequestList: true);
    await pumpAdminShell(tester, client);
    try {
      await tester.tap(find.text('用量').first);
      await pumpShellFrames(tester, 8);

      final indexBefore = shellStackIndex(tester);
      tester
          .widget<UsagePage>(find.byType(UsagePage, skipOffstage: false))
          .onOpenLogs(const LogFilter(downstreamId: 'd1'));
      await pumpShellFrames(tester, 8);

      expect(find.byType(RequestLogsBrowser), findsOneWidget);
      expect(find.text('请求失败'), findsOneWidget);
      final openSettingsBtn = find.widgetWithText(OutlinedButton, '打开设置');
      expect(openSettingsBtn, findsOneWidget);

      await tester.tap(openSettingsBtn);
      await pumpShellFrames(tester, 10);

      expect(find.byType(RequestLogsBrowser), findsNothing);
      expect(shellStackIndex(tester), isNot(indexBefore));
      expect(
        find.byKey(const Key('settings-section-connection')),
        findsWidgets,
      );
      expect(tester.takeException(), isNull);
    } finally {
      await tester.pumpWidget(const SizedBox.shrink());
      await tester.pump();
    }
  });
}
```

#### 11.4.3 `frontend/test/service_log_tab_test.dart`（整文件删除）与旧用例去向对照

- 变更性质：**整文件删除**（连同被测生产文件 `frontend/lib/pages/service_log_tab.dart` 一起删除，见 10.5 节 A 表）。原因：该文件 5 个用例均 import 并直接实例化/访问 `ServiceLogTab`（含 `tester.state<ServiceLogTabState>` 强类型访问私有状态逻辑），被测类删除后不可能编译通过；其中仍有效的通用行为已由重写后的单流 `LogsPage` 测试承接。
- 旧 5 个用例逐条去向（旧标题均在原 `service_log_tab_test.dart` 源码中逐字核实存在）：

| 原 `service_log_tab_test.dart` 用例标题 | 承接结论 | 新位置与差异说明 |
| --- | --- | --- |
| 1.5 秒增量合并按 seq 去重，reset 时丢弃旧缓冲 | 完整保留并由单流页覆盖 | 11.3 用例 12（`1.5s 增量轮询、seq 合并去重升序与 reset=true 整体替换`） |
| 仅激活时轮询，激活沿立即拉取，失活后计时器停止 | 激活沿行为**刻意变更**（对齐 Upstream：激活沿不立即拉取，只恢复周期 Timer） | 11.3 用例 17（`active=false 首载一次不建周期 Timer；激活沿不立即重拉只补选项并恢复轮询`） |
| 跟随停在底部，关闭后不追滚动，重新开启立即回到底部 | 完整保留并扩充为五场景矩阵 | 11.3 用例 18（`跟随五场景矩阵：初始跟随/上滚暂停/回底恢复/手动关不恢复/再开跳底`） |
| 客户端严格保留最后 2000 条 | 完整保留（合并与替换两路都测） | 11.3 用例 13（`合并与替换均按 seq 去重并裁剪保留尾部 2000 条`） |
| 级别与来源筛选重置游标，清空后重置本地状态 | 筛选行为**刻意变更**（4.5 纯客户端过滤不重置游标不发请求）；清空归 0 游标保留 | 11.3 用例 11（切换下拉不发请求不改 `since`）与用例 20（清空成功 `_since` 归 0） |

注意上表第 2、5 两行的**刻意行为变更**均已在第五、四章明确定案并对齐 Upstream：旧 `ServiceLogTab` 是「激活沿立即拉取、切筛选重置游标重拉」，新 `LogsPage` 与 Upstream 一致改为「激活沿仅恢复 1.5s 周期 Timer 并补下拉基底选项（不立即重拉）、切筛选纯客户端过滤不重置游标不发请求」。测试按新契约写，不保留旧行为兼容分支。

---

### 11.5 存量测试精确小改（2 个文件）与零改动清单

#### 11.5.1 `frontend/test/policy_cost_and_client_error_test.dart`（仅改 2 行）

该文件只有 1 处 `LogsPage(` 构造（原第 **449** 行）和 1 处 `logs_page.dart` import（原第 **7** 行），测的是用量页/成本页的请求日志展示。下面是由 Python `difflib.unified_diff` 直接对原仓文件与沙盒定稿文件生成的零上下文（`n=0`）真实 diff（行号精确，可用 `git apply` 直接应用）：

```diff
--- a/frontend/test/policy_cost_and_client_error_test.dart
+++ b/frontend/test/policy_cost_and_client_error_test.dart
@@ -7 +7 @@
-import 'package:msr_admin/pages/logs_page.dart';
+import 'package:msr_admin/pages/request_logs_browser.dart';
@@ -449 +449 @@
-      await pumpPage(tester, LogsPage(client: client));
+      await pumpPage(tester, RequestLogsBrowser(client: client));
```


精确替换规则（不依赖上下文行号）：
1. 把整行 `import 'package:msr_admin/pages/logs_page.dart';` 替换为 `import 'package:msr_admin/pages/request_logs_browser.dart';`（它在 `models.dart` 之后、`usage_page.dart` 之前，替换后字母序依然严格递增）。
2. 把整行 `      await pumpPage(tester, LogsPage(client: client));` 替换为 `      await pumpPage(tester, RequestLogsBrowser(client: client));`（全文件仅 1 处 `LogsPage(client: client)`）。

#### 11.5.2 `frontend/test/policy_hardening_ui_test.dart`（改 1 行 import、增 1 行 import、改 1 行构造）

该文件只有 1 处 `LogsPage(` 构造（原第 **784** 行），且它还 import 了 `request_log_detail.dart` 与 `policies_page.dart`，因此不能直接把 `logs_page.dart` 原地改名（`logs_page` 字母序在 `policies_page` 前，而 `request_logs_browser` 在 `request_log_detail` 后）。下面是 `difflib.unified_diff`（`n=0`）生成的精确真实 diff：

```diff
--- a/frontend/test/policy_hardening_ui_test.dart
+++ b/frontend/test/policy_hardening_ui_test.dart
@@ -8 +7,0 @@
-import 'package:msr_admin/pages/logs_page.dart';
@@ -11,0 +11 @@
+import 'package:msr_admin/pages/request_logs_browser.dart';
@@ -784 +784 @@
-    await pumpPage(tester, LogsPage(client: client));
+    await pumpPage(tester, RequestLogsBrowser(client: client));
```


精确替换规则：
1. 删除整行 `import 'package:msr_admin/pages/logs_page.dart';`。
2. 在 `import 'package:msr_admin/pages/request_log_detail.dart';` 之后紧接插入一行 `import 'package:msr_admin/pages/request_logs_browser.dart';`（位于 `settings_page.dart` 之前）。
3. 把 `    await pumpPage(tester, LogsPage(client: client));` 替换为 `    await pumpPage(tester, RequestLogsBrowser(client: client));`（全文件仅 1 处 `LogsPage(client: client)`）。

#### 11.5.3 `test/policy_tuning_test.dart` 及其余 33 个零改动测试文件清单

`frontend/test/policy_tuning_test.dart` **零改动**（它涉及策略调优 UI 与后端策略联动，不依赖 `LogsPage` 的 seed 参数，且在沙盒全量测试中通过）。

下表列出其余重点关注的零改动文件（全部已核实存在并在沙盒全量 `flutter test` 325 通过中跑过）：

| 零改动测试文件（均位于 `frontend/test/`） | 零改动也能通过的原因 |
| --- | --- |
| `admin_shell_test.dart` | `AdminShell` 以 `active: false` 挂载 `LogsPage`，`main.dart` 只删除了 `seed` 实参；`LogsPage` 首载 3 个 GET 内部自带 `try/catch`，mock fallback 不抛未捕获异常 |
| `policy_tuning_test.dart` | 不引用 `logs_page.dart`，路由 mock 与 `AdminShell` 下 `LogsPage(active: false)` 首载兼容 |
| `chat_page_test.dart` | 直接测 `ChatPage`，`onOpenLog` 回调签名未变 |
| `usage_page_test.dart` | 直接测 `UsagePage`，`onOpenLogs` 回调签名仍为 `ValueChanged<LogFilter>` |
| `system_console_api_client_test.dart` | `ApiClient.listServiceLogs` 保留可选 `level`/`source` 形参（见 10.5 B 表），模型 JSON 契约未改 |
| `system_console_models_test.dart` | `ServiceLogEntry`/`ServiceLogBatch`/`LogFilter` 模型字段与解析未改 |
| `log_filter_bar_test.dart` | `LogFilterBar`/`LogFilterField` 文件保留给 `RequestLogsBrowser` 使用（见 10.5 B 表） |
| `auto_refresh_test.dart` | `AutoRefresh` 组件文件保留，`RequestLogsBrowser` 继续使用 |
| `styled_dropdown_test.dart` | `StyledDropdown` 组件本身未改，仅使用方调整 |
| `feedback_test.dart` | `ErrorPanel`/`showError`/`ConfirmDialog` 相关反馈组件未改 |

全部 **33** 个经 SHA-256 对比确认与基点 `bdc6c9b` 逐字节相同的 `frontend/test/*_test.dart` 零改动文件名单如下（完整穷尽，非抽样）：

```text
adaptive_performance_margin_test.dart
admin_shell_test.dart
affinity_prefix_pin_test.dart
api_client_test.dart
auto_refresh_test.dart
chat_page_test.dart
component_alignment_test.dart
cooldown_ladder_ui_test.dart
downstreams_page_test.dart
dry_run_panel_test.dart
feedback_test.dart
image_source_test.dart
log_filter_bar_test.dart
logo_picker_test.dart
models_test.dart
policies_page_test.dart
policy_replay_test.dart
policy_rule_editor_test.dart
policy_rule_trace_test.dart
policy_templates_test.dart
policy_tools_api_test.dart
policy_tuning_test.dart
reason_chip_test.dart
redaction_test.dart
retry_policy_test.dart
settings_page_test.dart
styled_dropdown_test.dart
system_console_api_client_test.dart
system_console_models_test.dart
trend_chart_test.dart
upstream_health_tab_test.dart
upstreams_page_test.dart
usage_page_test.dart
```

---

## 十二、权威定稿文件对照与验收检查清单

### 12.1 权威定稿源码文件清单（沙盒已验证版本为代码准绳）

实现阶段应将下列文件从已验证沙盒逐字落入真实仓库 `W:\github.com\aceaura\model-surge-relay`（只拷贝本表列出的 `.go`/`.dart` 文件并执行本表列出的删除；不得拷贝沙盒的 `.dart_tool`、`build`、`pubspec.lock` 或其他未列文件）。`backend/go.mod`、`backend/go.sum`、`frontend/pubspec.yaml`、`frontend/pubspec.lock`、`frontend/analysis_options.yaml` 在沙盒与真实仓库基点间已核对字节一致，无需改动。

后端沙盒根：`W:\QoderCN\verify_backend_full`（其下直接是各 Go 包目录，对应仓库 `backend/` 目录）：

| 动作 | 相对 `backend/` 路径 |
| --- | --- |
| 新增（生产代码） | `svclog/level.go` |
| 新增（生产代码） | `svclog/quote.go` |
| 新增（生产代码） | `proxy/debuglog.go` |
| 新增（生产代码） | `gateway/debuglog.go` |
| 修改（生产代码） | `chat/service.go` |
| 修改（生产代码） | `cmd/server/main.go` |
| 修改（生产代码） | `gateway/gateway.go` |
| 修改（生产代码） | `httpapi/logger.go` |
| 修改（生产代码） | `httpapi/request_log.go` |
| 修改（生产代码） | `proxy/proxy.go` |
| 修改（生产代码） | `ratelimit/limiter.go` |
| 修改（生产代码） | `reqlog/janitor.go` |
| 修改（生产代码） | `reqlog/writer.go` |
| 修改（生产代码） | `settings/service.go` |
| 修改（生产代码） | `store/store.go` |
| 修改（生产代码） | `svclog/ring.go` |
| 修改（生产代码） | `svclog/tee.go` |
| 修改测试 | `svclog/tee_test.go` |
| 新增测试 | `chat/service_log_test.go` |
| 新增测试 | `gateway/debug_events_test.go` |
| 新增测试 | `httpapi/logger_test.go` |
| 新增测试 | `proxy/debuglog_test.go` |
| 新增测试 | `ratelimit/limiter_log_test.go` |
| 新增测试 | `reqlog/component_log_test.go` |
| 新增测试 | `settings/service_log_test.go` |
| 新增测试 | `store/circuit_log_test.go` |
| 新增测试 | `svclog/quote_test.go` |

前端沙盒根：`W:\QoderCN\verify_frontend_full`（其下直接是 `lib/`、`test/`，对应仓库 `frontend/` 目录）：

| 动作 | 相对 `frontend/` 路径 |
| --- | --- |
| 新增 | `lib/pages/request_logs_browser.dart` |
| 新增 | `test/logs_navigation_test.dart` |
| 新增 | `test/request_logs_browser_test.dart` |
| 修改 | `lib/main.dart` |
| 修改 | `lib/pages/logs_page.dart` |
| 修改 | `test/logs_page_test.dart` |
| 修改 | `test/policy_cost_and_client_error_test.dart` |
| 修改 | `test/policy_hardening_ui_test.dart` |
| 删除（连同专属旧测试清理） | `lib/pages/service_log_tab.dart` |
| 删除（连同专属旧测试清理） | `test/service_log_tab_test.dart` |

### 12.2 测试与静态门禁验收检查清单（真实仓库上执行）

以下检查必须在真实仓库 `W:\github.com\aceaura\model-surge-relay` 上执行，不能只看沙盒结果；命令直接取 exit code，不用管道掩盖失败。

- [ ] **G1 后端格式与编译**：`gofmt -l` 检查上述全部现存变更后端文件输出为空；`go build ./...` exit 0；`go vet ./...` exit 0。
- [ ] **G2 后端全量测试**：在隔离的测试 PG/Redis 实例（独立端口、测试库，跑完销毁本次新建测试容器，不动 `model-surge-relay-*` 正式容器与 `msr-hardening-*`）下运行 `go test` 全部包，exit 0 且 FAIL=0。注意沙盒阶段 `./gateway/` 曾出现需重跑 2 次才过的记录（`rerun_pkgs={'./gateway/': 2}`），必须定位原因：若与本次新增 `debug_events_test.go` 或重试/计时测试并发/计时竞态有关，必须修稳而非靠重跑掩盖；若确为基点既有偶发，给出基点同测复现证据。本机若无 gcc 导致 `-race` 不可用，说明即可，不强行跑 `-race`。
- [ ] **G3 前端格式与静态分析**：全部现存变更 Dart 文件 `dart format` 检查通过（0 changed）；`flutter analyze` exit 0 且 0 issue。
- [ ] **G4 前端全量测试**：`flutter test` 全量执行，exit 0，统计 PASS / SKIP / FAIL，FAIL=0，且新增 `logs_page_test.dart`（23 个单流用例）、`logs_navigation_test.dart`、`request_logs_browser_test.dart` 全部实际运行（非 SKIP）。

### 12.3 后端 API 与持久化不回归冒烟清单（隔离后端实例 + 隔离桩上游）

可参考研究阶段留在 `W:\QoderCN` 的排练脚本（`draft_run_smoke.py`、`draft_verify_pg_usage.py`、`draft_static_gates.py`、`setup_smoke_stack.py`、`msr_smoke_stub/stub.py`，使用前必须先阅读脚本确认其端口、容器名、路径与清理逻辑不冲突、不误伤正式容器，跑完清理自建容器与网络）或自行编写等价脚本执行：

- [ ] **S1 早期拒绝与模型名防泄露**：下游未认证/错密钥产生 `proxy` 来源告警行且 `model=-`；未知模型拒绝产生 `resolve` 拒绝行且按规格约定处理模型名。
- [ ] **S2 上游调用三件套与 SSE 正文展开**：正常流式请求（含多 SSE `data:` 块）与重试切换上游场景，ring 中出现 `resolve`（模型解析）、`policy`（策略/上游选择）、`proxy` 的 `→`（发往上游请求行 + `body=` 调试视图）、`↻ retry`（warn，发生重试/故障转移时）、`←`（响应行 + 状态码 + 字节数 + `body=` 响应/SSE 原文）；长文本字段按 `longTextKeys` 换 `(... omitted)` 占位、`tools` 压缩为工具名列表、超长字符串按 4000/2000 截断并带 `…(N chars total)`。
- [ ] **S3 脱敏红线**：配置上游真实形态密钥与下游网关密钥，发请求并在日志正文里植入 `api_key`/`authorization`/`x-api-key`/`token`/`password` 等键名与 `gateway_key` 参数，确认全部密钥值在 ring（API 返回 JSON）与 stdout/容器日志中均 0 出现；`← error` 的 `error=` 只出现固定错误分类码而非含 URL 的原始 `url.Error` 文本。
- [ ] **S4 HTTP 管理面与防自刷屏**：管理 API 调用产生 `http` 来源访问行（`METHOD path → status (耗时)`，warn/info 分级正确）；前端按 1.5s 连续轮询 `/admin/logs/service` 多轮（≥6s）后，ring 内不新增由该轮询自身产生的日志行，stdout 也不刷访问日志。
- [ ] **S5 通道 P/S 边界**：带大 body 的 `→`/`←`/`↻ retry`/`resolve`/`policy`（通道 P）只进内存 ring、不刷 stdout；普通 slog 生命周期/设置事件（通道 S）既进 ring 也进 stdout（`msg` 与非敏感标量按原样，敏感 attr 值两侧同步为 `"***"`），且不污染既有 stdout 测试。
- [ ] **S6 设置与 dry-run**：应用设置产生 `applied settings` 日志且敏感键掩码；非法设置校验失败有 warn 行；策略 dry-run 只产生 `http` 管理访问日志，不新增业务 `proxy`/`reqlog` 行。
- [ ] **S7 PG 请求日志、详情与用量不回归**：真实经网关发请求后，`/admin/request-logs`（以仓库实际路由为准）仍能查到该 `request_id` 记录且详情含 trace 与 attempts 行；用量接口全部 200 且计数增长；调用 `DELETE /admin/logs/service` 清空后内存 ring 清空，而 PG 请求日志行与用量统计保持不变。

### 12.4 真实 Windows 桌面 UI 冒烟与并排截图清单（测试验收阶段强制执行，widget 测试与 API 冒烟不可替代）

启动改造后的后端（优先隔离端口后端 + 隔离桌面配置目录；若必须复用本机共享 prefs 或正式 Relay 后端容器，先备份 prefs 并在结束后还原，容器重建须核对 image ID 已更新）与真实 Windows Flutter 桌面客户端（Debug 构建，直接启动刚构建的 exe 并核对 exe 路径与窗口标题，避开任务栏旧指向），进入「日志」页，并与 Upstream 日志页并排截图对照：

- [ ] **U1 单流无 Tab**：页面无「请求日志 / 服务日志」分段切换，无第二行筛选栏，无 10 列 `DataTable`，无 `加载更多` 分页条，无 `request_id 精确查找` 输入框。
- [ ] **U2 标题行逐项对等**：`日志` 标题右侧显示 `N 个`（N 等于当前过滤后条数，切筛选即时变化）；右侧依次是 4 个下拉（`全部来源` / `全部上游` / `全部模型` / `全部级别`）+ `跟随` 按钮 + `清空` 按钮，控件间距 8px、下拉 `fitContent` 宽度自适应；主色为 Relay 蓝紫 token，无 Upstream 绿色主色。**第三轮修订补充（以本条与 §14 为准）**：`PageHeader` 传 `expandedTrailing: true`、`trailingSpacing: 8`、`trailingRunSpacing: 8`（trailing 仅 6 个控件、不再夹 `SizedBox`，间距单一来源为 Wrap `spacing: 8`）；4 个下拉保留 `fitContent: true` 并加 `maxFitWidth: 124` 限宽触发器（展开菜单宽度不受限）；标题 `日志` 恒完整自然宽不省略（实测宽 `32.5px >= 32px`、`didExceedMaxLines == false`），`N 个` 恒完整显示；默认真实客户区几何（客户区 `(1062.9, 731.4)` 减侧栏 `236` = 内容宽 `826.9`）下单行预算实测 Wrap 可用宽 `689.01` ≥ 6 控件合计 `628.0` + 5 个间距 `40.0` = `668.0`（余量 `+21.01px`），6 控件同一行（中心线 `dy` 两两差 `<1.0`，实测全为 `42.0`）且相邻 `left - prev.right` 均为 `8.0`（±0.1）；长选项增长或窄窗口（如内容宽 `640`）下允许 `Wrap` 折行（同行间距仍精确 8px），不得出现 `RenderFlex OVERFLOWING`、控件不重叠、标题与 `N 个` 完整。
- [ ] **U3 四列与行格式对等**：表头 `时间` / `级别` / `来源` / `内容`，表头底色 `t.bg`、下方 1px 分隔线、`Card` 容器；列宽 64 / 52 / 68 / 剩余宽度、列间距 12；时间本地 `HH:mm:ss`（无毫秒无月日）；级别为内容自适应宽度的小胶囊（`info`/`warn`/`error` 小写 mono，非 52px 满宽色块）；来源 mono；正文 `SelectableText` 完整多行展示，多行 SSE `data:` 后续行左侧三列自然留空，与 Upstream 截图形态一致。
- [ ] **U4 四类信息同流可见**：同一画面（或连续截图）能看到下游/模型解析与策略选路信息、上游请求/响应（含 `model=`/`upstream=` 等键值与 `body=`）、多行 SSE 原文展开、HTTP 管理面与服务器事件。
- [ ] **U5 四下拉过滤实测**：真实鼠标/键盘操作分别切换来源、上游、模型、级别下拉（含交集组合），列表与标题 `N 个` 同步变化且不触发重新拉取重置列表；切回 `全部` 恢复。
- [ ] **U6 跟随与上翻暂停**：跟随开启自动贴底；上滚超过 40px 自动暂停跟随并变暂停图标，新日志不拽回底部；滚回底部 40px 内自动恢复跟随；手动点按钮关闭跟随后滚回底部也不自动开启（手动优先）。
- [ ] **U7 清空确认与取消**：点 `清空` 弹 `清空日志` 确认框；取消则列表不变；确认后 ring 与列表清空并显示「暂无日志条目，服务产生事件后会自动出现」；再发一笔网关请求，新日志正常追加且无旧条目复活，PG 请求日志仍在。
- [ ] **U8 外部跳转兼容实测**：对话页带 `requestId` 查看日志入口可打开对应请求详情抽屉/弹窗，关闭后回到触发跳转的原页面（对话页/用量页）；用量页或策略调优的时间范围跳转可打开请求日志浏览弹窗（`RequestLogsBrowser`）并支持筛选/加载更多/看详情。
- [ ] **并排截图交付**：交付 ①Relay 日志页全景（含多行 body 展开）与 Upstream 并排图、②下拉展开与过滤态图、③上翻暂停跟随态图、④清空确认弹窗图、⑤外部跳转详情/浏览弹窗图。截图用 VM 截图（`_flutter.screenshot`）或可靠 WGC 方式，避免 Release PrintWindow 伪影；验收结束清理全部临时进程/容器并恢复环境。
## 十三、评审后修复修订记录

> 本章与第 14 章为独立代码评审与真实桌面 UI 验收后多轮定向根因修复的契约增量。**§3–§12 中所有内嵌代码块与局部表格（涵盖 §5.7、§9.3、§10.6、§11 以及 §6.5、§9.4 规则示例等全部前文快照内容）均为初版快照，不再只列举个别小节；凡与第 13–14 章修订或当前仓库实际代码不一致之处，一律以第 13–14 章修订及当前仓库实际代码为准。**

### 13.1 契约变化对照表

| 领域 | 修复后最终契约 | 关键位置 |
| --- | --- | --- |
| `StyledDropdown` 重建安全 | `didUpdateWidget` 中 `options` 改用 `listEquals` 内容比较（同内容新 List 实例不刷新 overlay）；仅 `value` 变化或 `options` 内容真变化时，合并去重通过 `WidgetsBinding.instance.addPostFrameCallback` 在帧后 `_entry?.markNeedsBuild()`（字段 `_overlayRebuildScheduled` 去重，`mounted` 守卫），绝不在 build 阶段同步 `markNeedsBuild`；`enabled` 由 true 变 false 仍立即 `_close()`。 | `frontend/lib/ui/styled_dropdown.dart` |
| 日志页轮询与下拉 `'all'` | `_poll()` 增量返回中 `!batch.reset`、无新 `seq` 条目且 `_error == null` 时，仅更新 `_since = batch.next` 后直接 `return`（`finally` 仍复位 `_polling = false`），不触发 `setState`；有新日志、`reset` 或 `_error` 非空才 `setState`。`_choices` 提取 source/model/upstream 时排除空串与字面量 `'all'`，保证各下拉 `'all'` 仅一份。 | `frontend/lib/pages/logs_page.dart` |
| RetryStatus 零阻塞 drain | 命中 `RetryPolicy.RetryStatus` 时置 `retryBodySkipped = true` 并返回，分支内不另写显式 Close 也**绝不 Read/drain** 响应体，统一由上方注册的 `defer response.Body.Close()`（`proxy.go:239`）在 return 时**单次立即关闭**（RetryStatus 各返回路径均恰 Close 一次）；删除 `captureRetryBody`、`retryDrainTimeout`、`retryCaptureResult` 及其专属测试与 `debuglog.go` 多余 `context`/`io` import。慢 drip 上游响应体不再推迟下次尝试与 TTFT。 | `backend/proxy/proxy.go`、`backend/proxy/debuglog.go` |
| RetryStatus `←` 日志模板 | 固定输出 `← <status> <ct> model=<model> upstream=<up> native=<native> attempt=<n> duration_ms=<d> ttfb_ms=<ttfb> request_id=<rid> body=(not captured)`（RetryStatus 下 `ttfb` 实测为 `-`）；不再谎报 `(0 bytes) body=(empty)` 也不含被跳过的响应体内容；`level` 按 `status >= 400` 为 `warn`；`↻ retry` 行格式不变。 | `backend/proxy/debuglog.go` `pushAttemptExitLine` |
| 单次尝试耗时口径 | `startedAt := a.currentTime()` 在 `Execute` 首行记录；计时 `defer` 先于 `defer response.Body.Close()` 注册，故 LIFO 下 return 时先执行单次 `response.Body.Close()`，再进入计时 `defer` 计算一次 `dur := a.currentTime().Sub(startedAt)`，随后才执行 `pushAttemptExitLine` 内的退出响应体格式化/序列化。因此 `dur` **不含 RetryStatus drain 与退出响应体调试格式化/序列化耗时**，但**包含上行请求日志（`pushRequestLine` 内 `requestDebugBody`）格式化耗时与 defer `Close()` 耗时**；同一 `dur` 同时赋给 `result.Duration` 与 `←` 行 `duration_ms=`。`gateway.go` 以 `attemptDuration := result.Duration`（`<=0` 时回退 `time.Since(attemptStarted)`）写入 `trace.AttemptOutcome.Duration`，经 `Outcome.DurationMS` → `row.DurationMS` 落 PG，日志 `duration_ms` 与 PG `DurationMS` 同源。 | `backend/proxy/proxy.go`、`backend/gateway/gateway.go` |
| `IsSensitiveKey` 单一来源 | 在 `backend/svclog/tee.go` 导出 `IsSensitiveKey(key string) bool`，供 `tee.go` 与 `proxy/debuglog.go` 共用；删除 `proxy` 私有 `isSecretDebugKey`/`normalizeDebugKey` 与 `svclog` 私有 `isSensitiveAttrKey`。规则：`strings.ToLower(strings.TrimSpace(key))` 后用 `sensitiveKeyReplacer` 去 `-`/`_` 查 20 键集合；若含 `.`，再查全串去 `.` 后的规范化值以及 `.` 各分段的规范化值。20 键集合：`authorization, proxyauthorization, xapikey, apikey, gatewaykey, adminkey, managementkey, accesstoken, refreshtoken, xauthtoken, authtoken, token, secret, clientsecret, password, credential, credentials, privatekey, cookie, setcookie`。裸 `key` 与 `prompt_cache_key` 不命中。 | `backend/svclog/tee.go`、`backend/proxy/debuglog.go` |
| 非 JSON 正则与 Header 兜底 | `plainSecretRe` 扩展到 20 键族且分隔符允许 `-`/`_`/`.`；`sanitizePlainSecretText` 先执行 `(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+` → `${1}***` 与 `(?i)(basic\s+)[A-Za-z0-9+/=]+` → `${1}***`，再执行 `key[:=]value` 替换（裸 token 文本保留 scheme 前缀为 `Bearer ***`/`Basic ***`；带 `Authorization:`/`api_key=` 等敏感键名前缀时值整体替换为单个 `***`，输出 `Authorization: ***` 而非 `*** ***`，详见第 14 章）。`upstreamExtraSecrets` 汇总 `upstream.APIKey` 与 `upstream.Headers` 中 `IsSensitiveKey` 为真且 `TrimSpace(value) != ""` 的 header value，在 JSON 与非 JSON 两条路径都传给 `replaceKnownSecrets`；`replaceKnownSecrets` 跳过 `<3` rune 短值、空值/重复值及布尔/空值字面量 `true/false/null/none/nil/yes/no`（小写规范化后比较）。 | `backend/proxy/debuglog.go` |
| `Tee` 递归脱敏与 `Attrs` | 写入 `entry.Attrs` 前统一经 `sanitizeAttrValue`：`IsSensitiveKey(key)` 为真返回 `"***"`；`map[string]any` 逐键递归、`map[string]string` 逐键判敏感键（非敏感子键原样保留字符串）；`[]any` 逐元素以空 key 递归；`error` 转字符串；标量原样（此处为 ring 侧 `sanitizeAttrValue` 规则；发往 `next` 的 `sanitizeSlogAttrs` 契约见 14.1）。敏感父 group（含 `KindGroup` 的敏感 `attr.Key` 与 `WithGroup` 的敏感 group 名）整体置 `"***"` 并在 `Message` 中渲染 `<group>=***` 或 `<group>.<k>=***`。`Message` 拼接自已脱敏 `Attrs`，保证 `Attrs` JSON 与 `Message` 均无敏感原文。 | `backend/svclog/tee.go` |
| `_svclog_raw` 顶层唯一生效 | 仅 `Handle` 对 `record.Attrs` 顶层预扫描 `KindBool && Bool()` 得到唯一 `raw` 状态；`applyAttr` 不改 `metadata.raw`，`_svclog_raw` 不写入 ring `Attrs`；`WithAttrs` 对 ring 用 `kept` 循环调 `cleanRawMarkerAttr` 过滤 `_svclog_raw`（既不触发 raw 也不进 ring `Attrs`）；发往 `next` 的属性在 `Handle`/`WithAttrs` 统一由 `sanitizeSlogAttrs`/`sanitizeSlogAttr` 对顶层与嵌套 group 全层级剥除 `_svclog_raw`，stdout 无标记残留。嵌套或 `With` 的 `_svclog_raw` 不触发 raw，Message 保留 `k=v` 拼接。 | `backend/svclog/tee.go` |

### 13.2 本次新增/修改测试清单

| 测试文件 | 变化内容 |
| --- | --- |
| `frontend/test/styled_dropdown_test.dart` | 新增 2 个 `testWidgets`（共 5 个）：①「菜单打开时父组件多次传入内容相同的新 options List 不报错且菜单只有一份」；②「菜单打开时 options/value 真变化经 post-frame 刷新菜单且可点击选择」。 |
| `frontend/test/logs_page_test.dart` | 保留原 23 个并新增 2 个（共 25 个）：①「「全部来源」下拉打开跨多轮 1.5s 轮询来新日志不崩且关闭后页头/渲染树无孤儿节点」（断言 `PageHeader` 与标题文本唯一、无孤儿 `RenderPadding`/`RenderFlex`）；②「_choices 排除来源/模型/上游中的 all 值使各下拉 all 不重复」。 |
| `backend/proxy/debuglog_test.go` | `TestAttemptDebugRetryStatusDrainsBodyWithoutChangingMetrics` 改为 `TestAttemptDebugRetryStatusSkipsBodyWithPlaceholder`；删除 `TestCaptureRetryBodyReturnsOnContextCancelAndCloses`；更新 `respBearer` 断言覆盖未知 Bearer token；新增 `TestRetryStatusSlowDripBodyZeroDrainAndCleanDuration`（慢 drip 500ms/次下返回 `<200ms`、`reads==0`、body 已 `Close`、`res.Duration` 与 `← duration_ms=` 一致且不含等待延迟、日志为 `body=(not captured)`）与 `TestDebugSanitizationDottedKeysBearerBasicFamiliesAndHeaderSecrets`（点分敏感键 JSON 脱敏、`prompt_cache_key` 保留、Bearer/Basic/5 键族/自定义 Header 敏感 value 全脱敏、短值不误伤）。 |
| `backend/svclog/quote_test.go` | 改用导出 `IsSensitiveKey` 并补充点分敏感键正例与 `config.prompt_cache_key` 反例。 |
| `backend/svclog/tee_test.go` | 新增 `TestTeeDottedSensitiveKeysMaskedInAttrsAndMessage`、`TestTeeRecursiveSanitizeKindAnyAndSensitiveGroups`、`TestTeeNestedRawMarkerDoesNotTriggerRawOrLeakStdout` 共 3 个测试。 |
| 同步既有断言（非新增文件） | `backend/proxy/proxy_test.go`（`TestExecuteMetricsUseFirstReadAndGenerationDuration` 等固定时钟切片补末端时间元素，适配单次 defer 计时多取一次 `currentTime()`，TTFT/吞吐断言不变）；`backend/gateway/debug_events_test.go`（503 failover 第 4 条 `←` 断言改为含 `body=(not captured)`、不含 `bad gateway`，并保留全 ring `member-secret` 零泄漏检查）。 |

## 十四、第三轮收尾修复修订记录

> 本章为第三轮收尾修复（2 个复测阻断 + 后端 4 项顺手收尾）的最终契约增量。与 §3–§13 内嵌快照或旧表述冲突时，以本章与当前仓库实际代码为准。

### 14.1 契约变化对照表

| 领域 | 修复后最终契约 | 关键位置 |
| --- | --- | --- |
| `Tee` 发往 `next`（stdout）的属性脱敏 | 新增 `sanitizeSlogAttrs(attrs []slog.Attr, groups []string) []slog.Attr`（`tee.go:238`）、递归单属性 `sanitizeSlogAttr`（`tee.go:249`）与 `anySensitiveGroup`（`tee.go:282`），`Handle`（`tee.go:54` 计算 `nextAttrs`，`:55–56` 用原 `record.Time/Level/Message/PC` 构造 `clean` 后 `AddAttrs`）与 `WithAttrs`（`tee.go:136` 计算 `nextAttrs`，非空时 `h.next.WithAttrs(nextAttrs)`，空时复用 `h.next`）共用同一脱敏。规则：① 全层级（顶层与嵌套 group）剥除 `_svclog_raw`，raw 判定仍只来自 `Handle` 顶层 `_svclog_raw` 布尔 `true` 预扫描（R5 语义不破坏）；② `a.Key != ""` 且（`IsSensitiveKey(a.Key)` 或 `anySensitiveGroup(groups)` 命中）返回 `slog.String(a.Key, "***")`——`WithGroup(name)`（`tee.go:151–160`）已把非空 `name` 追加进 `h.groups` 并透传 `h.next.WithGroup(name)`，故敏感 `WithGroup`/`KindGroup` 路径下叶子在 stdout JSON 嵌套对象与 Text `group.key` 上均为 `***`，点号敏感键如 `auth.token` 与 `With("auth.token", ...)` 同样命中；③ 非敏感 `KindGroup` 把当前非空 `a.Key` 追加进 `childGroups` 递归子属性，空子列表返回 `nil` 不输出，`a.Key == ""` 内联 group 扁平返回子属性；④ `KindAny` 经 `sanitizeAttrValue` 后 `slog.Any`（`error` 取 `.Error()`，`map[string]any` 逐键递归，`map[string]string`（`tee.go:315–324`）敏感子键置 `"***"` 非敏感子键原样保留字符串，`[]any` 逐元素递归）；⑤ 非敏感普通标量原样保留 `attr.Value`（JSON next 中 `status` 仍为 number、`stream` 仍为 bool、`ratio` 仍为 number），`KindGroup` 非敏感结构与 `record.Message` 文本保持原样。实测 ring `Attrs` JSON、ring `Message`、next `TextHandler`、next `JSONHandler` 四处密钥明文与 `_svclog_raw` 计数均为 0，三侧一致。 | `backend/svclog/tee.go`（`Handle:38–61`、`WithAttrs:127–149`、`sanitizeSlogAttrs:238`、`sanitizeSlogAttr:249`、`sanitizeAttrValue:299`） |
| 日志页 U2 页头限宽、8px 间距与默认单行预算 | `PageHeader` 新增 `trailingSpacing = 6.0`、`trailingRunSpacing = 6.0`（`page_header.dart:18–19`），仅作用于 `expandedTrailing: true` 分支 `Wrap` 的 `spacing`/`runSpacing`（`:73–74`），默认 6 与非 `expandedTrailing` 分支不变。`StyledDropdown` 新增 `final double? maxFitWidth`（`styled_dropdown.dart:46`，构造参数默认 `null`），`_fitWidth` 末行 `math.min(width + 54, widget.maxFitWidth ?? 420.0)`（`:121`），仅限制触发器宽；`_show()` 的 `menuWidth`（`:139–142`）完全不变，菜单仍按最长选项文本宽 + 58 封顶 420。`logs_page.dart` `PageHeader`（`:351–356`）传 `expandedTrailing: true, trailingSpacing: 8, trailingRunSpacing: 8`；`trailing` 仅 6 个控件（4 个 `StyledDropdown` 各加 `maxFitWidth: 124`（`:368/377/386/395`）并保留 `key/value/options/labelOf/onChanged/fitContent: true`，加 `跟随` `Tooltip`/`OutlinedButton` 与 `清空` `OutlinedButton`），删除全部 5 个 `SizedBox(width: 8)`；`_filtered`/`_row`/`_columnHead`/`_poll`/筛选逻辑零改动，保留 `PageHeader`。默认单行预算实测（加载与桌面一致的 Segoe UI 比例字体，含 15 字符 `slow-upstream-A`/`chat-lg2-bd2008`、103 条日志、内容宽 `826.9`）：4 下拉宽 `107/124/124/107`、跟随/清空各 `83`（合计 `628.0`），相邻 5 间距 `5 × 8 = 40.0`，6 控件总需 `668.0`；左侧标题宽 `32.5`、`103 个` 宽 `37.39`，Wrap 可用宽 `689.01`，单行余量 `+21.01px`；6 控件 `centerDy` 全为 `42.0`（两两差 `0.0 < 1.0`），相邻 `left - prev.right` 均为 `8.0`（`±0.1`），标题与计数 `didExceedMaxLines` 均为 `false`。长选项（40+ 字符）增长后默认宽仍不溢出，缩至内容宽 `640` 时 4 下拉在第 1 行、`跟随`/`清空` 折到第 2 行，同行间距仍精确 `8px`、6 控件 `Rect` 两两不重叠、`RenderFlex OVERFLOWING=0`、标题与 `104 个` 完整。 | `frontend/lib/ui/page_header.dart`、`frontend/lib/ui/styled_dropdown.dart`、`frontend/lib/pages/logs_page.dart` |
| `replaceKnownSecrets` 阈值与字面量跳过 | `replaceKnownSecrets`（`debuglog.go:336`）先 `TrimSpace`、按原串去重并跳过 `<3` rune 短值；随后新增 `switch strings.ToLower(sec)` 跳过 `true`、`false`、`null`、`none`、`nil`、`yes`、`no`（`debuglog.go:346–349`），避免已知密钥/Header 值恰为这些字面量时把正文或 JSON 的 `true` 等全局替换成 `***`；`>=3` rune 且非上述字面量的真实密钥（如 `sk-real-secret-123`）仍正常替换为 `***`。`"ok":true` 与含真实密钥串的正文在替换后分别为 `"ok":true` 与 `***`。 | `backend/proxy/debuglog.go` |
| `plainSecretRe` scheme 分支消 `*** ***` | `plainSecretRe`（`debuglog.go:198`）值捕获组扩展为 bearer scheme、basic scheme 与普通非空白值三个分支（值组整体吃掉 `Bearer xxx`/`Basic xxx` 两段），分隔符组不变，`ReplaceAllString` 仍为 `"${1}${2}***"`；`sanitizePlainSecretText`（`:201–207`）保留前置 `bearerTokenRe`/`basicTokenRe` 掩码。效果：带键名的 `Authorization: Bearer sk-live-xyz123`（无论 token 是否已知）先经 scheme 预替换为 `Authorization: Bearer ***` 或直接命中 `plainSecretRe`，最终输出均为 `Authorization: ***`（Basic 同理），无 `*** ***` 叠字；不带键名前缀的裸 `Bearer sk-live-xyz123` 文本仍输出 `Bearer ***`（保留 scheme 前缀且不含 token 原文）。 | `backend/proxy/debuglog.go` |
| RetryStatus 响应体单次 Close | 删除 `RetryStatus` 分支内的显式 `response.Body.Close()`，保留 `proxy.go:239` 的 `defer response.Body.Close()`；命中 `RetryPolicy.RetryStatus`（`:243`）只置 `retryBodySkipped = true` 并返回 `Result{Status, RetryAfter, Metrics, Err}`，return 时由 defer 单次关闭。所有非 committed 早退路径不再重复 Close；committed 流式路径原有的 `stopBodyAndWaitPump()` 错误分支逻辑不变。 | `backend/proxy/proxy.go`（`:239`、`:243–253`） |

### 14.2 已知设计边界（非本轮缺陷，不在本轮扩大改动）

1. **`menuHeight` 打开即按初始选项数算定、后续增长菜单内滚动**：`styled_dropdown.dart:130` 在 `_show()` 时一次性计算 `fullMenuHeight = math.min(360.0, widget.options.length * 38.0 + 12.0)` 并据可用空间得出 `menuHeight` 固定进 overlay 约束；菜单保持打开期间后续轮询新增选项时，菜单项内容经 post-frame `markNeedsBuild` 原地刷新，但菜单外框高度不重算，超出部分在菜单内 `SingleChildScrollView` 滚动可见。此行为与 Upstream `_FilterSelect` 菜单一致，属有意对齐的设计边界。
2. **外部 `Ring.Clear()`/直接 DELETE 不清已打开页面本地列表**：若有调用方绕过本页「清空」按钮直接调用 `Ring.Clear()`（或直接发 `DELETE /admin/logs/service`），已打开日志页内存中的 `_entries` 本地展示列表不会被该外部调用主动清空；通过本页「清空」按钮 `_clear()`（弹确认框 → `clearServiceLogs()` → 本地 `_entries.clear()`、计数归零）清空正常，符合预期。此属已知设计边界。

### 14.3 第三轮新增/修改测试清单

| 测试文件 | 变化内容 |
| --- | --- |
| `backend/svclog/tee_test.go` | 新增 `TestTeeThreeWayRedactionEightFormsAndRawMarker`（9 个子用例：8 组泄漏形态 ①嵌套 map/slice、②`http` group 内 `api_key`、③`password` group `v`、④`WithGroup("credentials")` 下 `v`、⑤`auth.token`、⑥`With("auth.token", ...)`、⑦`WithGroup("password").Info("m","v",...)`、⑧`map[string]string{"api_key":...,"k":"keep"}`，外加顶层 `_svclog_raw=true` 一致性组；分别接真实 `TextHandler`、`JSONHandler` 与真实 `Ring`，断言四处 secret 与 `_svclog_raw` 计数均为 0、两次 ring 输出一致）与 `TestTeeNextPreservesNonSensitiveTypesGroupsAndMessage`（next JSON 中 `status` 为 number `200`、`stream` 为 bool、`ratio` 数字、`http` group 与 `meta` map 值及 `msg` 原样保留，Text next 同步验证，ring `Attrs` 类型值同步保留）。 |
| 隔离复测脚本 `TestAcceptR2TeeThreeWayRedaction` | 在仓库外隔离副本 `W:\QoderCN\fix_r3_scratch`（不往真实仓库放临时测试文件）验证：修前 `BEFORE_EXIT=1`（6 组敏感形态在 `next_text`/`next_json` 各泄漏 1 次，ring 0 泄漏，raw 标记子用例 PASS），修复 `tee.go` 拷入后 `AFTER_EXIT=0`（7/7 子用例全部 PASS）。 |
| `backend/proxy/debuglog_test.go` | 新增 `TestReplaceKnownSecretsShortThresholdAndLiteralSkip`（`["ab","ab"]` 不替换 `"ab"`、`abc123` 替换为 `***`、8 个字面量键大小写全保留、`"sk-real-secret-123"` → `***`、`responseDebugBody` 中 `"ok":true` 不破坏）、`TestSanitizePlainSecretTextAuthorizationSchemeSingleMask`（`Authorization: Bearer/Basic ...` 经三入口均输出单个 `Authorization: ***`，裸 `Bearer` 文本保留 `Bearer ***`）、`TestRetryStatusClosesBodyExactlyOnceWithoutRead`（非幂等计数 body 在 401/429/500 下 `reads==0 && closes==1`）；修改 `TestRetryStatusSlowDripBodyZeroDrainAndCleanDuration`（`stats` 增加累计 `closeCall` 并断言恰 `1` 次 Close，保留 `<200ms`、`res.Duration`/`duration_ms` 一致、`body=(not captured)` 断言）与 `TestDebugSanitizationDottedKeysBearerBasicFamiliesAndHeaderSecrets`（短值样例改 `"X-Api-Key": "ab"` 并显式断言其确实进入 `upstreamExtraSecrets` 含 `"ab"`，使 `"ab"` 保留断言非恒真）。 |
| `frontend/test/page_header_test.dart`（本轮新增文件） | 新增 2 个 `testWidgets`：①「页头 U2 默认真实客户区几何（客户区 1062.9 减侧栏 236=826.9、15 字符上游/模型、103 条）单行与 8px 间距」；②「页头 U2 长选项增长并缩至内容宽 640 时标题/计数完整、6 控件不重叠不溢出」。测试 isolate 内通过 `FontLoader` 只读加载系统 Segoe UI（及可用的 Microsoft YaHei），避免 Ahem 方块字宽虚增 ASCII 字宽。 |
| `frontend/test/styled_dropdown_test.dart` | 新增 1 个 `testWidgets`（共 6 个）：「`maxFitWidth` 只限触发器宽度上限，菜单宽度不受影响且长 label 完整可选中」（`maxFitWidth: 124` 触发器宽恰为 `124`；展开菜单宽明显大于触发器且不受 124 限制、菜单内 46 字符 label `didExceedMaxLines == false` 完整可见、点击后回报完整长 label 并关闭菜单；不传 `maxFitWidth` 触发器宽仍大于 124 且 `<= 420`）。 |
| `backend/settings/service_log_test.go` | 同步阻断 1 契约：`TestSettingsSyncOnceDeferredRecoveredAndAppliedOrdering` 中 stdout 断言由旧的 `"gateway_key":"changed"` 改为含 `"gateway_key":"***"` 且不含 `"gateway_key":"changed"`（与该行上方 :171 注释「stdout JSON field ... -> `***`」、ring `Attrs["gateway_key"] == "***"` 及 §14.1 一致）；`msg` 中 `gateway_key=changed` 断言不变。 |
| `frontend/test/logs_page_test.dart` | 适配首用例（现名「页头为单流 6 项 trailing（expandedTrailing 间距 8）且无 Tab/DataTable/PG 搜索或清空按钮」）：`expandedTrailing isTrue`、`trailingSpacing`/`trailingRunSpacing == 8`、`trailing` `hasLength(6)`、4 下拉索引 `0/1/2/3` 且 `maxFitWidth == 124`、`trailing[4]` 为 `Tooltip`、`trailing[5]` 为 `OutlinedButton`、无中间 `SizedBox`；`title`/`count`/`'3 个'`/`labelOf`/`fitContent`/`showValue`/`toolbar` 与全部无旧 Tab/分页/搜索按钮断言原样保留不放松。 |
