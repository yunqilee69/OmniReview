// 后端所有错误都是 { error: "中文说明" }，这里原样抛出，
// 由调用方直接 message.error()，不做二次翻译。

import type {
  BuiltinRule, LLMProfile, Project, PullSummary, RuleSet, Settings, SystemStatus, Task, TaskResult,
} from './types'

export interface RulesPreview {
  applied: boolean
  entries: { id: string; name: string; path: string; merge_system_rule: boolean; content_bytes: number }[]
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

  // 规则库
  listRuleSets: () => get<RuleSet[]>('/rule-sets'),
  saveRuleSet: (body: unknown) => post<RuleSet>('/rule-sets', body),
  deleteRuleSet: (id: string) => del(`/rule-sets/${encodeURIComponent(id)}`),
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
