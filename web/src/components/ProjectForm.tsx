import { useEffect, useMemo, useState } from 'react'
import {
  Alert, App as AntApp, Checkbox, Collapse, Divider, Form, Input, InputNumber,
  Modal, Select, Space, Switch, Typography,
} from 'antd'
import { api } from '../api'
import type { LLMProfile, Project, RuleSet, ThinkingOption } from '../types'

interface Props {
  project: Project | null
  onClose: () => void
  onSaved: () => void
}

export default function ProjectForm({ project, onClose, onSaved }: Props) {
  const { message } = AntApp.useApp()
  const [form] = Form.useForm()
  const [llm, setLlm] = useState<LLMProfile[]>([])
  const [ruleSets, setRuleSets] = useState<RuleSet[]>([])
  const [saving, setSaving] = useState(false)
  const [llmId, setLlmId] = useState(project?.llm_profile_id ?? '')

  useEffect(() => {
    Promise.all([api.listLLM(), api.listRuleSets()])
      .then(([a, b]) => { setLlm(a); setRuleSets(b) })
      .catch((e) => message.error((e as Error).message))
  }, [message])

  // 已选规则库
  const initialRuleIds = useMemo(() => {
    try { return JSON.parse(project?.rule_set_ids || '[]') as string[] } catch { return [] }
  }, [project])

  // 思考强度档位随模型级联：只列出该模型支持的档位
  const thinkingLabels = useMemo(() => {
    const p = llm.find((x) => x.id === llmId)
    if (!p) return []
    try { return (JSON.parse(p.thinking_options || '[]') as ThinkingOption[]).map((o) => o.label) }
    catch { return [] }
  }, [llm, llmId])

  const submit = async () => {
    const v = await form.validateFields()
    setSaving(true)
    try {
      await api.saveProject({
        id: project?.id ?? '',
        name: v.name,
        repo_url: v.repo_url,
        repo_full_name: v.repo_full_name ?? '',
        default_branch: v.default_branch || 'main',
        access_token: v.access_token ?? '',
        llm_profile_id: v.llm_profile_id ?? '',
        thinking: v.thinking ?? '',
        rule_set_ids: JSON.stringify(v.rule_set_ids ?? []),
        effort: v.effort,
        concurrency: v.concurrency,
        timeout_min: v.timeout_min,
        max_attempts: v.max_attempts,
        max_tokens_budget: v.max_tokens_budget ?? 0,
        report_severity: v.report_severity,
        notify_severity: v.notify_severity,
        exclude: v.exclude ?? '',
        dispatch_json: v.dispatch_json || '[]',
        rules_json: v.rules_json ?? '',
        auto_fix: !!v.auto_fix,
        max_fix_rounds: v.max_fix_rounds ?? 2,
        enabled: project?.enabled !== false,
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
      open
      width={720}
      title={project ? '编辑项目' : '新增项目'}
      onCancel={onClose}
      onOk={submit}
      okText="保存"
      cancelText="取消"
      confirmLoading={saving}
      destroyOnClose
    >
      <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
        名称和 Git 地址必填；模型、规则库从「配置」页里选，不用在这里重复写。
      </Typography.Paragraph>

      <Form
        form={form}
        layout="vertical"
        initialValues={{
          ...project,
          rule_set_ids: initialRuleIds,
          max_attempts: project?.max_attempts ?? 3,
          effort: project?.effort ?? 'medium',
          concurrency: project?.concurrency ?? 2,
          timeout_min: project?.timeout_min ?? 15,
          report_severity: project?.report_severity ?? 'high',
          notify_severity: project?.notify_severity ?? 'high',
          dispatch_json: project?.dispatch_json ?? '[]',
          default_branch: project?.default_branch ?? 'main',
        }}
      >
        <Form.Item name="name" label="名称" rules={[{ required: true, message: '必填' }]}>
          <Input placeholder="nebula" />
        </Form.Item>

        <Form.Item
          name="repo_url" label="Git 地址" rules={[{ required: true, message: '必填' }]}
          extra="支持 https://…、git@host:owner/repo.git、或内网裸仓库路径"
        >
          <Input placeholder="https://github.com/owner/repo.git" />
        </Form.Item>

        <div style={{ display: 'flex', gap: 16 }}>
          <Form.Item name="repo_full_name" label="仓库全名" style={{ flex: 1 }}>
            <Input placeholder="owner/repo（留空自动推断）" />
          </Form.Item>
          <Form.Item name="default_branch" label="默认分支" style={{ flex: 1 }}>
            <Input placeholder="main" />
          </Form.Item>
        </div>

        <Form.Item
          name="access_token" label="访问令牌"
          extra={project?.has_token ? '已保存，留空则不修改' : '用于克隆仓库、回写 MR 评论、读取 MR 列表'}
        >
          <Input.Password placeholder={project?.has_token ? '已配置' : 'ghp_… / fine-grained token'} />
        </Form.Item>

        <div style={{ display: 'flex', gap: 16 }}>
          <Form.Item name="llm_profile_id" label="模型" style={{ flex: 1 }}>
            <Select
              allowClear
              placeholder="（未选择）"
              onChange={(v) => setLlmId(v ?? '')}
              options={llm.map((x) => ({ value: x.id, label: `${x.name} · ${x.model}` }))}
            />
          </Form.Item>
          <Form.Item
            name="thinking" label="思考强度" style={{ flex: 1 }}
            extra={thinkingLabels.length ? `该模型可选：${thinkingLabels.join(' / ')}` : '该模型未配置档位'}
          >
            <Select
              allowClear
              placeholder="（用模型默认）"
              options={thinkingLabels.map((l) => ({ value: l, label: l }))}
              disabled={thinkingLabels.length === 0}
            />
          </Form.Item>
        </div>

        <Form.Item
          name="rule_set_ids" label="规则库"
          extra="内置的语言规则（Java / Python / Go…）按文件类型永远自动生效，不需要在这里选。留空则沿用仓库自带的 .opencodereview/rule.json"
        >
          <Checkbox.Group style={{ width: '100%' }}>
            <Space direction="vertical" style={{ width: '100%' }}>
              {ruleSets.length === 0 && (
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  规则库是空的，先去「配置」页添加
                </Typography.Text>
              )}
              {ruleSets.map((r) => (
                <Checkbox key={r.id} value={r.id} disabled={!r.enabled}>
                  <Space size={6}>
                    <span>{r.name}</span>
                    <Typography.Text type="secondary" style={{ fontSize: 12, fontFamily: 'monospace' }}>
                      {r.path_glob}
                    </Typography.Text>
                    {!r.merge_system_rule && <Typography.Text type="danger" style={{ fontSize: 12 }}>替换内置</Typography.Text>}
                    {!r.enabled && <Typography.Text type="secondary" style={{ fontSize: 12 }}>已停用</Typography.Text>}
                  </Space>
                </Checkbox>
              ))}
            </Space>
          </Checkbox.Group>
        </Form.Item>

        <div style={{ display: 'flex', gap: 16 }}>
          <Form.Item name="effort" label="Effort（审查投入）" style={{ flex: 1 }}>
            <Select options={['low', 'medium', 'high'].map((v) => ({ value: v, label: v }))} />
          </Form.Item>
          <Form.Item name="concurrency" label="并发子任务" style={{ flex: 1 }}>
            <InputNumber min={1} max={16} style={{ width: '100%' }} />
          </Form.Item>
          <Form.Item name="timeout_min" label="超时（分钟）" style={{ flex: 1 }}>
            <InputNumber min={1} max={180} style={{ width: '100%' }} />
          </Form.Item>
        </div>

        <Form.Item
          name="max_attempts" label="失败自动重试次数"
          extra="0=不重试。重试会复用 ocr 的 session 续跑，不会重新烧已有文件的 token"
        >
          <InputNumber min={0} max={10} style={{ width: 160 }} />
        </Form.Item>

        <div style={{ display: 'flex', gap: 16 }}>
          <Form.Item name="report_severity" label="评论门禁（≥此级别回写行内评论）" style={{ flex: 1 }}>
            <Select options={['critical', 'high', 'medium', 'low'].map((v) => ({ value: v, label: v }))} />
          </Form.Item>
          <Form.Item name="notify_severity" label="通知门禁（≥此级别发 IM）" style={{ flex: 1 }}>
            <Select options={['critical', 'high', 'medium', 'low'].map((v) => ({ value: v, label: v }))} />
          </Form.Item>
        </div>

        <Form.Item name="exclude" label="排除规则（gitignore 风格，逗号分隔）">
          <Input placeholder="**/generated/*,**/node_modules/*,**/*.min.js" />
        </Form.Item>

        <Collapse
          size="small"
          items={[{
            key: 'adv',
            label: '高级：分发渠道 / token 预算 / 自动修复 / 手工规则',
            children: (
              <>
                <Form.Item name="max_tokens_budget" label="token 预算（0 不限）">
                  <InputNumber min={0} style={{ width: 200 }} />
                </Form.Item>
                <Form.Item name="dispatch_json" label="分发渠道（JSON）">
                  <Input.TextArea rows={3} placeholder='[{"channel":"pr_summary","enabled":true}]' />
                </Form.Item>
                <Divider style={{ margin: '8px 0 16px' }} />
                <div style={{ display: 'flex', gap: 16 }}>
                  <Form.Item name="auto_fix" label="自动修复" valuePropName="checked" style={{ flex: 1 }}>
                    <Switch disabled />
                  </Form.Item>
                  <Form.Item name="max_fix_rounds" label="最多自动修复轮次" style={{ flex: 1 }}>
                    <InputNumber min={1} max={5} style={{ width: '100%' }} disabled />
                  </Form.Item>
                </div>
                <Alert
                  type="info" showIcon style={{ marginBottom: 12 }}
                  message="自动修复是第二期能力，当前关闭"
                />
                <Form.Item
                  name="rules_json" label="手工规则 JSON（兼容用，一般不需要）"
                  extra="优先用上面的「规则库」选择"
                >
                  <Input.TextArea rows={3} />
                </Form.Item>
              </>
            ),
          }]}
        />
      </Form>
    </Modal>
  )
}
