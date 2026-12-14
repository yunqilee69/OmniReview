import { useEffect, useState } from 'react'
import { Layout, Menu, Typography, Modal, Input, Button, Space, Dropdown, App as AntApp } from 'antd'
import {
  ApartmentOutlined, CodeOutlined, SettingOutlined, KeyOutlined, ApiOutlined, RobotOutlined,
} from '@ant-design/icons'
import { Link, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router-dom'
import Projects from './views/Projects'
import ProjectDetail from './views/ProjectDetail'
import Logs from './views/Logs'
import Config from './views/Config'
import TaskDetail from './views/TaskDetail'
import { tokenStore } from './api'
import { useSystemStatus } from './lib/useSystemStatus'
import { StatusBanner, StatusPill } from './components/StatusBar'

const { Header, Content } = Layout

export default function App() {
  const loc = useLocation()
  const nav = useNavigate()
  const { message } = AntApp.useApp()
  const [tkOpen, setTkOpen] = useState(false)
  const [tk, setTk] = useState(tokenStore.get())
  const { status } = useSystemStatus()

  // 一级入口只有三个；任务详情是从项目/日志点进去的，归属到「日志」
  const selected = loc.pathname.startsWith('/tasks')
    ? '/logs'
    : loc.pathname.startsWith('/docs/')
      ? loc.pathname
      : `/${loc.pathname.split('/')[1] || 'projects'}`

  // 标题随页面变化，便于多标签页区分
  useEffect(() => {
    const map: Record<string, string> = {
      '/projects': '项目', '/logs': '日志', '/config': '配置',
    }
    document.title = `OmniReview · ${map[selected] || '项目'}`
  }, [selected])

  return (
    <Layout style={{ minHeight: '100vh' }}>
      <Header
        style={{
          display: 'flex', alignItems: 'center', gap: 24, padding: '0 24px',
          borderBottom: '1px solid #262b38', position: 'sticky', top: 0, zIndex: 20,
        }}
      >
        <Space size={8} style={{ cursor: 'pointer' }} onClick={() => nav('/projects')}>
          <span
            style={{
              width: 9, height: 9, borderRadius: '50%', background: '#4f8cff',
              boxShadow: '0 0 10px #4f8cff', display: 'inline-block',
            }}
          />
          <Typography.Text strong style={{ fontSize: 15 }}>OmniReview</Typography.Text>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            AI 代码审查管理器
          </Typography.Text>
        </Space>

        <Menu
          mode="horizontal"
          theme="dark"
          selectedKeys={[selected]}
          style={{ flex: 1, minWidth: 0, background: 'transparent', borderBottom: 'none' }}
          items={[
            { key: '/projects', icon: <ApartmentOutlined />, label: <Link to="/projects">项目</Link> },
            { key: '/logs', icon: <CodeOutlined />, label: <Link to="/logs">日志</Link> },
            { key: '/config', icon: <SettingOutlined />, label: <Link to="/config">配置</Link> },
          ]}
        />

        <Dropdown
          trigger={['click']}
          menu={{
            items: [
              { key: 'api-docs', icon: <ApiOutlined />, label: <a href="/docs/openapi.yaml" target="_blank" rel="noreferrer">API 文档</a> },
              { key: 'agent-skill', icon: <RobotOutlined />, label: <a href="/docs/agent-skill.md" target="_blank" rel="noreferrer">Agent Skill</a> },
            ],
          }}
        >
          <Button type="text" icon={<ApiOutlined />}>开发者文档</Button>
        </Dropdown>

        <StatusPill status={status} />

        <Button type="text" icon={<KeyOutlined />} onClick={() => setTkOpen(true)}>
          令牌
        </Button>
      </Header>

      {/* 没有 worker 在线时必须显眼——否则用户会一直等一个没人执行的任务 */}
      <StatusBanner status={status} />

      <Content style={{ padding: '24px', maxWidth: 1320, width: '100%', margin: '0 auto' }}>
        <Routes>
          <Route path="/" element={<Navigate to="/projects" replace />} />
          <Route path="/projects" element={<Projects />} />
          <Route path="/projects/:id" element={<ProjectDetail />} />
          <Route path="/logs" element={<Logs />} />
          <Route path="/tasks/:id" element={<TaskDetail />} />
          <Route path="/config" element={<Config />} />
          <Route path="*" element={<Navigate to="/projects" replace />} />
        </Routes>
      </Content>

      <Modal
        title="访问令牌"
        open={tkOpen}
        onCancel={() => setTkOpen(false)}
        onOk={() => {
          tokenStore.set(tk.trim())
          setTkOpen(false)
          message.success(tk.trim() ? '已保存令牌' : '已清除令牌')
          // 令牌变了就重载，避免各页面还拿着旧响应
          setTimeout(() => window.location.reload(), 300)
        }}
        okText="保存"
        cancelText="取消"
      >
        <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
          服务端设置了 <code>OMNIREVIEW_ADMIN_TOKEN</code> 时，面板与 API 都需要令牌。
          令牌只存在浏览器本地（localStorage），不上传服务端。
        </Typography.Paragraph>
        <Input.Password
          value={tk}
          onChange={(e) => setTk(e.target.value)}
          placeholder="留空表示清除"
        />
      </Modal>
    </Layout>
  )
}
