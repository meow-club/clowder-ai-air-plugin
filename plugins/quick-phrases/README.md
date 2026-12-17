# 快捷用语

在输入框工具栏打开「快捷用语」。按分类或关键字查找，选中短语后由宿主在当前选区插入文本。发送和撤销由原输入框处理。导入前可先导出自己的 JSON 备份。单条插入不超过 8,000 个字符，整个短语库不超过 1 MiB。

W5 使用隔离的 iframe。看到暂存提示时，关闭面板或插入短语前请先将导出的 JSON 另存为本地文件，下一次可以导入。浏览器允许本地存储时，也可以单独打开 `dist/index.html` 整理短语。独立页面没有输入框授权。

在仓库根目录执行 `npm ci`，再执行 `npm --prefix plugins/quick-phrases run build` 和 `npm --prefix plugins/quick-phrases test`。
