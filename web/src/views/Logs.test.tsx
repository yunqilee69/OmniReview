import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import { App as AntApp } from 'antd'
import { MemoryRouter } from 'react-router-dom'
import Logs from './Logs'
import type { Task } from '../types'

const task = (over: Partial<Task>): Task => ({
  id: 'tsk_1', project_id: 'prj_1', kind: 'code_review', trigger: 'api',
  pr_number: 0, title: '', base_ref: 'master', head_ref: 'feat/x',
  base_sha: 'aaaa', head_sha: 'bbbb', merge_base_sha: 'aaaa', background: '',
  status: 'queued', cancel_requested: false, attempt: 0, next_retry_at: '',
  session_id: '', ocr_status: '', ocr_pid: 0, ocr_started_at: '', output_path: '',
  exit_code: 0, error: '', message: '',
  files_reviewed: 0, comments_count: 0, total_tokens: 0, elapsed_ms: 0,
  created_at: '2026-12-12T00:00:00.000000Z', started_at: '', finished_at: '',
  ...over,
})

// 第一次拉是「排队中」，之后是「失败」——用来验证轮询真的把页面刷新了
let calls = 0
const listTasks = vi.fn(async () => {
  calls++
  const item = calls === 1 ? task({ status: 'queued' }) : task({ status: 'failed' })
  return { items: [item], total: 1 }
})

vi.mock('../api', () => ({
  api: {
    listProjects: async () => [{ id: 'prj_1', name: 'p1' }],
    listTasks: (...a: unknown[]) => (listTasks as unknown as (...x: unknown[]) => unknown)(...a),
  },
}))

const renderPage = () =>
  render(
    <AntApp>
      <MemoryRouter><Logs /></MemoryRouter>
    </AntApp>,
  )

describe('日志列表的自动刷新', () => {
  beforeEach(() => { calls = 0; listTasks.mockClear(); vi.useFakeTimers() })
  afterEach(() => { vi.useRealTimers() })

  it('有排队任务时每 5 秒自动刷新，状态自己走到最终态', async () => {
    renderPage()
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(screen.getAllByText('排队中').length).toBeGreaterThan(0)

    // 没到点不拉
    await act(async () => { await vi.advanceTimersByTimeAsync(4000) })
    expect(listTasks).toHaveBeenCalledTimes(1)

    await act(async () => { await vi.advanceTimersByTimeAsync(1000) })
    expect(listTasks).toHaveBeenCalledTimes(2)
    expect(screen.getAllByText('失败').length).toBeGreaterThan(0)
  })

  it('没有活跃任务时不再轮询', async () => {
    calls = 1 // 让第一次返回「失败」
    renderPage()
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(screen.getAllByText('失败').length).toBeGreaterThan(0)

    await act(async () => { await vi.advanceTimersByTimeAsync(30000) })
    expect(listTasks).toHaveBeenCalledTimes(1)
  })
})
