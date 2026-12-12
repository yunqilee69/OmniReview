import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App as AntApp } from 'antd'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import TaskDetail from './TaskDetail'
import type { TaskResult } from '../types'

const result: TaskResult = {
  task: {
    id: 'tsk_1', project_id: 'prj_1', kind: 'code_review', trigger: 'api',
    pr_number: 0, title: '', base_ref: 'master', head_ref: 'feat/x',
    base_sha: 'aaaa', head_sha: 'bbbb', merge_base_sha: 'aaaa', background: '',
    status: 'completed', cancel_requested: false, attempt: 0, next_retry_at: '',
    session_id: '', ocr_status: 'complete', exit_code: 0, error: '', message: '',
    files_reviewed: 2, comments_count: 2, total_tokens: 100, elapsed_ms: 1000,
    created_at: '2026-12-12T00:00:00.000000Z', started_at: '', finished_at: '',
  },
  findings: [
    {
      id: 'f1', path: 'src/A.java', start_line: 10, end_line: 10,
      severity: 'high', category: 'bug', content: '数组越界',
      existing_code: 'for (i=0;i<=n;i++)', suggestion_code: 'for (i=0;i<n;i++)',
      fingerprint: 'fp1111111111', is_new: true,
    },
    {
      id: 'f2', path: 'src/B.java', start_line: 20, end_line: 20,
      severity: 'low', category: 'style', content: '命名不规范',
      existing_code: '', suggestion_code: '', fingerprint: 'fp2222222222', is_new: true,
    },
  ],
  dispatches: [],
}

const written: string[] = []
vi.mock('../lib/clipboard', () => ({
  copyText: async (t: string) => { written.push(t); return true },
}))
vi.mock('../api', () => ({
  api: {
    taskResult: async () => result,
    getProject: async () => ({ repo_full_name: 'owner/repo', repo_url: '' }),
    cancelTask: vi.fn(), resumeTask: vi.fn(), retryTask: vi.fn(), redispatchTask: vi.fn(),
  },
}))

const renderPage = () =>
  render(
    <AntApp>
      <MemoryRouter initialEntries={['/tasks/tsk_1']}>
        <Routes><Route path="/tasks/:id" element={<TaskDetail />} /></Routes>
      </MemoryRouter>
    </AntApp>,
  )

beforeEach(() => { written.length = 0 })

describe('任务详情的复制按钮', () => {
  it('复制全部问题：带仓库名与那句边界约束', async () => {
    const u = userEvent.setup()
    renderPage()
    await screen.findByText('审查结果（2）')

    await u.click(screen.getByRole('button', { name: /复制全部问题/ }))
    await waitFor(() => expect(written.length).toBe(1))
    expect(written[0]).toContain('仓库：owner/repo')
    expect(written[0]).toContain('数组越界')
    expect(written[0]).toContain('命名不规范')
    expect(written[0]).toContain('只修改涉及的文件与行')
  })

  it('复制需处理：只含 critical/high', async () => {
    const u = userEvent.setup()
    renderPage()
    await screen.findByText('审查结果（2）')

    await u.click(screen.getByRole('button', { name: /复制需处理/ }))
    await waitFor(() => expect(written.length).toBe(1))
    expect(written[0]).toContain('数组越界')
    expect(written[0]).not.toContain('命名不规范')
  })

  it('单条复制只含那一条', async () => {
    const u = userEvent.setup()
    renderPage()
    await screen.findByText('审查结果（2）')

    const btns = screen.getAllByTitle('复制这一条')
    expect(btns.length).toBe(2)
    await u.click(btns[0])
    await waitFor(() => expect(written.length).toBe(1))
    expect(written[0]).toContain('src/A.java:10')
    expect(written[0]).not.toContain('命名不规范')
  })
})
