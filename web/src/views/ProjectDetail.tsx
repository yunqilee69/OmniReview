import { useCallback, useEffect, useState } from 'react'
import {
  Alert, App as AntApp, Button, Card, Descriptions, Empty, Form, Input, Segmented,
  Select, Space, Spin, Table, Tag, Typography,
} from 'antd'
import { ArrowLeftOutlined, EditOutlined, PlayCircleOutlined } from '@ant-design/icons'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { api } from '../api'
import type { LLMProfile, Project, ProjectRule, PullSummary, Task } from '../types'
import { StatusTag, fmtAgo, fmtDur, fmtTime, rangeText } from '../lib/format'
import { usePolling } from '../lib/usePolling'
import ProjectForm from '../components/ProjectForm'
import ProjectRules from '../components/ProjectRules'

export default function ProjectDetail() {
  const { id = '' } = useParams()
  const nav = useNavigate()
  const { message, modal } = AntApp.useApp()

  const [project, setProject] = useState<Project | null>(null)
  const [llm, setLlm] = useState<LLMProfile[]>([])
  const [rules, setRules] = useState<ProjectRule[]>([])
  const [running, setRunning] = useState<Task[]>([])
  const [history, setHistory] = useState<Task[]>([])
  const [loading, setLoading] = useState(true)
  const [editing, setEditing] = useState(false)

  // 发起区
  const [mode, setMode] = useState<'branch' | 'mr'>('branch')
  const [branches, setBranches] = useState<string[]>([])
  const [branchErr, setBranchErr] = useState('')
  const [baseRef, setBaseRef] = useState('')
  const [headRef, setHeadRef] = useState('')
  const [pulls, setPulls] = useState<PullSummary[]>([])
  const [pullNote, setPullNote] = useState('')
  const [mrNumber, setMrNumber] = useState<number | undefined>()
  const [background, setBackground] = useState('')
  const [submitting, setSubmitting] = useState(false)

  const loadLive = useCallback(async () => {
    try {
      // 两张表一起刷：只刷「进行中」的话，任务刚跑完就会在历史表里继续显示「执行中」，
      // 直到用户手动刷新——那正是用户反馈的「页面数据不同步」。
      const [run, hist] = await Promise.all([
        api.listTasks({ project_id: id, status: 'queued,running', limit: 20 }),
        api.listTasks({ project_id: id, limit: 20 }),
      ])
      setRunning(run.items)
      setHistory(hist.items)
    } catch { /* 瞬时错误忽略，下个周期会再拉 */ }
  }, [id])

  // 项目页常驻 5s 轮询（原来轮询，这里换成公共 hook 并把历史表一起带上）
  usePolling(loadLive, 5000)

  const loadAll = useCallback(async () => {
    setLoading(true)
    try {
      const [p, profiles, projectRules, run, hist] = await Promise.all([
        api.getProject(id), api.listLLM(), api.listProjectRules(id),
        api.listTasks({ project_id: id, status: 'queued,running', limit: 20 }),
        api.listTasks({ project_id: id, limit: 20 }),
      ])
      setProject(p); setLlm(profiles); setRules(projectRules)
      setRunning(run.items); setHistory(hist.items)
    } catch (e) {
      message.error((e as Error).message)
    } finally {
      setLoading(false)
    }
  }, [id, message])

  useEffect(() => { loadAll() }, [loadAll])

  // 分支 / MR 列表按需加载
  useEffect(() => {
    if (mode !== 'branch' || branches.length > 0) return
    setBranchErr('')
    api.projectBranches(id)
      .then((r) => {
        setBranches(r.branches)
        setBaseRef(r.default)
        setHeadRef(r.branches.includes(r.default) ? r.default : (r.branches[0] ?? ''))
      })
      .catch((e) => setBranchErr((e as Error).message))
  }, [mode, id, branches.length])

  useEffect(() => {
    if (mode !== 'mr') return
    setPullNote('')
    api.projectPulls(id)
      .then((r) => { setPulls(r.pulls ?? []); setPullNote(r.note ?? '') })
      .catch((e) => setPullNote((e as Error).message))
  }, [mode, id])

  const submit = async () => {
    const body: Record<string, unknown> = { project_id: id, background: background.trim() }
    if (mode === 'branch') {
      if (!baseRef || !headRef) { message.warning('请选择基线分支和目标分支'); return }
      if (baseRef === headRef) {
        message.warning('基线分支和目标分支不能相同——那样不会有任何差异可以审')
        return
      }
      Object.assign(body, { kind: 'code_review', ref: headRef, base_ref: baseRef })
    } else {
      if (!mrNumber) { message.warning('请选择或填写 MR 号'); return }
      Object.assign(body, { kind: 'pr_review', pr_number: mrNumber })
    }
    setSubmitting(true)
    try {
      const r = await api.createTask(body)
      message.success(r.created === false ? '该提交已审过，复用已有任务' : '已创建审查任务')
      nav(`/tasks/${r.task.id}`)
    } catch (e) {
      message.error((e as Error).message)
    } finally {
      setSubmitting(false)
    }
  }

  const cancel = (t: Task) => {
    modal.confirm({
      title: '中断这个任务？',
      content: '已得结果会保留，之后可以续跑（不会重新烧 token）。',
      okText: '中断', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: async () => {
        try { await api.cancelTask(t.id); message.success('已置中断标记，worker 将在数秒内终止子进程'); loadLive() }
        catch (e) { message.error((e as Error).message) }
      },
    })
  }

  if (loading && !project) return <div style={{ padding: 60, textAlign: 'center' }}><Spin /></div>
  if (!project) return <Empty description="项目不存在" />

  const llmName = llm.find((x) => x.id === project.llm_profile_id)?.name ?? '未配置模型'
  const enabledRules = rules.filter((r) => r.enabled)

  const runningCols = [
    { title: '任务', dataIndex: 'id', render: (v: string) => <code style={{ fontSize: 12 }}>{v}</code> },
    { title: '范围', render: (_: unknown, t: Task) => <Typography.Text type="secondary">{rangeText(t)}</Typography.Text> },
    { title: '状态', render: (_: unknown, t: Task) => <StatusTag status={t.status} /> },
    { title: '开始', render: (_: unknown, t: Task) => <span title={fmtTime(t.started_at)}>{fmtAgo(t.started_at || t.created_at)}</span> },
    {
      title: '', width: 90, align: 'right' as const,
      render: (_: unknown, t: Task) => <Button size="small" danger onClick={() => cancel(t)}>中断</Button>,
    },
  ]

  const historyCols = [
    { title: '任务', dataIndex: 'id', render: (v: string) => <code style={{ fontSize: 12 }}>{v}</code> },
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
          <Link to="/projects"><Button type="text" icon={<ArrowLeftOutlined />}>项目</Button></Link>
          <Typography.Title level={4} style={{ margin: 0 }}>{project.name}</Typography.Title>
          {!project.enabled && <Tag>已停用</Tag>}
        </Space>
        <Button icon={<EditOutlined />} onClick={() => setEditing(true)}>编辑项目</Button>
      </Space>

      <Card size="small" style={{ marginBottom: 16 }}>
        <Descriptions column={{ xs: 1, sm: 2, lg: 3 }} size="small">
          <Descriptions.Item label="仓库">
            <span style={{ fontFamily: 'monospace' }}>{project.repo_full_name || project.repo_url}</span>
          </Descriptions.Item>
          <Descriptions.Item label="默认分支">{project.default_branch}</Descriptions.Item>
          <Descriptions.Item label="模型">{llmName}</Descriptions.Item>
          <Descriptions.Item label="思考强度">{project.thinking || '跟随模型默认'}</Descriptions.Item>
          <Descriptions.Item label="审查规则">
            {enabledRules.length
              ? <Tag color="blue">{enabledRules.map((r) => r.name).join(' / ')}</Tag>
              : '仅内置 + 仓库 rule.json'}
          </Descriptions.Item>
          <Descriptions.Item label="门禁">
            评论 ≥{project.report_severity} · 通知 ≥{project.notify_severity}
          </Descriptions.Item>
          <Descriptions.Item label="Effort">
            {project.effort} · 并发 {project.concurrency} · 超时 {project.timeout_min}m · 重试 {project.max_attempts}
          </Descriptions.Item>
        </Descriptions>
      </Card>

      <ProjectRules projectId={id} rules={rules} onChanged={loadAll} />

      <Card
        title="发起审查"
        extra={
          <Segmented
            value={mode}
            onChange={(v) => setMode(v as 'branch' | 'mr')}
            options={[{ label: '按分支', value: 'branch' }, { label: '按 MR', value: 'mr' }]}
          />
        }
      >
        {mode === 'branch' ? (
          branchErr ? (
            <Alert type="warning" showIcon message="读取分支失败" description={branchErr} style={{ marginBottom: 12 }} />
          ) : (
            <div style={{ display: 'flex', gap: 16, flexWrap: 'wrap' }}>
              <div style={{ flex: 1, minWidth: 220 }}>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>基线分支（对比起点）</Typography.Text>
                <Select
                  style={{ width: '100%' }} value={baseRef} onChange={setBaseRef}
                  options={branches.map((b) => ({ value: b, label: b }))}
                />
              </div>
              <div style={{ flex: 1, minWidth: 220 }}>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>目标分支（要审的内容）</Typography.Text>
                <Select
                  style={{ width: '100%' }} value={headRef} onChange={setHeadRef}
                  options={branches.map((b) => ({ value: b, label: b }))}
                />
              </div>
            </div>
          )
        ) : (
          <Space direction="vertical" style={{ width: '100%' }} size={8}>
            {pullNote && <Alert type="info" showIcon message={pullNote} />}
            <Select
              style={{ width: '100%' }} allowClear
              placeholder={pulls.length ? '选择一个开放的 MR' : '（该仓库没有可列出的 MR，可直接填号码）'}
              value={mrNumber}
              onChange={setMrNumber}
              options={pulls.map((p) => ({
                value: p.number,
                label: `#${p.number} ${p.title} (${p.head_ref} → ${p.base_ref})${p.draft ? ' [草稿]' : ''}`,
              }))}
            />
            <InputNumberWrapper value={mrNumber} onChange={setMrNumber} />
          </Space>
        )}

        <div style={{ marginTop: 16 }}>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            本次审查的补充信息（可选，会作为审查依据传给模型）
          </Typography.Text>
          <Input.TextArea
            rows={3} value={background} onChange={(e) => setBackground(e.target.value)}
            placeholder="例如：这次改动是把租户字典和平台字典合并展示，重点看覆盖逻辑与多租户隔离；文案必须走 i18n。"
          />
          <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: 6, marginBottom: 0 }}>
            比让模型自己从 diff 猜「这次改动想干什么」准得多，尤其适合有规范约束的仓库。
          </Typography.Paragraph>
        </div>

        <Button
          type="primary" icon={<PlayCircleOutlined />} loading={submitting}
          onClick={submit} style={{ marginTop: 16 }}
        >
          开始审查
        </Button>
      </Card>

      <Typography.Title level={5} style={{ marginTop: 24 }}>
        正在审查 {running.length > 0 && <Typography.Text type="secondary">（{running.length}）</Typography.Text>}
      </Typography.Title>
      <Card styles={{ body: { padding: 0 } }}>
        {running.length === 0 ? (
          <Empty description="当前没有正在跑的审查" image={Empty.PRESENTED_IMAGE_SIMPLE} style={{ margin: 24 }} />
        ) : (
          <Table
            rowKey="id" size="small" pagination={false}
            dataSource={running} columns={runningCols}
            onRow={(t) => ({ onClick: () => nav(`/tasks/${t.id}`), style: { cursor: 'pointer' } })}
          />
        )}
      </Card>

      <Typography.Title level={5} style={{ marginTop: 24 }}>最近审查</Typography.Title>
      <Card styles={{ body: { padding: 0 } }}>
        {history.length === 0 ? (
          <Empty description="还没有审查记录" image={Empty.PRESENTED_IMAGE_SIMPLE} style={{ margin: 24 }} />
        ) : (
          <Table
            rowKey="id" size="small" dataSource={history} columns={historyCols}
            pagination={{ pageSize: 10, hideOnSinglePage: true }}
            onRow={(t) => ({ onClick: () => nav(`/tasks/${t.id}`), style: { cursor: 'pointer' } })}
          />
        )}
      </Card>

      {editing && (
        <ProjectForm
          project={project}
          onClose={() => setEditing(false)}
          onSaved={() => { setEditing(false); loadAll() }}
        />
      )}
    </>
  )
}

// MR 号允许手填：没有访问令牌时列不出 MR，但仍可以按号码审查
function InputNumberWrapper({ value, onChange }: { value?: number; onChange: (v?: number) => void }) {
  return (
    <Form.Item label="MR 号" style={{ margin: 0 }}>
      <Input
        type="number" min={1} style={{ width: 200 }} value={value ?? ''}
        placeholder="例如 42"
        onChange={(e) => onChange(e.target.value ? Number(e.target.value) : undefined)}
      />
    </Form.Item>
  )
}
