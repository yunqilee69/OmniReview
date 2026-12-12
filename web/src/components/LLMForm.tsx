import { useMemo, useState } from 'react'
import {
  Alert, App as AntApp, Button, Card, Checkbox, Col, Form, Input, Modal, Row, Select,
  Space, Typography,
} from 'antd'
import { DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import { api } from '../api'
import type { LLMProfile, ThinkingOption } from '../types'

// OpenAI 兼容端点的四档预设。勾选即写入 thinking_options，
// 每档仍可在下面单独改 JSON，供非标准网关微调。
const PRESETS: ThinkingOption[] = [
  { label: '关闭', extra_body: { reasoning_effort: 'none' } },
  { label: '低', extra_body: { reasoning_effort: 'low' } },
  { label: '中', extra_body: { reasoning_effort: 'medium' } },
  { label: '高', extra_body: { reasoning_effort: 'high' } },
]
const PRESET_LABELS = PRESETS.map((p) => p.label)

/** 表单里每一行的形态：body 用字符串，方便直接编辑 JSON */
interface RowValue {
  label?: string
  extra_body?: string
}

interface Props {
  profile: LLMProfile | null
  onClose: () => void
  onSaved: () => void
}

export default function LLMForm({ profile, onClose, onSaved }: Props) {
  const { message } = AntApp.useApp()
  const [form] = Form.useForm()
  const [saving, setSaving] = useState(false)

  const initialRows: RowValue[] = useMemo(() => {
    let opts: ThinkingOption[] = []
    try { opts = JSON.parse(profile?.thinking_options || '[]') } catch { opts = [] }
    return opts.map((o) => ({ label: o.label, extra_body: JSON.stringify(o.extra_body ?? {}) }))
  }, [profile])

  // ★ 关键修复：默认档位下拉必须跟随当前编辑中的档位列表，
  //   而不是挂载时的初始值——否则刚加的档位选不到。
  const rows = Form.useWatch<RowValue[] | undefined>('thinking_options', form) ?? initialRows
  const liveLabels = (rows ?? []).map((r) => r?.label).filter((l): l is string => !!l)
  const presetChecked = PRESET_LABELS.filter((l) => liveLabels.includes(l))
  const customLabels = liveLabels.filter((l) => !PRESET_LABELS.includes(l))

  const setRows = (next: RowValue[]) => form.setFieldValue('thinking_options', next)

  const togglePreset = (checked: string[]) => {
    // 优先保留预设顺序；自定义档位原样保留在后面
    const kept = (rows ?? []).filter((r) => r?.label && !PRESET_LABELS.includes(r.label))
    const chosen = PRESETS.filter((p) => checked.includes(p.label))
      .map((p) => ({ label: p.label, extra_body: JSON.stringify(p.extra_body) }))
    setRows([...chosen, ...kept])
  }

  const save = async () => {
    const v = await form.validateFields()
    const list = (v.thinking_options ?? []) as RowValue[]
    const normalized: ThinkingOption[] = []
    for (const o of list) {
      if (!o?.label?.trim()) { message.error('每个档位都要填名字'); return }
      let body: Record<string, unknown> = {}
      if (o.extra_body?.trim()) {
        try { body = JSON.parse(o.extra_body) }
        catch { message.error(`档位「${o.label}」的参数不是合法 JSON`); return }
      }
      normalized.push({ label: o.label.trim(), extra_body: body })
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
      open width={780} destroyOnClose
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
          default_thinking: profile?.default_thinking || undefined,
          thinking_options: initialRows,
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

        {/* ---------- 思考强度 ---------- */}
        <Typography.Title level={5} style={{ marginTop: 4 }}>该模型支持哪些思考强度</Typography.Title>
        <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
          勾选后这些档位才会出现在项目里可选。每档对应一段原样合并进请求体的参数；
          OpenAI 兼容端点用 <code>reasoning_effort</code>，Anthropic 用 <code>thinking</code>。
        </Typography.Paragraph>

        <Space direction="vertical" size={10} style={{ width: '100%' }}>
          <Checkbox.Group
            value={presetChecked}
            onChange={(v) => togglePreset(v as string[])}
            options={PRESET_LABELS.map((l) => ({ label: l, value: l }))}
          />

          <Form.List name="thinking_options">
            {(fields, { add, remove }) => (
              <>
                {fields.map((f) => {
                  const isPreset = PRESET_LABELS.includes(rows?.[f.name]?.label ?? '')
                  return (
                    <Card
                      key={f.key} size="small" style={{ marginBottom: 6 }}
                      styles={{ body: { padding: '8px 10px' } }}
                    >
                      <Space align="start" style={{ width: '100%' }}>
                        <Form.Item name={[f.name, 'label']} noStyle>
                          <Input
                            placeholder="档位名" style={{ width: 120 }}
                            readOnly={isPreset}
                          />
                        </Form.Item>
                        <Form.Item name={[f.name, 'extra_body']} noStyle>
                          <Input
                            placeholder='{"reasoning_effort":"high"}'
                            style={{ width: 430, fontFamily: 'monospace', fontSize: 12 }}
                          />
                        </Form.Item>
                        <Button
                          danger size="small" icon={<DeleteOutlined />}
                          onClick={() => remove(f.name)}
                        />
                      </Space>
                    </Card>
                  )
                })}
                <Space>
                  <Button
                    size="small" icon={<PlusOutlined />}
                    onClick={() => add({ label: '', extra_body: '{}' })}
                  >
                    添加自定义档位
                  </Button>
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    {customLabels.length === 0 ? '（用于 reasoning_effort 之外的开关，如 thinking 预算）' : `自定义：${customLabels.join(' / ')}`}
                  </Typography.Text>
                </Space>
              </>
            )}
          </Form.List>
        </Space>

        <Form.Item
          name="default_thinking" label="默认档位（项目未单独选择时使用）"
          style={{ marginTop: 16 }}
          extra={liveLabels.length
            ? `可选：${liveLabels.join(' / ')}`
            : '先在上面勾选或添加档位'}
        >
          <Select
            allowClear placeholder="（不指定）" disabled={liveLabels.length === 0}
            options={liveLabels.map((l) => ({ value: l, label: l }))}
          />
        </Form.Item>
      </Form>
    </Modal>
  )
}
