import { useCallback, useEffect, useState } from 'react'
import {
  App as AntApp, Button, Card, Col, Empty, Row, Space, Spin, Tag, Typography,
} from 'antd'
import { DeleteOutlined, EditOutlined, PlusOutlined, RightOutlined } from '@ant-design/icons'
import { useNavigate } from 'react-router-dom'
import { api } from '../api'
import type { LLMProfile, Project, Task } from '../types'
import { StatusTag, fmtAgo, fmtTime } from '../lib/format'
import ProjectForm from '../components/ProjectForm'

type Row_ = { project: Project; last: Task | null }

export default function Projects() {
  const nav = useNavigate()
  const { message, modal } = AntApp.useApp()
  const [rows, setRows] = useState<Row_[]>([])
  const [llm, setLlm] = useState<LLMProfile[]>([])
  const [loading, setLoading] = useState(true)
  const [editing, setEditing] = useState<Project | null | undefined>(undefined)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const [projects, profiles] = await Promise.all([api.listProjects(), api.listLLM()])
      setLlm(profiles)
      // 每个项目带一条最近任务，卡片上直接能看到「最近怎样了」
      const withLast = await Promise.all(
        projects.map(async (p) => {
          try {
            const r = await api.listTasks({ project_id: p.id, limit: 1 })
            return { project: p, last: r.items[0] ?? null }
          } catch {
            return { project: p, last: null }
          }
        }),
      )
      setRows(withLast)
    } catch (e) {
      message.error((e as Error).message)
    } finally {
      setLoading(false)
    }
  }, [message])

  useEffect(() => { load() }, [load])

  const llmName = (id: string) => llm.find((x) => x.id === id)?.name ?? '未配置模型'

  const confirmDelete = (p: Project) => {
    modal.confirm({
      title: `删除项目「${p.name}」？`,
      content: '它的审查历史会一并删除，不可恢复。',
      okText: '删除', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: async () => {
        try {
          await api.deleteProject(p.id)
          message.success('已删除')
          load()
        } catch (e) { message.error((e as Error).message) }
      },
    })
  }

  return (
    <>
      <Space style={{ width: '100%', justifyContent: 'space-between', marginBottom: 16 }}>
        <Space align="baseline">
          <Typography.Title level={4} style={{ margin: 0 }}>项目</Typography.Title>
          <Typography.Text type="secondary">{rows.length} 个</Typography.Text>
        </Space>
        <Button type="primary" icon={<PlusOutlined />} onClick={() => setEditing(null)}>
          新增项目
        </Button>
      </Space>

      {loading ? (
        <div style={{ padding: 60, textAlign: 'center' }}><Spin /></div>
      ) : rows.length === 0 ? (
        <Card><Empty description="还没有项目，点右上角新增" /></Card>
      ) : (
        <Row gutter={[16, 16]}>
          {rows.map(({ project: p, last }) => (
            <Col key={p.id} xs={24} sm={12} lg={8} xxl={6}>
              <Card
                hoverable
                onClick={() => nav(`/projects/${p.id}`)}
                actions={[
                  <EditOutlined key="edit" onClick={(e) => { e.stopPropagation(); setEditing(p) }} />,
                  <DeleteOutlined key="del" onClick={(e) => { e.stopPropagation(); confirmDelete(p) }} />,
                ]}
              >
                <Space direction="vertical" size={4} style={{ width: '100%' }}>
                  <Space style={{ width: '100%', justifyContent: 'space-between' }}>
                    <Typography.Text strong style={{ fontSize: 15 }}>{p.name}</Typography.Text>
                    {!p.enabled && <Tag>已停用</Tag>}
                  </Space>
                  <Typography.Text
                    type="secondary" ellipsis
                    style={{ fontFamily: 'monospace', fontSize: 12 }}
                    title={p.repo_url}
                  >
                    {p.repo_full_name || p.repo_url}
                  </Typography.Text>

                  <div style={{ marginTop: 6, display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                    {last ? (
                      <>
                        <StatusTag status={last.status} />
                        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                          {last.comments_count || 0} 条发现 ·{' '}
                          <span title={fmtTime(last.created_at)}>{fmtAgo(last.created_at)}</span>
                        </Typography.Text>
                      </>
                    ) : (
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>还没有审查记录</Typography.Text>
                    )}
                  </div>
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    {llmName(p.llm_profile_id)}
                    {p.thinking ? ` · ${p.thinking}` : ''}
                  </Typography.Text>
                </Space>
              </Card>
            </Col>
          ))}
          <Col xs={24} sm={12} lg={8} xxl={6}>
            <Card
              hoverable onClick={() => setEditing(null)}
              style={{ borderStyle: 'dashed', textAlign: 'center', minHeight: 148 }}
              styles={{ body: { paddingTop: 44 } }}
            >
              <Space direction="vertical" size={2}>
                <PlusOutlined style={{ fontSize: 20, color: '#9aa3b2' }} />
                <Typography.Text type="secondary">新增项目</Typography.Text>
              </Space>
            </Card>
          </Col>
        </Row>
      )}

      <Space style={{ marginTop: 16 }}>
        <Button type="link" onClick={() => nav('/logs')} icon={<RightOutlined />}>
          查看全部审查日志
        </Button>
      </Space>

      {editing !== undefined && (
        <ProjectForm
          project={editing}
          onClose={() => setEditing(undefined)}
          onSaved={() => { setEditing(undefined); load() }}
        />
      )}
    </>
  )
}
