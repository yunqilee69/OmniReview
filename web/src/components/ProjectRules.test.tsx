import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App as AntApp } from 'antd'
import ProjectRules from './ProjectRules'
import type { ProjectRule } from '../types'

const rules: ProjectRule[] = [
  {
    id: 'rule_a', project_id: 'prj_1', name: 'Java 团队', path_glob: '**/*.java',
    content: '- 禁止拼 SQL', merge_system_rule: true, enabled: true, note: '',
  },
  {
    id: 'rule_b', project_id: 'prj_1', name: 'Go 团队', path_glob: '**/*.go',
    content: '- 不要用 panic', merge_system_rule: true, enabled: true, note: '',
  },
]

const apiMock = vi.hoisted(() => ({
  exportProjectRules: vi.fn(),
  importProjectRules: vi.fn(),
  deleteProjectRule: vi.fn(),
  saveProjectRule: vi.fn(),
  previewRules: vi.fn(),
  builtinRules: vi.fn(),
}))
vi.mock('../api', () => ({ api: apiMock }))

const renderCard = (rows: ProjectRule[] = rules) =>
  render(
    <AntApp>
      <ProjectRules projectId="prj_1" rules={rows} onChanged={() => {}} />
    </AntApp>,
  )

beforeEach(() => {
  apiMock.exportProjectRules.mockReset().mockImplementation(async () => ({ rules: [] }))
  apiMock.previewRules.mockReset().mockImplementation(async () => ({
    applied: true, entries: [], rule_path: '',
    note: '会传 --rule，以这些条目为准；仓库里的 .opencodereview/rule.json 随之失效',
  }))
})

describe('项目规则导出', () => {
  it('没勾选时不能导出，勾选后只把选中的 id 交给后端', async () => {
    const u = userEvent.setup()
    renderCard()

    const btn = screen.getByRole('button', { name: /导出勾选/ })
    expect(btn).toHaveProperty('disabled', true)

    const boxes = screen.getAllByRole('checkbox')
    // 第 0 个是表头全选，第 1 个是 Java 团队
    await u.click(boxes[1])

    expect(screen.getByRole('button', { name: /导出勾选/ })).toHaveProperty('disabled', false)
    await u.click(screen.getByRole('button', { name: /导出勾选/ }))

    expect(apiMock.exportProjectRules).toHaveBeenCalledWith('prj_1', ['rule_a'])
    expect(apiMock.exportProjectRules).not.toHaveBeenCalledWith('prj_1', ['rule_a', 'rule_b'])
  })
})

// 面板上「我的规则生效了吗」只能来自后端的预览。
// 写死一句「会传 --rule」，等后端改了判断就成了新的假话。
describe('项目规则预览', () => {
  it('没有生效规则时，按后端的说法显示不传 --rule', async () => {
    apiMock.previewRules.mockImplementation(async () => ({
      applied: false, entries: [], rule_path: '',
      note: '不传 --rule，改用仓库里的 .opencodereview/rule.json',
    }))
    renderCard([])

    expect(await screen.findByText('审查不传 --rule')).toBeTruthy()
    expect(screen.getByText(/改用仓库里的 .opencodereview\/rule.json/)).toBeTruthy()
    expect(screen.queryByText(/审查会传 --rule/)).toBeNull()
  })

  it('旧字段 rules_json 的残留要算进来，并说明面板里改不了', async () => {
    apiMock.previewRules.mockImplementation(async () => ({
      applied: true,
      entries: [
        { id: '', name: '旧规则 · **/*.java', path: '**/*.java', merge_system_rule: true, content_bytes: 12, source: 'legacy_rules_json' },
      ],
      rule_path: '',
      note: '会传 --rule，以这些条目为准；仓库里的 .opencodereview/rule.json 随之失效',
    }))
    renderCard([])

    expect(await screen.findByText(/审查会传 --rule（1 条生效）/)).toBeTruthy()
    expect(screen.getByText(/来自项目的旧字段/)).toBeTruthy()
  })

  it('规则结构坏掉时明确报错，不能装作一切正常', async () => {
    apiMock.previewRules.mockImplementation(async () => ({
      applied: false, entries: [], rule_path: '',
      error: '项目旧字段 rules_json 结构不合法，审查会直接失败：结构不符合 rule.json 格式',
      note: '不传 --rule，改用仓库里的 .opencodereview/rule.json',
    }))
    renderCard([])

    await waitFor(() => expect(screen.getByText('规则结构不合法，审查会直接失败')).toBeTruthy())
    expect(screen.getByText(/结构不符合 rule.json 格式/)).toBeTruthy()
  })
})
