# msr_admin

ModelSurge Relay 的独立 Flutter Windows 管理端，只调用本服务的 `/admin/*`。业务模型为 **Downstream → Policy → Upstream**：每个公开下游只选一个策略，策略通过有序、可启停的 N:N 成员绑定复用 Upstream；运行架构为 Go + PostgreSQL 16 + 可选 Redis 7。界面高保真沿用 ModelSurge Upstream 配置中心。

## 页面与操作

- **上游**：独立 Upstream CRUD；支持名称/真实模型多关键字搜索、统计芯片、隐藏禁用项、新建、内联编辑、拷贝、启停、删除与 Runtime 联动。表单覆盖连接、Logo、headers、默认/覆盖参数、推理档行式映射、点路径清除和路由元数据；推理档支持双端格式、动态档位或预算行、关思考落定及草稿保留。路由元数据以结构化数值框和键值行配置价格、配额、地域、合规、能力和标签，无需手写 JSON。Logo 支持上传 PNG/JPEG/WebP、九种内置厂商图标和默认 Relay 标识。
- **策略**：策略分组新建、改名、备注、启停、拷贝和删除；通过复选目录勾选 Upstream，以上下移动按钮排序并设置成员级启停；故障转移和轮询还可直接拖动成员手柄调整顺序。单一调度模式直接选择故障转移、粘性故障转移、轮询、随机、权重、最少在途、性能、配额、成本、会话亲和或规则路由；所有模式统一配置尝试次数和切换条件，并按模式动态展示成员权重、自适应参数、上游配额摘要、成本估算、会话键与后备模式，或完整的规则/条件/元数据编辑器。
- **下游**：公开 Downstream 模型 CRUD；每个模型通过单策略下拉框引用一个 Policy，卡片展示策略摘要与成员数。
- **Dry-run**：从下游卡片展开，查看实际顺序、尝试上限、轮询偏移、随机种子、命中规则、会话命中、候选和排除原因；可输入非敏感示例 headers/body/seed 复现选择，不访问真实上游、不写运行态且不推进游标。
- **运行态**：按策略、Upstream 和状态过滤，查看冷却、失败、三类 tokens、请求数和更新时间；支持上游直达与健康重置，重置保留用量。
- **连接设置**：通过策略列表测试连接成功后才保存；密钥默认遮蔽，失败不覆盖当前配置。

各页通过 IndexedStack 常驻，切页保留搜索、滚动和草稿。切页、取消编辑或换连接时，未保存内容必须经过确认。策略本体、调度参数和成员顺序作为同一份聚合草稿一次提交；保存失败不丢草稿。API Key 在创建、编辑和拷贝上游时必须手动输入且不可为空，已有密钥不回显；启停使用独立接口，不提交密钥。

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

Widget 测试使用 MockClient，不需要真实后端。画面验收仍须连接真实 Relay，并与 ModelSurge Upstream 参照画面对照，至少走一遍：创建独立上游 → 配置并保存推理档映射、默认/覆盖参数与清除路径 → 创建策略并勾选两个上游 → 调整成员顺序与启停 → 分别验证故障转移、轮询和各模式专属结构化参数 → 创建下游并选择唯一策略 → dry-run → 真实请求 → Upstream Runtime 与健康重置，并在默认 1180×760 和最小 900×600 窗口检查布局。
