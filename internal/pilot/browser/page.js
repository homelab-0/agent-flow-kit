// Runs in an isolated world: page scripts cannot see or patch any of this.
// It reads the page and its article, draws the cursor, guards one click and selects the
// text of the search field. Go decides.
(token) => {
  const box = el => { const r = el.getBoundingClientRect(); return r.width > 1 && r.height > 1 }
  const shown = el => el.checkVisibility({opacityProperty: true, visibilityProperty: true}) && box(el)

  // What on this page needs the person, if anything.
  function gate() {
    if (location.pathname.startsWith('/sorry/') || location.hostname === 'consent.google.com') return 'a check from the search site'
    if ([...document.querySelectorAll('input[type=password]')].some(shown)) return 'a sign-in'
    if (document.querySelector('#challenge-form, #captcha-form, #cf-challenge-running')) return 'a site check'
    if (/^(just a moment|attention required|access denied|are you (a )?(robot|human)|verify (that )?you are|security check)/i.test(document.title)) return 'a site check'
    for (const f of document.querySelectorAll('iframe[src]')) {
      if (/recaptcha|hcaptcha|challenges\.cloudflare\.com|arkoselabs/.test(f.src) && !/size=invisible/.test(f.src) && shown(f)) return 'a site check'
    }
    return ''
  }

  function state() {
    const nav = performance.getEntriesByType('navigation')[0]
    return {ready: document.readyState, url: location.href, type: document.contentType, status: nav?.responseStatus || 0, gate: gate()}
  }

  // Enter can use a submit button even if it is outside the form. Its
  // overrides could send the query somewhere the form itself would not.
  // A frame other than this one has no permit for the results.
  function submitsHere(form) {
    const target = form.getAttribute('target') || document.querySelector('base[target]')?.getAttribute('target')
    if (target && target.toLowerCase() !== '_self') return false
    for (const button of document.querySelectorAll('button, input[type=submit], input[type=image]')) {
      if (button.form === form && button.matches('[formtarget], [formaction], [formmethod]')) return false
    }
    return true
  }

  // The one search field, in a same-origin GET form and nothing sensitive.
  function field() {
    const all = [...document.querySelectorAll('form input[name=q], form textarea[name=q]')].filter(shown)
    if (all.length !== 1) return {n: all.length}
    const el = all[0], form = el.closest('form')
    const action = new URL(form.getAttribute('action') || '', document.baseURI)
    // The form attribute can make the field part of another form.
    const safe = el.form === form && (form.getAttribute('method') || 'get').toLowerCase() === 'get' && action.origin === location.origin &&
      action.pathname === '/search' && submitsHere(form) && !form.querySelector('input[type=password], input[type=file]') &&
      (el.localName === 'textarea' || ['text', 'search'].includes(el.type)) && !el.disabled && !el.readOnly
    return {n: 1, el, safe, value: el.value, focused: document.activeElement === el}
  }

  function destination(a) {
    const u = new URL(a.href, document.baseURI)
    if (u.origin === location.origin && u.pathname === '/url') return u.searchParams.get('q') || u.searchParams.get('url') || u.href
    return u.href
  }

  // Organic results in the order a person sees them, which CSS can make
  // different from document order. Anything labelled as an ad is left out even
  // if the label is hidden, drawn by CSS or split up. A label shared by several
  // results removes all of them, so an unclear layout never offers an ad.
  const squash = s => (s || '').replace(/\s+/g, ' ').trim()
  const web = s => URL.canParse(s) && /^https?:$/.test(new URL(s).protocol)
  const label = /^["']?(sponsored|ads?|advertisement|promoted)["']?$/i
  const paid = u => /(^|\.)(googleadservices\.com|doubleclick\.net)$/.test(u.hostname) || u.origin === location.origin && u.pathname === '/aclk'
  const labelled = el => el.textContent.length < 40 && label.test(squash(el.textContent).replace(/ /g, '')) || label.test(squash(el.getAttribute('aria-label'))) ||
    ['::before', '::after'].some(p => label.test(getComputedStyle(el, p).content))
  // Named inputs can hide a form's properties, even in an isolated world, and a loop
  // that follows such an input would never end.
  const above = Object.getOwnPropertyDescriptor(Node.prototype, 'parentElement').get
  const parent = el => above.call(el)
  function links() {
    const root = document.querySelector('#search')
    if (!root) return []
    const ads = '#tads, #tadsb, #bottomads, [data-text-ad], [aria-label="Ads"]'
    let all = [...root.querySelectorAll('a[href]')].filter(a => {
      const h = a.querySelector('h3')
      return h && shown(h) && squash(h.innerText) && !a.closest(ads) && web(a.href) && web(destination(a)) && !paid(a) && !paid(new URL(destination(a)))
    })
    // The widest block that holds this result and no other.
    const holds = new Map(), blocks = []
    for (const a of all) for (let el = a; el !== root; el = parent(el)) holds.set(el, (holds.get(el) || 0) + 1)
    const marked = new Set()
    for (const a of all) {
      let block = a
      while (parent(block) !== root && holds.get(parent(block)) === 1) block = parent(block)
      blocks.push(block)
      if ([block, ...block.querySelectorAll('*')].slice(0, 400).some(labelled)) marked.add(a)
    }
    const text = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
    while (text.nextNode()) {
      const el = text.currentNode.parentElement
      if (!label.test(squash(text.currentNode.data)) || !shown(el) || blocks.some(b => b.contains(el))) continue
      let group = el
      while (group !== root && !holds.get(group)) group = parent(group)
      for (const a of all) if (group.contains(a)) marked.add(a)
    }
    const spot = new Map(all.map(a => [a, a.querySelector('h3').getBoundingClientRect()]))
    all.sort((a, b) => {
      const p = spot.get(a), q = spot.get(b)
      return Math.abs(p.top - q.top) < 4 ? p.left - q.left : p.top - q.top
    })
    const seen = new Set()
    all = all.filter(a => {
      const url = destination(a).split('#')[0]
      return !marked.has(a) && !seen.has(url) && seen.add(url)
    }).slice(0, 20)
    // Drop a split pair at the cut and replace any other unpaired surrogates
    // as Go does when decoding the title.
    return all.map(a => ({a, title: squash(a.querySelector('h3').innerText).slice(0, 300).replace(/[\ud800-\udbff]$/, '').toWellFormed(), url: destination(a)}))
  }

  // The element that Go means, if it is still the same one.
  function target(want) {
    if (want.kind === 'field') { const f = field(); return f.safe ? f.el : null }
    const l = want.kind === 'result' && links()[want.index]
    return l && l.title === want.title && l.url === want.url ? l.a : null
  }

  // Where to click. It is clear only if the topmost element there is the target.
  function aim(want, scroll) {
    const el = target(want)
    if (!el) return {found: false}
    const face = want.kind === 'field' ? el : el.querySelector('h3')
    const rect = () => [...face.getClientRects()].find(r => r.width > 1 && r.height > 1)
    let r = rect()
    if (scroll && r && (r.top < 60 || r.bottom > innerHeight - 60)) { face.scrollIntoView({block: 'center', behavior: 'instant'}); r = rect() }
    if (!r) return {found: false}
    const x = Math.round(r.left + Math.min(r.width / 2, 160)), y = Math.round(r.top + r.height / 2)
    const top = document.elementFromPoint(x, y)
    return {found: true, x, y, clear: !!top && el.contains(top)}
  }

  // Where a link leads and how. For the field this is always the same.
  const way = el => JSON.stringify([el.href, el.target, el.hasAttribute('download'), el.hasAttribute('ping')])

  // Guard input delivered to this window. Events inside another frame and
  // the inside of a closed shadow tree are out of sight. A window handler
  // installed earlier can still run first. If a link changes during the
  // click, drop input until the next arm or disarm.
  let guard = null
  for (const type of ['pointerdown', 'mousedown', 'pointerup', 'mouseup', 'click', 'auxclick'])
    addEventListener(type, e => {
      if (!guard || !e.isTrusted) return
      let on = false
      try {
        if (way(guard.el) !== guard.way) guard.changed = true
        // A heading or span is fine. A nested control could act on its own.
        // Named inputs can hide a form's methods, even in an isolated world.
        const path = e.composedPath(), at = path.indexOf(guard.el)
        const control = 'a, area, form, button, input, select, textarea, label, summary, audio[controls], video[controls]'
        if (at > 0 && path.slice(0, at).some(el => el instanceof Element &&
          (Element.prototype.matches.call(el, control) || el.isContentEditable))) guard.changed = true
        on = !guard.changed && at >= 0
      } catch {
        guard.changed = true
      }
      if (!on) e.preventDefault()
      if (!on || guard.el.localName === 'a') e.stopImmediatePropagation()
      if (on && type === 'click') guard.hit = true
    }, {capture: true, passive: false})
  function arm(want) {
    guard = null
    const p = aim(want, false)
    if (!p.found || !p.clear) return p
    const el = target(want)
    // There is no second tab to open into, not even one that <base> asks for.
    if (el.localName === 'a') { el.target = '_self'; el.removeAttribute('ping'); el.removeAttribute('download') }
    guard = {el, way: way(el), changed: false, hit: false}
    return p
  }
  const disarm = () => { const hit = !!guard?.hit; guard = null; return {hit} }

  // The drawn cursor. It stays in place while the page scrolls, and never gets input.
  let host
  function cursor(x, y) {
    const move = () => host.style.setProperty('transform', `translate(${x}px, ${y}px)`, 'important')
    if (host?.isConnected) { move(); return }
    host = document.createElement('div')
    host.setAttribute('aria-hidden', 'true')
    const set = {all: 'initial', position: 'fixed', left: '0', top: '0', width: '0', height: '0', 'z-index': '2147483647', 'pointer-events': 'none',
      transition: 'transform 160ms ease-out', transform: `translate(${Math.round(innerWidth / 2)}px, ${Math.round(innerHeight / 2)}px)`}
    for (const k in set) host.style.setProperty(k, set[k], 'important')
    const c = document.createElement('canvas')
    c.width = 16; c.height = 24
    c.style.cssText = 'position:absolute;left:0;top:0;filter:drop-shadow(0 1px 1px #0008)'
    const g = c.getContext('2d')
    g.beginPath()
    for (const [a, b] of [[0, 0], [0, 17], [4, 13], [7, 20], [10, 19], [7, 12], [12, 12]]) g.lineTo(a, b)
    g.closePath(); g.fillStyle = '#111'; g.fill(); g.strokeStyle = '#fff'; g.stroke()
    host.attachShadow({mode: 'closed'}).append(c)
    document.documentElement.append(host)
    host.getBoundingClientRect() // so that the first move is animated too
    move()
  }
  const at = () => { const r = host?.isConnected && host.getBoundingClientRect(); return r ? {x: r.left, y: r.top} : null }

  // The text of the main article as a person sees it, up to limit characters. It leaves
  // out navigation, forms, whatever is marked as an ad and whatever is hidden.
  function article(limit) {
    const apart = 'nav, aside, dialog, [aria-hidden=true], [role=navigation], [role=complementary], [role=dialog], [role=alertdialog], ' +
      'ins.adsbygoogle, [data-ad], [data-ad-slot], [data-text-ad], [id^=google_ads]'
    const skip = apart + ', form, button, select, textarea, input, script, style, noscript, template, svg, canvas, iframe'
    // Named inputs can hide a form's methods, so a form must not be asked itself.
    const is = (el, sel) => Element.prototype.matches.call(el, sel)
    const best = sel => {
      let el = null, size = 0
      for (const e of [...document.querySelectorAll(sel)].slice(0, 50)) {
        const n = !is(e, skip) && !e.closest(apart) && shown(e) ? e.innerText.length : 0
        if (n > size) { el = e; size = n }
      }
      return {el, size}
    }
    const story = best('article'), main = best('main, [role=main]')
    const root = (story.size < 200 && main.size > story.size ? main : story).el || document.body
    const range = document.createRange()
    const onPage = r => r.width > 0 && r.height > 0 && r.right + scrollX > 0 && r.bottom + scrollY > 0
    const out = []
    let length = 0, nodes = 0
    const walk = el => {
      if (is(el, skip) || label.test(squash(el.getAttribute('aria-label')))) return
      const s = getComputedStyle(el), loose = s.display === 'contents'
      if (!loose && (Number(s.opacity) < 0.1 || !el.checkVisibility({opacityProperty: true}))) return
      if (!loose && el !== root && s.overflow !== 'visible') {
        const r = el.getBoundingClientRect()
        if (r.width <= 1 || r.height <= 1) return
      }
      const legible = s.visibility === 'visible' && parseFloat(s.fontSize) >= 6 && !/^rgba\(.*, 0\)$|\/ 0\)$/.test(s.color)
      const gaps = /^(pre|break)/.test(s.whiteSpace) ? /[^\S\n]+/g : /\s+/g
      const block = !/^(inline|contents)/.test(s.display), closed = el.localName === 'details' && !el.open
      if (block) out.push('\n')
      for (const n of el.childNodes) {
        if (length >= limit || ++nodes > 50000) break
        if (closed && n.localName !== 'summary') continue
        if (n.nodeType === 1) n.localName === 'br' ? out.push('\n') : walk(n)
        if (n.nodeType !== 3) continue
        if (!n.data.trim()) { out.push(' '); continue }
        range.selectNodeContents(n)
        if (!legible || ![...range.getClientRects()].some(onPage)) continue
        const text = n.data.replace(gaps, ' ')
        length += text.length
        out.push(text)
      }
      if (block) out.push('\n')
    }
    if (root) walk(root)
    return out.join('').replace(/[ \t]*\n[ \t\n]*/g, '\n').replace(/ {2,}/g, ' ').trim().slice(0, limit).replace(/[\ud800-\udbff]$/, '').toWellFormed()
  }

  // How far the page itself is scrolled and can be, and the size of the window.
  function scroll() {
    const el = document.scrollingElement
    return {y: Math.round(el.scrollTop), max: Math.max(0, Math.floor(el.scrollHeight - el.clientHeight)), w: innerWidth, h: innerHeight}
  }

  globalThis.afk = {
    token, state, aim, arm, disarm, cursor, at, article, scroll,
    field: () => { const f = field(); return {n: f.n, safe: !!f.safe, value: f.value || '', focused: !!f.focused} },
    clear: () => { const f = field(); if (!f.safe || !f.focused) return false; f.el.select(); return true },
    results: () => links().map(({title, url}) => ({title, url})),
  }
  return true
}
