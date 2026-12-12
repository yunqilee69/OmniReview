// 复制到剪贴板。
//
// 不能只用 navigator.clipboard：它要求安全上下文（https 或 localhost）。
// 本项目常见部署是 http://10.0.0.1:7788，在那里 clipboard API 直接不可用，
// 所以必须保留 execCommand 回退，否则「复制」按钮在真实环境里是坏的。
export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // 落到下面的回退
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    // 必须在可视区内，否则 iOS/Safari 选不中
    ta.style.position = 'fixed'
    ta.style.top = '0'
    ta.style.left = '0'
    ta.style.opacity = '0'
    ta.setAttribute('readonly', '')
    document.body.appendChild(ta)
    ta.select()
    ta.setSelectionRange(0, ta.value.length)
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}
