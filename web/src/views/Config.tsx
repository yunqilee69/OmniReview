import { useCallback, useEffect, useState } from 'react'
import {
  Alert, App as AntApp, Button, Card, Col, Divider, Form, Input, InputNumber, Row, Select,
  Space, Table, Tag, Typography,
} from 'antd'
import { PlusOutlined, ReloadOutlined } from '@ant-design/icons'
import { api, tokenStore } from '../api'
import type { LLMProfile, RuleSet, Settings, ThinkingOption } from '../types'
import LLMForm from '../components/LLMForm'
import RuleSetForm from '../components/RuleSetForm'
import BuiltinRulesModal from '../components/BuiltinRulesModal'

export default function Config() {
  const { message } = AntApp.useApp()
  const [llm, setLlm] = useState<LLMProfile[]>([])
  const [ruleSets, setRuleSets] = useState<RuleSet[]>([])
  const [settings, setSettings] = useState<Settings | null>(null)
  const [loading, setLoading] = useState(true)

  const [llmEditing, setLlmEditing] = useState<LLMProfile | null | undefined>(undefined)
  const [ruleEditing, setRuleEditing] = useState<RuleSet | null | undefined>(undefined)
  const [preset, setPreset] = useState<{ name: string; path_glob: string; content: string } | undefined>()
  const [builtinOpen, setBuiltinOpen] = useState(false)

  const [form] = Form.useForm()
  const [defForm] = Form.useForm()
  const [token, setToken] = useState(tokenStore.get())

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const [a, b, c] = await Promise.all([api.listLLM(), api.listRuleSets(), api.getSettings()])
      setLlm(a); setRuleSets(b); setSettings(c)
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
          <Typography.Text type="secondary">模型、规则库、Webhook 统一在这里维护，项目只做选择</Typography.Text>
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
              title: '', width: 80, align: 'right' as const,
              render: (_: unknown, p: LLMProfile) => (
                <Button size="small" type="link" onClick={() => setLlmEditing(p)}>编辑</Button>
              ),
            },
          ]}
        />
      </Card>

      {/* ---------- 规则库 ---------- */}
      <Card
        title="规则库"
        extra={
          <Space>
            <Button size="small" onClick={() => setBuiltinOpen(true)}>查看内置默认规则</Button>
            <Button type="primary" size="small" icon={<PlusOutlined />} onClick={() => { setPreset(undefined); setRuleEditing(null) }}>
              新增规则
            </Button>
          </Space>
        }
        style={{ marginBottom: 16 }}
      >
        <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
          ocr 内置 60+ 种文件类型规则，<b>按文件路径自动生效，不需要配</b>
          （<code>*.java</code> 走 Java 规则、<code>*.py</code> 走 Python 规则）。
          这里维护的是<b>你们自己的规范</b>：一条规则 = 一个覆盖范围 + 一段条目，可被多个项目复用。
        </Typography.Paragraph>
        <Table
          rowKey="id" size="small" pagination={false} dataSource={ruleSets}
          locale={{ emptyText: '规则库还是空的' }}
          columns={[
            { title: '名称', dataIndex: 'name' },
            { title: '作用范围', dataIndex: 'path_glob', render: (v: string) => <code style={{ fontSize: 12 }}>{v}</code> },
            {
              title: '与内置规则', width: 120,
              render: (_: unknown, r: RuleSet) =>
                r.merge_system_rule ? <Tag color="green">叠加</Tag> : <Tag color="red">替换内置</Tag>,
            },
            {
              title: '状态', width: 90,
              render: (_: unknown, r: RuleSet) => (r.enabled ? <Tag color="green">启用</Tag> : <Tag>停用</Tag>),
            },
            {
              title: '', width: 110, align: 'right' as const,
              render: (_: unknown, r: RuleSet) => (
                <Space size={0}>
                  <Button size="small" type="link" onClick={() => { setPreset(undefined); setRuleEditing(r) }}>编辑</Button>
                  <Button
                    size="small" type="link" danger
                    onClick={async () => {
                      try { await api.deleteRuleSet(r.id); message.success('已删除'); load() }
                      catch (e) { message.error((e as Error).message) }
                    }}
                  >
                    删除
                  </Button>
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
        <Typography.Text type="secondary">已登记项目见「项目」页；规则库 {ruleSets.length} 条、模型 {llm.length} 份。</Typography.Text>
      </Card>

      {llmEditing !== undefined && (
        <LLMForm profile={llmEditing} onClose={() => setLlmEditing(undefined)} onSaved={() => { setLlmEditing(undefined); load() }} />
      )}
      {ruleEditing !== undefined && (
        <RuleSetForm
          ruleSet={ruleEditing} preset={preset}
          onClose={() => { setRuleEditing(undefined); setPreset(undefined) }}
          onSaved={() => { setRuleEditing(undefined); setPreset(undefined); load() }}
        />
      )}
      {builtinOpen && (
        <BuiltinRulesModal
          onClose={() => setBuiltinOpen(false)}
          onUseAsBase={(r) => {
            setBuiltinOpen(false)
            setPreset({ name: `自定义 · ${r.pattern}`, path_glob: r.pattern, content: r.content })
            setRuleEditing(null)
          }}
        />
      )}
    </>
  )
}
