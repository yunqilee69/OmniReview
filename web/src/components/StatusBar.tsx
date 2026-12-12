import { Alert, Space, Tooltip, Typography } from 'antd'
import { CheckCircleFilled, CloseCircleFilled, WarningFilled } from '@ant-design/icons'
import type { SystemStatus } from '../types'

/** 顶栏右侧的状态点：一眼看出 worker 在不在 */
export function StatusPill({ status }: { status: SystemStatus | null }) {
  if (!status) return null
  const online = status.worker.online
  const q = status.queue
  const waiting = q.queued + q.waiting_retry
  const color = online ? '#34d399' : '#ff5d5d'
  const icon = online
    ? (waiting > 0 ? <WarningFilled style={{ color: '#ff9f43' }} /> : <CheckCircleFilled style={{ color }} />)
    : <CloseCircleFilled style={{ color }} />

  const tip = (
    <div style={{ fontSize: 12 }}>
      <div>{online ? `worker 在线（${status.worker.online_count} 个）` : '没有在线 worker'}</div>
      <div>运行中 {q.running} · 排队 {q.queued} · 待重试 {q.waiting_retry}</div>
      <div style={{ opacity: 0.8, marginTop: 4 }}>{status.hint}</div>
      {status.worker.instances.length > 0 && (
        <div style={{ opacity: 0.7, marginTop: 4 }}>
          {status.worker.instances.map((i) => (
            <div key={i.id}>{i.host} · pid {i.pid} · {i.age_seconds}s 前心跳</div>
          ))}
        </div>
      )}
    </div>
  )

  return (
    <Tooltip title={tip} placement="bottomRight">
      <Space size={6} style={{ cursor: 'default', paddingRight: 4 }}>
        {icon}
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {online ? (waiting > 0 ? `${waiting} 个待跑` : '空闲') : 'worker 离线'}
        </Typography.Text>
      </Space>
    </Tooltip>
  )
}

/** 离线时的横幅：必须显眼，否则用户会一直等一个永远不会跑的任务 */
export function StatusBanner({ status }: { status: SystemStatus | null }) {
  if (!status) return null
  const q = status.queue
  if (!status.worker.online) {
    return (
      <Alert
        type="error" banner showIcon
        message="没有在线的 worker —— 排队的任务不会被取走"
        description={
          <>
            {status.hint}
            <br />
            请确认 <code>worker</code> 进程或容器在运行（<code>docker compose ps</code> /
            <code>omnireview worker</code>）。超过 {status.offline_after_seconds} 秒没有心跳即判定离线。
          </>
        }
      />
    )
  }
  if (q.waiting_retry > 0) {
    return (
      <Alert
        type="warning" banner showIcon
        message={`${q.waiting_retry} 个任务在等待自动重试`}
        description={
          status.queue.next_wake_at
            ? `最近一次将在 ${new Date(status.queue.next_wake_at).toLocaleTimeString('zh-CN', { hour12: false })} 执行；重试会复用 session，不会重新烧 token。`
            : undefined
        }
      />
    )
  }
  return null
}
