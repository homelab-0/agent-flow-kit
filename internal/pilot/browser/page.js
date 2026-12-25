// Runs in an isolated world: page scripts cannot see or patch any of this.
// It only reads the page. Go decides.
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

  globalThis.afk = {token, state}
  return true
}
