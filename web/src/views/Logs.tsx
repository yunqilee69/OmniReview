import { useCallback, useEffect, useState } from 'react'
import {
  App as AntApp, Button, Card, DatePicker, Select, Space, Table, Typography,
} from 'antd'
import { ReloadOutlined } from '@ant-design/icons'
import dayjs, { type Dayjs } from 'dayjs'
import { useNavigate } from 'react-router-dom'
import { api } from '../api'
import type { Project, Task } from '../types'
import { StatusTag, dayEnd, dayStart, fmtAgo, fmtDur, fmtTime, kindText, rangeText } from '../lib/format'
import { usePolling } from '../lib/usePolling'

const PAGE = 50

export default function Logs() {
  const nav = useNavigate()
  const { message } = AntApp.useApp()
  const [projects, setProjects] = useState<Project[]>([])
  const [items, setItems] = useState<Task[]>([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(false)

  const [projectId, setProjectId] = useState<string>()
  const [status, setStatus] = useState<string>()
  const [kind, setKind] = useState<string>()
  const [range, setRange] = useState<[Dayjs, Dayjs] | null>(null)
  const [page, setPage] = useState(1)

  useEffect(() => {
    api.listProjects().then(setProjects).catch((e) => message.error((e as Error).message))
  }, [message])

  const load = useCallback(async (silent = false) => {
    if (!silent) setLoading(true)
    try {
      const r = await api.listTasks({
        project_id: projectId,
        status,
        kind,
        since: range?.[0] ? dayStart(range[0]) : undefined,
        until: range?.[1] ? dayEnd(range[1]) : undefined,
        limit: PAGE,
        offset: (page - 1) * PAGE,
      })
      setItems(r.items); setTotal(r.total)
    } catch (e) {
      // 轮询的失败不该糊用户一脸：下个周期会再拉，手动刷新时再报错
      if (!silent) message.error((e as Error).message)
    } finally {
      if (!silent) setLoading(false)
    }
  }, [projectId, status, kind, range, page, message])

  useEffect(() => { load() }, [load])

  // 当前页上有排队/执行中的任务就自动刷新：否则用户看到的永远是打开那一刻的快照，
  // 任务早跑完了页面还写着「排队中」，看起来像 worker 卡住。
  const active = items.some((t) => t.status === 'running' || t.status === 'queued')
  usePolling(() => load(true), 5000, active)

  const reset = () => {
    setProjectId(undefined); setStatus(undefined); setKind(undefined)
    setRange(null); setPage(1)
  }

  const columns = [
    { title: '任务', dataIndex: 'id', render: (v: string) => <code style={{ fontSize: 12 }}>{v}</code> },
    {
      title: '项目',
      render: (_: unknown, t: Task) => projects.find((p) => p.id === t.project_id)?.name ?? t.project_id,
    },
    { title: '类型', render: (_: unknown, t: Task) => <Typography.Text type="secondary" style={{ fontSize: 12 }}>{kindText(t)}</Typography.Text> },
    { title: '范围', render: (_: unknown, t: Task) => <Typography.Text type="secondary" style={{ fontSize: 12 }}>{rangeText(t)}</Typography.Text> },
    { title: '状态', render: (_: unknown, t: Task) => <StatusTag status={t.status} /> },
    { title: '发现', dataIndex: 'comments_count', align: 'right' as const },
    { title: 'tokens', dataIndex: 'total_tokens', align: 'right' as const },
    { title: '重试', render: (_: unknown, t: Task) => (t.attempt ? `${t.attempt}/自动` : '—'), align: 'right' as const },
    { title: '耗时', render: (_: unknown, t: Task) => fmtDur(t.elapsed_ms), align: 'right' as const },
    { title: '创建', render: (_: unknown, t: Task) => <span title={fmtTime(t.created_at)}>{fmtAgo(t.created_at)}</span> },
  ]

  return (
    <>
      <Space style={{ width: '100%', justifyContent: 'space-between', marginBottom: 16 }}>
        <Space align="baseline">
          <Typography.Title level={4} style={{ margin: 0 }}>日志</Typography.Title>
          <Typography.Text type="secondary">共 {total} 条</Typography.Text>
        </Space>
      </Space>

      <Card size="small" style={{ marginBottom: 16 }}>
        <Space wrap size={12}>
          <div>
            <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block' }}>项目</Typography.Text>
            <Select
              allowClear style={{ width: 190 }} placeholder="全部项目" value={projectId}
              onChange={(v) => { setProjectId(v); setPage(1) }}
              options={projects.map((p) => ({ value: p.id, label: p.name }))}
            />
          </div>
          <div>
            <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block' }}>状态</Typography.Text>
            <Select
              allowClear style={{ width: 140 }} placeholder="全部状态" value={status}
              onChange={(v) => { setStatus(v); setPage(1) }}
              options={[
                { value: 'queued', label: '排队中' },
                { value: 'running', label: '执行中' },
                { value: 'completed', label: '已完成' },
                { value: 'failed', label: '失败' },
                { value: 'canceled', label: '已中断' },
              ]}
            />
          </div>
          <div>
            <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block' }}>类型</Typography.Text>
            <Select
              allowClear style={{ width: 160 }} placeholder="全部类型" value={kind}
              onChange={(v) => { setKind(v); setPage(1) }}
              options={[
                { value: 'pr_review', label: 'MR 审查' },
                { value: 'code_review', label: '分支 / 提交审查' },
              ]}
            />
          </div>
          <div>
            <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block' }}>创建时间</Typography.Text>
            <DatePicker.RangePicker
              value={range} onChange={(v) => { setRange(v as [Dayjs, Dayjs] | null); setPage(1) }}
              presets={[
                { label: '今天', value: [dayjs().startOf('day'), dayjs().endOf('day')] },
                { label: '最近 7 天', value: [dayjs().subtract(6, 'day').startOf('day'), dayjs().endOf('day')] },
                { label: '最近 30 天', value: [dayjs().subtract(29, 'day').startOf('day'), dayjs().endOf('day')] },
              ]}
            />
          </div>
          <div style={{ paddingTop: 20 }}>
            <Space>
              <Button onClick={reset}>重置</Button>
              <Button icon={<ReloadOutlined />} onClick={() => load()}>刷新</Button>
            </Space>
          </div>
        </Space>
      </Card>

      <Card styles={{ body: { padding: 0 } }}>
        <Table
          rowKey="id" size="small" loading={loading} dataSource={items} columns={columns}
          onRow={(t) => ({ onClick: () => nav(`/tasks/${t.id}`), style: { cursor: 'pointer' } })}
          pagination={{
            current: page, pageSize: PAGE, total, showSizeChanger: false,
            onChange: setPage, showTotal: (n) => `共 ${n} 条`,
          }}
        />
      </Card>
    </>
  )
}
