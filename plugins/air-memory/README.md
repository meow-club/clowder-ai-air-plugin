# Air 长期记忆

`air-memory` 是 Manifest v2 伴生插件。随包版由宿主在首次启动时启用，已手动关闭的插件由宿主管理。没有配置外部服务时，检索、明确偏好与规则的提取、整理和回滚都在本机运行。

## 构建与交付

在本目录使用 Go 1.27.1 和 Node 24。发布机需要 npm，用户机器只运行 Go 二进制。

```sh
npm ci --ignore-scripts
npm run bundle
```

把目标平台的 `dist/<GOOS>-<GOARCH>/bundled-plugins/air-memory/` 整个目录放到宿主可执行文件旁的 `bundled-plugins/` 下。交叉编译时在运行打包脚本前设置 `GOOS` 和 `GOARCH`。Unix 制品须保留或恢复可执行位。打包脚本强制 `CGO_ENABLED=0`，输出一个可执行文件、清单、两个槽位入口和 `SHA256SUMS`。请勿分发整个 dist，里面也包含本地测试数据。

`web/tokens.css` 和 `web/primitives.css` 来自 Air 的 `web/src/styles/`。打包时将 Noto Sans SC Variable 字体及其许可嵌入二进制。两个入口在宿主的沙箱 iframe 内跳转到本机面板，只转发主题和界面样式。随包配置固定使用 `127.0.0.1:47863`，避免端口冲突。单独运行 `air-memory serve` 可用 `PORT` 更改监听端口，此时应直接打开对应的本机地址。

## 使用与数据边界

1. 侧栏打开「长期记忆」，或从「记忆设置」进入。选择插件数据目录里的 `admin.token` 文件解锁。令牌只保留在当前页面内存中。自动提取和召回无需打开面板。
2. 在「切换范围」选择项目和成员，浏览、搜索、编辑或遗忘记忆。在「关联」查看实体关系，在「做梦日志」检查变更并按次回滚。后续编辑、遗忘或其他整理已改变受影响的记录时，整次回滚会被拒绝。
3. 「权限」可撤销和恢复项目或成员的访问。任一命中撤权的身份都得不到记忆，包含全局项。撤权会删除相关待处理任务并使在途任务的写入租约失效。已发给外部接口的数据无法撤回。
4. 在「设置」复制 Codex 的 TOML 或 Claude、Antigravity 的 JSON。配置会指向相同的插件二进制、数据目录及所选身份，不含管理或模型密钥。独立 CLI 以 `air-memory stdio` 启动，仅处理 MCP。自动任务由 `serve` 进程消费。

数据目录按 `CLOWDER_PLUGIN_DATA_DIR`、`DATA_DIR`、系统配置目录下的 `clowder/plugins-data/air-memory` 依次选取。SQLite WAL 数据库固定为 `memory.sqlite`，不访问宿主数据库。记忆、索引、任务、预算、撤权和审计都有独立的表。遗忘即软归档，立即移出全文、向量、图谱和常规召回，保留审计和阻止相同原文被自动写回所需的记录。管理者可以查看归档。

管理者和能读取数据目录的本机账户属于信任边界。数据库与文件使用本机文件权限，未做静态加密。请限制该目录的访问，勿将其放入仓库或分享给其他用户。过滤器会在任务入队和记忆写入前筛除常见凭据、令牌、私钥与环境变量。模式匹配无法识别所有敏感信息。

## 模型和预算

在「配置接口」填写 OpenAI-compatible 基址（如 `https://example.org/v1`）和密钥，分别设置提取、整理和向量模型。只接受 HTTPS 或本机回环 HTTP，拒绝重定向。对话接口使用 `/chat/completions` 和 JSON 输出，向量接口使用 `/embeddings`。提取模型初始值为 `deepseek-flash`，请按供应商实际提供的名称设置。整理模型留空时只运行本地整理。

- 接口启用后，提取会发送过滤后的对话和工具摘要，模型辅助整理会发送同一范围内的候选记忆，向量服务会收到记忆正文和主动 MCP 检索词。自动召回不访问远端。
- 面板配置写入数据目录的明文 `model.json`，密钥不进入 SQLite 或配置回读响应。地址不变时留空密钥可沿用旧值。清空地址停用该服务，并删除对应密钥。已运行的独立 stdio 进程需要重启以读取文件变更。
- 也可通过 `AIR_MEMORY_BASE_URL`、`AIR_MEMORY_API_KEY` 和 `AIR_MEMORY_EMBEDDING_URL`、`AIR_MEMORY_EMBEDDING_MODEL`、`AIR_MEMORY_EMBEDDING_KEY` 在启动时配置。指定任一环境基址时，面板不允许覆盖接口设置。
- 远端请求共用 UTC 自然小时和自然日额度，默认分别为 32,000 和 180,000 Token。按输入字节、协议开销和最大输出保守预留，失败不退款。任一额度为零会暂停远端请求。超额任务下一小时重新检查。任务保留期为七天，结束或最终失败后清空对话载荷。停用自动提取或整理会取消相应任务。

## 接口与处理时序

HTTP 只绑定 IPv4 回环地址。独立宿主通过 `Authorization: Bearer <host.token 的内容>` 认证，附带 `X-Clowder-Agent-ID` 与 `X-Clowder-Project-Path`。这是可断言调用身份的宿主凭据，不能分发给普通客户端。随包模式还会校验发起连接的宿主父进程，MCP 同时支持其同目录的 clowder CLI。Windows 使用 TCP 所属进程表，Linux 使用 procfs，macOS 使用系统 ps 和 lsof。验证失败时拒绝请求。管理接口单独使用 `admin.token`。

`POST /mcp` 和逐行 JSON-RPC stdio 支持 `initialize`、`tools/list`、`tools/call`。stdio 身份取自 `CLOWDER_AGENT_ID` 和 `CLOWDER_PROJECT_PATH`，项目路径必须为绝对路径。工具参数不能切换身份或跨范围更新记录。

| 工具 | 行为 |
| --- | --- |
| `memory_context` | 返回绑定身份、范围规则和默认值 |
| `memory_search` | 按正文、类别、标签和范围检索，默认 10 条，最多 50 条 |
| `memory_save` | 按原子事实保存，带 id 时更新。profile、preference、rule 默认全局，reference、fact、procedure、episode 默认项目。成员私有需显式选择 agent |
| `memory_forget` | 按 id 遗忘可见记忆 |

- `POST /hooks/turn.after` 接收 `topicId, agentId, projectPaths, turnMessages, toolSummary`。写入持久队列即返回 202。只在主项目提取，没有项目时进入成员私有范围。单工作进程持锁，异常退出后重领任务。短暂失败按 1、2、4、8 秒退避。按入队顺序保护偏好修正，自动提取不提升为全局记忆。
- `POST /hooks/topic.sealed` 接收 `topicId, projectPaths, reason`，原因取 `archived` 或 `idle`。默认空闲 30 分钟也会触发。每次按范围检查最近 128 条，选配模型最多评审 24 条。合并相似项、软归档冲突项、强化跨话题复现的实体关系。每次整理将前后快照写入 `dream_runs`。
- `POST /hooks/turn.before` 接收 `topicId, agentId, projectPaths, userMessage`，返回 `injectedMarkdown`。仅检索本地 FTS5、字符和词项稀疏向量及同范围一跳实体关联。查询截止时间为进入处理器后 55 毫秒，最多返回 5 条。超时、资源饱和或无可靠命中时返回空上下文，给宿主的 80 毫秒目标留出传输余量。主动 MCP 检索可额外使用同供应商同模型的稠密向量，失败自动回落至本地。

## 验证

```sh
go mod verify
go vet ./...
go test -count=1 -v ./...
npm run smoke
```

Go 测试使用临时库、回环 HTTP 和模拟模型，包含 1,000 条记忆上的 100 次真实 HTTP 召回，逐次校验命中与 80 毫秒上限。浏览器测试需要本机 Chrome（可通过 `CHROME_BIN` 指定）及空闲的 47863 端口。它会启动独立数据目录中的服务，用沙箱 iframe 验证明暗主题、窄屏、键盘、空态、错误态、长文本和完整操作。截图位于 `dist/proof/`。
