import type { ThemeConfig } from 'antd'
import { theme } from 'antd'

// 沿用原来手写面板的暗色配色，让 antd 组件与自定义区域看起来是一套。
// 换成亮色只需改这一个文件。
export const themeConfig: ThemeConfig = {
  algorithm: theme.darkAlgorithm,
  token: {
    colorPrimary: '#4f8cff',
    colorBgBase: '#0f1115',
    colorBgContainer: '#161922',
    colorBgElevated: '#1d212c',
    colorBorder: '#262b38',
    colorBorderSecondary: '#20242f',
    colorText: '#e6e8ee',
    colorTextSecondary: '#9aa3b2',
    colorError: '#ff5d5d',
    colorWarning: '#ff9f43',
    colorSuccess: '#34d399',
    borderRadius: 8,
    fontFamily:
      '-apple-system, "PingFang SC", "Microsoft YaHei", system-ui, -apple-system, sans-serif',
    fontSize: 13,
  },
  components: {
    Layout: { headerBg: '#161922', bodyBg: '#0f1115', siderBg: '#161922' },
    Card: { colorBgContainer: '#161922' },
    Table: { headerBg: '#1a1e28', rowHoverBg: '#1d212c' },
    Menu: { darkItemBg: '#161922', darkItemSelectedBg: '#4f8cff' },
  },
}

export const monoStyle: React.CSSProperties = {
  fontFamily: 'ui-monospace, SFMono-Regular, "SF Mono", Menlo, monospace',
  fontSize: 12,
}
