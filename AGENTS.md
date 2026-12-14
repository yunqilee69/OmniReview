# OmniReview 协作约定

## 项目定位

自托管的 AI 代码审查**流程层**。审查引擎是外部二进制 `ocr`（Alibaba OpenCodeReview），
本项目不重新实现审查，只补它缺的东西：PR 语义、幂等、覆盖率、门禁、中断续跑、回写。

**主要工作量在流程层，不在审查引擎。** 审查引擎是下一行二进制的事。

## 硬性约束

1. **不照抄 `ocr` 的 `status`**。它会把人中断报成 `failed`。任务状态由 `review_task.status`
   持有，判据见 `ocr.Result.IsCancelled()`。改动这块逻辑前先看
   `internal/ocr/testdata/result_failed.json` 这份真实样本。
2. **PR 审查范围必须由我们算 `merge-base`**。`ocr review --from X --to Y` 传分支名会走
   merge-base 模式，传裸 SHA 就是两点 diff。直接传 `base_sha` 会把别人的提交算进本 PR。
3. **finding 指纹不含行号**。以 `path + category + existing_code` 为锚。
   把行号放进去会让「同一个问题」在下一轮变成「新问题」，收敛判定直接失效。
4. **同一个 PR 只能有一条摘要评论**。靠 `<!-- omnireview:summary:... -->` marker 定位后 PATCH。
   新增而不是更新，是噪音的最大来源。
5. **行内评论必须先校验行号在 diff hunk 内**（`github.CommentableLines`）。不校验就是 422。
6. **子进程环境用白名单，不用 `os.Environ()`**。serve 持有 GitHub token 与主密钥，
   而 ocr 会把代码发给外部 LLM。
7. **中断必须发 SIGTERM，不是 SIGKILL**。ocr 要靠它收尾落盘并写 session，
   否则续跑退化成重跑。见 `ocr.Runner.Run` 里的 `cmd.Cancel`。
8. **正常路径不做网络调用**。所有网络错误都要能在没有外网的环境里被定位到。
9. **面板只有三个一级入口：项目 / 日志 / 配置**。不要再往顶栏加标签，
   新功能归到这三页里（任务详情不算一级入口，从项目或日志点进去）。
10. **时间过滤必须带小数秒**。库里是 RFC3339Nano，`...T00:00:00Z` 与 `...T00:00:00.123Z`
   在字符串字典序上是反的，会静默漏数据。
11. **不要用 `OCR_LLM_*` 环境变量**。实测一旦设置，ocr 会短路掉整个 `llm` 配置块，
    `llm.extra_body` 不再注入请求——「思考强度」就彻底失效。端点/token/模型/extra_body
    一律写进每项目的 `<OCR_HOME>/config.json`（见 `ocr.WriteHomeConfig`）。
12. **规则归项目所有**。一条是 glob + Markdown，存在 `project_rule`，不活引用全局库。
    跨项目复用靠勾选导出 / 导入快照，不要退回「改一处同时改所有项目」，
    也不要退回项目里存一份不校验的大 JSON。
13. **项目规则必须在保存和导入时校验**。ocr 对 rule.json 的结构错误是**静默忽略**的
    （只有 JSON 语法错误才报错），不拦住就会让用户以为规则生效。见 `ocr.NormalizeRuleJSON`。
14. **项目有启用的规则就不要指望仓库的 `.opencodereview/rule.json`**。实测优先级
    `--rule` > Project > Global > Built-in；只有没有任何启用的项目规则、且 `rules_json` 为空时才不传 `--rule`。
    导出必须带勾选的 id，空选择不能变成全量导出。
    预览接口和面板上的「会不会传 `--rule`」必须与 `composeRules` 说同一件事：
    已经出现过「面板说用仓库 rule.json、实际它被 `--rule` 顶掉了」的错，
    所以判断只能来自后端预览，不能在前端写死。
15. **`merge_system_rule` 缺省归一为 true**。设成 false 会替换掉内置 70 份规则。
16. **重试必须保留 `session_id`**，并用 `--resume`，否则「重试」等于重新烧一遍 token。
17. **确定性失败不要重试**（401/403/400/404/422、`authentication`、`invalid_request`）。
    重试它们只会把同一个错误再撞 N 次，白白拖时间。见 `review.Classify`。
18. **任务级重试必须有上限**（`project.max_attempts`，默认 3）。没有上限的重试
    与「一直卡住」只差一个循环。
19. **改前端交互必须补 vitest 用例**（`cd web && npm test`）。已经有过一次
    「下拉候选读挂载时的初始值、不跟随编辑」的回归，靠用例才钉住。
    断言用 `screen.getByRole('button', { name: /保\\s*存/ })`：antd 会在两个中文字之间插空格。
20. **剪贴板必须带非安全上下文回退**。`navigator.clipboard` 只在 https / localhost 可用，
    内网 http 部署下必须走 `execCommand`，否则复制按钮静默失效。见 `lib/clipboard.ts`。
21. **前端产物必须提交**。`internal/webui/dist/` 是 go:embed 的输入，漏提交会导致
    二进制里跑的是旧界面，而本地看不出问题。
22. **必须保留全局基线样式**（`web/src/index.css` + `antd/dist/reset.css`）。antd 5 不再自动注入
    reset，一旦丢掉 `body{margin:0;background:...}`，页面四周会露出浏览器默认的白色 8px 边。
    引入顺序：先 `antd/dist/reset.css`，再 `./index.css`。
23. **antd 5.22 的 `Space` 没有 `styles.item`**，需要等宽列用普通 flex div，别传未知属性。（`display:none !important`）。任何给容器写了
   `display:flex/grid` 的类都会盖掉 UA 样式表的 `[hidden]`，弹窗空壳会永久挂在页面上。

24. **审查执行器跑在 serve 进程里，ocr 仍是一个任务一个子进程**。因此三件事缺一不可，
    否则「serve 重启、ocr 继续跑」只是句空话：`Stdout`/`Stderr` 必须落**文件**
    （指向 `bytes.Buffer` 时 `os/exec` 走管道，父进程一死子进程写满 64KB 就卡死或死在 EPIPE）；
    `--output` 路径必须由调用方给定且确定；`ocr_pid` / `ocr_started_at` / `output_path`
    必须在 `Wait` 之前落库。启动认领按「结果文件 → 进程存活 → session 重排」三条线索依次试，
    顺序不能颠倒：先看进程会漏掉已经跑完的结果，先重排会让同一个审查跑两份。

25. **「文件已审」必须取 `coverage.completed + reused`，不能取 ocr summary 的 `files_reviewed`**。
    实测 `files_reviewed` 把**失败**的文件也算进去：29 个文件全失败时它照样报 29，
    而覆盖率同时写着「完成 0 · 失败 29」——面板自相矛盾，看起来像审过了。同理，
    `--resume` 只复用**已完成**的文件，失败的文件会重跑；上一轮零完成时重试就是全量重跑，
    面板和 README 都不能写成「已审/已失败的文件不重审」。

26. **运行中进度只从 ocr 的 session JSONL 推，且定位要按「时间 + diff 范围」双条件**。
    进度必须运行中可得，而 ocr 的 `groups` 是跑完才有的，所以只能读
    `<OCR_HOME>/<project>/sessions/` 下的 session。两条判据缺一不可：
    `mtime ≥ ocr_started_at` 排除上一轮遗留，`session_start.diffFrom/diffTo` 与本轮范围
    一致排除同项目里手工跑的 ocr 或另一个任务——只按 mtime 实测会选错。
    解析失败要降级成「不返回 progress」，不能让它把 `/result` 变成 500。
    另外**失败的文件也算已处理**，否则有失败文件的任务进度永远到不了 100%。

## 测试约定

- 断言尽量针对**真实产物**。`internal/ocr/testdata/` 里的 JSON 全是真跑出来的，
  不是手写的；schema 一漂移就该炸。
- 涉及并发/幂等的逻辑（claim、去重、取消）必须有 store 层测试。
- 改分发渲染（`dispatch/render.go`）要保证「critical/high 展开、其余折叠」不退化。

## 提交约定

- 信息格式 `<type>(<scope>): <subject>`，一次提交聚焦一个变更。
- 改 `ocr` 契约相关的代码时，同步更新 `README.md` 的「实测的 ocr 契约」一节。

## 代码风格

- 手写 SQL，不用 ORM：这里的查询都带并发语义（部分唯一索引、`BEGIN IMMEDIATE` claim），
  ORM 会把它们藏起来。
- 注释解释**为什么**，不复述代码在做什么。踩过的坑要写清后果。
- 前端是 React 18 + antd 5 + TS + Vite，源码在 `web/`，产物落到 `internal/webui/dist/` 并 go:embed 进二进制。
  **产物必须提交**——这样 `go build` 和离线镜像（`docker/Dockerfile.prebuilt`）都不需要 Node。
- 改前端后要跑 `make web`（或 `cd web && npm run build`）并提交 `dist`，否则二进制里还是旧界面。
