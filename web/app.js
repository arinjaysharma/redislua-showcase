'use strict';

/* ═══════════════ Helpers ═══════════════ */

const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

// Every string that came from the server or the user goes through esc()
// before it touches innerHTML. Player names are broadcast to every visitor
// over SSE, so this is what stops one visitor running script on everyone else.
const esc = (v) => String(v ?? '').replace(/[&<>"']/g, (c) => (
  { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]
));

const icon = (name) => `<svg class="icon" aria-hidden="true"><use href="#i-${name}"/></svg>`;
const nf = new Intl.NumberFormat();
const fmtMoney = (n) => (n < 0 ? '−₹' : '₹') + nf.format(Math.abs(n));
const fmtTime = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' });

function fmtUs(us) {
  if (us >= 100000) return `${nf.format(Math.round(us / 1000))} ms`;
  if (us >= 1000) return `${(us / 1000).toFixed(1)} ms`;
  return `${Math.round(us)} µs`;
}

function toast(message, tone = 'info') {
  const el = document.createElement('div');
  el.className = 'toast';
  el.dataset.tone = tone;
  el.innerHTML = `${icon(tone === 'error' ? 'circle-alert' : 'circle-check')}<span>${esc(message)}</span>`;
  $('#toasts').append(el);
  setTimeout(() => el.remove(), 4200);
}

async function api(method, url, body) {
  const opts = { method, headers: {} };
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(body);
  }
  const t0 = performance.now();
  let res;
  try {
    res = await fetch(url, opts);
  } catch {
    throw new Error('Could not reach the server. Check that it is running and try again.');
  }
  const latency = Math.round(performance.now() - t0);
  let data = null;
  const text = await res.text();
  try { data = text ? JSON.parse(text) : null; } catch { data = { error: text.trim() }; }
  if (!res.ok && res.status !== 429) {
    const msg = (data && data.error) || `Request failed with status ${res.status}.`;
    const err = new Error(msg);
    err.status = res.status;
    throw err;
  }
  return { res, data, latency };
}

// Disable a button and show progress while an async action runs.
async function busy(btn, fn) {
  if (btn.getAttribute('aria-busy') === 'true') return;
  btn.setAttribute('aria-busy', 'true');
  btn.disabled = true;
  try {
    return await fn();
  } catch (e) {
    toast(e.message, 'error');
  } finally {
    btn.removeAttribute('aria-busy');
    btn.disabled = false;
  }
}

function log(listId, tone, label, html) {
  const list = document.getElementById(listId);
  if (!list) return;
  const li = document.createElement('li');
  const badge = { ok: 'badge--ok', bad: 'badge--bad', warn: 'badge--warn', info: 'badge--atomic' }[tone] || '';
  li.innerHTML = `<time>${fmtTime.format(new Date())}</time><span class="badge ${badge}">${esc(label)}</span><span>${html}</span>`;
  list.prepend(li);
  while (list.children.length > 200) list.lastElementChild.remove();
}

$$('[data-clear]').forEach((b) => b.addEventListener('click', () => { document.getElementById(b.dataset.clear).innerHTML = ''; }));

$$('[data-curl]').forEach((b) => b.addEventListener('click', async () => {
  const [method, path] = b.dataset.curl.split(' ');
  const cmd = `curl -i${method === 'GET' ? '' : ` -X ${method}`} ${location.origin}${path}`;
  try {
    await navigator.clipboard.writeText(cmd);
    toast('Copied the curl command.');
  } catch {
    window.prompt('Copy this command:', cmd);
  }
}));

/* ═══════════════ Tabs (state lives in the URL hash) ═══════════════ */

const TABS = ['ratelimit', 'lock', 'flashsale', 'wallet', 'leaderboard'];

function showTab(name, { focus = false } = {}) {
  if (!TABS.includes(name)) name = 'ratelimit';
  for (const t of TABS) {
    const on = t === name;
    const tab = document.getElementById(`tab-${t}`);
    tab.setAttribute('aria-selected', String(on));
    tab.tabIndex = on ? 0 : -1;
    document.getElementById(`panel-${t}`).hidden = !on;
  }
  if (focus) document.getElementById(`tab-${name}`).focus();
  Scripts.loadVisible();
}

$$('.tab').forEach((tab) => {
  tab.addEventListener('click', () => {
    history.replaceState(null, '', `#${tab.dataset.tab}`);
    showTab(tab.dataset.tab);
  });
  tab.addEventListener('keydown', (e) => {
    const i = TABS.indexOf(tab.dataset.tab);
    let next = null;
    if (e.key === 'ArrowRight') next = TABS[(i + 1) % TABS.length];
    if (e.key === 'ArrowLeft') next = TABS[(i - 1 + TABS.length) % TABS.length];
    if (e.key === 'Home') next = TABS[0];
    if (e.key === 'End') next = TABS[TABS.length - 1];
    if (next) {
      e.preventDefault();
      history.replaceState(null, '', `#${next}`);
      showTab(next, { focus: true });
    }
  });
});
window.addEventListener('hashchange', () => showTab(location.hash.slice(1)));

/* ═══════════════ Lua source, fetched from the server and highlighted ═══════════════ */

const LUA_KEYWORDS = new Set(['local', 'if', 'then', 'else', 'elseif', 'end', 'return', 'not', 'and', 'or',
  'function', 'for', 'in', 'do', 'while', 'repeat', 'until', 'nil', 'true', 'false', 'break']);

function highlightLua(src) {
  const re = /(--[^\n]*)|('(?:[^'\\\n]|\\.)*'|"(?:[^"\\\n]|\\.)*")|(\b\d+(?:\.\d+)?\b)|(redis\.call|redis\.pcall)|([A-Za-z_][A-Za-z0-9_.]*)(?=\s*\()|([A-Za-z_][A-Za-z0-9_]*)/g;
  let out = '';
  let last = 0;
  for (const m of src.matchAll(re)) {
    out += esc(src.slice(last, m.index));
    const [tok, cmt, str, num, rc, fn, word] = m;
    if (cmt) out += `<span class="tok-c">${esc(cmt)}</span>`;
    else if (str) out += `<span class="tok-s">${esc(str)}</span>`;
    else if (num) out += `<span class="tok-n">${esc(num)}</span>`;
    else if (rc) out += `<span class="tok-r">${esc(rc)}</span>`;
    else if (fn) out += LUA_KEYWORDS.has(fn) ? `<span class="tok-k">${esc(fn)}</span>` : `<span class="tok-f">${esc(fn)}</span>`;
    else if (word && LUA_KEYWORDS.has(word)) out += `<span class="tok-k">${esc(word)}</span>`;
    else out += esc(tok);
    last = m.index + tok.length;
  }
  out += esc(src.slice(last));
  return out.split('\n').map((l) => `<span class="ln">${l || ' '}</span>`).join('');
}

const Scripts = {
  cache: new Map(),
  async get(name) {
    if (!this.cache.has(name)) {
      this.cache.set(name, fetch(`/api/scripts/${name}`).then((r) => {
        if (!r.ok) throw new Error(`Could not load ${name}.lua`);
        return r.text();
      }));
    }
    return this.cache.get(name);
  },
  async render(card) {
    if (card.dataset.loaded) return;
    card.dataset.loaded = 'pending';
    const head = document.createElement('div');
    head.className = 'code-card-head';
    head.innerHTML = `<span class="file">${icon('cylinder')}${esc(card.dataset.file)}</span><span class="badge badge--atomic">Runs atomically</span>`;
    const pre = document.createElement('pre');
    pre.className = 'code';
    pre.tabIndex = 0;
    pre.setAttribute('aria-label', `Lua source of ${card.dataset.file}`);
    pre.textContent = 'Loading…';
    card.prepend(head, pre);
    try {
      const src = await this.get(card.dataset.scriptCard);
      pre.innerHTML = highlightLua(src.replace(/\s+$/, ''));
      card.dataset.loaded = 'true';
    } catch (e) {
      pre.textContent = `${e.message} Reload the page to try again.`;
    }
  },
  loadVisible() {
    $$('.panel:not([hidden]) [data-script-card]').forEach((c) => this.render(c));
  },
};

/* ═══════════════ Race timeline ═══════════════ */

function renderTimeline(container, result, { compact = false, animate = false } = {}) {
  // Sort by finish time so the order Redis served them reads top to bottom.
  // The lock story is told per worker, so it keeps A, B, C order.
  const lanes = result.demo === 'lock' ? result.lanes : [...result.lanes].sort((a, b) => laneEnd(a) - laneEnd(b));
  const dur = Math.max(1, ...lanes.flatMap((l) => l.ops.map((o) => o.t1)));
  const broken = !result.verdict.held;

  const rows = lanes.map((lane) => {
    const ops = lane.ops.map((o) => {
      const left = (o.t0 / dur) * 100;
      const width = Math.max(((o.t1 - o.t0) / dur) * 100, 0.6);
      const tip = `${o.cmd}${o.result ? ` → ${o.result}` : ''} (${fmtUs(o.t0)} to ${fmtUs(o.t1)})`;
      return `<span class="tl-op" data-kind="${esc(o.kind)}" style="left:${left.toFixed(3)}%;width:${width.toFixed(3)}%;--t:${(o.t0 / dur).toFixed(3)}" title="${esc(tip)}"></span>`;
    }).join('');
    const read = lane.ops.find((o) => o.kind === 'read');
    const lastT = (laneEnd(lane) / dur).toFixed(3);
    const cols = compact ? '' : `<div class="tl-cols" style="--t:${lastT}">
        <span class="tl-read">${read ? `read <b>${esc(read.result)}</b>` : ''}</span>
        <span class="tl-out" data-won="${lane.won}">${esc(lane.outcome)}</span>
      </div>`;
    const summary = lane.ops.map((o) => `${o.cmd}${o.result ? ` returned ${o.result}` : ''}`).join(', then ');
    return `<div class="tl-row" data-won="${lane.won}" data-mode="${esc(result.mode)}" data-broken="${broken}">
      ${compact ? '' : `<span class="tl-label">${esc(lane.id)}</span>`}
      <div class="tl-track" role="img" aria-label="${esc(`${lane.id}: ${summary}. Outcome: ${lane.outcome}.`)}">${ops}</div>
      ${cols}
    </div>`;
  }).join('');

  const v = result.verdict;
  container.innerHTML = `
    <div class="tl${compact ? ' tl--compact' : ''}" data-animate="${animate}">${rows}</div>
    <div class="tl-axis" aria-hidden="true"><div></div><div><span>0</span><span>${fmtUs(dur / 2)}</span><span>${fmtUs(dur)}</span></div><div></div></div>
    ${compact ? '' : LEGEND}
    <div class="verdict${compact ? ' verdict--compact' : ''}" data-held="${v.held}">
      ${icon(v.held ? 'circle-check' : 'circle-alert')}
      <strong>${esc(v.headline)}</strong>
      <p>${esc(v.detail)}</p>
    </div>`;
}

const laneEnd = (l) => Math.max(0, ...l.ops.map((o) => o.t1));

const LEGEND = `<div class="legend" aria-hidden="true">
  <span><i data-kind="read"></i>Read</span>
  <span><i data-kind="write"></i>Write</span>
  <span><i data-kind="work"></i>App logic or pause</span>
  <span><i data-kind="script"></i>Lua script</span>
</div>`;

function setupRaceCard(card) {
  const demo = card.dataset.race;
  const id = `race-${demo}`;
  const hasClients = card.dataset.noClients !== 'true';
  card.innerHTML = `
    <div class="card-head">
      <div>
        <h3>Run the race</h3>
        <p>Runs on the server against a fresh Redis key, so it doesn't touch the shared demo below.</p>
      </div>
    </div>
    <div class="race-controls">
      <div class="segmented" role="group" aria-label="Implementation">
        <button type="button" aria-pressed="true" data-mode="naive"><span class="dot dot--race" aria-hidden="true"></span>${esc(card.dataset.labelNaive)}</button>
        <button type="button" aria-pressed="false" data-mode="lua"><span class="dot dot--atomic" aria-hidden="true"></span>${esc(card.dataset.labelLua)}</button>
      </div>
      <div class="btn-row">
        ${hasClients ? `<label class="sr-only" for="${id}-n">${esc(card.dataset.clientsLabel)}</label>
        <span style="font-size:14px;color:var(--ink-3)" aria-hidden="true">${esc(card.dataset.clientsLabel)}</span>
        <input id="${id}-n" class="input mono" style="width:72px" type="number" inputmode="numeric" min="2" max="${esc(card.dataset.clientsMax)}" value="${esc(card.dataset.clients)}" autocomplete="off">` : ''}
        <button class="btn btn--primary" type="button" data-run>${icon('play')}Run</button>
      </div>
    </div>
    <div class="timeline" id="${id}-tl" aria-live="polite">
      <div class="timeline-empty">Pick an implementation and press Run. Try the Go version first, then the Lua script.</div>
    </div>`;

  let mode = 'naive';
  $$('[data-mode]', card).forEach((b) => b.addEventListener('click', () => {
    mode = b.dataset.mode;
    $$('[data-mode]', card).forEach((x) => x.setAttribute('aria-pressed', String(x === b)));
  }));

  const runBtn = $('[data-run]', card);
  runBtn.addEventListener('click', () => busy(runBtn, async () => {
    const body = { mode };
    if (hasClients) body.clients = parseInt($(`#${id}-n`).value, 10) || undefined;
    const { data } = await api('POST', `/api/race/${demo}`, body);
    renderTimeline($(`#${id}-tl`), data, { animate: true });
  }));
}

$$('[data-race]').forEach(setupRaceCard);

/* Hero: the same flash-sale race, both ways, side by side */
const Hero = {
  async run(animate) {
    const btn = $('#hero-run');
    await busy(btn, async () => {
      const [naive, lua] = await Promise.all([
        api('POST', '/api/race/flashsale', { mode: 'naive', clients: 20, stock: 5 }),
        api('POST', '/api/race/flashsale', { mode: 'lua', clients: 20, stock: 5 }),
      ]);
      renderTimeline($('#hero-naive'), naive.data, { compact: true, animate });
      renderTimeline($('#hero-lua'), lua.data, { compact: true, animate });
    });
  },
};
$('#hero-run').addEventListener('click', () => Hero.run(true));

/* ═══════════════ Rate limiter ═══════════════ */

const RL = {
  bucket: { tokens: 10, capacity: 10, rate: 2, lastMs: Date.now() },

  init() {
    $('#tb-coins').innerHTML = Array.from({ length: 10 }, () => '<span class="coin" data-full="true"></span>').join('');
    $$('#rl-algos [data-algo]').forEach((b) => b.addEventListener('click', () => this.showAlgo(b.dataset.algo)));
    $('#rl-send').addEventListener('click', (e) => busy(e.currentTarget, async () => { await this.ping(1); await this.status(); }));
    $('#rl-spam').addEventListener('click', (e) => busy(e.currentTarget, async () => {
      await Promise.all(Array.from({ length: 12 }, (_, i) => this.ping(i + 1)));
      await this.status();
    }));
    $('#rl-reset').addEventListener('click', (e) => busy(e.currentTarget, async () => {
      await api('DELETE', '/api/ratelimit/reset');
      await this.status();
      log('rl-log', 'info', 'Cleared', 'Your sliding window is empty again.');
    }));
    $('#tb-send').addEventListener('click', (e) => busy(e.currentTarget, () => this.tbPing(1)));
    $('#tb-burst').addEventListener('click', (e) => busy(e.currentTarget, () => this.tbMany(5)));
    $('#tb-spam').addEventListener('click', (e) => busy(e.currentTarget, () => this.tbMany(15)));
    $('#tb-reset').addEventListener('click', (e) => busy(e.currentTarget, async () => {
      await api('DELETE', '/api/ratelimit/token-bucket/reset');
      await this.tbStatus();
      log('rl-log', 'info', 'Refilled', 'Token bucket is back to 10 tokens.');
    }));
    $('#bm-run').addEventListener('click', (e) => busy(e.currentTarget, () => this.benchmark()));
    setInterval(() => this.tickBucket(), 250);
    this.status();
    this.tbStatus();
  },

  showAlgo(algo) {
    $$('#rl-algos [data-algo]').forEach((b) => {
      const on = b.dataset.algo === algo;
      b.setAttribute('aria-selected', String(on));
      document.getElementById(`rl-sub-${b.dataset.algo}`).hidden = !on;
    });
    if (algo === 'bucket') this.tbStatus();
    if (algo === 'sliding') this.status();
  },

  headers(method, url, res, latency) {
    const st = $('#http-status');
    st.textContent = res.status === 200 ? '200 OK' : res.status === 429 ? '429 Too Many Requests' : String(res.status);
    st.className = `badge ${res.status === 200 ? 'badge--ok' : 'badge--bad'}`;
    $('#http-latency').textContent = `${latency} ms`;
    for (const [id, h] of [['hdr-limit', 'X-RateLimit-Limit'], ['hdr-remaining', 'X-RateLimit-Remaining'], ['hdr-reset', 'X-RateLimit-Reset'], ['hdr-algo', 'X-RateLimit-Algorithm']]) {
      const v = res.headers.get(h);
      if (v) $(`#${id}`).textContent = v;
    }
  },

  async status() {
    try {
      const { data } = await api('GET', '/api/ratelimit/status');
      const limit = data.limit || 10;
      const remaining = data.remaining ?? limit;
      const used = data.used ?? limit - remaining;
      $('#rl-used').textContent = used;
      const meter = $('#rl-meter');
      meter.setAttribute('aria-valuenow', used);
      meter.dataset.level = used >= limit ? 'full' : used >= limit * 0.7 ? 'mid' : 'low';
      meter.firstElementChild.style.width = `${Math.min(100, (used / limit) * 100)}%`;
      const st = $('#rl-status');
      st.textContent = remaining === 0 ? 'Blocked (429)' : `${remaining} left`;
      st.className = `badge ${remaining === 0 ? 'badge--bad' : 'badge--ok'}`;
      $('#rl-reset-in').textContent = `${data.reset_in_seconds ?? 60} s`;
      if (data.key) { $('#sw-key').textContent = data.key; $('#sw-key').title = data.key; }
      $('#sw-card').textContent = `${used} / ${limit}`;
      if (data.ttl_ms !== undefined) $('#sw-ttl').textContent = data.ttl_ms > 0 ? `${(data.ttl_ms / 1000).toFixed(1)} s` : 'no key';
      const items = data.items || [];
      $('#sw-items').innerHTML = items.length
        ? items.map((it) => `<div class="window-item"><span>req_${esc(String(it.member).slice(0, 6))}</span><span>${esc(it.age_sec.toFixed(1))} s ago</span><span>score ${esc(Math.round(it.score))}</span></div>`).join('')
        : '<div class="window-item" style="grid-template-columns:1fr;color:var(--ink-3)">Empty. Each request you send is stored here with its timestamp as the score.</div>';
    } catch (e) {
      toast(e.message, 'error');
    }
  },

  async ping(n) {
    const { res, data, latency } = await api('GET', '/api/ping');
    this.headers('GET', '/api/ping', res, latency);
    if (res.status === 429) log('rl-log', 'bad', '429', `Request ${n} blocked. ${esc(data.message)} <span class="num">(${latency} ms)</span>`);
    else log('rl-log', 'ok', '200', `Request ${n} allowed, ${esc(data.remaining)} left. <span class="num">(${latency} ms)</span>`);
  },

  renderBucket() {
    const { tokens } = this.bucket;
    $('#tb-tokens').textContent = tokens.toFixed(1);
    $('#tb-stored').textContent = tokens.toFixed(2);
    $$('#tb-coins .coin').forEach((c, i) => { c.dataset.full = String(i < Math.floor(tokens)); });
    const st = $('#tb-status');
    st.textContent = tokens < 1 ? 'Empty, refilling' : `${Math.floor(tokens)} available`;
    st.className = `badge ${tokens < 1 ? 'badge--bad' : 'badge--ok'}`;
  },

  tickBucket() {
    const b = this.bucket;
    const now = Date.now();
    if (b.tokens < b.capacity) {
      b.tokens = Math.min(b.capacity, b.tokens + ((now - b.lastMs) / 1000) * b.rate);
      if (!$('#rl-sub-bucket').hidden) this.renderBucket();
    }
    b.lastMs = now;
  },

  async tbStatus() {
    try {
      const { data } = await api('GET', '/api/ratelimit/token-bucket/status');
      Object.assign(this.bucket, { tokens: data.tokens, capacity: data.capacity || 10, rate: data.rate_per_second || 2, lastMs: Date.now() });
      this.renderBucket();
      if (data.key) { $('#tb-key').textContent = data.key; $('#tb-key').title = data.key; }
      $('#tb-elapsed').textContent = `${nf.format(Math.round(data.elapsed_ms || 0))} ms`;
      if (data.ttl_ms !== undefined) $('#tb-ttl').textContent = data.ttl_ms > 0 ? `${(data.ttl_ms / 1000).toFixed(1)} s` : 'no key';
    } catch (e) {
      toast(e.message, 'error');
    }
  },

  async tbPing(n) {
    const { res, data, latency } = await api('GET', '/api/ratelimit/token-bucket/ping');
    this.headers('GET', '/api/ratelimit/token-bucket/ping', res, latency);
    this.bucket.tokens = data.remaining;
    this.bucket.lastMs = Date.now();
    this.renderBucket();
    if (res.status === 429) log('rl-log', 'bad', '429', `Request ${n}: bucket empty. ${esc(data.message)}`);
    else log('rl-log', 'ok', '200', `Request ${n} used a token, ${esc(Number(data.remaining).toFixed(1))} left. <span class="num">(${latency} ms)</span>`);
  },

  async tbMany(count) {
    await Promise.all(Array.from({ length: count }, (_, i) => this.tbPing(i + 1)));
    await this.tbStatus();
  },

  async benchmark() {
    const total = parseInt($('#bm-total').value, 10);
    const workers = parseInt($('#bm-workers').value, 10);
    const rate = parseInt($('#bm-rate').value, 10);
    log('rl-log', 'info', 'Benchmark', `Running ${nf.format(total)} calls on ${workers} goroutines…`);
    const { data } = await api('POST', '/api/ratelimit/benchmark', { total_requests: total, workers, rate_limit: rate });
    $('#bm-stats').hidden = false;
    $('#bm-rps').textContent = `${nf.format(data.rps || 0)}/s`;
    $('#bm-allowed').textContent = nf.format(data.allowed || 0);
    $('#bm-denied').textContent = nf.format(data.denied || 0);
    $('#bm-duration').textContent = `${nf.format(data.duration_ms)} ms`;
    log('rl-log', 'ok', 'Done', `${nf.format(data.rps || 0)} calls per second: ${nf.format(data.allowed)} allowed, ${nf.format(data.denied)} limited.`);
  },
};

/* ═══════════════ Distributed lock ═══════════════ */

const Lock = {
  tokens: { A: null, B: null },
  timers: { A: null, B: null },

  init() {
    $$('[data-lock]').forEach((b) => b.addEventListener('click', () => busy(b, () => this[b.dataset.lock](b.dataset.worker))));
    $('#lock-race').addEventListener('click', (e) => busy(e.currentTarget, async () => {
      log('lock-log', 'info', 'Race', 'Workers A and B both try to acquire at the same moment.');
      await Promise.all([this.acquire('A'), this.acquire('B')]);
    }));
  },

  async acquire(w) {
    const resource = $('#lock-resource').value;
    const ttl = parseInt($('#lock-ttl').value, 10);
    const { data } = await api('POST', '/api/lock/acquire', { resource, worker: `Worker ${w}`, ttl_ms: ttl });
    if (data.acquired) {
      this.tokens[w] = data.token;
      this.set(w, true, data.token);
      log('lock-log', 'ok', 'Acquired', `Worker ${w} holds <code>${esc(resource)}</code> for ${ttl / 1000} s.`);
      clearTimeout(this.timers[w]);
      this.timers[w] = setTimeout(() => {
        if (this.tokens[w] === data.token) {
          this.set(w, false);
          log('lock-log', 'warn', 'Expired', `Worker ${w}'s lock on <code>${esc(resource)}</code> timed out.`);
        }
      }, ttl);
    } else {
      log('lock-log', 'warn', 'Refused', `Worker ${w}: ${esc(data.message)}`);
    }
  },

  async release(w) {
    const resource = $('#lock-resource').value;
    const { data } = await api('POST', '/api/lock/release', { resource, worker: `Worker ${w}`, token: this.tokens[w] });
    if (data.released) {
      this.tokens[w] = null;
      clearTimeout(this.timers[w]);
      this.set(w, false);
      log('lock-log', 'info', 'Released', `Worker ${w} released <code>${esc(resource)}</code>.`);
    } else {
      log('lock-log', 'bad', 'Refused', esc(data.message));
    }
  },

  set(w, held, token) {
    const card = document.getElementById(`worker-${w}`);
    card.dataset.held = String(held);
    const st = $('[data-role="status"]', card);
    st.textContent = held ? 'Holds the lock' : 'Free';
    st.className = `badge ${held ? 'badge--atomic' : ''}`;
    $('[data-role="token"]', card).textContent = held && token ? `${token.slice(0, 16)}…` : 'none';
    $('[data-lock="acquire"]', card).disabled = held;
    $('[data-lock="release"]', card).disabled = !held;
  },
};

/* ═══════════════ Flash sale ═══════════════ */

const FS = {
  max: 10,

  init() {
    $('#fs-init').addEventListener('click', (e) => busy(e.currentTarget, () => this.start()));
    $('#fs-buy').addEventListener('click', (e) => busy(e.currentTarget, () => this.buy()));
    $('#fs-stress').addEventListener('click', (e) => busy(e.currentTarget, () => this.stress()));
    this.refresh();
  },

  show(stock) {
    const s = Math.max(0, stock);
    const num = $('#fs-stock');
    num.textContent = nf.format(s);
    num.dataset.level = s === 0 ? 'out' : s <= this.max * 0.3 ? 'low' : 'ok';
    const meter = $('#fs-meter');
    const pct = this.max > 0 ? Math.min(100, (s / this.max) * 100) : 0;
    meter.firstElementChild.style.width = `${pct}%`;
    meter.dataset.level = s === 0 ? 'full' : pct < 30 ? 'mid' : 'low';
  },

  async refresh() {
    try {
      const { data } = await api('GET', '/api/flash-sale/stock');
      if (data.stock > this.max) this.max = data.stock;
      this.show(data.stock);
    } catch (e) { toast(e.message, 'error'); }
  },

  async start() {
    const stock = Math.max(1, parseInt($('#fs-stock-input').value, 10) || 10);
    this.max = stock;
    const { data } = await api('POST', '/api/flash-sale/init', { stock });
    this.show(data.stock);
    $('#fs-result').hidden = true;
    log('fs-log', 'info', 'Started', `Sale opened with ${nf.format(stock)} units.`);
  },

  async buy() {
    const uid = `buyer_${Math.floor(Math.random() * 900 + 100)}`;
    const { data } = await api('POST', '/api/flash-sale/buy', { user_id: uid, qty: 1 });
    if (data.success) {
      this.show(data.remaining);
      log('fs-log', 'ok', 'Bought', `${esc(uid)} bought 1. ${esc(data.remaining)} left.`);
    } else {
      log('fs-log', 'bad', 'Refused', `${esc(uid)}: ${esc(data.message)}`);
    }
  },

  async stress() {
    const buyers = Math.min(200, Math.max(1, parseInt($('#fs-buyers').value, 10) || 50));
    const { data } = await api('POST', '/api/flash-sale/stress', { buyers });
    await this.refresh();
    $('#fs-result').hidden = false;
    $('#fs-ok').textContent = data.succeeded;
    $('#fs-fail').textContent = data.failed;
    $('#fs-dur').textContent = data.duration;
    $('#fs-buyer-grid').innerHTML = data.purchases.map((p) => `<span data-won="${p.success}" title="${esc(p.user_id)}: ${esc(p.success ? 'bought' : p.message)}"></span>`).join('');
    log('fs-log', data.failed ? 'warn' : 'ok', 'Rush', `${buyers} buyers at once: ${data.succeeded} bought, ${data.failed} turned away, in ${esc(data.duration)}.`);
  },
};

/* ═══════════════ Wallet ═══════════════ */

const Wallet = {
  init() {
    $$('[data-topup]').forEach((b) => b.addEventListener('click', () => busy(b, () => this.topup(b.dataset.topup))));
    $('#w-send').addEventListener('click', (e) => busy(e.currentTarget, () => this.transfer()));
    $('#w-overdraft').addEventListener('click', (e) => busy(e.currentTarget, () => this.transfer(99999)));
    this.balances();
  },

  async balances() {
    try {
      for (const id of ['A', 'B']) {
        const { data } = await api('GET', `/api/wallet/balance/${id}`);
        $(`#wallet-${id}`).textContent = nf.format(data.balance);
      }
    } catch (e) { toast(e.message, 'error'); }
  },

  async topup(id) {
    const amount = parseInt($(`#topup-${id}`).value, 10);
    if (!(amount > 0)) throw new Error('Enter an amount above zero.');
    const { data } = await api('POST', '/api/wallet/topup', { wallet_id: id, amount });
    $(`#wallet-${id}`).textContent = nf.format(data.balance);
    log('wallet-log', 'ok', 'Added', `${fmtMoney(amount)} to wallet ${id}. Balance ${fmtMoney(data.balance)}.`);
  },

  async transfer(override) {
    const from = $('#w-from').value;
    const to = $('#w-to').value;
    const amount = override ?? parseInt($('#w-amount').value, 10);
    if (from === to) throw new Error('Choose two different wallets.');
    if (!(amount > 0)) throw new Error('Enter an amount above zero.');
    const { data } = await api('POST', '/api/wallet/transfer', { from, to, amount });
    if (data.success) {
      await this.balances();
      log('wallet-log', 'ok', 'Sent', `${fmtMoney(amount)} from ${esc(from)} to ${esc(to)} <code>${esc(data.txn_id)}</code>`);
    } else {
      log('wallet-log', 'bad', 'Refused', `${esc(data.message)}. Wallet ${esc(from)} has ${fmtMoney(data.from_balance)}.`);
    }
  },
};

/* ═══════════════ Leaderboard ═══════════════ */

const LB = {
  init() {
    $('#lb-form').addEventListener('submit', (e) => {
      e.preventDefault();
      busy(e.submitter || $('#lb-form button'), () => this.submit());
    });
    $('#lb-seed').addEventListener('click', (e) => busy(e.currentTarget, async () => {
      await api('POST', '/api/leaderboard/seed', { count: 20 });
      await this.refresh();
    }));
    $('#lb-reset').addEventListener('click', (e) => {
      if (!window.confirm('Clear the leaderboard for everyone viewing this page?')) return;
      busy(e.currentTarget, async () => {
        await api('DELETE', '/api/leaderboard/reset');
        $('#lb-rank').hidden = true;
        this.table([]);
      });
    });
    this.refresh();
    this.stream();
  },

  table(entries) {
    const body = $('#lb-body');
    if (!entries || !entries.length) {
      body.innerHTML = '<tr><td colspan="3" class="empty">No scores yet. Submit one or add sample players.</td></tr>';
      return;
    }
    body.innerHTML = entries.map((e) => `<tr class="${e.rank === 1 ? 'top1' : ''}">
      <td class="rank">${esc(e.rank)}</td><td>${esc(e.player)}</td><td class="r">${esc(nf.format(e.score))}</td></tr>`).join('');
  },

  async submit() {
    const player = $('#lb-player').value.trim();
    const score = parseInt($('#lb-score').value, 10);
    if (!player) { $('#lb-player').focus(); throw new Error('Enter a player name.'); }
    if (Number.isNaN(score)) { $('#lb-score').focus(); throw new Error('Enter a whole-number score.'); }
    const { data } = await api('POST', '/api/leaderboard/score', { player, score });
    this.table(data.top);
    $('#lb-rank').hidden = false;
    $('#lb-you').textContent = player;
    $('#lb-my-rank').textContent = data.rank;
    $('#lb-total').textContent = data.total_players;
    $('#lb-my-score').textContent = nf.format(data.score);
    const nb = data.neighbors || [];
    const above = nb.find((n) => n.rank === data.rank - 1);
    const below = nb.find((n) => n.rank === data.rank + 1);
    $('#lb-above').textContent = above ? `${above.player} (${nf.format(above.score)})` : 'nobody';
    $('#lb-below').textContent = below ? `${below.player} (${nf.format(below.score)})` : 'nobody';
  },

  async refresh() {
    try {
      const { data } = await api('GET', '/api/leaderboard/top?n=10');
      this.table(data.entries);
    } catch (e) { toast(e.message, 'error'); }
  },

  stream() {
    const el = $('#sse');
    const label = $('[data-role="label"]', el);
    const es = new EventSource('/api/leaderboard/stream');
    es.onopen = () => { el.dataset.state = 'on'; label.textContent = 'Live updates on'; };
    es.onerror = () => { el.dataset.state = 'off'; label.textContent = 'Reconnecting…'; };
    es.onmessage = (ev) => {
      try {
        const p = JSON.parse(ev.data);
        if (p.top) this.table(p.top);
      } catch { /* ignore malformed events */ }
    };
  },
};

/* ═══════════════ Start ═══════════════ */

showTab(location.hash.slice(1));
RL.init();
Lock.init();
FS.init();
Wallet.init();
LB.init();
Hero.run(true);
