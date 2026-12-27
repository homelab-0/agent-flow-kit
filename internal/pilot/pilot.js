'use strict';

// The one-time link disappears before the first request. Keep the session
// key in this page's closure, including when the panel moves to a float.
(async function () {
  const link = location.hash.slice(1);
  history.replaceState(null, '', '/');
  const $ = id => document.getElementById(id);
  const panel = $('panel');
  const ui = Object.fromEntries([...panel.querySelectorAll('[id]')].map(el => [el.id, el]));
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');
  const pip = window.documentPictureInPicture;
  let key = '', ticket = '', poses, floating, active, idleTimer, timer;
  let sequence = 0, stoppedReview = 0;
  let phase = 'opening', since = performance.now(), looking = 0, direction = '', frame = '';

  async function post(path, data = {}, token = key) {
    const res = await fetch('/' + path, {
      method: 'POST', headers: { 'Content-Type': 'application/json', Authorization: 'Bearer ' + token },
      body: JSON.stringify(data), cache: 'no-store', credentials: 'omit', redirect: 'error',
      keepalive: path === 'close',
      signal: path === 'close' || path === 'stop' ? AbortSignal.timeout(6000) : undefined
    });
    if (res.status === 204) return;
    const value = await res.json();
    if (res.status === 403) finish(value.error);
    if (!res.ok) throw new Error(value.error);
    return value;
  }

  function finish(message) {
    key = '';
    clearTimeout(idleTimer);
    clearInterval(timer);
    floating?.close();
    panel.hidden = true;
    $('park').hidden = true;
    $('ended').textContent = message;
    $('ended').hidden = false;
    ui.prompt.value = ui.answer.textContent = ui.message.textContent = '';
  }
  function resetIdle() {
    clearTimeout(idleTimer);
    idleTimer = setTimeout(() => finish('Session ended. Run afk pilot --text to reconnect.'), 30 * 60000);
  }
  async function quit() {
    if (!key || ui.quit.disabled) return;
    ui.quit.disabled = true;
    try {
      await post('close');
      finish('Pilot closed. You can close this tab.');
    } catch {
      if (!key) return;
      ui.quit.disabled = false;
      ui.notice.textContent = 'Could not confirm shutdown. Choose Quit again or press Ctrl+C in the launching terminal.';
      ui.notice.hidden = false;
    }
  }
  window.addEventListener('pagehide', () => {
    if (key) post('close').catch(() => {});
    finish('Run afk pilot --text to reconnect.');
  });
  ui.quit.disabled = true;
  ui.quit.onclick = quit;

  function pose(t) {
    const step = Math.floor(t / 520);
    if (phase === 'error') return 'wide';
    if (phase === 'compose') {
      if (ui.prompt.value) return 'peek';
      return reduced.matches ? 'sleep3' : 'sleep' + (Math.floor(t / 900) % 2 * 4 + Math.floor(t / 650) % 4);
    }
    if (phase === 'result') {
      if (t > 2800 || reduced.matches) return 'rest';
      return t < 500 ? 'hop' : 'smile';
    }
    if (reduced.matches) return 'lidded';
    if (performance.now() < looking) return direction;
    if (phase === 'approval') return step % 6 === 1 ? 'right' : step % 6 === 4 ? 'left' : 'lidded';
    if (t < 380) return 'wake';
    if (t < 780) return 'stretch';
    if (phase === 'run') return 'walk' + Math.floor((t - 780) / 145) % 16;
    return step % 2 ? 'right' : 'left';
  }
  function paint() {
    const elapsed = performance.now() - since;
    if (active) ui.elapsed.textContent = Math.floor(elapsed / 1000) + 's';
    const name = pose(elapsed);
    if (frame === name) return;
    frame = name;
    const { rows, palette, z, bang, bang_x } = poses[name];
    const g = ui.esc.getContext('2d');
    g.clearRect(0, 0, 144, 84);
    rows.forEach((row, y) => [...row].forEach((pixel, x) => {
      if (pixel === '.') return;
      g.fillStyle = palette[pixel];
      g.fillRect(x * 6, 12 + y * 6, 6, 6);
    }));
    g.font = 'bold 20px monospace';
    g.fillStyle = palette.S;
    if (z) g.fillText('zzZ'.slice(0, z), 101, 19);
    if (bang) { g.fillStyle = palette.H; g.fillText('!', bang_x * 6, 26); }
  }
  panel.addEventListener('pointermove', e => {
    const b = ui.esc.getBoundingClientRect();
    const dx = e.clientX - b.left - b.width / 2;
    direction = Math.abs(dx) < 8 ? 'lidded' : dx < 0 ? 'left' : 'right';
    looking = performance.now() + 750;
  });

  function show(next, notice = '') {
    phase = next;
    since = performance.now();
    looking = 0;
    const composing = phase === 'compose' || phase === 'error';
    ui.notice.hidden = !notice;
    ui.notice.textContent = notice;
    ui.compose.hidden = !composing;
    ui.approval.hidden = phase !== 'approval';
    ui.progress.hidden = !active;
    ui.result.hidden = phase !== 'result';
    ui.stop.hidden = !active;
    ui.stop.disabled = false;
    if (active) ui.stop.focus();
    ui.hint.textContent = composing ? 'Text only · No screen or microphone access' :
      phase === 'review' ? 'Checking routes · No task sent to a model yet' :
      phase === 'result' ? 'One answer · New requests start fresh' :
      'Answer only · Tools and MCP off · No failover';
    if (composing) {
      ticket = '';
      ui.review.disabled = !ui.prompt.value.trim();
      ui.prompt.focus();
    }
    paint();
  }
  ui.local.onchange = () => show('compose');
  ui.prompt.oninput = () => {
    ui.review.disabled = !ui.prompt.value.trim();
    if (phase === 'error') show('compose');
    paint();
  };
  for (const b of ui.ideas.children) b.onclick = () => {
    const task = { Explain: 'Explain this in plain English', Summarize: 'Summarize the key points', Rewrite: 'Rewrite this for clarity' };
    ui.prompt.value = task[b.textContent] + ':\n\n' + ui.prompt.value;
    show('compose');
  };

  async function request(path) {
    if (active || !key || ui.quit.disabled) return;
    const preview = path === 'review';
    if (preview && !ui.prompt.value.trim()) return;
    const id = ++sequence;
    const data = preview ? { id, text: ui.prompt.value.trim(), local: ui.local.checked } : { id, ticket };
    active = id;
    ticket = '';
    resetIdle();
    ui.state.textContent = preview ? 'Checking routes' : 'Waiting for an answer';
    ui.description.textContent = preview ? 'Finding an eligible model for your request…' : ui.model.textContent;
    show(path);
    try {
      const value = await post(path, data);
      if (!key) return;
      active = null;
      if (preview) {
        if (stoppedReview === id) return show('compose', 'Stopped.');
        ticket = value.ticket;
        const o = value.offer;
        ui.message.textContent = data.text;
        ui.model.textContent = o.model;
        ui.destination.textContent = o.destination + (o.effort ? ' · ' + o.effort + ' effort' : '');
        ui.byline.textContent = o.model + ' · ' + o.harness;
        ui.cost.textContent = o.cost;
        ui.question.textContent = o.cost === 'Local' ? 'Ask this local model?' : 'Share this text with the provider?';
        ui.switch.hidden = o.cost === 'Local';
        show('approval');
        ui.message.scrollTop = 0;
        ui.edit.focus();
      } else {
        ui.answer.textContent = value.answer;
        ui.copy.textContent = 'Copy';
        show('result');
        ui.answer.scrollTop = 0;
        ui.answer.focus();
      }
    } catch (err) {
      active = null;
      if (!key) return;
      if (err instanceof TypeError) return show('error', 'Lost contact with AFK. Check the terminal before retrying.');
      show(err.message === 'Stopped.' ? 'compose' : 'error', err.message);
    }
  }
  ui.review.onclick = () => request('review');
  ui.send.onclick = () => request('run');
  ui.switch.onclick = () => { ui.local.checked = true; request('review'); };
  ui.edit.onclick = ui.revise.onclick = () => show('compose');
  ui.new.onclick = () => {
    ui.message.textContent = ui.answer.textContent = ui.prompt.value = '';
    show('compose');
  };
  ui.stop.onclick = async () => {
    const id = active;
    if (!id || ui.stop.disabled) return;
    if (phase === 'review') stoppedReview = id;
    ui.stop.disabled = true;
    ui.state.textContent = 'Stopping…';
    try { await post('stop', { id }); }
    catch {
      if (active !== id || !key) return;
      ui.stop.disabled = false;
      ui.state.textContent = 'Stop unconfirmed. Try again.';
    }
  };
  panel.addEventListener('keydown', e => {
    if (e.isComposing) return;
    if (e.key === 'Escape') {
      if (active) ui.stop.click();
      else if (phase === 'approval') show('compose');
      else floating?.close();
    }
    if (e.target === ui.prompt && e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      if (!e.repeat) ui.review.click();
    }
  });
  ui.copy.onclick = async () => {
    try {
      await panel.ownerDocument.defaultView.navigator.clipboard.writeText(ui.answer.textContent);
      ui.copy.textContent = 'Copied';
    } catch {
      const range = panel.ownerDocument.createRange();
      range.selectNodeContents(ui.answer);
      const selection = panel.ownerDocument.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
      ui.copy.textContent = 'Use Ctrl/Cmd+C';
    }
  };

  $('return').onclick = () => floating?.close();
  ui.float.onclick = async () => {
    if (floating) return floating.close();
    // Chromium uses the opener's title at creation. Tiling desktops
    // recognize the exact PiP title and apply their floating rules.
    const title = document.title;
    document.title = 'Picture-in-Picture';
    try {
      const win = await pip.requestWindow({ width: 510, height: 370 });
      if (!key) { document.title = title; return win.close(); }
      floating = win;
      win.document.title = document.title;
      const css = win.document.createElement('link');
      css.rel = 'stylesheet';
      css.href = new URL('/pilot.css', location.href).href;
      win.document.head.append(css);
      win.document.body.className = 'floating';
      win.document.body.append(panel);
      $('park').hidden = false;
      const label = ui.float.querySelector('span');
      label.textContent = ui.float.title = 'Return to tab';
      win.addEventListener('pagehide', () => {
        document.querySelector('main').prepend(panel);
        $('park').hidden = true;
        label.textContent = 'Float';
        ui.float.title = 'Keep Pilot on top';
        document.title = title;
        floating = null;
      }, { once: true });
      if (!ui.compose.hidden) ui.prompt.focus();
    } catch {
      document.title = title;
      ui.notice.textContent = 'This browser could not float Pilot. You can keep using this tab.';
      ui.notice.hidden = false;
    }
  };

  try {
    if (!link) return finish('Run afk pilot --text to start, or afk pilot --print for a private link.');
    const welcome = await post('open', {}, link);
    if (!$('ended').hidden) {
      await post('close', {}, welcome.key);
      return;
    }
    poses = welcome.poses;
    key = welcome.key;
    ui.quit.disabled = false;
    ui.float.hidden = !pip;
    show('compose');
    timer = setInterval(paint, 100);
    resetIdle();
  } catch {
    if ($('ended').hidden) finish('Could not open Pilot. Run afk pilot --print for a fresh link.');
  }
})();
