import { describe, expect, it } from 'vitest'

describe('测试环境', () => {
  it('jsdom + antd 打桩可用', () => {
    expect(typeof window.matchMedia).toBe('function')
    expect(document.createElement('div')).toBeTruthy()
  })
})
