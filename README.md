# PersonalAgent

> **Local-First、单二进制部署、事务安全型个人 Markdown 工作空间 Agent（Go + SQLite FTS5 + DeepSeek + React/Vite）**

完整系统架构图、状态机、时序图、三层自愈流水线与数据库 ER 图请参见架构单一事实来源：[docs/architecture.md](docs/architecture.md)。

---

## 核心特性

* **双阶段显式状态机（FSM）**：只读检索自动执行，所有文件写操作统一暂存至 `ChangeSet` 并挂起等待人工审批（HITL），绝不盲目篡改磁盘。
* **事务快照与字节级一键回滚**：提交前执行 SHA256 乐观锁校验（防外部并发修改）与原始文件快照备份（`~/.pagent/snapshots/`）；任一步异常自动逆向补偿，提交后随时可一键回滚。
* **严格的路径沙箱（Path Jail）**：拦截绝对路径、`../` 穿越、软链接逃逸及 `.git` / `.pagent` / `.env` 访问。
* **DeepSeek `deepseek-flash` 原生适配 + 三层容错自愈**：默认关闭 thinking 实现低延迟低成本，支持 UI 按需开启 thinking 并回传 `reasoning_content`；支持 Strict Mode 工具 Schema、429/5xx 指数退避重试与校验错误喂回自愈回路。
* **零外部中间件**：纯 Go SQLite（`modernc.org/sqlite`，零 CGO）统一持久化会话、全链路 Trace、事务记录与 Markdown FTS5 全文/反向链接索引，元信息存于 `~/.pagent/`，不污染你的笔记目录。
* **双模式 React 控制台**：支持本地 Live Go 后端模式（内嵌进单一二进制）与零后端静态 Playground 演示模式（可直接部署至 GitHub Pages / Vercel）。

---

## 快速开始

### 1. 构建单二进制（含内嵌 React 控制台）
```bash
cd web && npm install && npm run build
cd .. && go build -o pagent.exe ./cmd/pagent
```

### 2. 配置 DeepSeek API Key 并启动
```powershell
$env:DEEPSEEK_API_KEY = "sk-your-key"
.\pagent.exe -app
```
* 也可以不设环境变量直接运行 `.\pagent.exe`，然后在控制台右上角 **设置** 中填入 DeepSeek API Key 并挂载本地 Markdown 目录。
* 加 `-app` 参数会以无浏览器地址栏的独立窗口形态打开工作台。

### 3. 前后端热更新开发模式
```bash
# 终端 1：启动 Go 后端 (127.0.0.1:8080)
go run ./cmd/pagent

# 终端 2：启动 React Vite 前端 (http://localhost:5173，自动代理 /api)
cd web && npm run dev
```

### 4. 构建零后端在线 Playground（部署 GitHub Pages / Vercel）
```bash
cd web && npm run build:demo
```
将生成的 `web/dist` 发布到 GitHub Pages 或 Vercel，即可获得永久免费、零服务器、不暴露 API Key 的公网 HTTPS 交互式展示链接。

---

## 运行测试
```bash
go test -v ./...
```
