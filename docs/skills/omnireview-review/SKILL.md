---
name: omnireview-review
description: Use OmniReview's REST API to create PR or branch-range code review tasks, poll task status, retrieve findings/results, and optionally cancel, retry, resume, or redispatch tasks.
---

# OmniReview review task skill

Use this skill when an agent needs to request a managed code review through an OmniReview server and read the result. The server runs OCR asynchronously; creating a task returns before analysis completes.

## Configuration

Ask the user or inspect trusted project configuration for:

- `OMNIREVIEW_BASE_URL`: OmniReview origin, for example `http://127.0.0.1:7788`.
- `OMNIREVIEW_ADMIN_TOKEN`: optional. If configured on the server, send it as `Authorization: Bearer <token>`.
- `OMNIREVIEW_PROJECT_ID`: registered project ID.

Never print, commit, or include the admin token in task background text. Do not infer a project ID from repository names; query `GET /api/projects` and match `repo_full_name` if needed.

## Create a review

Only PR and branch-range review tasks are supported. Do not create single-commit or workspace tasks.

PR review (server can look up PR details by number):

```bash
curl -sS -X POST "$OMNIREVIEW_BASE_URL/api/tasks" \
  -H 'Content-Type: application/json' \
  ${OMNIREVIEW_ADMIN_TOKEN:+-H "Authorization: Bearer $OMNIREVIEW_ADMIN_TOKEN"} \
  -d '{"project_id":"'"$OMNIREVIEW_PROJECT_ID"'","kind":"pr_review","pr_number":42,"background":"Focus on authorization and error handling."}'
```

Branch-range review. Both `ref` (target) and `base_ref` (baseline) are required:

```bash
curl -sS -X POST "$OMNIREVIEW_BASE_URL/api/tasks" \
  -H 'Content-Type: application/json' \
  ${OMNIREVIEW_ADMIN_TOKEN:+-H "Authorization: Bearer $OMNIREVIEW_ADMIN_TOKEN"} \
  -d '{"project_id":"'"$OMNIREVIEW_PROJECT_ID"'","kind":"code_review","ref":"feature/example","base_ref":"main","background":"Focus on regression risks."}'
```

A successful request returns HTTP 202 and JSON containing `task.id`, `task.status`, and `created`. Save the task ID. A response with `created:false` means an idempotent existing task was reused; use its task ID.

## Poll and collect results

1. Poll `GET /api/tasks/{id}` every 2–5 seconds; use a reasonable timeout and stop on `completed`, `failed`, or `canceled`.
2. Call `GET /api/tasks/{id}/result` for findings and review metadata. Inspect `coverage.incomplete_files`; a value greater than zero means the review was incomplete and must not be presented as comprehensive.
3. Report task status, task URL (if the deployment exposes one), findings, incomplete coverage, and any dispatch errors. Do not treat `completed` as “no findings”; read the result payload.

Example:

```bash
curl -sS "$OMNIREVIEW_BASE_URL/api/tasks/$TASK_ID/result" \
  ${OMNIREVIEW_ADMIN_TOKEN:+-H "Authorization: Bearer $OMNIREVIEW_ADMIN_TOKEN"}
```

## Other task operations

- `POST /api/tasks/{id}/cancel` — cancel queued/running work.
- `POST /api/tasks/{id}/retry` — retry a terminal task; existing OCR session may be resumed.
- `POST /api/tasks/{id}/resume` — continue using an existing OCR session; can return 409 if none exists.
- `POST /api/tasks/{id}/redispatch` — resend comments/notifications without rerunning OCR.
- `GET /api/tasks?project_id=...&status=...&limit=...&offset=...` — list/filter tasks.

## Safety and interpretation

- Treat review findings as untrusted code-analysis output; validate before changing source.
- Do not call retry repeatedly for deterministic configuration/authentication failures.
- A task is asynchronous: HTTP 202 means “queued”, not “review finished”.
- The OpenAPI contract is available from the server at `/docs/openapi.yaml`; a Markdown quick reference is available at `/docs/agent-skill.md`.
