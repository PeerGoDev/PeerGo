// ==  Rousi 圣诞装扮 · 12 月限定层  ==
// 有效期：12/1 - 12/31 24:00，1/1 00:00 自动结束（不注入 / 已注入的自动移除）
// 依赖：无。与 rousi-snow.js 完全独立，单独引用或单独下线都不影响对方
// 接入：全站 footer 模板里 <script src="/static/rousi-xmas.js"></script>，或直接内联
// 注意：装饰定位(.xm-hat 等)按当前页面宽度调过，若模板结构不同微调 CSS 数值即可
;(function () {
  function active(d) {
    return d.getMonth() === 11
  } // 只在 12 月，1/1 00:00 起 false
  if (!active(new Date())) return // 过期直接不注入，零残留
  if (document.getElementById("xmas-deco")) return // 防重复：多放一次也只有一层装饰

  var css = [
    "#xmas-deco{position:fixed;inset:0;pointer-events:none;z-index:9100;overflow:hidden}",
    "#xmas-deco .xm-lights{position:absolute;top:4px;left:0;right:0;height:18px}",
    '#xmas-deco .xm-lights:before{content:"";position:absolute;top:8px;left:0;right:0;height:1px;background:#DDE2EA}',
    "#xmas-deco .xm-lights i{position:absolute;top:4px;width:9px;height:9px;border-radius:50%;background:currentColor;animation:xmb 1.8s infinite ease-in-out}",
    "#xmas-deco .xm-lights b{position:absolute;top:9px;width:11px;height:9px;background:#2F7D3B;clip-path:polygon(50% 0,100% 100%,0 100%);opacity:.85}",
    "@keyframes xmb{0%,100%{opacity:.3}50%{opacity:1}}",
    "#xmas-deco .xm-drift{position:absolute;left:0;right:0;bottom:0;height:14px;background:#fff;opacity:.85;border-radius:50% 50% 0 0 / 100% 100% 0 0}",
    "#xmas-deco .xm-hat{position:absolute;right:18%;top:10px;width:28px;height:19px;background:#D93A3A;clip-path:polygon(0 100%,58% 0,100% 100%);transform:rotate(-12deg)}",
    "#xmas-deco .xm-stocking{position:absolute;left:26px;bottom:22px;width:30px;height:40px;background:#D93A3A;clip-path:polygon(20% 0,70% 0,70% 55%,100% 70%,100% 100%,0 100%,0 60%,20% 45%);animation:xms 3.5s ease-in-out infinite;transform-origin:top center}",
    "@keyframes xms{0%,100%{transform:rotate(-4deg)}50%{transform:rotate(5deg)}}",
    "#xmas-deco .xm-note{position:absolute;left:50%;top:12px;transform:translateX(-50%);font-size:13px;color:#8A4B12;background:#FFF3E8;border:1px solid #F3DCC4;border-radius:20px;padding:5px 16px;white-space:nowrap}",
  ].join("")
  var st = document.createElement("style")
  st.id = "xmas-deco-style"
  st.textContent = css
  document.head.appendChild(st)

  var box = document.createElement("div")
  box.id = "xmas-deco"
  document.body.appendChild(box)

  var COL = ["#E5484D", "#F5C518", "#2F9E44", "#3B6FE0", "#F97316"]
  var l = document.createElement("div")
  l.className = "xm-lights"
  for (var i = 0; i < 12; i++) {
    var b = document.createElement("i")
    b.style.left = 4 + i * 8 + "%"
    b.style.color = COL[i % 5]
    b.style.animationDelay = i * 0.2 + "s"
    l.appendChild(b)
    var p = document.createElement("b")
    p.style.left = 4 + i * 8 + "%"
    l.appendChild(p)
  }
  box.appendChild(l)
  ;["xm-drift", "xm-hat", "xm-stocking"].forEach(function (k) {
    var e = document.createElement("div")
    e.className = k
    box.appendChild(e)
  })
  var note = document.createElement("div")
  note.className = "xm-note"
  note.textContent = "Merry Seedmas · 圣诞装扮 12/31 后自动收起"
  box.appendChild(note)

  // 不刷新页面也会自动收工：每 60 秒检查，跨到 1 月就移除装饰并停掉检查
  var t = setInterval(function () {
    if (!active(new Date())) {
      clearInterval(t)
      box.remove()
      st.remove()
    }
  }, 60000)
})()
