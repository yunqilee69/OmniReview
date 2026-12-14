import { useCallback, useEffect, useState } from 'react'
import {
  Alert, App as AntApp, Button, Card, Col, Divider, Form, Input, InputNumber, Row, Select,
  Space, Table, Tag, Typography,
} from 'antd'
import { PlusOutlined, ReloadOutlined } from '@ant-design/icons'
import { api, tokenStore } from '../api'
import type { LLMProfile, Settings, ThinkingOption } from '../types'
import LLMForm from '../components/LLMForm'

export default function Config() {
  const { message, modal } = AntApp.useApp()
  const [llm, setLlm] = useState<LLMProfile[]>([])
  const [settings, setSettings] = useState<Settings | null>(null)
  const [loading, setLoading] = useState(true)

  const [llmEditing, setLlmEditing] = useState<LLMProfile | null | undefined>(undefined)

  const [form] = Form.useForm()
  const [defForm] = Form.useForm()
  const [token, setToken] = useState(tokenStore.get())

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const [a, c] = await Promise.all([api.listLLM(), api.getSettings()])
      setLlm(a); setSettings(c)
      form.setFieldsValue({
        public_base_url: c.public_base_url,
        github_api_base: c.github_api_base,
        webhook_secret: '',
      })
      defForm.setFieldsValue({
        default_effort: c.default_effort || undefined,
        default_concurrency: c.default_concurrency ? Number(c.default_concurrency) : undefined,
        default_timeout_min: c.default_timeout_min ? Number(c.default_timeout_min) : undefined,
      })
    } catch (e) {
      message.error((e as Error).message)
    } finally {
      setLoading(false)
    }
  }, [message, form, defForm])

  useEffect(() => { load() }, [load])

  // 删除前必须问一句：模型配置里存着令牌，删掉不可恢复，
  // 而且还有项目在用时后端会直接拒绝（409），所以理由写在弹窗里。
  const removeLLM = (p: LLMProfile) => {
    modal.confirm({
      title: `删除模型「${p.name}」？`,
      content: '删除后不可恢复，令牌也会一并消失。若还有项目在用这份配置，需要先在项目里换掉。',
      okText: '确认删除', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: async () => {
        try {
          await api.deleteLLM(p.id)
          message.success('已删除')
          load()
        } catch (e) {
          message.error((e as Error).message)
        }
      },
    })
  }

  const thinkingLabels = (p: LLMProfile) => {
    try { return (JSON.parse(p.thinking_options || '[]') as ThinkingOption[]).map((o) => o.label) }
    catch { return [] }
  }

  const saveWebhook = async () => {
    const v = await form.validateFields()
    try {
      const body: Record<string, unknown> = {
        public_base_url: v.public_base_url ?? '',
        github_api_base: v.github_api_base ?? '',
      }
      if (v.webhook_secret) body.webhook_secret = v.webhook_secret
      await api.saveSettings(body)
      message.success('已保存')
      load()
    } catch (e) { message.error((e as Error).message) }
  }

  const genSecret = () => {
    const a = new Uint8Array(24); crypto.getRandomValues(a)
    form.setFieldValue('webhook_secret', Array.from(a).map((b) => b.toString(16).padStart(2, '0')).join(''))
    message.info('已生成，记得点保存')
  }

  const clearSecret = async () => {
    try {
      await api.saveSettings({ clear_webhook_secret: true })
      message.success('已清除')
      load()
    } catch (e) { message.error((e as Error).message) }
  }

  const saveDefaults = async () => {
    const v = await defForm.validateFields()
    try {
      await api.saveSettings({
        default_effort: v.default_effort ?? '',
        default_concurrency: v.default_concurrency ? String(v.default_concurrency) : '',
        default_timeout_min: v.default_timeout_min ? String(v.default_timeout_min) : '',
      })
      message.success('已保存')
      load()
    } catch (e) { message.error((e as Error).message) }
  }

  return (
    <>
      <Space style={{ width: '100%', justifyContent: 'space-between', marginBottom: 16 }}>
        <Space align="baseline">
          <Typography.Title level={4} style={{ margin: 0 }}>配置</Typography.Title>
          <Typography.Text type="secondary">模型、Webhook 在这里维护；审查规则在各项目详情里维护</Typography.Text>
        </Space>
        <Button icon={<ReloadOutlined />} onClick={load} loading={loading}>刷新</Button>
      </Space>

      {/* ---------- 模型 ---------- */}
      <Card
        title="模型"
        extra={<Button type="primary" size="small" icon={<PlusOutlined />} onClick={() => setLlmEditing(null)}>新增模型</Button>}
        style={{ marginBottom: 16 }}
      >
        <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
          每份模型配置可带多个<b>思考强度档位</b>（如「关闭 / 低 / 高」），每档是一段原样合并进请求体的参数。
          项目审查时按需选一个。
        </Typography.Paragraph>
        <Table
          rowKey="id" size="small" pagination={false} dataSource={llm}
          locale={{ emptyText: '还没有配置模型' }}
          columns={[
            { title: '名称', dataIndex: 'name' },
            { title: '端点', dataIndex: 'base_url', render: (v: string) => <code style={{ fontSize: 12 }}>{v}</code> },
            { title: '模型', dataIndex: 'model', render: (v: string) => <code style={{ fontSize: 12 }}>{v}</code> },
            { title: '协议', dataIndex: 'protocol', width: 100 },
            {
              title: '思考强度',
              render: (_: unknown, p: LLMProfile) => {
                const labels = thinkingLabels(p)
                return labels.length
                  ? labels.map((l) => <Tag key={l} color={l === p.default_thinking ? 'blue' : undefined}>{l}</Tag>)
                  : <Typography.Text type="secondary">未配置</Typography.Text>
              },
            },
            {
              title: '令牌', width: 100,
              render: (_: unknown, p: LLMProfile) =>
                p.has_token ? <Tag color="green">已配置</Tag> : <Tag>未配置</Tag>,
            },
            {
              title: '', width: 140, align: 'right' as const,
              render: (_: unknown, p: LLMProfile) => (
                <Space size={0}>
                  <Button size="small" type="link" onClick={() => setLlmEditing(p)}>编辑</Button>
                  <Button size="small" type="link" danger onClick={() => removeLLM(p)}>删除</Button>
                </Space>
              ),
            },
          ]}
        />
      </Card>

      {/* ---------- Webhook ---------- */}
      <Card title="Webhook" style={{ marginBottom: 16 }}>
        <Form form={form} layout="vertical">
          <Form.Item label="入站地址（填到仓库的 Webhook 里）">
            <Space.Compact style={{ width: '100%' }}>
              <Input readOnly value={settings?.webhook_url} style={{ fontFamily: 'monospace' }} />
              <Button onClick={() => { navigator.clipboard?.writeText(settings?.webhook_url ?? ''); message.success('已复制') }}>
                复制
              </Button>
            </Space.Compact>
          </Form.Item>
          <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
            Content type 选 <code>application/json</code>，事件只勾 <code>Pull requests</code>。
            只处理 opened / synchronize / reopened，其它事件一律 200 丢弃（GitHub 会对非 2xx 反复重投）。
          </Typography.Paragraph>

          <Form.Item
            label="验签密钥（Secret）"
            extra={settings?.webhook_secret_set
              ? `已配置：${settings.webhook_secret_hint}（留空不修改）`
              : '未配置——此时任何请求都会被接受，仅适合本机调试'}
          >
            <Space.Compact style={{ width: '100%' }}>
              <Form.Item name="webhook_secret" noStyle>
                <Input.Password placeholder={settings?.webhook_secret_set ? '留空不修改' : '手动填写或点右侧生成'} />
              </Form.Item>
              <Button onClick={genSecret}>生成</Button>
              {settings?.webhook_secret_set && <Button danger onClick={clearSecret}>清除</Button>}
            </Space.Compact>
          </Form.Item>

          <Row gutter={16}>
            <Col span={12}>
              <Form.Item name="public_base_url" label="公开访问地址">
                <Input placeholder="http://10.0.0.1:7788" />
              </Form.Item>
            </Col>
            <Col span={12}>
              <Form.Item name="github_api_base" label="GitHub API 基址" extra="GitHub Enterprise 填 https://ghe.内网/api/v3">
                <Input placeholder="https://api.github.com" />
              </Form.Item>
            </Col>
          </Row>
          <Button type="primary" onClick={saveWebhook}>保存</Button>
        </Form>
      </Card>

      {/* ---------- 默认值 ---------- */}
      <Card title="新建项目时的默认值" style={{ marginBottom: 16 }}>
        <Form form={defForm} layout="vertical">
          <Row gutter={16}>
            <Col span={8}>
              <Form.Item name="default_effort" label="Effort（审查投入）">
                <Select allowClear placeholder="默认 medium"
                  options={['low', 'medium', 'high'].map((v) => ({ value: v, label: v }))} />
              </Form.Item>
            </Col>
            <Col span={8}>
              <Form.Item name="default_concurrency" label="并发子任务">
                <InputNumber min={1} max={16} style={{ width: '100%' }} placeholder="2" />
              </Form.Item>
            </Col>
            <Col span={8}>
              <Form.Item name="default_timeout_min" label="超时（分钟）">
                <InputNumber min={1} max={180} style={{ width: '100%' }} placeholder="15" />
              </Form.Item>
            </Col>
          </Row>
          <Alert
            type="info" showIcon style={{ marginBottom: 12 }}
            message="并发建议 2 —— ocr 默认 8 个子任务 × 每个 20 万 token 会直接打爆 provider 限流。"
          />
          <Button type="primary" onClick={saveDefaults}>保存</Button>
        </Form>
      </Card>

      {/* ---------- 智能体接入 ---------- */}
      <Card title="智能体 / API 接入" style={{ marginBottom: 16 }}>
        <Typography.Paragraph type="secondary">
          智能体可以通过 REST API 创建 PR 或分支审查任务、轮询状态并获取 findings。接口为异步任务：创建成功返回 202，不代表审查已经完成。
        </Typography.Paragraph>
        <Space wrap>
          <Button href="/docs/openapi.yaml" target="_blank" rel="noreferrer">OpenAPI 接口文档</Button>
          <Button href="/docs/agent-skill.md" target="_blank" rel="noreferrer">Agent Skill 使用说明</Button>
          <Button href="https://github.com/yunqilee69/OmniReview/blob/main/docs/skills/omnireview-review/SKILL.md" target="_blank" rel="noreferrer">仓库 Skill 源文件</Button>
        </Space>
        <Typography.Paragraph type="secondary" style={{ marginTop: 12, marginBottom: 0, fontSize: 12 }}>
          需要在 Agent 客户端安装 <code>omnireview-review</code> Skill，并配置服务地址、项目 ID（以及服务端要求的管理令牌）。
        </Typography.Paragraph>
      </Card>

      {/* ---------- 令牌 ---------- */}
      <Card title="访问令牌">
        <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
          服务端设置了 <code>OMNIREVIEW_ADMIN_TOKEN</code> 时，面板与 API 都需要令牌。
          令牌只存在浏览器本地，不上传服务端。
        </Typography.Paragraph>
        <Space.Compact style={{ width: 400 }}>
          <Input.Password value={token} onChange={(e) => setToken(e.target.value)} placeholder="留空表示清除" />
          <Button onClick={() => { tokenStore.set(token.trim()); message.success(token.trim() ? '已保存' : '已清除') }}>
            保存
          </Button>
        </Space.Compact>
        <Divider />
        <Typography.Text type="secondary">已登记项目见「项目」页；模型 {llm.length} 份。</Typography.Text>
      </Card>

      {llmEditing !== undefined && (
        <LLMForm profile={llmEditing} onClose={() => setLlmEditing(undefined)} onSaved={() => { setLlmEditing(undefined); load() }} />
      )}
    </>
  )
}
