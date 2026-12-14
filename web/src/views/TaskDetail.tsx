import { useCallback, useEffect, useRef, useState } from 'react'
import {
  Alert, App as AntApp, Button, Card, Col, Collapse, Descriptions, Empty, Progress as AntProgress,
  Row, Space, Spin, Statistic, Table, Tag, Typography,
} from 'antd'
import {
  ArrowLeftOutlined, CopyOutlined, DownloadOutlined, PauseCircleOutlined,
  RedoOutlined, SendOutlined,
} from '@ant-design/icons'
import { Link, useParams } from 'react-router-dom'
import { api } from '../api'
import type { Dispatch, Finding, Task, TaskResult } from '../types'
import { SeverityTag, StatusTag, attemptText, fmtDur, fmtTime, kindText, rangeText } from '../lib/format'
import { copyText } from '../lib/clipboard'
import { findingToMarkdown, findingsToMarkdown } from '../lib/findingMd'

export default function TaskDetail() {
  const { id = '' } = useParams()
  const { message, modal } = AntApp.useApp()
  const [data, setData] = useState<TaskResult | null>(null)
  const [repo, setRepo] = useState('')
  const [loading, setLoading] = useState(true)
  const timer = useRef<number | null>(null)

  const load = useCallback(async (silent = false) => {
    if (!silent) setLoading(true)
    try {
      const r = await api.taskResult(id)
      setData(r)
      // 仓库名只用于"复制出去给开发智能体"的抬头，失败也不该影响主流程
      api.getProject(r.task.project_id)
        .then((p) => setRepo(p.repo_full_name || p.repo_url))
        .catch(() => setRepo(''))
    } catch (e) {
      message.error((e as Error).message)
    } finally {
      if (!silent) setLoading(false)
    }
  }, [id, message])

  useEffect(() => { load() }, [load])

  // 还在跑就自动刷新
  const running = data?.task.status === 'running' || data?.task.status === 'queued'
  useEffect(() => {
    if (!running) return
    timer.current = window.setInterval(() => {
      if (document.visibilityState === 'visible') load(true)
    }, 4000)
    return () => { if (timer.current) window.clearInterval(timer.current) }
  }, [running, load])

  const copy = async (text: string, okText: string) => {
    const ok = await copyText(text)
    if (ok) message.success(okText)
    else message.error('复制失败：浏览器不允许写入剪贴板，请手动选择文本')
  }

  const act = async (fn: () => Promise<unknown>, okText: string) => {
    try {
      await fn()
      message.success(okText)
      load(true)
    } catch (e) {
      message.error((e as Error).message)
    }
  }

  if (loading && !data) return <div style={{ padding: 60, textAlign: 'center' }}><Spin /></div>
  if (!data) return <Empty description="任务不存在" />
  const t: Task = data.task
  const findings = data.findings ?? []
  const counts = findings.reduce<Record<string, number>>((m, f) => {
    m[f.severity] = (m[f.severity] || 0) + 1
    return m
  }, {})
  const actionable = (counts.critical || 0) + (counts.high || 0)

  // 「文件已审」直接用 ocr summary 的 files_reviewed 是错的：实测它把**试过但失败**的
  // 文件也算进去（29 个文件全失败时它照样报 29），于是面板会显示「已审 29」而覆盖率
  // 写着「完成 0 · 失败 29」，自相矛盾。真实完成数只能来自 coverage：完成 ∪ 复用。
  const cov = data.coverage
  const filesDone = cov ? cov.completed + cov.reused : (t.files_reviewed || 0)
  // 没有 coverage 时不显示总数：此时 files_reviewed 的语义本身就不可信，写「n / n」是假精确。
  const filesTotal = cov ? cov.selected : null
  const canCancel = t.status === 'queued' || t.status === 'running'
  const canRetry = ['failed', 'canceled', 'completed'].includes(t.status)
  // 运行中的 bundle 级进度：ocr 先串行做语义分组（一次 LLM 调用），
  // 再按组并发审查。分组完成前还不知道要跑几个 bundle，此时只能显示阶段。
  const prog = data.progress
  const progPhaseText = prog
    ? prog.phase === 'grouping'
      ? '正在做语义分组（把相关文件打包成审查单元）'
      : prog.phase === 'reviewing'
        ? '审查单元并发审查中'
        : '准备中（解析 diff、过滤文件、匹配规则）'
    : ''

  const confirmCancel = () => modal.confirm({
    title: '确认中断？', content: '已得结果会保留。之后点「重试」会接着这份 session 跑，不重头烧 token。',
    okText: '中断', okButtonProps: { danger: true }, cancelText: '取消',
    onOk: () => act(() => api.cancelTask(t.id), '已置中断标记，worker 将在数秒内终止子进程'),
  })

  return (
    <>
      <Space style={{ width: '100%', justifyContent: 'space-between', marginBottom: 16 }} wrap>
        <Space align="baseline" wrap>
          <Link to="/logs"><Button type="text" icon={<ArrowLeftOutlined />}>日志</Button></Link>
          <Typography.Title level={5} style={{ margin: 0, fontFamily: 'monospace', fontSize: 14 }}>{t.id}</Typography.Title>
          <StatusTag status={t.status} />
          {attemptText(t) && <Tag color="orange">{attemptText(t)}</Tag>}
        </Space>
        <Space wrap>
          <Button danger icon={<PauseCircleOutlined />} disabled={!canCancel} onClick={confirmCancel}>中断</Button>
          <Button
            icon={<RedoOutlined />} disabled={!canRetry}
            title={t.session_id
              ? '清零重试计数后重新排队；会用已有 session 接着跑，上一轮已完成的文件直接复用'
              : '清零重试计数后重新排队；没有可续的 session，会从头跑一遍'}
            onClick={() => act(
              () => api.retryTask(t.id),
              t.session_id ? '已重新排队，将接着原 session 跑' : '已重新排队',
            )}
          >
            重试
          </Button>
          <Button
            icon={<SendOutlined />} disabled={!['completed', 'failed'].includes(t.status)}
            onClick={() => act(() => api.redispatchTask(t.id), '已重发通知（不会重跑审查）')}
          >
            重发通知
          </Button>
          <Button
            icon={<DownloadOutlined />}
            onClick={() => {
              const w = window.open('', '_blank')
              w?.document.write(
                `<pre style="white-space:pre-wrap;font:12px/1.5 monospace;padding:16px;background:#0f1115;color:#e6e8ee">${
                  JSON.stringify(data, null, 2).replace(/[<>&]/g, (c) => ({ '<': '&lt;', '>': '&gt;', '&': '&amp;' }[c] as string))
                }</pre>`,
              )
            }}
          >
            原始 JSON
          </Button>
        </Space>
      </Space>

      {(data.incomplete_files ?? 0) > 0 && (
        <Alert
          type="warning" showIcon style={{ marginBottom: 16 }}
          message={`覆盖不完整：${data.incomplete_files} 个文件没审完`}
          description="下面的结论不代表全量代码。"
        />
      )}

      {/* 运行中才显示：让用户知道「一共要审几个单元、已经跑完几个」，
          否则只有「执行中」三个字，长任务看起来像卡住了。 */}
      {progPhaseText && (
        <Card size="small" style={{ marginBottom: 16 }}>
          <Space direction="vertical" size={8} style={{ width: '100%' }}>
            <Space wrap style={{ width: '100%', justifyContent: 'space-between' }}>
              <Typography.Text>{progPhaseText}</Typography.Text>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {prog!.files_total > 0
                  ? `文件 ${prog!.files_done + prog!.files_failed} / ${prog!.files_total}${
                      prog!.files_failed > 0 ? `（失败 ${prog!.files_failed}）` : ''
                    }`
                  : '正在统计文件数…'}
              </Typography.Text>
            </Space>
            {prog!.bundles_total > 0 ? (
              <AntProgress
                percent={Math.round((prog!.bundles_done / prog!.bundles_total) * 100)}
                format={() => `审查单元 ${prog!.bundles_done} / ${prog!.bundles_total}`}
                status={prog!.phase === 'reviewing' ? 'active' : 'normal'}
              />
            ) : (
              <AntProgress percent={100} status="active" showInfo={false} />
            )}
          </Space>
        </Card>
      )}

      <Row gutter={12} style={{ marginBottom: 16 }}>
        <Col xs={12} md={5}><Card size="small"><Statistic title="需处理 (critical/high)" value={actionable} valueStyle={{ color: '#ff5d5d' }} /></Card></Col>
        <Col xs={12} md={5}><Card size="small"><Statistic title="全部发现" value={findings.length} /></Card></Col>
        <Col xs={12} md={5}>
          <Card size="small">
            <Statistic
              title="文件已审"
              value={filesDone}
              suffix={filesTotal === null ? undefined : (
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>/ {filesTotal}</Typography.Text>
              )}
            />
          </Card>
        </Col>
        <Col xs={12} md={5}><Card size="small"><Statistic title="tokens" value={t.total_tokens || 0} /></Card></Col>
        <Col xs={24} md={4}><Card size="small"><Statistic title="耗时" value={fmtDur(t.elapsed_ms)} /></Card></Col>
      </Row>

      <Card size="small" style={{ marginBottom: 16 }}>
        <Descriptions column={{ xs: 1, sm: 2 }} size="small">
          <Descriptions.Item label="类型">{kindText(t)} · 触发 {t.trigger}</Descriptions.Item>
          <Descriptions.Item label="范围">{rangeText(t)}</Descriptions.Item>
          {t.title && <Descriptions.Item label="MR 标题" span={2}>{t.title}</Descriptions.Item>}
          {t.head_sha && (
            <Descriptions.Item label="提交区间" span={2}>
              <code>{(t.merge_base_sha || t.base_sha).slice(0, 10)} .. {t.head_sha.slice(0, 10)}</code>
            </Descriptions.Item>
          )}
          {t.background && (
            <Descriptions.Item label="补充信息" span={2}>
              <Typography.Paragraph style={{ margin: 0, whiteSpace: 'pre-wrap' }}>{t.background}</Typography.Paragraph>
            </Descriptions.Item>
          )}
          <Descriptions.Item label="ocr 状态">
            {t.ocr_status || '—'} {t.exit_code ? `（退出码 ${t.exit_code}）` : ''}
          </Descriptions.Item>
          <Descriptions.Item label="session"><code>{t.session_id || '—'}</code></Descriptions.Item>
          {t.status === 'running' && t.ocr_pid > 0 && (
            <Descriptions.Item label="ocr 进程">
              <Tag color="processing">pid {t.ocr_pid}</Tag>
              <span style={{ opacity: 0.7, fontSize: 12 }}>
                启动于 {fmtTime(t.ocr_started_at)}
              </span>
            </Descriptions.Item>
          )}
          <Descriptions.Item label="创建 / 完成">
            {fmtTime(t.created_at)} → {fmtTime(t.finished_at)}
          </Descriptions.Item>
          {t.status === 'queued' && t.next_retry_at && (
            <Descriptions.Item label="下次自动重试">
              <Tag color="orange">{fmtTime(t.next_retry_at)}（第 {t.attempt + 1} 次）</Tag>
            </Descriptions.Item>
          )}
          {data.coverage && (
            <Descriptions.Item label="覆盖率" span={2}>
              选中 {data.coverage.selected} · 完成 {data.coverage.completed} · 复用 {data.coverage.reused} · 失败 {data.coverage.failed} · 排除 {data.coverage.excluded}
            </Descriptions.Item>
          )}
          {t.message && <Descriptions.Item label="消息" span={2}>{t.message}</Descriptions.Item>}
          {t.error && (
            <Descriptions.Item label="错误" span={2}>
              <Space align="start">
                <Typography.Text type="danger">{t.error}</Typography.Text>
                <Button
                  size="small" type="text" icon={<CopyOutlined />}
                  onClick={() => copy(t.error, '已复制错误信息')}
                />
              </Space>
            </Descriptions.Item>
          )}
        </Descriptions>
      </Card>

      <Space style={{ width: '100%', justifyContent: 'space-between', alignItems: 'center', margin: '8px 0' }}>
        <Typography.Title level={5} style={{ margin: 0 }}>审查结果（{findings.length}）</Typography.Title>
        <Space>
          <Button
            size="small" icon={<CopyOutlined />} disabled={findings.length === 0}
            title="把全部问题整理成一段可直接粘给开发智能体的文本"
            onClick={() => copy(findingsToMarkdown(t, findings, repo), '已复制全部问题（可直接粘给开发智能体）')}
          >
            复制全部问题
          </Button>
          {findings.some((f) => f.severity === 'critical' || f.severity === 'high') && (
            <Button
              size="small" type="primary" ghost icon={<CopyOutlined />}
              title="只复制 critical / high"
              onClick={() => copy(
                findingsToMarkdown(t, findings.filter((f) => ['critical', 'high'].includes(f.severity)), repo),
                '已复制需处理的问题（critical / high）',
              )}
            >
              复制需处理
            </Button>
          )}
        </Space>
      </Space>
      {findings.length === 0 ? (
        <Card><Empty description={t.status === 'failed' ? '审查失败，请看上面的错误' : '没有发现记录'} /></Card>
      ) : (
        <Collapse
          items={findings.map((f: Finding) => ({
            key: f.id,
            extra: (
              <Button
                size="small" type="text" icon={<CopyOutlined />}
                title="复制这一条"
                onClick={(e) => { e.stopPropagation(); copy(findingToMarkdown(f, repo), '已复制这一条') }}
              />
            ),
            label: (
              <Space wrap>
                <SeverityTag severity={f.severity} />
                <Tag>{f.category}</Tag>
                <code style={{ fontSize: 12 }}>{f.path}:{f.start_line}{f.end_line && f.end_line !== f.start_line ? `-${f.end_line}` : ''}</code>
                <Typography.Text ellipsis style={{ maxWidth: 620 }}>{f.content}</Typography.Text>
                {f.is_new && <Tag color="green">新增</Tag>}
              </Space>
            ),
            children: (
              <>
                <Typography.Paragraph style={{ whiteSpace: 'pre-wrap' }}>{f.content}</Typography.Paragraph>
                {f.existing_code && (
                  <>
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>当前代码</Typography.Text>
                    <pre style={{ background: '#0b0d12', padding: 12, borderRadius: 8, overflow: 'auto', fontSize: 12 }}>
                      {f.existing_code}
                    </pre>
                  </>
                )}
                {f.suggestion_code && (
                  <>
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>建议修改</Typography.Text>
                    <pre style={{ background: '#0b0d12', padding: 12, borderRadius: 8, overflow: 'auto', fontSize: 12 }}>
                      {f.suggestion_code}
                    </pre>
                  </>
                )}
                <Typography.Text type="secondary" style={{ fontSize: 11, fontFamily: 'monospace' }}>
                  指纹 {f.fingerprint.slice(0, 12)}
                </Typography.Text>
              </>
            ),
          }))}
        />
      )}

      {data.dispatches?.length > 0 && (
        <>
          <Typography.Title level={5} style={{ marginTop: 24 }}>分发记录</Typography.Title>
          <Card styles={{ body: { padding: 0 } }}>
            <Table
              rowKey="id" size="small" pagination={false} dataSource={data.dispatches as Dispatch[]}
              columns={[
                { title: '渠道', dataIndex: 'channel', width: 140 },
                { title: '目标', dataIndex: 'target', render: (v: string) => <code style={{ fontSize: 12 }}>{v}</code> },
                {
                  title: '状态', dataIndex: 'status', width: 90,
                  render: (v: string) => v === 'ok' ? <Tag color="green">成功</Tag> : v === 'failed' ? <Tag color="red">失败</Tag> : <Tag>跳过</Tag>,
                },
                { title: 'HTTP', dataIndex: 'http_code', width: 80, align: 'right' as const },
                { title: '说明', dataIndex: 'last_error', render: (v: string) => <Typography.Text type="secondary" style={{ fontSize: 12 }}>{v}</Typography.Text> },
              ]}
            />
          </Card>
        </>
      )}
    </>
  )
}
