# msr_admin

ModelSurge Relay 的独立 Flutter Windows 管理端，只调用本服务的 `/admin/*`。管理对象是 Group → Member，不再包含 Collection、UserModel 或脚本策略页面。

## 页面与操作

- **模型组**：Group 新建、改名、备注、启停和级联删除；Member 协议、Base URL、可选 API Key、真实模型名、自定义 headers、启停、增删改和拖拽排序。
- **Dry-run**：在 Group 详情中选择入口协议，查看已保存配置产生的候选顺序和排除原因；不访问真实上游、不写运行态。
- **运行态**：区分正常、冷却、禁用和无记录，显示冷却截止、失败数、三类 tokens、请求数和更新时间；按 Member 重置健康状态但保留用量。
- **连接设置**：保存 Relay 地址与管理密钥，支持密钥显示切换、测试连接和失败重试。

Member 的新增、编辑、删除和排序先保存在本地草稿中，只有「保存整组」才发出一次完整 PUT。保存失败不会丢失草稿。已有密钥缺省保留，显式清除才改为无认证；读响应和默认表单均不显示旧密钥。

## 运行

```bash
flutter pub get
flutter run -d windows
```

首次启动填写 Relay 地址与 `MSR_ADMIN_KEY`，保存后持久化到本机。管理密钥不是客户端 `MSR_GATEWAY_KEY`，混用会返回 401。

需要预写本机配置时，文件为 `%APPDATA%\com.aceaura\msr_admin\shared_preferences.json`：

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

Widget 测试使用 `http` 的 MockClient，不需要真实后端。画面验收仍须连接真实 Relay，至少走一遍：建组 → 添加三种协议 Member → 拖拽并保存 → dry-run → 发起客户端请求 → 查看运行态 → 重置健康状态。
