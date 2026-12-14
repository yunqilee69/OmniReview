# OmniReview

自托管的 AI 代码审查管理器。审查引擎用 [Alibaba OpenCodeReview](https://github.com/alibaba/open-code-review)（`ocr`），本项目补的是它缺的那一层：**PR 语义、幂等、覆盖率暴露、严重度门禁、中断续跑、评论回写**。

```
PR 事件 ──► serve（秒回 202）──► review_task 表 ──► 执行器（spawn ocr）──► PR 评论 / IM 通知
             面板 API + 页面 + 执行器        │
                                             └─► 结构化结果（供下游智能体消费）
```

## 它解决什么

`ocr` 是一个**命令行 job**，不是服务。它自己搞不定这些东西：

| 问题 | omni 的做法 |
|---|---|
| PR 的 base/head 语义 | 网关侧显式算 `merge-base(base, head)`，避免把无关提交算进审查范围 |
| webhook 10 秒超时 vs 单次最久 45 分钟 | 入队后由执行器异步跑，入口只做一次数据库写入 |
| 同一次 push 被 webhook 和轮询各发现一次 | `UNIQUE(project_id, dedupe_key)`，谁先来谁建任务 |
| 一个 PR 越审越多份摘要评论 | 摘要评论带 marker，重跑 `PATCH` 更新而不是新增 |
| 行号不在 diff 内导致 GitHub 422 | 解析 patch 算出可评论行，落不进去的降级进摘要 |
| AI 评论没人看（实测采纳率 0.9%–19.2%） | 只把 critical/high 打成行内评论，其余折叠；同一缺陷去重 |
| 审查失败看不出原因 | 保留 `retry_report` / `coverage` / `manifest`，面板直接展示 |
| 中断 = 白跑一遍 | SIGTERM 让 ocr 收尾落盘 + 保留 session，可 `--resume` 续跑 |

## 部署形态

**一个镜像，一个进程**。`serve` 同时承担入口、面板与审查执行器：

| 组件 | 职责 |
|---|---|
| `serve` | webhook 入口、面板 API 与页面、审查执行器（认领队列 → spawn ocr → 收结果 → 回写） |
| `ocr` 子进程 | **一个任务一个**。审查本身仍然完全由它做，我们只负责起、等、收 |

执行器跑在 serve 里，所以升级面板、重启容器会中断正在跑的审查；换来的是少一个进程、少一种「面板正常但没人干活」的状态。进程崩溃留下的残局由启动时的认领逻辑处理（见下）。

**OCR 不是第二个容器**。它是一个 `exec.Command` 子进程，落在 serve 的信任域里——把它拆进独立容器就得挂 `docker.sock`，等于把宿主机 root 交给一个会跑 LLM 的进程。

并发默认 1（`OMNIREVIEW_WORKER_CONCURRENCY`），一次审查就是一个 ocr 子进程，放开之前先想想机器内存和 token 预算。

### 快速开始

```bash
cp .env.example .env      # 填 OMNIREVIEW_WEBHOOK_SECRET 等
docker compose up -d --build

# 打开面板
open http://127.0.0.1:7788
```

首次启动会在 `./data/master.key` 生成主密钥。**这个文件丢了，数据库里的所有令牌都解不开**，请一并备份。

### 本地开发

```bash
make build
./omnireview doctor                 # 自检：ocr / git / 数据库 / 凭据
./omnireview serve                  # 入口 + 面板 + 执行器，一个就够
```

## 配置

分两层，界线很清楚：

- **审查规则** → 放仓库里的 `.opencodereview/rule.json`，进 git、可 review、可版本化
- **运维配置** → 放面板（数据库），因为里面是密钥：访问令牌、webhook 地址、门禁阈值

启动层用环境变量（见 `omnireview help`），容器化时不需要烘焙 yaml。

### 一个项目要配什么

| 字段 | 说明 |
|---|---|
| `repo_url` | 克隆地址。内网裸仓库、GitHub、GHE 都行 |
| `access_token` | 仓库读写令牌，落库前 AES-256-GCM 加密 |
| `llm_profile_id` | 指向一份 LLM 配置（每项目可以不同模型） |
| `effort` | `low`/`medium`/`high`，直接决定 ocr 的审查轮数与超时（15/30/45 分钟） |
| `concurrency` | 子任务并发，**建议 2**；默认 8 会打爆 provider 限流 |
| `report_severity` | ≥ 此级别才回写**行内评论**（默认 `high`） |
| `notify_severity` | ≥ 此级别才发 **IM 通知**（默认 `high`） |
| `dispatch_json` | 分发渠道，见下 |

```jsonc
[
  {"channel": "pr_summary",      "enabled": true},
  {"channel": "pr_line_comment", "enabled": true},
  {"channel": "wecom",  "url": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...", "enabled": true},
  {"channel": "webhook","url": "http://127.0.0.1:9000/fix", "secret": "hmac-key", "enabled": false}
]
```

> 注意：**严重度门禁只在分发阶段生效**，所有 finding 都会入库。所以调阈值不需要重跑审查（重跑要烧 token）。

## 审查规则是怎么进去的

提示词由 ocr 自己拼装，本项目只注入参数。一次请求的实际结构是两条 message：

```
messages[0] role=system   2571 字符   全局固定（角色 / 怎么读 diff / 必须调 task_done）
messages[1] role=user     每次渲染：
    <other_changed_files>  同批次其他改动文件（只给名字）
    <review_files>         本组文件的 unified diff
    Current time in the real world: ...
    <user_task>
      ### Requirement Background (Optional)   ← --background 落这里
      ### Review Checklist                    ← 规则落这里
      Now please review the code changes ...
```

所以要区分三件事：

| 段 | 是否按项目变 | 怎么定制 |
|---|---|---|
| system prompt | 不变，全局唯一 | 改不了（写死在 ocr 里） |
| **Review Checklist** | **按文件路径变，不按项目变** | `.opencodereview/rule.json` |
| Requirement Background | 每次不同 | 面板里发起审查时填 |

### 语言规则不用配，自动按路径匹配

内置 70 份规则按 glob 命中，互相独立：

```
a.py        → **/*.{py,pyi,ipynb}      rule_docs/python.md
b.go        → **/*.go                   rule_docs/go.md
C.java      → **/*.java                 rule_docs/java.md
mapper.xml  → **/*{mapper,dao}*.xml     rule_docs/mapper_dao_xml.md   ← MyBatis 专用
pom.xml     → **/pom.xml                rule_docs/pom_xml.md
app.ts      → **/*.{ts,js,tsx,jsx,...}  rule_docs/ts_js_tsx_jsx.md
```

一个 Java 仓库里混着 Java + MyBatis XML + SQL + workflow yml 时，**同一次审查会同时应用 4 套不同清单**。这比「一个项目一套规则」更准确，所以 Python / Java / Go 三个项目不需要任何配置差异。

### 项目规则

语言规则自动生效。**这个项目自己的规范**在项目详情里维护，不在配置页：

```
项目详情 → 审查规则     ← 一条规则 = 一个 glob + 一段 Markdown
           勾选后导出   ← 只导出勾中的条目，不是一次性全量
           导入         ← 整包校验后追加成这个项目的副本
```

规则归项目所有。导入导出是快照：改源项目不会改到已经导入的项目。
同一实例里要复用，也是导出再导入，不做活引用。

条目字段：

| 字段 | 说明 |
|---|---|
| `name` | 名称 |
| `path_glob` | 作用范围，相对仓库根，如 `**/*.java`；留空等于 `**/*` |
| `content` | Markdown 规则条目，会拼进 `<user_task>` 的 Review Checklist |
| `merge_system_rule` | `true` 叠加在内置规则之上（默认）；`false` 替换内置 |
| `enabled` | 停用后不进合并结果，但保留定义 |

项目详情还有「查看内置默认规则」：枚举 ocr 自带的规则（pattern + 完整正文），
可以点「以此为底新建」把某条内置规则复制成这个项目的一份再改。

两个入口的取舍不变：**仓库 `.opencodereview/rule.json`** 适合随代码走的规范；
**项目规则**适合没权限改仓库、或规范不想进仓库的情况。项目一旦有启用的规则，
审查就会传 `--rule`，仓库那份随之失效（`Custom > Project > Global > Built-in`）。

已有部署里，启动时会把各项目当时勾选的全局规则抄进项目自己的表，只迁一次。
没被任何项目选用的旧条目不会自动出现在某个项目里。

项目上那个旧的 `rules_json` 大字段也会一并拆成上面这样的条目（复制成 `旧规则 · <glob>`，
`merge_system_rule` 原样保留），拆完就清空——留着会让同一条规则被叠第二遍，
也会让「改哪份才生效」重新变成猜谜。结构不合法的保持原样不清空，
让审查在合并规则时明确报错，而不是悄悄把用户唯一一份数据删掉。

面板上的「审查会传 --rule / 审查不传 --rule」来自
`GET /api/projects/{id}/rules/preview`，不是前端写死的判断：两边说的必须是同一件事。
预览把停用条目不列出，旧字段的残留会标成 `source: legacy_rules_json`；
`error` 非空表示规则本身不合法，审查会直接失败。

### 思考强度

模型配置里可以定义多个**思考强度档位**，每档是一段原样合并进请求体的参数：

```jsonc
[
  {"label": "关闭", "extra_body": {"reasoning_effort": "none"}},
  {"label": "高",   "extra_body": {"reasoning_effort": "high", "top_k": 5}}
]
```

不同提供商开关不同，所以做成「名字 + 任意 body 片段」而不是硬编码 low/medium/high：
OpenAI 兼容端点用 `reasoning_effort`，Anthropic 用 `thinking`。配置页有一键套用
OpenAI 四档预设。项目里选「模型 + 思考强度」，未选档位时用模型的默认档位。

> **实现要点**：`extra_body` 只能经 `<OCR_HOME>/config.json` 注入。实测一旦设了
> `OCR_LLM_*` 环境变量，整个 `llm` 配置块会被短路，`extra_body` 就不再生效。
> 所以本项目不用 `OCR_LLM_*`，而是给**每个项目一个专属 OCR_HOME**
> （`data/ocr-home/<projectID>/`），把端点、token、模型、思考强度一起写进那里的
> `config.json`（0600）。顺带还带来两个好处：会话按项目隔离（`--resume` 不会串项目），
> 不同项目可以用不同模型和档位。

### 一个必须防的坑

ocr 对 **JSON 语法错误**会报错，但对 **结构写错（字段名错、层级错）是静默忽略**：
规则无声退回内置，你以为生效了，其实什么都没加。所以本项目在保存时就校验
（`ocr.NormalizeRuleJSON`，拒绝未知字段、空 rules、缺 path/rule），
并提供干跑校验：

```bash
POST /api/projects/{id}/rules/check
{ "rules_json": "...", "files": ["src/A.java", ".github/workflows/ci.yml"] }
→ { "matches": [{ "file": "src/A.java", "source": "Custom (--rule)", "pattern": "**/*.java" },
                { "file": ".github/workflows/ci.yml", "source": "System built-in", ... }] }
```

`source` 是 `System built-in` 就说明规则没命中，回头检查 glob。

## 面板

React 18 + Ant Design 5 + TypeScript + Vite。三个一级页面：

| 页面 | 内容 |
|---|---|
| **项目** | 卡片式项目列表（每张卡显示最近一次审查的状态与发现数）→ 点进项目详情 |
| **日志** | 全部审查任务的查询页：项目 / 状态 / 类型 / 日期区间过滤，分页，点行看详情 |
| **配置** | 模型（含思考强度档位）、Webhook、新建项目默认值 |

项目详情里可以直接发起审查：

- **按分支**：选基线 + 目标分支，范围算成 `merge-base(基线, 目标)..目标`，基线分支上的无关提交不会混进来
- **按 MR**：选一个开放的 MR 或手填号码，后端向 GitHub 取该 MR 的 base/head 提交
- 发起时还能填**本次审查的补充信息**，会作为 `--background` 传给 ocr

### 前端开发

```bash
cd web && npm ci
npm run dev          # 起 Vite dev server，/api 与 /webhook 自动代理到 127.0.0.1:7788
                     # 另开一个终端跑 ./omnireview serve
npm test             # vitest + jsdom + @testing-library（改交互必须补用例）
```

构建产物直接落到 `internal/webui/dist/`，再由 `go:embed` 打进二进制——**运行期不需要 Node**。

| 场景 | 做法 | 需要什么 |
|---|---|---|
| 日常开发 | `npm run dev` | 本机 Node |
| 出可执行文件 | `make web && make build` | 本机 Node（`dist` 已提交，改前端才需要） |
| 常规镜像 | `docker compose up -d --build` | 能拉 `node:22-alpine`（Dockerfile 里有 Node 阶段重建 dist） |
| 离线/内网镜像 | `docker compose -f docker-compose.prebuilt.yml up -d` | 只要本地有 `alpine`，用仓库里提交好的 `dist`，**连 Node 都不需要** |

代码分层：`web/src/api.ts` 是唯一的网络出口（含令牌注入与错误解包），
`web/src/types.ts` 与后端 JSON 一一对应——后端改字段名时这里会编译失败，这正是换到 TS 的收益。

### 把结果交给开发智能体

任务详情页有两处复制按钮，产出的是**可以直接粘贴给智能体**的 Markdown：

| 按钮 | 复制内容 |
|---|---|
| **复制全部问题** | 仓库名 + 提交范围 + 按严重度排序的全部发现（含当前代码与建议修改） |
| **复制需处理** | 只含 critical / high |
| 每条发现右侧的图标 | 只复制那一条 |

文本里刻意带了一句边界约束：**「只修改涉及的文件与行，不要重构无关代码；修改后运行测试」**——
没有它，智能体会顺手重构，改动面会失控。零发现时则改成「本次审查未发现问题，无需修复」，
不会给智能体派活。错误信息旁边也有复制按钮，便于把配置类问题原样贴出去。

> 复制用 `lib/clipboard.ts`：优先 `navigator.clipboard`，但它要求安全上下文，
> 而本项目常见部署是 `http://10.0.0.1:7788`，那里 API 不可用，所以保留了
> `execCommand` 回退——否则「复制」在真实环境里是坏的。

### 模型与思考强度

思考强度是**模型级**定义、**项目级**选择：

1. 配置页 → 模型 → 编辑：勾选该模型支持哪些档位（关闭/低/中/高 预设，或加自定义），
   每档对应一段原样合并进请求体的参数；再指定一个默认档位。
2. 项目 → 编辑：选了模型之后，「思考强度」下拉自动变成该模型支持的档位。

档位做成「名字 + 任意 body 片段」而不是硬编码 low/medium/high，因为各家开关不同：
OpenAI 兼容端点用 `reasoning_effort`，Anthropic 用 `thinking`。

## API

面板和管理接口都在 `/api` 下；配了 `OMNIREVIEW_ADMIN_TOKEN` 时需要 `Authorization: Bearer <token>`。

### 智能体接入（API 文档与 Skill）

运行中的服务直接提供文档：

- OpenAPI：`http://<host>:7788/docs/openapi.yaml`
- Agent 快速说明：`http://<host>:7788/docs/agent-skill.md`
- 可安装的 Skill 源文件：[`docs/skills/omnireview-review/SKILL.md`](docs/skills/omnireview-review/SKILL.md)

面板「配置 → 智能体 / API 接入」提供文档入口。给智能体安装 `omnireview-review` Skill 后，配置 `OMNIREVIEW_BASE_URL`、`OMNIREVIEW_PROJECT_ID`，以及服务要求时的 `OMNIREVIEW_ADMIN_TOKEN`。Skill 会指导智能体创建 PR/分支任务、轮询状态并读取结果；HTTP 202 仅表示已入队，不表示审查完成。

### 任务生命周期

```
POST /api/tasks         创建 → queued
GET  /api/tasks/{id}    查状态
GET  /api/tasks/{id}/result   取实际审查结果与信息
POST /api/tasks/{id}/cancel   中断（排队中=立即；执行中=置标记，数秒内终止子进程）
POST /api/tasks/{id}/retry    重试（清零重试计数、立刻排队；有 session 就接着它跑）
POST /api/tasks/{id}/resume   续跑（等价于 retry 的「带 session」形态，保留给 API 调用方）
POST /api/tasks/{id}/redispatch  只重发评论/通知，不重跑审查
```

创建任务：

```jsonc
// PR 审查（幂等键 = project + head_sha）
POST /api/tasks
{ "project_id": "prj_x", "kind": "pr_review", "pr_number": 12,
  "head_sha": "a1b2c3...", "base_ref": "master", "head_ref": "feat/x" }

// 分支范围审查（必须同时提供目标分支 ref 和基线分支 base_ref）
{ "project_id": "prj_x", "kind": "code_review", "ref": "feat/x", "base_ref": "master" }
// 任何任务都可以带 background，作为审查依据
// { "background": "这次是把租户字典和平台字典合并展示，重点看覆盖逻辑" }
```

服务端仅支持 **PR 审查**与**分支范围审查**。`code_review` 缺少 `ref` 或 `base_ref` 会被 API 以 400 拒绝；单提交和本地 workspace 审查不属于管理器的任务类型。

任务状态只有五种，由本项目持有（**不照抄 ocr 的 status**）：`queued` / `running` / `completed` / `failed` / `canceled`。

### 结果

`GET /api/tasks/{id}/result` 返回：

```jsonc
{
  "task":       { "status": "completed", "session_id": "...", "tokens": 22242, ... },
  "findings":   [ { "path", "start_line", "severity", "category", "content",
                    "existing_code", "suggestion_code", "fingerprint", "is_new" } ],
  "coverage":   { "selected": 8, "completed": 8, "failed": 0, "excluded": 0 },
  "incomplete_files": 0,
  "dispatches": [ { "channel": "pr_summary", "status": "ok" } ],
  "ocr":        { "summary": {...}, "manifest": {...}, "retry_report": {...} }
}
```

`coverage.incomplete_files > 0` 意味着**这次结论不代表全量代码**——面板和 PR 摘要都会显式警告，不要忽略它。

运行中的任务（`status=running`）还会多一个 `progress` 字段，给出 **bundle 级**进度：

```jsonc
"progress": {
  "phase": "reviewing",        // preparing | grouping | reviewing
  "bundles_total": 7,          // 语义分组后确定的审查单元数
  "bundles_done": 3,           // 组内所有文件都到终态的单元数
  "files_total": 29, "files_done": 12, "files_failed": 2
}
```

它回答的是「一共要审几个、已经跑完几个」——一次审查里 29 个文件会被语义分组
成若干 bundle 并发跑，只给「执行中」等于没有信息。

两个细节决定了它的可信度：

- **分组完成前 `bundles_total` 是 0**，此时只报 `phase=grouping`。不能编一个总数出来。
- **失败的文件也算「已处理」**（`files_failed`）。只数成功的话，有失败文件的任务进度
  会永远停在 100% 以下，看起来像卡死。

数据源是 ocr 自己写在 `<OCR_HOME>/<project>/sessions/` 下的 session JSONL（它本来就要写，
用来 `--resume`）。定位方式：`mtime ≥ ocr_started_at` **且** `session_start` 里的
`diffFrom/diffTo` 与本轮范围一致——只看时间会把同项目里手工跑的 ocr 或另一个任务算进来。
**解析失败一律降级为不返回该字段**：进度是锦上添花，不能因为它让 `/result` 变成 500。

### 辅助接口（面板用）

| 接口 | 用途 |
|---|---|
| `GET /api/projects/{id}/branches` | 列远端分支（`git ls-remote`，不产生本地副作用），供「按分支审查」选择 |
| `GET /api/projects/{id}/pulls` | 列开放中的 MR，供「按 MR 审查」选择；无令牌时返回空列表 + 说明 |
| `GET /api/settings` | 读运行期设置；密钥只回显掩码 |
| `POST /api/settings` | 改 webhook 密钥（传 `"generate"` 自动生成）、公开地址、GitHub 基址、新建项目默认值 |

`GET /api/tasks` 支持组合过滤：`project_id` / `status`（逗号分隔多值）/ `kind` / `since` / `until`（RFC3339）。

> 时间边界必须带小数秒。库里存的是 RFC3339Nano（`2026-12-12T13:13:30.530215Z`），
> 而 `2026-12-12T00:00:00Z` 里的 `Z` 在字典序上大于 `.`，按字符串比较会把同一天的记录错误排除。

### 入站 webhook

```
POST /webhook/github      头：X-GitHub-Event: pull_request
                         签名：X-Hub-Signature-256（配了 OMNIREVIEW_WEBHOOK_SECRET 才校验）
```

只处理 `opened` / `synchronize` / `reopened`。其它 action 一律 200 丢弃（GitHub 会对非 2xx 反复重投）。

## 实测的 ocr 契约

这些结论来自对本项目锁定版本（v1.14.12）的**实际运行**，不是文档推测。样本保存在 `internal/ocr/testdata/`。

**输出 JSON 顶层**：`status` / `llm` / `message` / `summary` / `tool_calls` / `comments` / `groups` / `session_id` / `manifest` / `retry_report`

**单条 finding（`comments[]`）**：`path` `content` `suggestion_code` `existing_code` `start_line` `end_line` `category` `severity` `thinking`

三个容易踩的坑：

1. **`status` 不区分「被中断」和「失败」**。中断时它报 `status: "failed"`，只在 `message` 里带 `(cancelled)`。真正的判据在 `retry_report`：中断是 `error_class="cancelled"` / `failure_phase="context"`，provider 故障是 `error_class="provider"` / `failure_phase="http"`。
2. **没有 finding 级 `fingerprint`，也没有 `rule_id`**。`manifest.coverage[].fingerprint` 是**文件级**的。所以收敛用的指纹得自己算：`path + category + existing_code`，**不含行号**（否则开发智能体修一行，后面的问题全都变成「新问题」）。
3. **会对同一缺陷重复输出**。实测一次 8 文件审查出了 32 条 comment，实际只有 16 个缺陷。不去重会同时污染行内评论、摘要统计和收敛判定。

**模型端点**走环境变量，每次调用独立注入（所以不同项目可以用不同模型）：`OCR_LLM_URL`（**要带 `/v1`**）、`OCR_LLM_TOKEN`、`OCR_LLM_MODEL`、`OCR_LLM_PROTOCOL`。
`OCR_LLM_PROTOCOL` 不设会默认打 `/v1/messages`，对着 OpenAI 兼容网关表现为 **404**——这个 404 很容易被误读成「API key 无效」。

**中断**：`ocr` 收到 SIGTERM 后仍会把已得结果落盘，并在 stderr 给出 `--resume <session_id>`。所以中断是**暂停**而不是丢弃。本项目为此专门把 `cmd.Cancel` 从默认的 SIGKILL 改成 SIGTERM——否则拿不到 session，续跑就变成了重跑。

## 「为什么任务一直排队」——心跳、认领与看门狗

执行器跑在 serve 进程里，所以「谁在干活」不再是一个外部依赖。仍然保留心跳，
是因为它回答的是另一个问题：**执行循环还活着吗**。面板能建任务、能显示「排队中」，
但执行循环要是停了（panic 逃逸、卡在系统调用上），任务会一直没人取——
这是最难排查的一类卡住，必须一眼看出来。

- 执行器每 5 秒写一次心跳（`worker_heartbeat` 表）
- `GET /api/status` 返回 `executor.online`、队列构成、并发上限，以及一句人话结论 `hint`
- 面板顶部状态条（`web/src/components/StatusBar.tsx`，每 10 秒轮询）：心跳断了 → 红色横幅写明「任务不会被取走」；
  有任务在退避等待 → 黄色横幅带下次重跑时间；正常 → 蓝色一行

| 情况 | 面板显示 | 任务会怎样 |
|---|---|---|
| 执行器还没开始心跳 | 红色：serve 可能刚启动或启动即退出，看日志 | 一直排队 |
| 心跳超 30 秒没更新 | 红色：执行器停止 | 一直排队，重启 serve 才恢复 |
| 执行器在线、有任务在跑 | 蓝色：到并发上限的其余排队 | 数秒内被取走 |
| 任务在自动重试退避中 | 黄色：最早 X 点重跑 | 到点自动重跑 |

### 重启之后：靠任务表里的现场把任务认回来

审查跑在 serve 里，「serve 被重启」就等于「等着 `cmd.Wait()` 的那个 goroutine 没了」。
所以任务的 pid、启动时刻、结果落点都写在 `review_task` 里，启动时按三条线索依次认领：

| 线索 | 含义 | 动作 |
|---|---|---|
| 结果文件在（`output_path`） | ocr 已经跑完并落盘 | 直接收尾落库，**不重跑** |
| 进程还在（`ocr_pid` + 命令行校验） | serve 死了但 ocr 还活着 | 轮询等它退出，退出后收结果 |
| 都没有 | 两边都没了 | 带 `session_id` 重排，下次 `--resume` 续跑 |

为了让前两条成立，`ocr.Runner.Run` 做了三件事，少一件都会让「父进程重启、子进程继续跑」变成空话：

1. `Stdout`/`Stderr` 落**文件**。指向 `bytes.Buffer` 时 `os/exec` 会建管道 + 拷贝 goroutine，父进程一死读端就没了，管道写满 64KB 子进程就卡死或死在 EPIPE 上
2. 结果路径由调用方给定且确定（`data/ocr-out/<task_id>.json`），不再是随机临时名 + `defer os.Remove`
3. `SysProcAttr{Setpgid: true}`，终端 Ctrl-C 或容器给整个进程组发信号时不连带打死 ocr

`ocr_pid` 的存活判断会额外校验命令行里还带着 ocr 可执行文件名：pid 会被复用，
只看 pid 活着会把无关进程当成「还在跑」。

还有一层兜底：执行器每 5 分钟把停在 `running` 超过 `OMNIREVIEW_WORKER_STALE_AFTER`（默认 2h）
的任务重新排队，防止 `kill -9` / 断电留下永远卡住的任务。serve 优雅退出（SIGTERM）时
也会把手上那条任务带着 session 放回队列。

## 失败与重试：两层，各管一段

模型报错时不会一直卡着——但「不卡」要从两个层面保证。

### 第一层：ocr 内部重试（实测）

| 响应 | 行为 |
|---|---|
| `5xx` | **默认重试**，无需配置（`retry_codes` 只接受 4xx：`5xx codes are already retried by default`） |
| `429` | 默认重试，归类 `rate_limited` |
| `401` | **不重试**，归类 `authentication`，立即失败 |
| `400`/`403`/`404` | 不重试，归类 `invalid_request` / `provider` |

退避实测约 `0.5s → 1s → 2s → 4s → 7s`；重试耗尽后还有一轮 grace round，一共约 6 次请求、十几秒。

诊断信息全在结果的 `retry_report` 里（每个 attempt 的 `status_code` / `error_class` / `failure_phase`），面板的「原始 JSON」能看到。

### 第二层：任务级自动重试（本项目）

ocr 的重试窗口只有十几秒，而供应商限流常常持续几分钟。所以失败后按分类再排一次：

| 分类 | 判定 | 动作 |
|---|---|---|
| `rate_limited` / `provider` / `timeout` / `network` | 临时故障 | **重排**，退避 2 → 10 → 30 分钟 |
| HTTP `408` / `425` / `429` / `5xx` | 临时故障 | 同上 |
| HTTP `401` / `403` / `400` / `404` / `422` | 确定性失败 | **不重试**，直接终结并说明原因 |
| `error_class=cancelled` / `failure_phase=context` | 用户中断 | **不重试**（否则等于无视用户意图） |
| 准备阶段失败（clone / 网络） | 基础设施 | 重排 |

两个关键点：

1. **重试复用 `--resume <session_id>`**，所以不是从头再烧一遍 token——上一轮**已完成**的文件会被复用（覆盖率里的「复用」）。但**失败的文件会重跑**：如果上一轮一个文件都没完成（例如全撞上 provider 503），重试就是完整重跑一遍，全部 token 重新消耗。
   还有一种情况必须放弃续跑：ocr 会校验「输入指纹」，一旦 `--from/--to` 指向的提交变了（分支又推了新提交）或选中文件集变了，它直接拒绝续跑（`resume rejected: the reviewed input changed since session ...`）。这时继续拿同一个 session 重试只会每次撞同一堵墙、把重试预算耗光，所以 `Engine.Execute` 会丢掉 session 从头跑一次——续跑是省 token 的手段，不是正确性要求。
2. **有上限**：项目的 `max_attempts`（默认 3，0 表示不重试）。超限后任务终结，消息里写明「已达自动重试上限」。
3. **重试时刻只存在 `next_retry_at` 里**，不拼进 `error` 文案。拼进去的话，任务被重新取走、乃至失败终结之后，那句「将于 23:28:24 自动重试」还躺在库里，面板就会显示「执行中 + 三分钟前说会重试」这种自相矛盾的画面。同理，重新取任务时会把上一轮的 `error` / `message` / `ocr_status` / `exit_code` 清空，只留 `session_id`（续跑要用）。

面板上能看到任务的 `attempt` 次数、`next_retry_at` 时间，任务详情页只有一个「重试」按钮：清零计数后立刻排队，**有 session 就接着它跑**（上一轮已完成的文件复用，不重复烧 token；失败的文件重跑）。想要全新上下文就重新发一次审查——那会创建新任务、新 session。执行中的任务想重来，先「中断」再「重试」，本质就是续跑。

「文件已审」这个卡片取的是 `coverage.completed + coverage.reused`，**不是** ocr summary 的 `files_reviewed`。实测后者把失败的文件也算进去：29 个文件全失败时它照样报「已审 29」，而覆盖率写着「完成 0 · 失败 29」，两者直接矛盾。完成数只能来自 `--output` 里的 `coverage`。

> 另外执行器启动时、以及每 5 分钟会把停在 `running` 超过 `OMNIREVIEW_WORKER_STALE_AFTER`（默认 2h）的任务重新排队，防止进程崩溃留下永远卡住的任务。

## 目录结构

```
cmd/omnireview/        命令行入口：serve / doctor
internal/ocr/          ocr 子进程调用、JSON 契约、指纹、git 范围计算
internal/store/        SQLite schema 与查询（手写 SQL，无 ORM）
internal/review/       任务创建、执行引擎、finding 归一
internal/dispatch/     评论/通知渲染与投递
internal/github/       最小 GitHub 客户端 + diff 行映射
internal/api/          webhook 入站与面板 REST
internal/webui/        内嵌面板（go:embed 产物）
internal/executor/     审查执行器（serve 内跑）：认领队列、spawn/收尾 ocr、重启认领
```

## 已知限制

- 增量审查尚未实现：同一 PR 多次 push 会重审整个 `merge-base..head` 范围（省心但费 token）。
- SARIF 上传未接（私有仓库的 Code Scanning 需要额外授权）。
- 修复闭环（把结果推给开发智能体、防死循环收敛判定、配额封顶）是第二期，数据模型里的 `is_new` / `fingerprint` / `pr_state.fix_rounds` 已经为它留好了位置。
- 面板为单用户、无 RBAC，定位是内网个人/小团队自用。
