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
    session_id: '', ocr_status: 'complete', ocr_pid: 0, ocr_started_at: '', output_path: '',
    exit_code: 0, error: '', message: '',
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

const apiMock = vi.hoisted(() => ({
  taskResult: vi.fn(),
  getProject: vi.fn(),
  cancelTask: vi.fn(),
  resumeTask: vi.fn(),
  retryTask: vi.fn(),
  redispatchTask: vi.fn(),
}))
vi.mock('../api', () => ({ api: apiMock }))

// 每个用例可以替换返回值；默认是上面那份已完成的任务
let current: TaskResult = result

const renderPage = () =>
  render(
    <AntApp>
      <MemoryRouter initialEntries={['/tasks/tsk_1']}>
        <Routes><Route path="/tasks/:id" element={<TaskDetail />} /></Routes>
      </MemoryRouter>
    </AntApp>,
  )

const withTask = (over: Partial<TaskResult['task']>): TaskResult => ({
  task: { ...result.task, ...over },
  findings: [],
  dispatches: [],
})

beforeEach(() => {
  written.length = 0
  current = result
  apiMock.taskResult.mockReset().mockImplementation(async () => current)
  apiMock.getProject.mockReset().mockImplementation(
    async () => ({ repo_full_name: 'owner/repo', repo_url: '' }),
  )
  apiMock.retryTask.mockReset().mockImplementation(async () => ({}))
})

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

// 「文件已审」曾直接取 ocr summary 的 files_reviewed，而实测它把失败的文件也算进去：
// 29 个文件全失败时它照样报「已审 29」，与覆盖率「完成 0 · 失败 29」自相矛盾。
// 这两个用例钉住「完成数只能来自 coverage」以及「总数要跟着显示」。
describe('文件计数', () => {
  it('全失败时不能把失败算成已审，并显示总数', async () => {
    current = {
      ...withTask({ status: 'failed', files_reviewed: 29 }),
      coverage: { selected: 29, completed: 0, reused: 0, failed: 29, waived: 0, excluded: 5 },
      incomplete_files: 29,
    }
    renderPage()
    await screen.findByText('覆盖率')

    expect(screen.getByText('文件已审')).toBeTruthy()
    expect(screen.getByText('/ 29')).toBeTruthy()
    expect(screen.queryByText('29', { selector: 'span' })).toBeNull()
  })

  it('续跑时把复用的文件算进已完成', async () => {
    current = {
      ...withTask({ status: 'completed' }),
      coverage: { selected: 10, completed: 6, reused: 3, failed: 1, waived: 0, excluded: 2 },
    }
    renderPage()
    await screen.findByText('覆盖率')
    expect(screen.getByText('9')).toBeTruthy()
    expect(screen.getByText('/ 10')).toBeTruthy()
  })

  it('没有 coverage 时退回 summary 里的 files_reviewed，不显示总数', async () => {
    current = withTask({ status: 'completed', files_reviewed: 4 })
    renderPage()
    await screen.findByText('审查结果（0）')
    expect(screen.getByText('4')).toBeTruthy()
    expect(screen.queryByText('/ 4')).toBeNull()
  })
})

// 运行中必须能看出「一共几个审查单元、跑完几个」，否则长任务只有「执行中」
// 三个字，用户无法判断是在推进还是卡死了。
describe('运行中的进度', () => {
  it('审查阶段：显示审查单元 已完成/总数 与文件计数', async () => {
    current = {
      ...withTask({ status: 'running', files_reviewed: 0 }),
      progress: {
        phase: 'reviewing',
        bundles_total: 7, bundles_done: 3,
        files_total: 29, files_done: 12, files_failed: 2,
      },
    }
    renderPage()
    await screen.findByText('审查单元并发审查中')

    expect(screen.getByText('审查单元 3 / 7')).toBeTruthy()
    // 失败的文件也算「已处理」，否则进度会看起来卡住
    expect(screen.getByText(/文件 14 \/ 29（失败 2）/)).toBeTruthy()
  })

  it('分组阶段：还不知道总数，只说明在做语义分组', async () => {
    current = {
      ...withTask({ status: 'running' }),
      progress: {
        phase: 'grouping',
        bundles_total: 0, bundles_done: 0,
        files_total: 29, files_done: 0, files_failed: 0,
      },
    }
    renderPage()
    await screen.findByText(/正在做语义分组/)
    expect(screen.queryByText(/审查单元 \d+ \/ \d+/)).toBeNull()
    expect(screen.getByText(/文件 0 \/ 29/)).toBeTruthy()
  })

  it('没有 progress（还没起来）时不显示进度卡片', async () => {
    current = withTask({ status: 'running' })
    renderPage()
    await screen.findByText('审查结果（0）')
    expect(screen.queryByText(/审查单元并发审查中/)).toBeNull()
    expect(screen.queryByText(/正在做语义分组/)).toBeNull()
  })
})

// 这三个用例钉住「面板说 23:28 会重试，实际早就在跑了」的回归：
// 重试时刻只能是 next_retry_at 渲染出来的，不能是存在 error 里的一句话。
describe('重试状态', () => {
  it('排队等重试：说明是第几次，且不把时刻写进错误文案', async () => {
    current = withTask({
      status: 'queued', attempt: 1,
      next_retry_at: '2026-12-12T15:28:24.365147Z',
      error: 'nebula-auth/...: provider @http status=503',
    })
    renderPage()
    await screen.findByText('等待第 2 次尝试')
    expect(screen.getByText('下次自动重试')).toBeTruthy()
    expect(screen.queryByText(/将于 .* 自动重试/)).toBeNull()
  })

  it('重试已在跑：显示第 2 次尝试，且不残留上一轮的失败与重试时刻', async () => {
    current = withTask({
      status: 'running', attempt: 1, next_retry_at: '', error: '', finished_at: '',
      session_id: 'sess-1', ocr_status: '', exit_code: 0, message: '',
    })
    renderPage()
    await screen.findByText('第 2 次尝试')
    expect(screen.queryByText('下次自动重试')).toBeNull()
    expect(screen.queryByText(/自动重试/)).toBeNull()
  })

  it('没重试过的任务不显示次数标签', async () => {
    renderPage()
    await screen.findByText('审查结果（2）')
    expect(screen.queryByText(/次尝试/)).toBeNull()
  })
})

// 「续跑」和「重试」本来是同一件事（都走 --resume），只留一个按钮，少一个选择。
describe('重试按钮', () => {
  it('不再提供「续跑」按钮；失败且带 session 时「重试」可用并说明会接着跑', async () => {
    current = withTask({ status: 'failed', session_id: 'sess-1', error: 'provider @http status=503' })
    renderPage()
    await screen.findByText(/provider @http status=503/)

    expect(screen.queryByRole('button', { name: /续\s*跑/ })).toBeNull()
    const retry = screen.getByRole('button', { name: /重\s*试/ }) as HTMLButtonElement
    expect(retry.disabled).toBe(false)
    expect(retry.getAttribute('title')).toContain('session')
  })

  it('点「重试」调的是同一个 retry 接口，并提示会接着原 session 跑', async () => {
    const u = userEvent.setup()
    current = withTask({ status: 'failed', session_id: 'sess-1' })
    renderPage()
    await screen.findByText('重试')

    await u.click(screen.getByRole('button', { name: /重\s*试/ }))
    await waitFor(() => expect(apiMock.retryTask).toHaveBeenCalledWith('tsk_1'))
    expect(await screen.findByText('已重新排队，将接着原 session 跑')).toBeTruthy()
  })

  it('没有 session 时提示会从头跑一遍', async () => {
    current = withTask({ status: 'failed', session_id: '' })
    renderPage()
    await screen.findByText('重试')

    const retry = screen.getByRole('button', { name: /重\s*试/ })
    expect(retry.getAttribute('title')).toContain('从头跑')
  })
})
