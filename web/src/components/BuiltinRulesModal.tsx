import { useEffect, useMemo, useState } from 'react'
import { App as AntApp, Button, Collapse, Input, Modal, Space, Spin, Typography } from 'antd'
import { api } from '../api'
import type { BuiltinRule } from '../types'

interface Props {
  onClose: () => void
  onUseAsBase: (r: BuiltinRule) => void
}

export default function BuiltinRulesModal({ onClose, onUseAsBase }: Props) {
  const { message } = AntApp.useApp()
  const [rules, setRules] = useState<BuiltinRule[]>([])
  const [loading, setLoading] = useState(true)
  const [kw, setKw] = useState('')

  useEffect(() => {
    api.builtinRules()
      .then((r) => setRules(r.rules ?? []))
      .catch((e) => message.error((e as Error).message))
      .finally(() => setLoading(false))
  }, [message])

  const filtered = useMemo(
    () => rules.filter((r) => !kw || r.pattern.toLowerCase().includes(kw.toLowerCase())),
    [rules, kw],
  )

  return (
    <Modal open width={860} title="内置默认规则" onCancel={onClose} footer={<Button onClick={onClose}>关闭</Button>}>
      <Space direction="vertical" style={{ width: '100%' }} size={10}>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          这些是 ocr 自带的，按文件路径自动匹配、只读。想在自己的规范里改某一条，点「以此为底新建」。
        </Typography.Text>
        <Input.Search
          allowClear placeholder="按 pattern 过滤，如 java / go / mapper" value={kw}
          onChange={(e) => setKw(e.target.value)}
        />
        {loading ? (
          <div style={{ padding: 40, textAlign: 'center' }}><Spin /></div>
        ) : (
          <div style={{ maxHeight: '56vh', overflow: 'auto' }}>
            <Collapse
              size="small"
              items={filtered.map((r) => ({
                key: r.pattern,
                label: (
                  <Space>
                    <code>{r.pattern}</code>
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>{r.sample}</Typography.Text>
                  </Space>
                ),
                extra: (
                  <Button
                    size="small" type="link"
                    onClick={(e) => { e.stopPropagation(); onUseAsBase(r) }}
                  >
                    以此为底新建
                  </Button>
                ),
                children: (
                  <pre style={{ whiteSpace: 'pre-wrap', fontSize: 12, margin: 0 }}>{r.content}</pre>
                ),
              }))}
            />
          </div>
        )}
      </Space>
    </Modal>
  )
}
