import dayjs from 'dayjs'
import relativeTime from 'dayjs/plugin/relativeTime'
import utc from 'dayjs/plugin/utc'
import 'dayjs/locale/zh-cn'
import { Tag } from 'antd'
import type { Severity, Task, TaskStatus } from '../types'

dayjs.extend(relativeTime)
dayjs.extend(utc)
dayjs.locale('zh-cn')

export const fmtTime = (s?: string) => (s ? dayjs(s).format('MM-DD HH:mm:ss') : '—')
export const fmtAgo = (s?: string) => (s ? dayjs(s).fromNow() : '—')

export function fmtDur(ms?: number) {
  if (!ms) return '—'
  const sec = ms / 1000
  if (sec < 60) return `${sec.toFixed(1)}s`
  return `${Math.floor(sec / 60)}m${Math.round(sec % 60)}s`
}

// 时间过滤必须带小数秒：库里是 RFC3339Nano（...T13:13:30.530215Z），
// 而 "...T00:00:00Z" 的 'Z' 在字典序上大于 '.'，会把同一天的记录错误排除。
export const dayStart = (d: dayjs.Dayjs) => d.startOf('day').utc().toISOString()
export const dayEnd = (d: dayjs.Dayjs) => d.endOf('day').utc().toISOString()

const STATUS_META: Record<TaskStatus, { text: string; color: string }> = {
  queued: { text: '排队中', color: 'default' },
  running: { text: '执行中', color: 'processing' },
  completed: { text: '已完成', color: 'success' },
  failed: { text: '失败', color: 'error' },
  canceled: { text: '已中断', color: 'warning' },
}

export const statusMeta = (s: TaskStatus) => STATUS_META[s] ?? { text: s, color: 'default' }
export const StatusTag = ({ status }: { status: TaskStatus }) => {
  const m = statusMeta(status)
  return <Tag color={m.color}>{m.text}</Tag>
}

const SEV_COLOR: Record<Severity, string> = {
  critical: 'red',
  high: 'orange',
  medium: 'gold',
  low: 'green',
}
export const SeverityTag = ({ severity }: { severity: Severity }) => (
  <Tag color={SEV_COLOR[severity] ?? 'default'}>{severity}</Tag>
)

// 任务范围的可读描述：PR 号 / 分支对 / 提交
export function rangeText(t: Task) {
  if (t.pr_number) return `MR #${t.pr_number}`
  if (t.head_ref && t.base_ref) return `${t.base_ref} → ${t.head_ref}`
  if (t.head_sha) return `提交 ${t.head_sha.slice(0, 8)}`
  return '工作区'
}

export const kindText = (t: Task) => (t.kind === 'pr_review' ? 'MR 审查' : '分支/提交')

/**
 * 「第几次尝试」的措辞必须跟状态走。
 *
 * 数据里只有 attempt（**已安排**的重试次数，失败时 +1、开跑前就被写进去），
 * 把它直接渲染成「已自动重试 N 次」会当场说错话：第一次失败后 attempt=1，
 * 但那一刻重试还没发生。所以按状态分开说：
 *   running → 正在跑第 attempt+1 轮
 *   queued + next_retry_at → 在等第 attempt+1 轮
 *   终态 → 一共跑了 attempt+1 轮
 */
export function attemptText(t: Task): string {
  if (t.status === 'running') return t.attempt > 0 ? `第 ${t.attempt + 1} 次尝试` : ''
  if (t.status === 'queued' && t.next_retry_at) return `等待第 ${t.attempt + 1} 次尝试`
  if (t.attempt > 0) return `共尝试 ${t.attempt + 1} 次`
  return ''
}
