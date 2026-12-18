# 问题反馈

从侧栏打开反馈页，填写类型、标题和描述，自动附带经过白名单校验的环境摘要，并生成预填的 GitHub Issue 链接或脱敏 Markdown。目标仓库固定为 `meow-club/clowder-ai-air`。

- 草稿自动保存，重开后恢复。环境摘要只读取宿主公开的 `hostVersion`、`os` 和少量安全的浏览器摘要；不会收集账号、原始 UA、话题标识、文件或敏感路径。摘要项可逐项取消勾选，选择会随草稿记住。
- 生成 Issue 链接、复制 Markdown 前都会按脱敏规则移除邮箱、电话、令牌、密码、URL 凭据、路径和私网地址等常见敏感内容。复制不可用时会选中只读文本框，便于手动复制；iframe 内不会打开弹窗或导航。
- 生成或复制不会冒充已提交。可在浏览器提交后点击“标记已提交”，或回填真实的 GitHub Issue 链接留存到最近提交记录（限制条数与字节）。
- 宿主通过 `readPluginState` / `writePluginState` 安全持久化；独立页使用 localStorage。旧版独立页记录（`clowder.plugin.feedback.v1`）原样保留，不会静默覆盖。仅当宿主明确回复“不支持的操作”时降级为本次会话内存保存并轻提示，其他读写失败会保留输入并提示重试。
- 不包含网络请求、Webhook 发送或远端配置。

在仓库根目录执行 `npm ci`，再执行 `npm --prefix plugins/feedback run build` 和 `npm --prefix plugins/feedback test`。
