import { afterEach } from 'vitest'
import { cleanup } from '@testing-library/react'

// antd 的响应式组件依赖 matchMedia，jsdom 里没有，必须打桩
if (!window.matchMedia) {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: (query: string) => ({
      matches: false, media: query, onchange: null,
      addListener: () => {}, removeListener: () => {},
      addEventListener: () => {}, removeEventListener: () => {},
      dispatchEvent: () => false,
    }),
  })
}

// antd v5 用 ResizeObserver 做尺寸观察，jsdom 同样缺失
class RO {
  observe() {} unobserve() {} disconnect() {}
}
window.ResizeObserver = window.ResizeObserver || RO

afterEach(() => cleanup())
