// 后端所有错误都是 { error: "中文说明" }，这里原样抛出，
// 由调用方直接 message.error()，不做二次翻译。

import type {
  BuiltinRule, LLMProfile, Project, ProjectRule, PullSummary, RulePack, Settings, SystemStatus, Task, TaskResult,
} from './types'

export interface RulesPreview {
  applied: boolean
  // source 必须有：旧字段 rules_json 的残留也会进 --rule，
  // 用户得知道这条该去哪儿改。
  entries: {
    id: string; name: string; path: string
    merge_system_rule: boolean; content_bytes: number
    source?: 'project_rule' | 'legacy_rules_json'
  }[]
  rule_path?: string
  // 非空表示规则本身有问题，审查会直接失败
  error?: string
  note: string
}

export interface RulesCheck {
  applied: boolean
  match: unknown
  matches: { file: string; source?: string; pattern?: string; error?: string }[]
  summary?: { count: number; paths: string[]; replaces_builtin: boolean }
  note: string
}

const TOKEN_KEY = 'omnireview_token'

export const tokenStore = {
  get: () => localStorage.getItem(TOKEN_KEY) || '',
  set: (v: string) => {
    if (v) localStorage.setItem(TOKEN_KEY, v)
    else localStorage.removeItem(TOKEN_KEY)
  },
}

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    ...((init?.headers as Record<string, string>) || {}),
  }
  const tk = tokenStore.get()
  if (tk) headers.Authorization = `Bearer ${tk}`

  const res = await fetch('/api' + path, { ...init, headers })
  const text = await res.text()
  let body: unknown = null
  try {
    body = text ? JSON.parse(text) : null
  } catch {
    body = { error: text }
  }
  if (!res.ok) {
    const msg =
      body && typeof body === 'object' && 'error' in body
        ? String((body as { error: unknown }).error)
        : `HTTP ${res.status}`
    throw new Error(msg)
  }
  return body as T
}

const get = <T>(p: string) => req<T>(p)
const post = <T>(p: string, data?: unknown) =>
  req<T>(p, { method: 'POST', body: data === undefined ? undefined : JSON.stringify(data) })
const del = <T>(p: string) => req<T>(p, { method: 'DELETE' })

export const api = {
  // 运行状态（worker 是否在线、队列构成）
  systemStatus: () => get<SystemStatus>('/status'),

  // 项目
  listProjects: () => get<Project[]>('/projects'),
  getProject: (id: string) => get<Project>(`/projects/${encodeURIComponent(id)}`),
  saveProject: (body: unknown) => post<Project>('/projects', body),
  deleteProject: (id: string) => del(`/projects/${encodeURIComponent(id)}`),
  projectBranches: (id: string) =>
    get<{ branches: string[]; default: string }>(`/projects/${encodeURIComponent(id)}/branches`),
  projectPulls: (id: string) =>
    get<{ pulls: PullSummary[]; note?: string }>(`/projects/${encodeURIComponent(id)}/pulls`),
  previewRules: (id: string) => get<RulesPreview>(`/projects/${encodeURIComponent(id)}/rules/preview`),
  checkRules: (id: string, rulesJson: string, files: string[]) =>
    post<RulesCheck>(`/projects/${encodeURIComponent(id)}/rules/check`, {
      rules_json: rulesJson,
      files,
    }),

  // 模型
  listLLM: () => get<LLMProfile[]>('/llm-profiles'),
  saveLLM: (body: unknown) => post<LLMProfile>('/llm-profiles', body),
  deleteLLM: (id: string) => del(`/llm-profiles/${encodeURIComponent(id)}`),

  // 项目规则：归项目所有，不走全局库
  listProjectRules: (id: string) => get<ProjectRule[]>(`/projects/${encodeURIComponent(id)}/rules`),
  saveProjectRule: (id: string, body: unknown) =>
    post<ProjectRule>(`/projects/${encodeURIComponent(id)}/rules`, body),
  deleteProjectRule: (id: string, ruleID: string) =>
    del(`/projects/${encodeURIComponent(id)}/rules/${encodeURIComponent(ruleID)}`),
  exportProjectRules: (id: string, ids: string[]) =>
    post<RulePack>(`/projects/${encodeURIComponent(id)}/rules/export`, { ids }),
  importProjectRules: (id: string, pack: RulePack) =>
    post<{ imported: number }>(`/projects/${encodeURIComponent(id)}/rules/import`, pack),
  builtinRules: () => get<{ count: number; rules: BuiltinRule[] }>('/rules/builtin'),

  // 配置
  getSettings: () => get<Settings>('/settings'),
  saveSettings: (body: unknown) => post<Settings>('/settings', body),

  // 任务
  listTasks: (q: Record<string, string | number | undefined>) => {
    const usp = new URLSearchParams()
    Object.entries(q).forEach(([k, v]) => {
      if (v !== undefined && v !== '') usp.set(k, String(v))
    })
    return get<{ items: Task[]; total: number }>(`/tasks?${usp.toString()}`)
  },
  createTask: (body: unknown) => post<{ task: Task; created?: boolean }>('/tasks', body),
  taskResult: (id: string) => get<TaskResult>(`/tasks/${encodeURIComponent(id)}/result`),
  cancelTask: (id: string) => post(`/tasks/${encodeURIComponent(id)}/cancel`),
  resumeTask: (id: string) => post(`/tasks/${encodeURIComponent(id)}/resume`),
  retryTask: (id: string) => post(`/tasks/${encodeURIComponent(id)}/retry`),
  redispatchTask: (id: string) => post(`/tasks/${encodeURIComponent(id)}/redispatch`),
}
