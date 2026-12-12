import type { Finding, Task } from '../types'

// 常见扩展名 → markdown 代码块语言，让粘贴到对话里能高亮
const LANG: Record<string, string> = {
  java: 'java', go: 'go', py: 'python', ts: 'ts', tsx: 'tsx', js: 'js', jsx: 'jsx',
  kt: 'kotlin', kts: 'kotlin', rs: 'rust', rb: 'ruby', php: 'php', cs: 'csharp',
  c: 'c', h: 'c', cpp: 'cpp', cc: 'cpp', m: 'objc', swift: 'swift', scala: 'scala',
  sql: 'sql', xml: 'xml', yml: 'yaml', yaml: 'yaml', json: 'json', toml: 'toml',
  sh: 'bash', bash: 'bash', properties: 'properties', md: 'markdown',
}

const langOf = (path: string) => LANG[path.split('.').pop()?.toLowerCase() ?? ''] ?? ''

const fence = (path: string, code: string) => {
  const lang = langOf(path)
  return `\`\`\`${lang}\n${code.replace(/\s+$/, '')}\n\`\`\``
}

export function findingLocation(f: Finding) {
  const range = f.end_line && f.end_line !== f.start_line ? `${f.start_line}-${f.end_line}` : `${f.start_line}`
  return `${f.path}:${range}`
}

/** 单条发现的可复制文本：够一个智能体直接动手 */
export function findingToMarkdown(f: Finding, repo?: string): string {
  const head = `### [${f.severity}/${f.category}] ${findingLocation(f)}`
  const parts: string[] = []
  if (repo) parts.push(`仓库：${repo}`)
  parts.push(head, '', f.content.trim())
  if (f.existing_code) parts.push('', '当前代码：', fence(f.path, f.existing_code))
  if (f.suggestion_code) parts.push('', '建议修改：', fence(f.path, f.suggestion_code))
  parts.push('', `<!-- fingerprint ${f.fingerprint.slice(0, 12)} -->`)
  return parts.join('\n')
}

const severityOrder: Finding['severity'][] = ['critical', 'high', 'medium', 'low']

/**
 * 整批结果的可复制文本。
 *
 * 刻意写成「一个可以直接粘给开发智能体的任务描述」：带仓库与提交范围、
 * 带一句边界约束（只改涉及代码 + 改完跑测试），而不是干巴巴的问题列表。
 * 那句约束很关键——没有它，智能体倾向于顺手重构，改动面会失控。
 */
export function findingsToMarkdown(task: Task, findings: Finding[], repo?: string): string {
  const counts = findings.reduce<Record<string, number>>((m, f) => {
    m[f.severity] = (m[f.severity] || 0) + 1
    return m
  }, {})
  const sorted = [...findings].sort(
    (a, b) => severityOrder.indexOf(a.severity) - severityOrder.indexOf(b.severity),
  )

  const lines: string[] = ['# OmniReview 审查结果', '']
  if (repo) lines.push(`- 仓库：${repo}`)
  if (task.pr_number) lines.push(`- MR：#${task.pr_number}${task.title ? ` ${task.title}` : ''}`)
  else if (task.head_ref && task.base_ref) lines.push(`- 分支：${task.base_ref} → ${task.head_ref}`)
  if (task.head_sha) {
    // 基线可能是空的（单提交审查），别产出 "..abc123" 这种残缺写法
    const base = (task.merge_base_sha || task.base_sha || '').slice(0, 10)
    const head = task.head_sha.slice(0, 10)
    lines.push(base ? `- 提交范围：\`${base}..${head}\`` : `- 提交：\`${head}\``)
  }
  const dist = severityOrder.filter((s) => counts[s]).map((s) => `${s} ${counts[s]}`).join(' / ')
  lines.push(`- 共 ${findings.length} 个问题${dist ? `：${dist}` : ''}`)

  if (task.background) lines.push('', `> 本次改动背景：${task.background.trim()}`)

  // 零发现时不该给智能体派活——直接把结论说清楚就结束
  if (findings.length === 0) {
    lines.push('', '> 本次审查未发现问题，无需修复。')
    return lines.join('\n') + '\n'
  }

  lines.push('', '> 请修复以下问题。只修改涉及的文件与行，不要重构无关代码；修改后运行测试。')

  for (const f of sorted) {
    lines.push('', '---', '', findingToMarkdown(f))
  }
  return lines.join('\n') + '\n'
}
