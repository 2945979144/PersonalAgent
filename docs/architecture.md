# PersonalAgent 系统架构设计文档

> **文档地位**：本文档为 `PersonalAgent` 的**单一事实来源（Architecture Source of Truth）**。后续任何功能开发、接口调整或模块扩展，必须先同步更新本文档中的架构图与契约设计，再进行代码实现。

---

## 1. 项目定位与核心原则

**PersonalAgent** 是一个用 **Go** 编写的、**Local-First（本地优先）**、**单二进制交付** 的事务安全型个人工作空间 Agent。一期聚焦 **Markdown 个人知识库/文档工作空间**，提供从“检索、阅读、归纳”到“批量整理、标签修订、重命名归档”的完整闭环。

### 核心设计原则
1. **读自由、写受控（Transactional Safety）**：所有只读工具自动执行；所有磁盘写操作绝不直接落盘，而是进入变更暂存区（ChangeSet）生成 Unified Diff，经人工审批后通过快照备份（WAL）原子提交，且随时支持一键回滚。
2. **零外部中间件（Zero-Ops Local-First）**：不依赖 Redis、Kafka、MySQL 或独立向量数据库。并发调度使用 Go 原生并发原语，持久化与全文检索统一使用纯 Go 嵌入式 SQLite（`modernc.org/sqlite`，零 CGO 依赖），元数据统一存于用户主目录 `~/.pagent/`，不污染用户的 Markdown 目录。
3. **显式状态机与护栏（Deterministic Runtime）**：拒绝失控的裸循环。通过显式 FSM 管控生命周期，结合最大步数、Token 预算、死循环检测与三层结构化校验自愈，确保生产级可靠性。
4. **模型无关，默认极速低成本（Model-Agnostic）**：采用标准 OpenAI-Compatible 协议封装，默认接入 DeepSeek 最新极速模型 `deepseek-flash`（默认关闭 thinking 模式以降低延迟和成本，支持 UI 按需开启 thinking 并严格回传 `reasoning_content`）。
5. **前后端分离开发，单二进制发布**：Go 后端采用标准库 `net/http` 提供 REST + SSE 接口；前端采用 React + Vite，生产构建后通过 `//go:embed` 打包进单一 Go 可执行文件。

---

## 2. 系统全景架构图

```mermaid
flowchart TB
    subgraph Client ["前端控制台 (React + Vite, 生产环境 //go:embed 内嵌)"]
        UI_Chat["对话与任务流面板"]
        UI_Trace["实时 Trace / Token 消耗可观测面板"]
        UI_Diff["Diff 变更预览与逐条审批面板 (HITL)"]
        UI_Tx["事务历史与一键回滚面板"]
    end

    subgraph Transport ["接入层 (internal/server - Go 标准库 net/http)"]
        REST["REST API (工作空间 / 会话 / 审批 / 回滚 / 配置)"]
        SSE["SSE Event Stream (流式推送思考、工具调用、状态切换)"]
        Static["静态资源服务 (embed FS)"]
    end

    subgraph Runtime ["Agent 核心运行时 (internal/agent)"]
        Orch["Orchestrator (会话调度 / Per-Workspace 读写锁 / Context 取消)"]
        FSM["FSM Runner (显式状态机 + Agentic 多轮循环)"]
        Guard["Guardrails (步数上限 / Token 预算 / 死循环检测)"]
        CtxMgr["Context Manager (对话滑动管理 / 工具输出截断)"]
        Bus["In-Memory EventBus (事件广播至 SSE & 落盘)"]
    end

    subgraph Domain ["领域能力层"]
        LLM["LLM Provider (internal/llm)<br/>DeepSeek deepseek-flash / Strict Mode / 重试"]
        Tools["Tool Engine (internal/tool)<br/>强类型 Schema / 权限分级 / 3层自愈校验"]
        Sandbox["Path Jail (internal/sandbox)<br/>路径规范化 / 防穿越 / 防软链接逃逸"]
        Indexer["Markdown Indexer (internal/indexer)<br/>Frontmatter / 标题大纲 / 反向链接 / FTS5"]
        TxEngine["Transaction Engine (internal/tx)<br/>ChangeSet / Unified Diff / 快照备份 / 回滚"]
    end

    subgraph Storage ["本地存储层 (~/.pagent/)"]
        SQLite[("pagent.db (纯Go SQLite + WAL + FTS5)")]
        Snaps["snapshots/ (基于内容哈希的原始文件备份)"]
    end

    subgraph Workspace ["用户授权的本地工作空间"]
        MD["Markdown 文件目录 (受 Path Jail 保护)"]
    end

    UI_Chat <--> REST
    UI_Diff <--> REST
    UI_Tx <--> REST
    UI_Trace <-- SSE
    UI_Chat <-- SSE

    REST --> Orch
    SSE <-- Bus
    Orch --> FSM
    FSM --> Guard
    FSM --> CtxMgr
    FSM --> Bus
    FSM --> LLM
    FSM --> Tools

    Tools --> Sandbox
    Tools --> Indexer
    Tools --> TxEngine

    Sandbox --> MD
    Indexer --> SQLite
    Indexer --> MD
    TxEngine --> Snaps
    TxEngine --> SQLite
    TxEngine --> MD
    FSM --> SQLite
    Orch --> SQLite
```

---

## 3. Agent 双阶段显式状态机（FSM）

Agent 执行循环绝不是无约束的 `while True`，而是严格受控的状态流转。每个状态变更都会持久化到 SQLite 的 `runs` 表，并通过 EventBus 实时推送至前端。

```mermaid
stateDiagram-v2
    [*] --> Idle
    Idle --> Running: 用户发送消息 (创建 Run)

    state Running {
        [*] --> Reasoning: 组装上下文 & 调用 DeepSeek
        Reasoning --> ToolDispatch: 返回 tool_calls
        ToolDispatch --> ReadExecution: 只读工具 (fs_list / md_search / md_read)
        ToolDispatch --> StageMutation: 写操作工具 (patch / create / move_delete)
        ToolDispatch --> SelfCorrection: 参数校验失败 -> 包装 Error 喂回模型
        ReadExecution --> Reasoning: 工具结果写入上下文
        StageMutation --> Reasoning: 写入 ChangeSet 暂存区, 返回 Diff 摘要
        SelfCorrection --> Reasoning: 未超自愈上限 (<= 3次)
    }

    Running --> AwaitingUserInput: 调用 ask_user 澄清模糊意图
    AwaitingUserInput --> Running: 用户补充信息继续执行

    Running --> AwaitingApproval: 探索结束且 ChangeSet 非空 (挂起等待审批)
    AwaitingApproval --> Running: 用户拒绝并附带修改意见 (重新规划)
    AwaitingApproval --> Committing: 用户批准 (支持全部或逐条勾选)
    AwaitingApproval --> Cancelled: 用户直接放弃本次变更

    Running --> Completed: 探索结束且无写操作 (直接问答 / 检索总结)
    Running --> Failed: 触发护栏熔断 (超步数/超预算/死循环/API不可恢复错误)
    Running --> Cancelled: 用户手动点击停止 (context.Cancel)

    Committing --> Completed: 快照备份完成 + 变更全部原子落盘
    Committing --> RolledBack: 落盘中途发生 I/O 异常或哈希冲突 -> 自动逆向补偿

    Completed --> RolledBack: 用户事后点击一键回滚 (Rollback Tx)
    RolledBack --> [*]
    Failed --> [*]
    Cancelled --> [*]
```

---

## 4. 核心执行与事务回滚时序图

下图展示了典型的 Markdown 整理任务从发起、Agentic 多轮探索、暂存变更、人工审批落盘，到事后一键回滚的完整交互时序：

```mermaid
sequenceDiagram
    actor User as 用户 (React UI)
    participant API as HTTP / SSE Server
    participant Orch as Orchestrator + FSM
    participant LLM as DeepSeek API (deepseek-flash)
    participant Tool as Tool Engine + Sandbox
    participant Tx as Transaction Engine
    participant DB as SQLite (~/.pagent/pagent.db)
    participant FS as 本地 Markdown 目录

    User->>API: POST /api/sessions/{id}/messages ("整理 Go 并发笔记并加标签")
    API->>Orch: 启动异步 Run (绑定 context.WithCancel)
    API-->>User: SSE 连接建立，实时推送 Run 事件

    loop Agentic 多轮探索 (受 max_steps / token_budget 约束)
        Orch->>LLM: ChatCompletions (messages + tools + thinking开关)
        LLM-->>Orch: 返回 tool_calls (如 md_search / md_read)
        Orch->>DB: 写入 run_steps Trace & Usage
        Orch-->>User: SSE 推送 tool_start / tool_end 事件
        Orch->>Tool: 执行只读工具 (Path Jail 校验)
        Tool->>DB: 查询 FTS5 索引
        Tool->>FS: 安全读取目标文件
        Tool-->>Orch: 返回截断/结构化后的结果
    end

    Note over Orch,Tx: 阶段二：模型决定修改文件，调用写操作工具（不直接改盘）
    Orch->>LLM: 继续推理
    LLM-->>Orch: 返回 tool_calls (md_stage_patch / fs_stage_move_or_delete)
    Orch->>Tool: 参数校验 + Path Jail + 读取原文件计算 SHA256
    Tool->>Tx: 计算 Unified Diff，写入 Pending ChangeSet
    Tx->>DB: 持久化 tx_changesets & tx_items
    Tool-->>Orch: 返回暂存成功与 Diff 摘要

    Orch->>LLM: 汇总变更说明
    LLM-->>Orch: 返回最终自然语言说明 (无更多 tool_calls)
    Orch->>DB: Run 状态更新为 AWAITING_APPROVAL
    Orch-->>User: SSE 推送 approval_required + 完整 Diff 列表

    Note over User,FS: 阶段三：人类审批 (HITL) 与事务落盘
    User->>API: POST /api/transactions/{tx_id}/approve (附带勾选的 item_ids)
    API->>Tx: 获取 Workspace 写锁并执行 Commit
    Tx->>FS: 校验每个目标文件当前 SHA256 与暂存时一致 (乐观锁防并发篡改)
    Tx->>FS: 将受影响的原始文件备份到 ~/.pagent/snapshots/{tx_id}/
    Tx->>FS: 按顺序执行文件写入/移动/删除
    alt 全部成功
        Tx->>DB: 更新 tx_changesets = COMMITTED，触发增量更新 FTS5 索引
        API-->>User: 返回提交成功 (附带 tx_id)
    else 任一步失败
        Tx->>FS: 从 snapshots 自动逆向恢复已修改文件
        Tx->>DB: 更新 tx_changesets = ROLLED_BACK
        API-->>User: 返回失败详情与已安全回滚提示
    end

    Note over User,FS: 阶段四：事后随时一键回滚
    User->>API: POST /api/transactions/{tx_id}/rollback
    API->>Tx: 读取 tx_items 与 snapshots 备份，逆向还原磁盘状态
    Tx->>DB: 更新 tx_changesets = ROLLED_BACK，刷新索引
    API-->>User: 返回回滚成功
```

---

## 5. DeepSeek API 接入规范与三层结构化校验/自愈机制

### 5.1 DeepSeek 调用策略（基于官方最新规范）
* **默认模型**：`deepseek-flash`（支持 1M 上下文、Tool Calling、Strict Mode 与 Prompt Cache）。
* **极速模式（默认）**：请求体显式携带 `"thinking": {"type": "disabled"}`，降低首字延迟与 Token 成本。
* **深度思考模式（前端按需切换）**：携带 `"thinking": {"type": "enabled"}`；Go 消息结构体必须显式建模 `ReasoningContent string`，并在同一轮 Agentic Tool Calling 历史中**原样回传 `reasoning_content`**，避免 API 报 `400 Bad Request`。
* **Strict Mode 约束**：配置支持 `https://api.deepseek.com/beta`，所有 Tool Schema 声明 `"strict": true` 与 `"additionalProperties": false`，从模型解码阶段锁死 JSON 结构。

### 5.2 三层容错与自愈流水线

```mermaid
flowchart LR
    Req["发起 LLM 请求"] --> L1{"Layer 1: 传输层重试<br/>(429 / 5xx / 超时)"}
    L1 -->|"可重试错误 (<=3次)"| Backoff["指数退避 + Jitter"] --> Req
    L1 -->|"400/401 或超限"| Fail["标记 Run Failed"]
    L1 -->|"HTTP 200"| Parse["提取 tool_calls / content"]

    Parse --> L2{"Layer 2: Go 强类型校验<br/>(JSON解码 / 字段校验 / Path Jail)"}
    L2 -->|"校验通过"| Exec["执行 Tool 确定性管道"]
    L2 -->|"JSON残缺 / 缺字段 / 路径越界"| L3{"Layer 3: 语义自愈回路<br/>(单任务校验错误 <=3次?)"}

    Exec -->|"业务执行失败 (如 old_text 未匹配)"| L3
    Exec -->|"成功"| Ok["写入 tool 结果 -> 下一轮推理"]

    L3 -->|"未超限"| Feed["包装精准 Error Message<br/>作为 role=tool 喂回模型"] --> Req
    L3 -->|"超过上限 / 死循环"| Trip["Guardrail 熔断停止"]
```

---

## 6. 本地存储与数据库 ER 图

所有运行时数据存储在用户主目录 `~/.pagent/` 下，零外部数据库依赖：
```text
~/.pagent/
├── config.yaml              # 全局配置 (DeepSeek API BaseURL / Model / 预算默认值)
├── pagent.db                # SQLite 主库 (WAL 模式 + FTS5 全文检索)
└── snapshots/
    └── <tx_id>/             # 事务提交前的原始文件快照与回滚清单
```

### SQLite 核心数据模型（ER 图）

```mermaid
erDiagram
    workspaces ||--o{ sessions : "contains"
    workspaces ||--o{ md_documents : "indexes"
    sessions ||--o{ messages : "has"
    sessions ||--o{ runs : "executes"
    runs ||--o{ run_steps : "traces"
    runs ||--o| tx_changesets : "proposes"
    tx_changesets ||--o{ tx_items : "contains"

    workspaces {
        string id PK
        string name
        string root_path UK
        datetime created_at
        datetime updated_at
    }

    sessions {
        string id PK
        string workspace_id FK
        string title
        string thinking_mode "disabled | enabled"
        datetime created_at
        datetime updated_at
    }

    messages {
        string id PK
        string session_id FK
        string run_id
        string role "system | user | assistant | tool"
        text content
        text reasoning_content "Thinking 模式必须保留回传"
        text tool_calls_json
        string tool_call_id
        datetime created_at
    }

    runs {
        string id PK
        string session_id FK
        string status "running | awaiting_input | awaiting_approval | committing | completed | failed | cancelled | rolled_back"
        string model
        int total_steps
        int prompt_tokens
        int cached_tokens
        int completion_tokens
        int duration_ms
        text error_message
        datetime created_at
        datetime finished_at
    }

    run_steps {
        string id PK
        string run_id FK
        int step_index
        string step_type "llm_call | tool_call | validation_retry | approval"
        string tool_name
        text input_json
        text output_text
        string status "ok | error"
        int duration_ms
        datetime created_at
    }

    tx_changesets {
        string id PK
        string workspace_id FK
        string run_id FK
        string status "pending | committed | rejected | rolled_back"
        text summary
        datetime created_at
        datetime committed_at
        datetime rolled_back_at
    }

    tx_items {
        string id PK
        string changeset_id FK
        string op_type "patch | create | move | delete"
        string source_path
        string target_path
        string base_sha256 "乐观锁: 暂存时原文件哈希"
        text staged_content "目标完整内容(patch/create)"
        text unified_diff "供前端渲染的 Diff"
        text backlink_warnings_json "移动/删除时检测到的引用文件"
        string snapshot_path "Commit前备份的原始文件路径"
        bool approved "支持前端逐条勾选"
        string apply_status "pending | applied | skipped | reverted"
    }

    md_documents {
        string id PK
        string workspace_id FK
        string rel_path
        string content_sha256
        int64 mtime_unix
        text frontmatter_json
        text headings_json
        text links_json
        datetime indexed_at
    }
```

> 注：除上述 8 张业务表外，同时建立 SQLite `FTS5` 虚拟表 `md_fts(workspace_id, rel_path, title, tags, body)` 用于毫秒级全文与标题检索，由 `internal/indexer` 在启动和事务提交后自动增量同步。

---

## 7. 核心原语 Tools 契约规范（9 个高内聚通用工具）

底层工具保持 100% 领域无关与高内聚；垂直业务能力（如面试复盘、题库溯源、弱项抽查）全部通过 **Progressive Disclosure（渐进式披露：`load_skill`）** 与 Local AppConfig 声明式 Skill 块热插拔实现，**不引入会破坏 Prompt Cache 的独立前置 LLM 路由器**。

| 工具名 | 风险级别 | 核心职责 | 内部确定性 Workflow |
| :--- | :--- | :--- | :--- |
| `fs_list` | `READ_ONLY` | 列出工作空间目录树、文件大小与修改时间 | Path Jail 校验 → 受限深度扫描（忽略 `.git`/隐藏目录）→ 返回截断后的树结构 |
| `md_search` | `READ_ONLY` | 按关键词、标签或标题搜索 Markdown 文档 | 触发轻量增量索引校验 → 查询 SQLite FTS5 → 返回匹配片段与路径列表（限 Top-K） |
| `md_query_meta` | `READ_ONLY` | 按 Frontmatter 元数据（`tag`/`category`/`mastery`/`status`/目录前缀）做 100% 确定性筛选 | 触发轻量增量索引校验 → 查 SQLite `md_documents` 并精确匹配 JSON 字段 → 返回命中文档清单与元信息 |
| `md_read` | `READ_ONLY` | 读取单个 `.md` 全文、指定行区间或仅读 Frontmatter + 标题大纲 | Path Jail 校验 → 文件类型与大小校验 → 按模式切片返回（防撑爆上下文） |
| `load_skill` | `READ_ONLY` | **Progressive Disclosure**：按需加载 Local AppConfig 中注册的能力分块完整 SOP 指令 | 从 `config.Manager` 实时读取启用态 Skill → 返回完整 SOP 指令注入上下文（Trace 可观测） |
| `ask_user` | `INTERACTIVE` | 需求有歧义时向用户发起结构化澄清问题 | 写入挂起问题 → 状态机切至 `AWAITING_USER_INPUT` → SSE 通知前端 |
| `md_stage_patch` | `MUTATING` (暂存) | 局部文本替换（`old_text` → `new_text`）或修改 YAML Frontmatter | Path Jail 校验 → 读基线内容+算 SHA256 → 校验唯一匹配 → 内存应用补丁 → 生成 Unified Diff → 写 `tx_items` |
| `fs_stage_create` | `MUTATING` (暂存) | 暂存新建 Markdown 文档或汇总报告 | Path Jail 校验 → 校验目标不存在 → 生成新增 Diff → 写 `tx_items` |
| `fs_stage_move_or_delete` | `MUTATING` (暂存) | 暂存文件重命名、移动或删除 | Path Jail 校验 → 校验源文件存在+算 SHA256 → 查 `md_documents` 反向链接生成警告 → 写 `tx_items` |

---

## 8. 前端控制台架构与双模式展示设计

### 8.1 双一级视图控制台架构
前端采用 **React + TypeScript + Vite + Tailwind CSS**，顶部提供两个一级导航页面：

1. **工作台（Workbench — 三栏式布局）**：
   * **顶部状态栏**：工作空间路径与 FTS5 索引状态、当前激活模型与“深度思考”开关、Run 状态徽章、实时 Token 与费用估算、一键中止按钮。
   * **左侧导航栏**：文件树（带 `[M]/[A]/[D]/[R]` 暂存徽标）、会话列表、事务与回滚历史。
   * **中间主交互区**：自然语言对话流、可折叠 `reasoning_content` 思考块、内联工具调用卡片与 `ask_user` 澄清卡。
   * **右侧检查器**：红绿 Unified Diff 逐条审批 Tab + 实时执行 Trace Tab。
2. **配置中心（Local AppConfig — 独立管理页）**：
   * 模拟 AWS AppConfig 的本地化动态配置中心，后端每次启动自动加载 `~/.pagent/config.yaml` 并维护配置版本号与历史快照（`~/.pagent/config_history/`）。
   * **模型 Profile 管理**：配置多个模型条目（默认预置 `deepseek-flash`、`deepseek-v4-pro`），随时自由新增任意 OpenAI-Compatible 模型 ID，无需改动代码；支持调上游 `GET /models` 拉取账号真实可用模型并一键选用。
   * **完整 System Prompt 与 Modular Skills 热配置（Progressive Disclosure）**：将完整 `system_prompt` 与声明式 `skills` 能力分块（内置 `interview_ingest` / `interview_recall` / `interview_drill`）纳入 AppConfig，常驻前缀仅注入极简 Skill 目录保住 Prompt Cache，命中场景时由 `load_skill` 按需加载完整 SOP；支持版本发布与一键回滚，零重启生效。
   * **运行时护栏与扩展特性开关（Guardrails & Feature Flags）**：动态调整 `max_steps`、`max_token_budget`、`max_validation_retries`、`max_loop_repeats` 及自定义扩展键值，保存后**零重启热生效**。
   * **配置版本历史与热重载**：支持从磁盘主动 Reload，或一键回滚到历史配置版本。

### 8.2 双运行模式抽象（`AgentClient`）
前端所有数据读写和实时事件流统一通过 `AgentClient` 接口抽象，一套代码支持两种部署形态：

```mermaid
flowchart LR
    UI["React 三栏式控制台 UI"] --> Interface["AgentClient 接口抽象"]
    Interface -->|"本地 Live 模式 (默认)"| Http["HttpAgentClient<br/>REST API + SSE 直连本地 Go 后端"]
    Interface -->|"在线 Playground 模式 (VITE_DEMO_MODE=true)"| Demo["DemoAgentClient<br/>浏览器内存虚拟工作空间 + 预录制回放引擎"]
    Http --> GoBackend["Go 单二进制 (//go:embed 托管)"]
    Demo --> GHPages["GitHub Pages / Vercel (免费公网 HTTPS 展示)"]
```

### 8.3 核心 REST API 与 SSE 事件契约
* `GET /api/health` — 健康检查与当前激活模型状态
* `GET/PUT /api/appconfig` — 获取/发布新版 Local AppConfig（自动递增版本号、落盘备份并热更新运行时）
* `POST /api/appconfig/reload` — 主动从磁盘 `~/.pagent/config.yaml` 热重载配置
* `GET /api/appconfig/history` & `POST /api/appconfig/rollback` — 查看历史配置快照并一键回滚
* `POST /api/appconfig/models` — 使用当前或指定 BaseURL/APIKey 调用上游 `GET /models` 拉取账号真实可用模型列表
* `GET/POST/DELETE /api/workspaces` — 管理授权的本地 Markdown 工作空间
* `GET /api/fs/browse?path=...` & `POST /api/fs/mkdir` — 本地盘符/目录可视化浏览与新建目录（供前端工作空间选择器使用）
* `GET /api/workspaces/{id}/files` & `GET /api/workspaces/{id}/file?path=...` — 获取文件树与安全读取预览
* `POST /api/workspaces/{id}/reindex` — 触发 Markdown FTS5 增量重建索引
* `GET/POST /api/workspaces/{id}/sessions` — 会话管理
* `GET /api/sessions/{id}/messages` & `POST /api/sessions/{id}/messages` — 拉取历史并启动新 Run（返回 `run_id`）
* `POST /api/runs/{id}/cancel` & `POST /api/runs/{id}/reply` — 取消运行 / 回答 `ask_user` 澄清问题
* `GET /api/runs/{id}/events` (**SSE**) — 实时推送 `run_status`, `thinking_delta`, `content_delta`, `tool_start`, `tool_end`, `validation_retry`, `approval_required`, `user_input_required`, `run_done`, `run_error`
* `GET /api/runs/{id}/steps` — 获取完整 Trace 步骤详情
* `GET /api/workspaces/{id}/transactions` — 事务历史列表
* `GET /api/transactions/{id}` — 获取指定 ChangeSet 及所有 `tx_items` 与 Unified Diff
* `POST /api/transactions/{id}/approve` — 批准指定 `item_ids` 并执行快照 + 原子提交
* `POST /api/transactions/{id}/reject` — 拒绝变更并可选附带反馈触发重规划
* `POST /api/transactions/{id}/rollback` — 对已提交事务执行一键回滚

---

## 9. 工程目录结构规范

```text
PersonalAgent/
├── cmd/
│   └── pagent/              # 程序入口 (启动 HTTP/SSE 服务、配置加载、优雅退出)
├── internal/
│   ├── config/              # 配置加载 (~/.pagent/config.yaml + 环境变量)
│   ├── storage/             # SQLite 初始化、Schema 迁移、Repository 实现
│   ├── sandbox/             # Path Jail 路径沙箱 (严防穿越与软链接逃逸)
│   ├── indexer/             # Markdown 解析器 (Frontmatter/大纲/双链) + FTS5 增量索引
│   ├── llm/                 # LLM Provider 接口、DeepSeek 实现、指数退避重试
│   ├── tx/                  # 事务引擎 (ChangeSet 暂存、Unified Diff、快照 Commit、Rollback)
│   ├── tool/                # Tool Registry、强类型参数校验、7 个核心原语工具
│   ├── agent/               # Orchestrator (Workspace锁)、FSM 状态机、Guardrails、EventBus
│   └── server/              # Go net/http 路由、SSE 推送、//go:embed 静态前端托管
├── web/                     # React + Vite + TypeScript 控制台前端源码
├── docs/
│   └── architecture.md      # 本架构设计文档 (Single Source of Truth)
├── go.mod
└── go.sum
```

---

## 10. 演进路线边界（严格区分 P0 与后续扩展）

* **P0（一期核心闭环 — 当前目标）**：
  * 完成上述架构中全部核心模块：SQLite 存储、Path Jail、Markdown FTS5 索引、DeepSeek `deepseek-flash` Provider（含三层校验自愈）、7 个核心 Tools、事务 Diff 审批与快照回滚、Go HTTP/SSE 后端、React + Vite 控制台。
* **P1（增强体验与数据能力）**：
  * 新增 PDF/CSV/Excel 读取与只读 SQLite 分析工具（覆盖账单与报表分析）；
  * 引入用户个人归档偏好记忆（`memories` 表）；
  * 移动/重命名文件时支持一键联动生成“修复反向链接”的补丁项；
  * 生产构建脚本：将 `web/dist` 通过 `//go:embed` 打入单个 Go 可执行文件。
* **P2（工程化与开源/求职包装）**：
  * 实现 LLM VCR 录制/回放 Mock Provider（零成本 CI 单测与无 Key 演示模式）；
  * 构建 `cmd/eval` 自动化评测套件（输出准确率、耗时、Token 成本量化报告）；
  * 可选接入 MCP（Model Context Protocol）客户端以扩展外部工具生态。
