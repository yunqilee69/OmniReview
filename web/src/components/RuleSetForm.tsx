import { App as AntApp, AutoComplete, Form, Input, Modal, Select } from 'antd'
import { useState } from 'react'
import { api } from '../api'
import type { ProjectRule } from '../types'

const GLOB_PRESETS = [
  '**/*.java', '**/*.{py,pyi,ipynb}', '**/*.go', '**/*.{ts,js,tsx,jsx}',
  '**/*{mapper,dao}*.xml', '**/pom.xml', '**/*.sql', '.github/workflows/**/*.{yaml,yml}',
]

interface Props {
  projectId: string
  ruleSet: ProjectRule | null
  preset?: { name: string; path_glob: string; content: string }
  onClose: () => void
  onSaved: () => void
}

export default function RuleSetForm({ projectId, ruleSet, preset, onClose, onSaved }: Props) {
  const { message } = AntApp.useApp()
  const [form] = Form.useForm()
  const [saving, setSaving] = useState(false)

  const save = async () => {
    const v = await form.validateFields()
    setSaving(true)
    try {
      await api.saveProjectRule(projectId, {
        id: ruleSet?.id ?? '',
        name: v.name,
        path_glob: v.path_glob ?? '',
        content: v.content,
        merge_system_rule: v.merge_system_rule !== false,
        enabled: v.enabled !== false,
        note: v.note ?? '',
      })
      message.success('已保存')
      onSaved()
    } catch (e) {
      message.error((e as Error).message)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      open width={760} destroyOnClose
      title={ruleSet ? '编辑规则' : '新增规则'}
      onCancel={onClose} onOk={save} okText="保存" cancelText="取消"
      confirmLoading={saving}
    >
      <Form
        form={form} layout="vertical"
        initialValues={{
          name: ruleSet?.name ?? preset?.name ?? '',
          path_glob: ruleSet?.path_glob ?? preset?.path_glob ?? '',
          content: ruleSet?.content ?? preset?.content ?? '',
          merge_system_rule: ruleSet ? ruleSet.merge_system_rule : true,
          enabled: ruleSet ? ruleSet.enabled : true,
          note: ruleSet?.note ?? '',
        }}
      >
        <Form.Item name="name" label="名称" rules={[{ required: true, message: '必填' }]}>
          <Input placeholder="Java 团队强制规范" />
        </Form.Item>

        <Form.Item
          name="path_glob" label="作用范围"
          extra="glob 相对仓库根。留空等于 **/*（所有文件）"
        >
          <AutoComplete
            options={GLOB_PRESETS.map((v) => ({ value: v }))}
            placeholder="**/*.java"
            filterOption={(input, opt) => (opt?.value ?? '').includes(input)}
          />
        </Form.Item>

        <Form.Item
          name="content" label="规则内容" rules={[{ required: true, message: '不能为空' }]}
          extra="Markdown。会拼进 ocr 的 Review Checklist 段"
        >
          <Input.TextArea
            rows={8} style={{ fontFamily: 'monospace', fontSize: 12 }}
            placeholder={'#### 团队强制\n- Service 层禁止拼 SQL，一律走 MyBatis Mapper\n- 新增文案必须走 i18n 词条'}
          />
        </Form.Item>

        <Form.Item
          name="merge_system_rule" label="与内置规则的关系"
          extra="选「替换」会关掉该范围内的内置检查项，除非你明确要用自己的一套替代，否则保持叠加"
        >
          <Select options={[
            { value: true, label: '叠加在内置规则之上（推荐）' },
            { value: false, label: '替换内置规则' },
          ]} />
        </Form.Item>

        <Form.Item name="enabled" label="状态">
          <Select options={[{ value: true, label: '启用' }, { value: false, label: '停用' }]} />
        </Form.Item>

        <Form.Item name="note" label="备注">
          <Input placeholder="可选" />
        </Form.Item>
      </Form>
    </Modal>
  )
}
