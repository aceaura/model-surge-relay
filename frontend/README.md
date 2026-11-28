# msr_admin

ModelSurge Relay 的独立 Flutter Windows 管理端，只调用本服务的 `/admin/*`。业务模型为 Group → Member，运行架构为 Go + PostgreSQL 16 + 可选 Redis 7。

## 页面与操作

- **模型组**：公开名/备注多关键字搜索；Group 新建、改名、备注、启停和级联删除；内联 FormPage 编辑。
- **上游管理**：聚合全部 Group 的 Member，支持名称/组/真实模型多关键字搜索、协议和启停过滤；新建、内联编辑、拷贝、启停、删除与 Runtime 联动。表单覆盖连接、headers、默认参数、覆盖参数和点路径清除。
- **模型组内 Member 编排**：协议、Base URL、可选 API Key、真实模型名、自定义 headers、启停、增删改和拖拽优先级；支持协议/启停过滤，过滤态禁拖且保存仍提交完整草稿。
- **Dry-run**：选择入口协议查看已保存配置的候选和排除原因；不访问真实上游、不写运行态。
- **运行态**：Group/Member/状态过滤，查看冷却、失败、三类 tokens、请求数和更新时间；支持 Member 直达与健康重置，重置保留用量。
- **连接设置**：测试连接成功后才保存；密钥默认遮蔽，失败不覆盖当前配置。

四页通过 IndexedStack 常驻，切页保留搜索、滚动和草稿。切页、切 Group、取消编辑或换连接时，未保存内容必须经过确认。Member 编辑始终先写本地草稿，只有「保存整组」发出一次事务请求；保存失败不丢草稿。已有密钥缺省保留，显式清除才改为无认证。

## 运行

```bash
flutter pub get
flutter run -d windows
```

首次启动填写 Relay 地址与 `MSR_ADMIN_KEY`，保存后持久化到本机。管理密钥不是客户端 `MSR_GATEWAY_KEY`，混用会返回 401。

可预写 `%APPDATA%\com.aceaura\msr_admin\shared_preferences.json`：

```json
{
  "flutter.msr.base_url": "http://127.0.0.1:8081",
  "flutter.msr.admin_key": "替换为管理密钥"
}
```

## 验证

```bash
flutter analyze
flutter test
flutter build windows
```

Widget 测试使用 MockClient，不需要真实后端。画面验收仍须连接真实 Relay，至少走一遍：Group 搜索 → 内联编辑 → Member 过滤与拖拽 → 整组保存 → dry-run → Member→Runtime → 健康重置，并缩小窗口检查布局。
