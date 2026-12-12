import { describe, expect, it, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App as AntApp } from 'antd'
import LLMForm from './LLMForm'
import type { LLMProfile } from '../types'

const saveLLM = vi.fn(async (_body: unknown) => ({}))
vi.mock('../api', () => ({ api: { saveLLM: (b: unknown) => saveLLM(b) } }))

const wrap = (ui: React.ReactNode) => render(<AntApp>{ui}</AntApp>)

const profile = (over: Partial<LLMProfile> = {}): LLMProfile => ({
  id: 'llm_1', name: 'm', base_url: 'http://x/v1', model: 'mm',
  protocol: 'openai', thinking_options: '[]', default_thinking: '',
  has_token: true, ...over,
})

beforeEach(() => saveLLM.mockClear())

describe('LLMForm 思考强度档位', () => {
  it('渲染出档位配置区', () => {
    wrap(<LLMForm profile={profile()} onClose={vi.fn()} onSaved={vi.fn()} />)
    expect(screen.getByText('该模型支持哪些思考强度')).toBeTruthy()
  })

  it('勾选预设后，默认档位立刻反映当前编辑中的档位', async () => {
    const u = userEvent.setup()
    wrap(<LLMForm profile={profile()} onClose={vi.fn()} onSaved={vi.fn()} />)

    // 初始没有档位：下拉禁用，提示「先勾选或添加」
    expect(screen.getByLabelText('默认档位（项目未单独选择时使用）').getAttribute('disabled')).not.toBeNull()

    await u.click(screen.getByLabelText('高'))
    await u.click(screen.getByLabelText('低'))

    // ★ 这是之前坏掉的地方：下拉候选必须来自"当前编辑中"的档位，而不是挂载时的初始值
    const dflt = screen.getByLabelText('默认档位（项目未单独选择时使用）')
    await waitFor(() => expect(dflt.getAttribute('disabled')).toBeNull())
    await waitFor(() => {
      const hint = screen.getByText(/^可选：/)
      expect(hint.textContent).toContain('高')
      expect(hint.textContent).toContain('低')
    })

    // 取消勾选后应立刻从候选里消失
    await u.click(screen.getByLabelText('低'))
    await waitFor(() => {
      const hint = screen.getByText(/^可选：/)
      expect(hint.textContent).not.toContain('低')
    })
  })

  it('保存时把勾选的档位规范化成 thinking_options', async () => {
    const u = userEvent.setup()
    const onSaved = vi.fn()
    wrap(<LLMForm profile={profile()} onClose={vi.fn()} onSaved={onSaved} />)

    await u.click(screen.getByLabelText('高'))
    await u.click(screen.getByRole('button', { name: /保\s*存/ }))

    await waitFor(() => expect(saveLLM).toHaveBeenCalled())
    const body = JSON.parse(JSON.stringify(saveLLM.mock.calls[0][0]))
    const opts = JSON.parse(body.thinking_options)
    expect(opts).toEqual([{ label: '高', extra_body: { reasoning_effort: 'high' } }])
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
  })

  it('自定义档位也能进默认下拉', async () => {
    const u = userEvent.setup()
    wrap(<LLMForm profile={profile()} onClose={vi.fn()} onSaved={vi.fn()} />)
    await u.click(screen.getByText('添加自定义档位'))

    const inputs = screen.getAllByPlaceholderText('档位名')
    await u.type(inputs[inputs.length - 1], '预算8k')

    const dflt = screen.getByLabelText('默认档位（项目未单独选择时使用）')
    await waitFor(() => expect(dflt.getAttribute('disabled')).toBeNull())
    expect(screen.getByText(/可选：/).textContent).toContain('预算8k')
  })

  it('已配置的档位回显并勾上预设', () => {
    wrap(
      <LLMForm
        profile={profile({
          thinking_options: JSON.stringify([
            { label: '关闭', extra_body: { reasoning_effort: 'none' } },
            { label: '高', extra_body: { reasoning_effort: 'high', top_k: 5 } },
          ]),
          default_thinking: '高',
        })}
        onClose={vi.fn()} onSaved={vi.fn()}
      />,
    )
    expect((screen.getByLabelText('关闭') as HTMLInputElement).checked).toBe(true)
    expect((screen.getByLabelText('高') as HTMLInputElement).checked).toBe(true)
    expect((screen.getByLabelText('低') as HTMLInputElement).checked).toBe(false)
  })
})
