import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App as AntApp } from 'antd'
import { MemoryRouter } from 'react-router-dom'
import App from './App'

vi.mock('./lib/useSystemStatus', () => ({
  useSystemStatus: () => ({ status: null, error: '' }),
}))

function renderApp() {
  return render(
    <AntApp>
      <MemoryRouter initialEntries={['/projects']}>
        <App />
      </MemoryRouter>
    </AntApp>,
  )
}

describe('主导航中的智能体文档入口', () => {
  it('在配置菜单下提供 API 文档和 Agent Skill', async () => {
    const user = userEvent.setup()
    renderApp()

    await user.click(screen.getByRole('button', { name: /开发者文档/ }))

    expect((await screen.findByRole('link', { name: 'API 文档' })).getAttribute('href')).toBe('/docs/openapi.yaml')
    expect(screen.getByRole('link', { name: 'Agent Skill' }).getAttribute('href')).toBe('/docs/agent-skill.md')
  })
})
