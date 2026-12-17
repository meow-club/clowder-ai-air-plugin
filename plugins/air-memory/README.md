# Air 长期记忆

`air-memory` 是可独立运行的本机长期记忆服务与 MCP 工具集。它不依赖宿主插件清单、侧栏槽位或嵌入 iframe，只通过独立控制台、MCP 和可选只读 Air 库采集工作；宿主代码与 Air 数据库都不会被修改。同一个可执行文件提供 `serve`/`serve-ui` 控制台、`stdio` MCP 服务和 `print-mcp-config` 配置输出。

## 运行独立服务

```sh
air-memory serve          # 与 serve-ui 同义，默认监听 127.0.0.1:47863
PORT=47900 air-memory serve
air-memory stdio          # 供外部 MCP 客户端逐行调用，也运行持锁后台 worker
```

- 控制台只提供 `http://127.0.0.1:47863/ui/`（`PORT` 可改）。`/` 和 `/ui` 会跳转到 `/ui/`，页面不允许被任何宿主 iframe 嵌入。服务只绑定 IPv4 回环地址。
- 首次打开面板，选择记忆数据目录中的 `admin.token`，或粘贴其中的令牌。令牌只保留在当前页面内存中，关闭页面后需要重新解锁。管理接口与 `host.token` 分别使用独立凭据。
- 记忆数据目录优先取 `AIR_MEMORY_DATA_DIR`，其次兼容 `CLOWDER_PLUGIN_DATA_DIR`、`DATA_DIR`，都为空时使用系统配置目录下的 `clowder/plugins-data/air-memory`（Windows 为 `%AppData%\clowder\plugins-data\air-memory`）。目录中包含 `memory.sqlite`（WAL 及附属文件）、`admin.token`、`host.token`、`worker.lock` 和可选的 `model.json`。
- `serve`、`serve-ui` 与 `stdio` 都会启动后台 worker，同一数据目录通过 `worker.lock` 只允许一个持有者处理任务和采集；`stdio` 即使只处理 MCP 也会参与持锁，避免多进程重复整理。
- 面板可切换成员与项目范围、搜索/筛选/编辑/遗忘记忆、查看实体关系图、检查并回滚每次做梦整理、撤销或恢复项目与成员访问，以及在「设置」保存自动提取/整理开关、空闲触发分钟数、预算、模型接口和复制 CLI 配置。遗忘是软归档，立即移出常规检索并保留审计与防自动写回记录；回滚在记录已被后续修改时会被拒绝；撤权会删除相关待处理任务并使在途任务租约失效，已发给外部接口的数据无法撤回。

## Air 只读采集与身份限制

Air 数据库路径优先取 `AIR_MEMORY_AIR_DB`；值为 `off` 时禁用采集且不轮询；否则依次回退到 `CLOWDER_DATA_PATH` 和 `~/.clowder-l/clowder.db`。采集以只读、`query_only` 方式打开 Air 库，不创建、不迁移、不写入 Air 数据。数据库不可读时不会猜测或改用其他库。

- 初次启动默认跳过 Air 中已完成的历史话题；设置 `AIR_MEMORY_BACKFILL=1` 可在启动时补导历史。之后采集只处理新产生的已完成话题。
- 采集在 worker 成功持锁且 `AIR_MEMORY_AIR_DB` 未被设为 `off`、Air 路径非空时启动。项目与成员身份从 Air 库记录继承，只覆盖库中明确关联的项目与成员，不会跨项目广播；缺少项目关联的话题只进入成员范围或仅保留全局可用范围。继承不到的身份不会用当前目录、请求头或 MCP 参数猜测。
- MCP/stdio 的进程身份来自环境变量：`CLOWDER_AGENT_ID` 与 `CLOWDER_PROJECT_PATH`（项目必须是绝对路径）。仅当项目为空、设置了 `CLOWDER_TOPIC_ID` 且 Air 库可读时，才按该话题的主项目解析项目。工具参数和 HTTP 请求头不能切换身份。
- 未配置模型接口时，检索、明确偏好/规则/决策的提取、合并与回滚都在本机完成。自动提取不会把项目内容提升为全局记忆；只有显式 MCP 保存才能选择全局范围。

### 不使用宿主 hook 注入

服务不再提供 `/hooks/turn.before`、`/hooks/turn.after`、`/hooks/topic.sealed` 等宿主 hook，也不会在模型回合前自动注入记忆。需要召回时由 CLI/Agent 通过已配置的 MCP 调用 `memory_search`（或先调用 `memory_context` 了解当前身份与范围规则），在任务提示或工具使用约定中要求模型主动检索。

## 外部 MCP 配置

- 同端口 `POST http://127.0.0.1:47863/mcp` 需要 `Authorization: Bearer <host.token 的内容>`，并拒绝带浏览器 `Origin` 的请求；身份绑定到启动服务的进程环境，不读取请求头或工具参数里的身份。`host.token` 是可断言调用身份的本地凭据，不要分发给普通客户端。
- `air-memory stdio` 供 Air、Claude、Codex、Antigravity 等外部客户端以 stdio 方式启动。`air-memory print-mcp-config [air|claude|codex|antigravity]` 输出对应配置，也可从面板「设置 → 命令行接入」复制；`/api/cli` 返回 `air`、`claude`、`codex`、`antigravity` 四个字段。配置只包含二进制路径、`stdio` 参数、数据目录与所选身份的环境变量白名单，不会复制进程环境、管理令牌或模型密钥。
- `print-mcp-config air` 默认不固定身份，因为 Air 会按会话注入 `CLOWDER_AGENT_ID` 与 `CLOWDER_TOPIC_ID`。Claude/Codex/Antigravity 的 JSON/TOML 配置会固定当前成员与项目，若切换项目请重新生成。

Air 的 MCP 配置 JSON 结构如下（`env` 仅包含实际设置的环境变量；当前 Air 界面只有表单字段与目标多选，**不能把整段 JSON 粘贴到某个字段**）：

```json
{
  "name": "air-memory",
  "transport": "stdio",
  "command": "/绝对路径/air-memory",
  "args": ["stdio"],
  "env": {
    "AIR_MEMORY_DATA_DIR": "/绝对路径/air-memory-data"
  },
  "agents": [
    "claude", "codex", "agy", "antigravity", "gemini", "devin", "dsh",
    "pi", "kimi", "grok", "zcode", "codebuddy", "workbuddy", "cursor", "opencode"
  ]
}
```

若启动环境设置了 `AIR_MEMORY_AIR_DB`，生成的 `env` 中也会带上它。在 Air 中按字段填写：

1. 运行 `air-memory print-mcp-config air`（或使用面板 Air 配置的复制按钮），把输出当作字段来源，不要整段粘贴。
2. 在 Air 的库/MCP 新建表单填写：名称 `air-memory`；传输 `stdio`；命令填 `command` 的值（二进制绝对路径）；参数按 `args` 数组逐行填写（通常只有一行 `stdio`）；环境变量按 `KEY=VALUE` 逐行填写 `env` 中的内容，例如 `AIR_MEMORY_DATA_DIR=...`，需要时可加 `AIR_MEMORY_AIR_DB=...`；URL 与 Headers 留空。
3. 在目标/agents 多选里选择实际启用记忆的 Air 目标。生成列表是支持的目标 ID，不表示当前 Air 已安装全部目标，按本机情况勾选。
4. 保存并同步后，让 Agent 通过 MCP 调用 `memory_search`/`memory_save`/`memory_forget`/`memory_context`。若 Air 未注入成员身份，记忆只能落在全局可见范围，项目与成员范围需要显式环境变量或可读的 Air 话题关联。

## 模型、预算与隐私边界

在「设置 → 配置接口」填写 OpenAI-compatible 对话基址（如 `https://example.org/v1`）、密钥、向量接口地址、向量模型和密钥。只接受 HTTPS 或本机回环 HTTP，拒绝重定向；对话接口使用 `/chat/completions` 和 JSON 输出，向量接口使用 `/embeddings`。提取模型初始值为 `deepseek-flash`，请按供应商实际提供的名称修改；整理模型留空时只运行本地整理。

- 接口启用后，提取会发送经过滤的 Air 对话内容与工具摘要，模型辅助整理会发送同一范围内的候选记忆，向量服务会收到记忆正文和主动 MCP 检索词。未配置接口时上述数据都不出本机。
- 面板配置写入数据目录的明文 `model.json`，密钥不进入 SQLite、配置回读、CLI 配置或日志。地址不变时留空密钥可沿用旧值；清空地址会停用服务并删除对应密钥。修改后已运行的独立进程需要重启读取。也可用 `AIR_MEMORY_BASE_URL`、`AIR_MEMORY_API_KEY`、`AIR_MEMORY_EMBEDDING_URL`、`AIR_MEMORY_EMBEDDING_MODEL`、`AIR_MEMORY_EMBEDDING_KEY` 在启动时配置；指定任一环境基址时，面板不能覆盖接口设置。
- 远端请求共用 UTC 自然小时与自然日预算，默认各 32,000 和 180,000 Token。按输入字节、协议开销与最大输出保守预留，失败不退款；任一预算为 0 会暂停远端调用，超额任务下一小时重新检查。任务保留期为七天，结束或最终失败后清空对话载荷；停用自动提取或整理会取消相应任务。
- 管理者和能读取数据目录的本机账户属于信任边界。数据库与文件使用本机文件权限，未做静态加密；请限制目录访问，勿放入仓库或分享。过滤器会在入队和保存前筛除常见凭据、令牌、私钥与环境变量模式，但无法识别所有敏感信息。`admin.token` 与 `host.token` 只应留在本机数据目录。

## 构建、发布与验证

发布机需要 Go 1.27.1 与 Node 24；用户机器只需运行单个 Go 二进制。

```sh
npm ci --ignore-scripts
npm run bundle
```

`npm run bundle` 强制 `CGO_ENABLED=0`，把 Noto Sans SC Variable 字体及其 `LICENSE` 复制进 `web/fonts/` 并嵌入二进制，然后只输出：

- `dist/<GOOS>-<GOARCH>/air-memory`（Windows 为 `air-memory.exe`）
- `dist/<GOOS>-<GOARCH>/SHA256SUMS`（仅对应二进制的 SHA-256）

脚本会清空目标平台目录并断言二进制小于 25 MiB（25×1024×1024 字节）。输出目录不再包含插件清单或槽位 HTML。交叉编译时先设置 `GOOS`、`GOARCH`；Unix 制品须保留或恢复可执行位。分发时只取这两个文件，不要分发整个 `dist/`，其中包含本地测试临时目录与验证截图。

```sh
go mod verify
go vet ./...
go test -count=1 ./...
go test -race ./...       # 需要 CGO_ENABLED=1 与 gcc；分发仍使用 CGO_ENABLED=0
npm run smoke
```

`npm run smoke` 会先执行打包，再用本机 Chrome（可用 `CHROME_BIN` 指定）与 Playwright 直接打开独立的 `/ui/`，不模拟宿主 iframe 或 hook。测试在独立临时目录、随机空闲端口和 `AIR_MEMORY_AIR_DB=off` 下启动服务，禁用真实数据；覆盖明暗主题、320/420/820 宽度、空/错/截断状态、管理编辑与遗忘、撤权恢复、图谱、模型接口、键盘操作、复制、日志回滚、减少动效与动效关键帧，截图保存在 `dist/proof-standalone/`。自动提炼与做梦后端由 Go 测试覆盖，浏览器测试通过设置空闲时间触发一次本地做梦来验证日志与回滚。
