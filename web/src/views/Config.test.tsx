import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App as AntApp } from 'antd'
import { MemoryRouter } from 'react-router-dom'
import Config from './Config'
import type { LLMProfile, Settings } from '../types'

const profile: LLMProfile = {
  id: 'llm_1', name: 'glm-thinking', base_url: 'http://127.0.0.1:17777/v1',
  model: 'glm-5.3', protocol: 'openai', thinking_options: '[]',
  default_thinking: '', has_token: true,
}

const settings: Settings = {
  public_base_url: '', github_api_base: '', webhook_url: '',
  webhook_secret_set: false, webhook_secret_hint: '',
  default_effort: '', default_timeout_min: '', default_concurrency: '',
}

const apiMock = vi.hoisted(() => ({
  listLLM: vi.fn(),
  getSettings: vi.fn(),
  saveSettings: vi.fn(),
  deleteLLM: vi.fn(),
}))
vi.mock('../api', () => ({
  api: apiMock,
  tokenStore: { get: () => 'tk', set: () => {} },
}))

const renderPage = () =>
  render(
    <AntApp>
      <MemoryRouter><Config /></MemoryRouter>
    </AntApp>,
  )

// 点这一行的「删除」，等确认弹窗出来，返回弹窗节点
const openConfirm = async (u: ReturnType<typeof userEvent.setup>) => {
  const row = await screen.findByText('glm-thinking')
  const tr = row.closest('tr') as HTMLElement
  await u.click(within(tr).getByRole('button', { name: /删\s*除/ }))
  const dlg = await screen.findByRole('dialog')
  return dlg as HTMLElement
}

beforeEach(() => {
  apiMock.listLLM.mockReset().mockImplementation(async () => [profile])
  apiMock.getSettings.mockReset().mockImplementation(async () => settings)
  apiMock.deleteLLM.mockReset().mockImplementation(async () => ({ deleted: true }))
})

describe('配置页的智能体接入文档', () => {
  it('提供 OpenAPI 和 Agent Skill 下载入口', async () => {
    renderPage()
    expect((await screen.findByRole('link', { name: 'OpenAPI 接口文档' })).getAttribute('href')).toBe('/docs/openapi.yaml')
    expect(screen.getByRole('link', { name: 'Agent Skill 使用说明' }).getAttribute('href')).toBe('/docs/agent-skill.md')
  })
})

describe('模型配置的删除', () => {
  it('每一行都有删除按钮，并且删除前要二次确认', async () => {
    const u = userEvent.setup()
    renderPage()
    const dlg = await openConfirm(u)

    // 标题带名字，避免「删错了行」
    expect(dlg.textContent).toContain('删除模型「glm-thinking」？')
    expect(apiMock.deleteLLM).not.toHaveBeenCalled()

    await u.click(within(dlg).getByRole('button', { name: /确认删除/ }))
    await waitFor(() => expect(apiMock.deleteLLM).toHaveBeenCalledWith('llm_1'))
  })

  it('后端拒绝（还被项目引用）时把原因原样显示出来', async () => {
    apiMock.deleteLLM.mockImplementation(async () => {
      throw new Error('仍被引用：还有 1 个项目在用这份配置，请先在项目里换掉')
    })
    const u = userEvent.setup()
    renderPage()
    const dlg = await openConfirm(u)

    await u.click(within(dlg).getByRole('button', { name: /确认删除/ }))
    expect(await screen.findByText(/还有 1 个项目在用这份配置/)).toBeTruthy()
  })
})
