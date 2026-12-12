import { useEffect, useState } from 'react'
import { api } from '../api'
import type { SystemStatus } from '../types'

/**
 * 轮询 /api/status。
 *
 * 为什么需要：serve 与 worker 是两个进程。worker 挂了以后，任务照样能建、
 * 状态照样显示「排队中」，但永远没人执行——这是最难排查的一类"卡住"。
 * 面板必须能一眼看出"没有 worker 在线"。
 *
 * 10 秒一次，页面不可见时跳过（切回标签页会立刻再拉一次）。
 */
export function useSystemStatus(intervalMs = 10_000) {
  const [status, setStatus] = useState<SystemStatus | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    let alive = true
    const tick = async () => {
      try {
        const s = await api.systemStatus()
        if (!alive) return
        setStatus(s)
        setError('')
      } catch (e) {
        if (alive) setError((e as Error).message)
      }
    }
    tick()
    const t = window.setInterval(() => {
      if (document.visibilityState === 'visible') tick()
    }, intervalMs)
    const onVisible = () => { if (document.visibilityState === 'visible') tick() }
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      alive = false
      window.clearInterval(t)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [intervalMs])

  return { status, error }
}
