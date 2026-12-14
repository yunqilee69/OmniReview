import { useEffect, useRef, useState } from 'react'
import { Alert, App as AntApp, Button, Card, Space, Table, Tag, Typography } from 'antd'
import { DownloadOutlined, PlusOutlined, UploadOutlined } from '@ant-design/icons'
import { api, type RulesPreview } from '../api'
import type { ProjectRule, RulePack } from '../types'
import RuleSetForm from './RuleSetForm'
import BuiltinRulesModal from './BuiltinRulesModal'

interface Props {
  projectId: string
  rules: ProjectRule[]
  onChanged: () => void
}

export default function ProjectRules({ projectId, rules, onChanged }: Props) {
  const { message, modal } = AntApp.useApp()
  const [selected, setSelected] = useState<string[]>([])
  const [editing, setEditing] = useState<ProjectRule | null | undefined>(undefined)
  const [preset, setPreset] = useState<{ name: string; path_glob: string; content: string } | undefined>()
  const [builtinOpen, setBuiltinOpen] = useState(false)
  const [exporting, setExporting] = useState(false)
  const [preview, setPreview] = useState<RulesPreview | null>(null)
  const fileRef = useRef<HTMLInputElement>(null)

  // 规则一改就要重新问后端「现在到底会传什么」。
  // 前端自己猜一份判断，迟早和后端 composeRules 说的不一样。
  useEffect(() => {
    let alive = true
    api.previewRules(projectId)
      .then((p) => { if (alive) setPreview(p) })
      .catch(() => { if (alive) setPreview(null) })
    return () => { alive = false }
  }, [projectId, rules])

  const exportSelected = async () => {
    if (selected.length === 0) return
    setExporting(true)
    try {
      const pack = await api.exportProjectRules(projectId, selected)
      const blob = new Blob([JSON.stringify(pack, null, 2)], { type: 'application/json' })
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = `omnireview-rules-${selected.length}.json`
      a.click()
      URL.revokeObjectURL(url)
      message.success(`已导出 ${pack.rules.length} 条`)
    } catch (e) {
      message.error((e as Error).message)
    } finally {
      setExporting(false)
    }
  }

  const onFile = async (file: File) => {
    let pack: RulePack
    try {
      pack = JSON.parse(await file.text()) as RulePack
    } catch {
      message.error('不是合法的规则包 JSON')
      return
    }
    if (!pack?.rules?.length) {
      message.error('规则包是空的')
      return
    }
    try {
      const res = await api.importProjectRules(projectId, pack)
      message.success(`已导入 ${res.imported} 条`)
      onChanged()
    } catch (e) {
      message.error((e as Error).message)
    }
  }

  return (
    <Card
      title="审查规则"
      style={{ marginBottom: 16 }}
      extra={
        <Space>
          <Button size="small" onClick={() => setBuiltinOpen(true)}>查看内置默认规则</Button>
          <Button
            size="small" icon={<DownloadOutlined />}
            disabled={selected.length === 0} loading={exporting}
            onClick={exportSelected}
          >
            导出勾选{selected.length > 0 ? `（${selected.length}）` : ''}
          </Button>
          <Button size="small" icon={<UploadOutlined />} onClick={() => fileRef.current?.click()}>
            导入
          </Button>
          <Button type="primary" size="small" icon={<PlusOutlined />} onClick={() => { setPreset(undefined); setEditing(null) }}>
            新增规则
          </Button>
          <input
            ref={fileRef} type="file" accept="application/json,.json" hidden
            onChange={(e) => {
              const f = e.target.files?.[0]
              e.target.value = ''
              if (f) onFile(f)
            }}
          />
        </Space>
      }
    >
      <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 8 }}>
        这些规则只属于这个项目。内置语言规则按文件类型自动生效，不需要在这里配。
        复用时勾选后导出，到另一个项目导入——导入的是当时的快照，之后互不影响。
      </Typography.Paragraph>
      {preview?.error ? (
        <Alert
          type="error" showIcon style={{ marginBottom: 12 }}
          message="规则结构不合法，审查会直接失败"
          description={preview.error}
        />
      ) : preview ? (
        <Alert
          type={preview.applied ? 'success' : 'info'}
          showIcon
          style={{ marginBottom: 12 }}
          message={preview.applied
            ? `审查会传 --rule（${preview.entries.length} 条生效）`
            : '审查不传 --rule'}
          description={
            <>
              {preview.note}
              {preview.entries.some((e) => e.source === 'legacy_rules_json') && (
                <div style={{ marginTop: 4 }}>
                  其中 {preview.entries.filter((e) => e.source === 'legacy_rules_json').length} 条
                  来自项目的旧字段 <code>rules_json</code>，面板里改不了——保存一次项目会把它迁成上面的规则。
                </div>
              )}
            </>
          }
        />
      ) : null}
      <Table
        rowKey="id" size="small" pagination={false} dataSource={rules}
        locale={{ emptyText: '还没有项目规则' }}
        rowSelection={{
          selectedRowKeys: selected,
          onChange: (keys) => setSelected(keys.map(String)),
        }}
        columns={[
          { title: '名称', dataIndex: 'name' },
          { title: '作用范围', dataIndex: 'path_glob', render: (v: string) => <code style={{ fontSize: 12 }}>{v}</code> },
          {
            title: '与内置规则', width: 120,
            render: (_: unknown, r: ProjectRule) =>
              r.merge_system_rule ? <Tag color="green">叠加</Tag> : <Tag color="red">替换内置</Tag>,
          },
          {
            title: '状态', width: 90,
            render: (_: unknown, r: ProjectRule) => (r.enabled ? <Tag color="green">启用</Tag> : <Tag>停用</Tag>),
          },
          {
            title: '', width: 110, align: 'right' as const,
            render: (_: unknown, r: ProjectRule) => (
              <Space size={0}>
                <Button size="small" type="link" onClick={() => { setPreset(undefined); setEditing(r) }}>编辑</Button>
                <Button
                  size="small" type="link" danger
                  onClick={() => {
                    modal.confirm({
                      title: `删除规则「${r.name}」？`,
                      okText: '删除', okButtonProps: { danger: true }, cancelText: '取消',
                      onOk: async () => {
                        try {
                          await api.deleteProjectRule(projectId, r.id)
                          message.success('已删除')
                          setSelected((cur) => cur.filter((id) => id !== r.id))
                          onChanged()
                        } catch (e) { message.error((e as Error).message) }
                      },
                    })
                  }}
                >
                  删除
                </Button>
              </Space>
            ),
          },
        ]}
      />
      {editing !== undefined && (
        <RuleSetForm
          projectId={projectId}
          ruleSet={editing} preset={preset}
          onClose={() => { setEditing(undefined); setPreset(undefined) }}
          onSaved={() => { setEditing(undefined); setPreset(undefined); onChanged() }}
        />
      )}
      {builtinOpen && (
        <BuiltinRulesModal
          onClose={() => setBuiltinOpen(false)}
          onUseAsBase={(r) => {
            setBuiltinOpen(false)
            setPreset({ name: `自定义 · ${r.pattern}`, path_glob: r.pattern, content: r.content })
            setEditing(null)
          }}
        />
      )}
    </Card>
  )
}
