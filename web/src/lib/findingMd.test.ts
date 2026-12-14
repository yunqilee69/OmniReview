import { describe, expect, it } from 'vitest'
import { findingToMarkdown, findingsToMarkdown } from './findingMd'
import type { Finding, Task } from '../types'

const finding = (over: Partial<Finding> = {}): Finding => ({
  id: 'f1', path: 'src/main/java/A.java', start_line: 23, end_line: 25,
  severity: 'high', category: 'bug', content: '数组越界',
  existing_code: 'for (int i = 0; i <= a.length; i++) {',
  suggestion_code: 'for (int i = 0; i < a.length; i++) {',
  fingerprint: 'abcdef1234567890', is_new: true, ...over,
})

const task = (over: Partial<Task> = {}): Task => ({
  id: 'tsk_1', project_id: 'p', kind: 'code_review', trigger: 'api',
  pr_number: 0, title: '', base_ref: 'master', head_ref: 'feat/x',
  base_sha: 'aaaa1111', head_sha: 'bbbb2222', merge_base_sha: 'aaaa1111',
  background: '', status: 'completed', cancel_requested: false, attempt: 0,
  next_retry_at: '', session_id: '', ocr_status: 'complete', exit_code: 0,
  ocr_pid: 0, ocr_started_at: '', output_path: '',
  error: '', message: '', files_reviewed: 3, comments_count: 1,
  total_tokens: 1000, elapsed_ms: 2000, created_at: '', started_at: '', finished_at: '',
  ...over,
})

describe('单条发现的可复制文本', () => {
  it('带位置、描述、当前代码、建议修改', () => {
    const md = findingToMarkdown(finding(), 'owner/repo')
    expect(md).toContain('[high/bug]')
    expect(md).toContain('src/main/java/A.java:23-25')
    expect(md).toContain('数组越界')
    expect(md).toContain('```java')       // 按扩展名推断语言
    expect(md).toContain('建议修改')
    expect(md).toContain('仓库：owner/repo')
  })

  it('单行时不显示区间', () => {
    expect(findingToMarkdown(finding({ start_line: 7, end_line: 7 }))).toContain('.java:7')
    expect(findingToMarkdown(finding({ start_line: 7, end_line: 7 }))).not.toContain('7-7')
  })

  it('没有代码片段时不产生空代码块', () => {
    const md = findingToMarkdown(finding({ existing_code: '', suggestion_code: '' }))
    expect(md).not.toContain('```')
  })
})

describe('整批结果的可复制文本', () => {
  it('包含仓库/范围/统计与一句边界约束', () => {
    const md = findingsToMarkdown(task(), [finding()], 'owner/repo')
    expect(md).toContain('# OmniReview 审查结果')
    expect(md).toContain('仓库：owner/repo')
    expect(md).toContain('分支：master → feat/x')
    expect(md).toContain('aaaa1111..bbbb2222')
    expect(md).toContain('high 1')
    // 这句是给智能体的边界约束，缺了它改动面会失控
    expect(md).toContain('只修改涉及的文件与行，不要重构无关代码')
  })

  it('按严重度排序（critical 在前）', () => {
    const md = findingsToMarkdown(task(), [
      finding({ id: 'low', severity: 'low', content: '低' }),
      finding({ id: 'crit', severity: 'critical', content: '严重' }),
      finding({ id: 'med', severity: 'medium', content: '中' }),
    ])
    expect(md.indexOf('严重')).toBeLessThan(md.indexOf('中'))
    expect(md.indexOf('中')).toBeLessThan(md.indexOf('低'))
  })

  it('基线为空时只写提交号，不产出残缺的 "..abc" 写法', () => {
    const md = findingsToMarkdown(
      task({ merge_base_sha: '', base_sha: '', head_sha: 'bbbb2222cccc' }), [finding()],
    )
    expect(md).toContain('提交：`bbbb2222cc`')
    expect(md).not.toContain('..')
  })

  it('PR 任务显示 MR 号，并带上本次改动背景', () => {
    const md = findingsToMarkdown(
      task({ pr_number: 42, title: 'feat: 合并字典', background: '租户字典与平台字典合并展示' }),
      [finding()],
    )
    expect(md).toContain('MR：#42 feat: 合并字典')
    expect(md).toContain('本次改动背景：租户字典与平台字典合并展示')
  })

  it('零发现时给出结论，而不是给智能体派活', () => {
    const md = findingsToMarkdown(task(), [])
    expect(md).toContain('# OmniReview 审查结果')
    expect(md).toContain('共 0 个问题')
    expect(md).not.toContain('共 0 个问题：')      // 不留悬空冒号
    expect(md).toContain('本次审查未发现问题，无需修复')
    expect(md).not.toContain('请修复以下问题')
  })
})
