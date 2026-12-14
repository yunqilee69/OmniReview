# OmniReview review task skill

用于通过 OmniReview REST API 发起受管代码审查、轮询任务、读取 findings。

## 配置

- `OMNIREVIEW_BASE_URL`：服务地址，如 `http://127.0.0.1:7788`
- `OMNIREVIEW_ADMIN_TOKEN`：可选；服务端配置后，必须设置并发送 `Authorization: Bearer <token>`
- `OMNIREVIEW_PROJECT_ID`：面板登记的项目 ID；可从 `GET /api/projects` 匹配 `repo_full_name` 获取

切勿把 admin token 写入请求的 `background`、仓库或任务说明。

## 发起任务

只支持 PR 和分支范围审查。

PR：`POST /api/tasks`，请求体 `{"project_id":"...","kind":"pr_review","pr_number":42,"background":"重点检查权限边界"}`。后端可按 PR 号获取 base/head 信息。

分支：`POST /api/tasks`，请求体 `{"project_id":"...","kind":"code_review","ref":"feature/x","base_ref":"main","background":"重点关注回归"}`。`ref` 和 `base_ref` 都必填。

返回 HTTP 202 表示入队，不表示审查完成。保存 `task.id`，若 `created:false` 则任务已存在并被复用。

## 轮询与结果

轮询 `GET /api/tasks/{id}`（建议每 2–5 秒），直到 `completed`、`failed` 或 `canceled`。之后调用 `GET /api/tasks/{id}/result`，读取 `findings`、`coverage`、OCR 摘要及分发状态。若 `coverage.incomplete_files > 0`，结果不完整；不能把任务完成等同于没有发现问题。

响应错误统一为 `{"error":"..."}`。如果启用了 `OMNIREVIEW_ADMIN_TOKEN`，所有 `/api/*` 请求均须带 Bearer token。OpenAPI 文档：`/docs/openapi.yaml`。

## 其他操作

- `POST /api/tasks/{id}/cancel`：取消
- `POST /api/tasks/{id}/retry`：重试，存在 OCR session 时可续跑
- `POST /api/tasks/{id}/resume`：带 session 续跑；无 session 可返回 409
- `POST /api/tasks/{id}/redispatch`：重新发通知，不重新审查
- `GET /api/tasks?project_id=...&status=...`：查询任务列表

审查发现是模型分析结果，应先核实再据此修改代码。确定性认证/配置错误不要循环重试。
