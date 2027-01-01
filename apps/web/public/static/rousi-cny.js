// ==  Rousi 春节倒计时 · 1/1 - 2/6，节后自动收工  ==
// 有效期：2027/1/1 - 2/6（2027 春节为 2/6），2/7 00:00 起自动移除
// 依赖：无。与 rousi-snow.js / rousi-xmas.js 完全独立，单独引用或单独下线都不影响对方
// 接入：footer 模板里 <script src="/static/rousi-cny.js"></script>
// 维护：每年只需改 CNY 常量那一行（春节日期），START/END 会自动跟着算
;(function () {
  var CNY = new Date(2027, 1, 6) // ← 每年改这一行：春节当天
  var START = new Date(CNY.getFullYear(), 0, 1) // 1/1 起显示
  var END = new Date(CNY.getTime() + 86400000) // 春节次日收工
  // 状态栏容器选择器：推荐给 HeaderTrafficSummary 最外层 div 加
  // data-seasonal-countdown 属性；找不到则不显示，不会乱插
  var TARGET =
    "[data-seasonal-countdown], .stat, .status-bar, .status, #statusbar, #status"

  function inWindow(d) {
    return d >= START && d < END
  }
  if (!inWindow(new Date())) return // 不在档期直接不注入，零残留

  var el = document.createElement("span")
  el.id = "rousi-cny"
  // 内联样式，沿用状态栏橙棕色，不注入全局 CSS，避免与模板冲突
  el.style.cssText =
    "color:#C2410C;font-weight:600;pointer-events:none;margin-right:4px"

  function isCnyDay(d) {
    return (
      d.getFullYear() === CNY.getFullYear() &&
      d.getMonth() === CNY.getMonth() &&
      d.getDate() === CNY.getDate()
    )
  }
  function render() {
    var now = new Date()
    if (isCnyDay(now)) {
      el.textContent = "春节快乐 · 新春大吉"
      return
    }
    var n = Math.ceil((CNY - now) / 86400000)
    el.innerHTML =
      '新春倒计时 · 距春节 <b style="font-variant-numeric:tabular-nums">' +
      (n > 0 ? n : 0) +
      "</b> 天"
  }
  // 首屏可能只有登录页或加载占位。页头挂载时复用同一个节点和定时器。
  var timer
  function mount() {
    if (!inWindow(new Date()) || document.getElementById("rousi-cny")) return
    var host = document.querySelector(TARGET)
    if (!host) return
    render()
    host.insertBefore(el, host.firstChild)
    clearInterval(timer)
    timer = setInterval(function () {
      if (!inWindow(new Date())) {
        document.removeEventListener("rousi:countdown-host", mount)
        clearInterval(timer)
        el.remove()
      } else if (!el.isConnected) {
        clearInterval(timer)
        el.remove()
      } else render()
    }, 60000)
  }
  document.addEventListener("rousi:countdown-host", mount)
  mount()
})()
