import { useEffect, useState } from 'react'
import { api } from '../api'
import type { SystemStatus } from '../types'

/**
 * 轮询 /api/status。
 *
 * 为什么需要：审查执行器跑在 serve 进程内。执行循环要是停了（panic 逃逸、
 * 卡死），面板照样能建任务、照样显示「排队中」，但永远没人取——
 * 这是最难排查的一类"卡住"，必须能一眼看出来。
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
