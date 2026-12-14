import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { renderHook } from '@testing-library/react'
import { usePolling } from './usePolling'

const setVisible = (v: 'visible' | 'hidden') => {
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => v })
}

describe('usePolling', () => {
  beforeEach(() => { vi.useFakeTimers(); setVisible('visible') })
  afterEach(() => {
    vi.useRealTimers()
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
  })

  it('到点拉一次，卸载后不再拉', () => {
    const fn = vi.fn()
    const { unmount } = renderHook(() => usePolling(fn, 5000))
    vi.advanceTimersByTime(4999)
    expect(fn).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1)
    expect(fn).toHaveBeenCalledTimes(1)
    vi.advanceTimersByTime(5000)
    expect(fn).toHaveBeenCalledTimes(2)

    unmount()
    vi.advanceTimersByTime(20000)
    expect(fn).toHaveBeenCalledTimes(2)
  })

  it('active=false 时完全不轮询（没有活跃任务就别打扰后端）', () => {
    const fn = vi.fn()
    renderHook(() => usePolling(fn, 5000, false))
    vi.advanceTimersByTime(30000)
    expect(fn).not.toHaveBeenCalled()
  })

  it('页面不可见时跳过，切回来立刻补一次', () => {
    const fn = vi.fn()
    renderHook(() => usePolling(fn, 5000))
    setVisible('hidden')
    vi.advanceTimersByTime(15000)
    expect(fn).not.toHaveBeenCalled()

    setVisible('visible')
    document.dispatchEvent(new Event('visibilitychange'))
    expect(fn).toHaveBeenCalledTimes(1)
  })

  it('每次渲染换函数也不会丢轮询（内联箭头函数的陷阱）', () => {
    const a = vi.fn()
    const b = vi.fn()
    const { rerender } = renderHook(({ fn }) => usePolling(fn, 5000), { initialProps: { fn: a } })
    vi.advanceTimersByTime(5000)
    expect(a).toHaveBeenCalledTimes(1)

    rerender({ fn: b })
    vi.advanceTimersByTime(5000)
    expect(b).toHaveBeenCalledTimes(1)
  })
})
