// ==  Rousi 全站飘雪 · 常驻层  ==
// 有效期：常驻，延续到下次页面改版时统一评估（无时间窗判断）
// 依赖：无。不引外部库、不读任何后台接口、不改 DOM 结构（只追加一个 canvas）
// 接入：全站 footer 模板里 <script src="/static/rousi-snow.js"></script>，或直接内联
;(function () {
  if (document.getElementById("rousi-snow")) return // 防重复：多放一次也只有一个画布
  var cv = document.createElement("canvas")
  cv.id = "rousi-snow"
  cv.style.cssText =
    "position:fixed;inset:0;width:100%;height:100%;pointer-events:none;z-index:9000"
  document.body.appendChild(cv)

  var c = cv.getContext("2d"),
    W = 0,
    H = 0,
    flakes = []
  var dpr = Math.min(window.devicePixelRatio || 1, 2)
  var MAX = 70,
    SPD = 1
  var reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches

  function resize() {
    W = innerWidth
    H = innerHeight
    cv.width = W * dpr
    cv.height = H * dpr
    c.setTransform(dpr, 0, 0, dpr, 0, 0)
  }
  resize()
  addEventListener("resize", resize)

  function flake(y) {
    var r = 1 + Math.random() * 2.8
    return {
      x: Math.random() * W,
      y: y === undefined ? -10 : y,
      r: r,
      vy: 0.25 + r * 0.22,
      vx: (Math.random() - 0.5) * 0.4,
      ph: Math.random() * 6.28,
      a: 0.32 + r * 0.2,
    }
  }

  function sync() {
    var n = Math.round(MAX * (reduce ? 0.5 : 1) * (W < 768 ? 0.5 : 1))
    while (flakes.length < n) flakes.push(flake(Math.random() * H))
    if (flakes.length > n) flakes.length = n
  }
  sync()

  function frame() {
    c.clearRect(0, 0, W, H)
    for (var i = 0; i < flakes.length; i++) {
      var f = flakes[i]
      f.ph += 0.012 * SPD
      f.y += f.vy * SPD
      f.x += (f.vx + (reduce ? 0 : Math.sin(f.ph) * 0.35)) * SPD
      if (f.y > H + 10) {
        flakes[i] = flake(-10)
        continue
      }
      if (f.x > W + 10) f.x = -10
      if (f.x < -10) f.x = W + 10
      c.globalAlpha = f.a
      c.beginPath()
      c.arc(f.x, f.y, f.r, 0, 6.28)
      c.fillStyle = "#fff"
      c.shadowColor = "rgba(110,145,200,.35)"
      c.shadowBlur = 3
      c.fill()
      c.shadowBlur = 0
      c.strokeStyle = "rgba(120,150,200,.35)"
      c.lineWidth = 0.6
      c.stroke()
    }
    c.globalAlpha = 1
    if (!document.hidden) requestAnimationFrame(frame)
    else setTimeout(frame, 500)
  }
  frame()
})()
