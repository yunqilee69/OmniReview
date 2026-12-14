import { useEffect, useRef } from 'react'

/**
 * 定时拉一次数据，页面不可见时跳过，切回标签页立刻补一次。
 *
 * 为什么列表页也需要：「日志」「项目详情」原来是纯手动刷新，
 * 一个后台任务失败或刚被 worker 取走，页面会一直显示几分钟前的快照——
 * 用户看到的「排队中 / 将于 X 重试」早就不是事实了。轮询是最便宜的解法。
 *
 * fn 用 ref 转存：调用方通常传内联箭头函数，把它放进依赖数组会让
 * interval 每次渲染都重建（等于永不触发）。
 */
export function usePolling(fn: () => void | Promise<void>, intervalMs: number, active = true) {
  const ref = useRef(fn)
  ref.current = fn

  useEffect(() => {
    if (!active || intervalMs <= 0) return
    const tick = () => {
      if (document.visibilityState !== 'visible') return
      void ref.current()
    }
    const t = window.setInterval(tick, intervalMs)
    const onVisible = () => { tick() }
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      window.clearInterval(t)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [active, intervalMs])
}
