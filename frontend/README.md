# msr_admin

ModelSurge Relay 的独立 Flutter Windows 管理端，只调用本服务的 `/admin/*`。业务模型为 **Downstream → Group → Upstream**，两类关系均为有序、可启停的 N:N 动态绑定；运行架构为 Go + PostgreSQL 16 + 可选 Redis 7。

## 页面与操作

- **上游管理**：独立 Upstream CRUD，不依赖 Group；支持名称/真实模型多关键字搜索、协议和启停过滤、新建、内联编辑、拷贝、启停、删除与 Runtime 联动。表单覆盖连接、headers、默认参数、覆盖参数和点路径清除。
- **组管理**：内部 Group 新建、改名、备注、启停和删除；通过绑定编辑器添加、解除、上下移动和启停 Upstream 引用。删除或解除绑定不删除独立上游。
- **下游管理**：公开 Downstream 模型 CRUD；通过另一组绑定编辑器引用 Group。公开模型名与内部组名完全分离。
- **Dry-run**：在 Downstream 详情选择入口协议，查看 Downstream → Group → Upstream 完整候选顺序和排除原因；不访问真实上游、不写运行态。
- **运行态**：按多组位置、Upstream 和状态过滤，查看冷却、失败、三类 tokens、请求数和更新时间；支持上游直达与健康重置，重置保留用量。
- **连接设置**：测试连接成功后才保存；密钥默认遮蔽，失败不覆盖当前配置。

五页通过 IndexedStack 常驻，切页保留搜索、滚动和草稿。切页、切实体、取消编辑或换连接时，未保存内容必须经过确认。上游本体直接 CRUD；绑定草稿只在「保存绑定」时提交目标 ID、绑定启停和数组顺序，保存失败不丢草稿。已有密钥缺省保留，显式清除才改为无认证。

## 运行

```bash
flutter pub get
flutter run -d windows
```

首次启动填写 Relay 地址与 `MSR_ADMIN_KEY`，保存后持久化到本机。管理密钥不是客户端 `MSR_GATEWAY_KEY`，混用会返回 401。

可预写 `%APPDATA%\com.aceaura\msr_admin\shared_preferences.json`：

```json
{
  "flutter.msr.base_url": "http://127.0.0.1:12346",
  "flutter.msr.admin_key": "替换为管理密钥"
}
```

## 验证

```bash
flutter analyze
flutter test
flutter build windows
```

Widget 测试使用 MockClient，不需要真实后端。画面验收仍须连接真实 Relay，至少走一遍：创建独立上游 → 创建组并绑定两个上游 → 创建两个下游并复用同一组 → 调整两级绑定顺序与启停 → dry-run → 真实请求 → Upstream Runtime 与健康重置，并缩小窗口检查布局。
