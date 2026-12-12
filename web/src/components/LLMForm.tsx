import { useState } from 'react'
import {
  Alert, App as AntApp, Button, Card, Col, Form, Input, Modal, Row, Select, Space, Typography,
} from 'antd'
import { DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import { api } from '../api'
import type { LLMProfile, ThinkingOption } from '../types'

const PRESETS: ThinkingOption[] = [
  { label: '关闭', extra_body: { reasoning_effort: 'none' } },
  { label: '低', extra_body: { reasoning_effort: 'low' } },
  { label: '中', extra_body: { reasoning_effort: 'medium' } },
  { label: '高', extra_body: { reasoning_effort: 'high' } },
]

interface Props {
  profile: LLMProfile | null
  onClose: () => void
  onSaved: () => void
}

export default function LLMForm({ profile, onClose, onSaved }: Props) {
  const { message } = AntApp.useApp()
  const [form] = Form.useForm()
  const [saving, setSaving] = useState(false)

  const initialOpts: ThinkingOption[] = (() => {
    try { return JSON.parse(profile?.thinking_options || '[]') } catch { return [] }
  })()

  const save = async () => {
    const v = await form.validateFields()
    const opts = (v.thinking_options ?? []) as { label?: string; extra_body?: string }[]
    const normalized: ThinkingOption[] = []
    for (const o of opts) {
      if (!o?.label) { message.error('每个档位都要填名字'); return }
      let body: Record<string, unknown> = {}
      if (o.extra_body?.trim()) {
        try { body = JSON.parse(o.extra_body) }
        catch { message.error(`档位「${o.label}」的参数不是合法 JSON`); return }
      }
      normalized.push({ label: o.label, extra_body: body })
    }
    setSaving(true)
    try {
      await api.saveLLM({
        id: profile?.id ?? '',
        name: v.name,
        base_url: v.base_url,
        model: v.model,
        protocol: v.protocol,
        token: v.token ?? '',
        thinking_options: JSON.stringify(normalized),
        default_thinking: v.default_thinking ?? '',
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
      title={profile ? '编辑模型配置' : '新增模型配置'}
      onCancel={onClose} onOk={save} okText="保存" cancelText="取消"
      confirmLoading={saving}
    >
      <Alert
        type="info" showIcon style={{ marginBottom: 16 }}
        message="协议与地址"
        description={
          <>
            协议必须选 <code>openai</code> 才能对接 OpenAI 兼容网关；<code>base_url</code> 要带 <code>/v1</code>
            （OCR 会自行拼 <code>/chat/completions</code>）。协议留空会默认打 <code>/v1/messages</code>，
            表现为 404，很容易被误读成「API key 无效」。
          </>
        }
      />

      <Form
        form={form} layout="vertical"
        initialValues={{
          name: profile?.name ?? '',
          base_url: profile?.base_url ?? '',
          model: profile?.model ?? '',
          protocol: profile?.protocol ?? 'openai',
          default_thinking: profile?.default_thinking ?? undefined,
          thinking_options: initialOpts.map((o) => ({
            label: o.label, extra_body: JSON.stringify(o.extra_body ?? {}),
          })),
        }}
      >
        <Row gutter={16}>
          <Col span={12}>
            <Form.Item name="name" label="名称" rules={[{ required: true, message: '必填' }]}>
              <Input placeholder="omnigate-glm" />
            </Form.Item>
          </Col>
          <Col span={12}>
            <Form.Item name="model" label="模型" rules={[{ required: true, message: '必填' }]}>
              <Input placeholder="glm-5.3" />
            </Form.Item>
          </Col>
        </Row>
        <Row gutter={16}>
          <Col span={16}>
            <Form.Item name="base_url" label="Base URL" rules={[{ required: true, message: '必填' }]}>
              <Input placeholder="http://127.0.0.1:17777/v1" />
            </Form.Item>
          </Col>
          <Col span={8}>
            <Form.Item name="protocol" label="协议">
              <Select options={[{ value: 'openai', label: 'openai' }, { value: 'anthropic', label: 'anthropic' }]} />
            </Form.Item>
          </Col>
        </Row>
        <Form.Item
          name="token" label="API Token"
          extra={profile?.has_token ? '已保存，留空则不修改' : undefined}
        >
          <Input.Password placeholder={profile?.has_token ? '已配置' : 'sk-… / vk-…'} />
        </Form.Item>

        <Typography.Title level={5} style={{ marginTop: 8 }}>思考强度档位</Typography.Title>
        <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
          每个档位是原样合并进请求体的一段参数。不同提供商开关不同：
          OpenAI 兼容端点用 <code>reasoning_effort</code>，Anthropic 用 <code>thinking</code>。
          不需要就留空，走端点默认行为。
        </Typography.Paragraph>

        <Form.List name="thinking_options">
          {(fields, { add, remove }) => (
            <>
              {fields.map((f) => (
                <Card key={f.key} size="small" style={{ marginBottom: 8 }}
                  styles={{ body: { padding: 10 } }}>
                  <Space align="start" style={{ width: '100%' }}>
                    <Form.Item name={[f.name, 'label']} noStyle>
                      <Input placeholder="档位名，如 高" style={{ width: 130 }} />
                    </Form.Item>
                    <Form.Item name={[f.name, 'extra_body']} noStyle>
                      <Input placeholder='{"reasoning_effort":"high"}' style={{ width: 420, fontFamily: 'monospace' }} />
                    </Form.Item>
                    <Button danger size="small" icon={<DeleteOutlined />} onClick={() => remove(f.name)} />
                  </Space>
                </Card>
              ))}
              <Space>
                <Button size="small" icon={<PlusOutlined />} onClick={() => add({ label: '', extra_body: '{}' })}>
                  添加一行
                </Button>
                <Button
                  size="small" ghost
                  onClick={() => {
                    form.setFieldValue(
                      'thinking_options',
                      PRESETS.map((o) => ({ label: o.label, extra_body: JSON.stringify(o.extra_body) })),
                    )
                    message.info('已套用 OpenAI 四档预设，可继续改')
                  }}
                >
                  套用 OpenAI 四档预设
                </Button>
              </Space>
            </>
          )}
        </Form.List>

        <Form.Item name="default_thinking" label="默认档位（项目未选时使用）" style={{ marginTop: 16 }}>
          <Select
            allowClear placeholder="（不指定）"
            options={initialOpts.map((o) => ({ value: o.label, label: o.label }))}
          />
        </Form.Item>
      </Form>
    </Modal>
  )
}
