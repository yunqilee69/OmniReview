import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import { StatusBanner, StatusPill } from './StatusBar'
import type { SystemStatus } from '../types'

const st = (over: Partial<SystemStatus> = {}): SystemStatus => ({
  time: '2026-12-12T00:00:00Z',
  hint: '执行器在线，任务将在下一次轮询（数秒内）被取走',
  offline_after_seconds: 30,
  executor: { online: true, online_count: 1, instances: [], concurrency: 1 },
  queue: { queued: 0, waiting_retry: 0, running: 0, next_wake_at: '' },
  ...over,
})

describe('审查执行器状态条', () => {
  it('在线且空闲时不出横幅（不打扰）', () => {
    const { container } = render(<StatusBanner status={st()} />)
    expect(container.textContent).toBe('')
  })

  it('执行器没心跳时出红色横幅并说明后果', () => {
    render(
      <StatusBanner
        status={st({
          hint: '审查执行器心跳中断超过 30 秒：任务不会被取走，请重启 serve 并查看日志',
          executor: { online: false, online_count: 0, instances: [], concurrency: 1 },
          queue: { queued: 3, waiting_retry: 0, running: 0, next_wake_at: '' },
        })}
      />,
    )
    // getByText 会命中父节点导致 multiple，直接看整体文本更稳
    const alert = screen.getByRole('alert')
    expect(alert.textContent).toContain('审查执行器没有心跳')
    // 必须说清"任务不会被取走"，否则用户只会以为只是慢
    expect(alert.textContent).toContain('不会被取走')
    // 执行器在 serve 里，指错地方等于让人去查一个不存在的进程
    expect(alert.textContent).toContain('serve')
  })

  it('有任务在等重试时提示重试不影响 token', () => {
    render(<StatusBanner status={st({ queue: { queued: 0, waiting_retry: 2, running: 0, next_wake_at: '' } })} />)
    expect(screen.getByText(/2 个任务在等待自动重试/)).toBeTruthy()
  })

  it('顶栏状态点：在线显示空闲，有排队时显示待跑数', () => {
    const { rerender } = render(<StatusPill status={st()} />)
    expect(screen.getByText('空闲')).toBeTruthy()
    rerender(<StatusPill status={st({ queue: { queued: 2, waiting_retry: 1, running: 1, next_wake_at: '' } })} />)
    expect(screen.getByText('3 个待跑')).toBeTruthy()
  })

  it('顶栏状态点：执行器停了要直接写出来', () => {
    render(<StatusPill status={st({ executor: { online: false, online_count: 0, instances: [], concurrency: 1 } })} />)
    expect(screen.getByText('执行器停止')).toBeTruthy()
  })

  it('status 还没拉到时什么都不渲染（不闪烁）', () => {
    const { container } = render(<StatusBanner status={null} />)
    expect(container.textContent).toBe('')
    const { container: c2 } = render(<StatusPill status={null} />)
    expect(c2.textContent).toBe('')
  })
})
