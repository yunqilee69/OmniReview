// 与后端 JSON 一一对应的类型。改后端字段名时这里会编译报错，
// 这正是从原生 JS 换到 TS 的主要收益。

export type TaskStatus = 'queued' | 'running' | 'completed' | 'failed' | 'canceled'
export type Severity = 'critical' | 'high' | 'medium' | 'low'

export interface Project {
  id: string
  name: string
  provider: string
  repo_full_name: string
  repo_url: string
  default_branch: string
  enabled: boolean
  has_token: boolean
  llm_profile_id: string
  thinking: string
  effort: string
  concurrency: number
  timeout_min: number
  max_tokens_budget: number
  rule_path: string
  rules_json: string
  rule_set_ids: string
  exclude: string
  report_severity: Severity
  notify_severity: Severity
  dispatch_json: string
  auto_fix: boolean
  max_fix_rounds: number
  max_attempts: number
  created_at: string
  updated_at: string
}

export interface ThinkingOption {
  label: string
  extra_body: Record<string, unknown>
}

export interface LLMProfile {
  id: string
  name: string
  base_url: string
  model: string
  protocol: string
  thinking_options: string
  default_thinking: string
  has_token: boolean
}

export interface ProjectRule {
  id: string
  project_id: string
  name: string
  path_glob: string
  content: string
  merge_system_rule: boolean
  enabled: boolean
  note: string
}

export interface RulePackEntry {
  name: string
  path_glob: string
  content: string
  merge_system_rule: boolean
  enabled: boolean
  note: string
}

export interface RulePack {
  rules: RulePackEntry[]
}

export interface Task {
  id: string
  project_id: string
  kind: 'pr_review' | 'code_review'
  trigger: string
  pr_number: number
  title: string
  base_ref: string
  head_ref: string
  base_sha: string
  head_sha: string
  merge_base_sha: string
  background: string
  status: TaskStatus
  cancel_requested: boolean
  attempt: number
  next_retry_at: string
  session_id: string
  ocr_status: string
  // ocr 子进程现场：执行中能看到真实 pid，重启后靠它把任务认回来
  ocr_pid: number
  ocr_started_at: string
  output_path: string
  exit_code: number
  error: string
  message: string
  files_reviewed: number
  comments_count: number
  total_tokens: number
  elapsed_ms: number
  created_at: string
  started_at: string
  finished_at: string
}

export interface Finding {
  id: string
  path: string
  start_line: number
  end_line: number
  severity: Severity
  category: string
  content: string
  existing_code: string
  suggestion_code: string
  fingerprint: string
  is_new: boolean
}

export interface Dispatch {
  id: string
  channel: string
  target: string
  status: string
  http_code: number
  last_error: string
}

export interface Coverage {
  selected: number
  completed: number
  reused: number
  failed: number
  waived: number
  excluded: number
}

/** 运行中的 bundle 级进度：ocr 把文件语义分组后按组并发审查。 */
export interface TaskProgress {
  phase: 'preparing' | 'grouping' | 'reviewing' | string
  bundles_total: number
  bundles_done: number
  files_total: number
  files_done: number
  files_failed: number
}

export interface TaskResult {
  task: Task
  findings: Finding[]
  dispatches: Dispatch[]
  coverage?: Coverage
  incomplete_files?: number
  progress?: TaskProgress
}

export interface Settings {
  public_base_url: string
  github_api_base: string
  webhook_url: string
  webhook_secret_set: boolean
  webhook_secret_hint: string
  default_effort: string
  default_timeout_min: string
  default_concurrency: string
}

export interface BuiltinRule {
  pattern: string
  sample: string
  content: string
}

export interface PullSummary {
  number: number
  title: string
  draft: boolean
  user: string
  base_ref: string
  head_ref: string
}

export interface WorkerInstance {
  id: string
  host: string
  pid: number
  last_seen: string
  age_seconds: number
  online: boolean
}

/** /api/status：worker 存活 + 队列快照 + 一句人话结论 */
export interface SystemStatus {
  time: string
  hint: string
  offline_after_seconds: number
  // 审查执行器现在跑在 serve 进程内，心跳断了就是执行循环停了
  executor: { online: boolean; online_count: number; instances: WorkerInstance[]; concurrency: number }
  queue: { queued: number; waiting_retry: number; running: number; next_wake_at: string }
}
