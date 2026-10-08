let currentRateLimitEndpoint = '/api/ping';

function copyApiUrl() {
  const url = window.location.origin + currentRateLimitEndpoint;
  navigator.clipboard.writeText(url).then(() => {
    const textSpan = document.getElementById('copy-text');
    const iconSpan = document.getElementById('copy-icon');
    if (textSpan) textSpan.textContent = 'Copied!';
    if (iconSpan) iconSpan.textContent = '✅';
    setTimeout(() => {
      if (textSpan) textSpan.textContent = 'Copy for Postman / cURL';
      if (iconSpan) iconSpan.textContent = '📋';
    }, 2000);
  }).catch(() => {
    prompt('Copy URL:', url);
  });
}

function updateBannerUrl() {
  const elem = document.getElementById('api-url-display');
  if (elem) {
    elem.textContent = window.location.origin + currentRateLimitEndpoint;
  }
}

// ═══════════════ NAVIGATION ═══════════════
function switchTab(name) {
  document.querySelectorAll('.tab-panel').forEach(p => p.classList.add('hidden'));
  document.querySelectorAll('.tab-btn').forEach(b => b.classList.remove('active-tab'));
  const target = document.getElementById('panel-' + name);
  if (target) target.classList.remove('hidden');
  const btn = document.getElementById('tab-btn-' + name);
  if (btn) btn.classList.add('active-tab');
}

// ═══════════════ HELPERS ═══════════════
let logEntryCount = 0;
function logLine(containerId, html) {
  const container = document.getElementById(containerId);
  if (!container) return;
  const d = document.createElement('div');
  d.className = 'py-0.5 border-b border-gray-900/50 flex items-start gap-2';
  d.innerHTML = `<span class="text-gray-600 shrink-0 select-none">[${new Date().toLocaleTimeString()}]</span> <div class="flex-1">${html}</div>`;
  container.prepend(d);
  logEntryCount++;
  const countBadge = document.getElementById('log-count');
  if (countBadge) countBadge.textContent = `${logEntryCount} logs`;
}

// ═══════════════ RATE LIMITER ═══════════════
const RL = {
  currentSubTab: 'sliding',
  tbState: { tokens: 10, capacity: 10, rate: 2.0, lastUs: Date.now() * 1000 },
  tbInterval: null,

  init() {
    this.startLocalRefillAnimation();
    this.fetchSlidingStatus();
    this.fetchTokenBucketStatus();
  },

  switchSubTab(tab) {
    this.currentSubTab = tab;
    // Update subtab buttons
    ['sliding', 'bucket', 'benchmark', 'compare'].forEach(t => {
      const btn = document.getElementById('btn-sub-' + t);
      const panel = document.getElementById('subpanel-' + t);
      if (btn) {
        if (t === tab) {
          btn.className = 'subtab-btn subtab-active';
        } else {
          btn.className = 'subtab-btn';
        }
      }
      if (panel) {
        if (t === tab) panel.classList.remove('hidden');
        else panel.classList.add('hidden');
      }
    });

    // Update banner URL
    if (tab === 'sliding') {
      currentRateLimitEndpoint = '/api/ping';
      this.switchScriptTab('sliding');
      this.fetchSlidingStatus();
    } else if (tab === 'bucket') {
      currentRateLimitEndpoint = '/api/ratelimit/token-bucket/ping';
      this.switchScriptTab('bucket');
      this.fetchTokenBucketStatus();
    } else if (tab === 'benchmark') {
      currentRateLimitEndpoint = '/api/ratelimit/benchmark';
      this.switchScriptTab('bucket');
    }
    updateBannerUrl();
  },

  switchScriptTab(type) {
    const btnSliding = document.getElementById('btn-script-sliding');
    const btnBucket = document.getElementById('btn-script-bucket');
    const viewSliding = document.getElementById('code-view-sliding');
    const viewBucket = document.getElementById('code-view-bucket');

    if (type === 'sliding') {
      if (btnSliding) btnSliding.className = 'px-2 py-0.5 rounded text-[11px] bg-gray-800 text-white font-semibold';
      if (btnBucket) btnBucket.className = 'px-2 py-0.5 rounded text-[11px] text-gray-400 hover:text-white';
      if (viewSliding) viewSliding.classList.remove('hidden');
      if (viewBucket) viewBucket.classList.add('hidden');
    } else {
      if (btnBucket) btnBucket.className = 'px-2 py-0.5 rounded text-[11px] bg-gray-800 text-white font-semibold';
      if (btnSliding) btnSliding.className = 'px-2 py-0.5 rounded text-[11px] text-gray-400 hover:text-white';
      if (viewBucket) viewBucket.classList.remove('hidden');
      if (viewSliding) viewSliding.classList.add('hidden');
    }
  },

  updateTelemetry(method, url, status, latencyMs, headers) {
    const statusBadge = document.getElementById('http-status-badge');
    if (statusBadge) {
      if (status === 200) {
        statusBadge.textContent = '200 OK';
        statusBadge.className = 'px-2 py-0.5 rounded text-[11px] font-bold bg-emerald-950 text-emerald-400 border border-emerald-800';
      } else if (status === 429) {
        statusBadge.textContent = '429 TOO MANY REQUESTS';
        statusBadge.className = 'px-2 py-0.5 rounded text-[11px] font-bold bg-red-950 text-red-400 border border-red-800';
      } else {
        statusBadge.textContent = `${status} ERROR`;
        statusBadge.className = 'px-2 py-0.5 rounded text-[11px] font-bold bg-gray-800 text-yellow-400';
      }
    }

    const latElem = document.getElementById('http-latency');
    if (latElem) latElem.textContent = `${latencyMs} ms`;

    const epElem = document.getElementById('http-endpoint');
    if (epElem) epElem.textContent = `${method} ${url}`;

    if (headers) {
      const limit = headers.get('X-RateLimit-Limit');
      const rem = headers.get('X-RateLimit-Remaining');
      const reset = headers.get('X-RateLimit-Reset');
      const algo = headers.get('X-RateLimit-Algorithm');

      if (limit) document.getElementById('hdr-limit').textContent = limit;
      if (rem) document.getElementById('hdr-remaining').textContent = rem;
      if (reset) document.getElementById('hdr-reset').textContent = reset;
      if (algo) document.getElementById('hdr-algo').textContent = algo;
    }
  },

  // ── SLIDING WINDOW LOG METHODS ──
  updateSlidingUI(data) {
    const limit = data.limit || 10;
    const remaining = data.remaining !== undefined ? data.remaining : 10;
    const used = data.used !== undefined ? data.used : (limit - remaining);
    const pct = Math.min(100, Math.max(0, (used / limit) * 100));

    const usedElem = document.getElementById('rl-used');
    if (usedElem) usedElem.textContent = used;

    const bar = document.getElementById('rl-bar');
    if (bar) {
      bar.style.width = pct + '%';
      bar.className = 'h-3 rounded-full transition-all duration-300 ' +
        (pct >= 100 ? 'bg-red-500' : pct >= 70 ? 'bg-amber-500' : 'bg-emerald-500');
    }

    const badge = document.getElementById('rl-status-badge');
    if (badge) {
      if (remaining === 0) {
        badge.textContent = '⛔ 429 BLOCKED';
        badge.className = 'px-2.5 py-0.5 rounded-full text-xs font-semibold bg-red-950 text-red-400 border border-red-800';
      } else {
        badge.textContent = `${remaining} remaining`;
        badge.className = 'px-2.5 py-0.5 rounded-full text-xs font-semibold bg-emerald-950 text-emerald-400 border border-emerald-800';
      }
    }

    const resetElem = document.getElementById('rl-reset');
    if (resetElem) resetElem.textContent = data.reset_in_seconds || 60;

    // Under-the-hood Redis inspector
    if (data.key) {
      const keyElem = document.getElementById('sw-redis-key');
      if (keyElem) {
        keyElem.textContent = data.key;
        keyElem.title = data.key;
      }
    }
    const cardElem = document.getElementById('sw-redis-card');
    if (cardElem) cardElem.textContent = `${used} / ${limit}`;

    const ttlElem = document.getElementById('sw-redis-ttl');
    if (ttlElem && data.ttl_ms !== undefined) {
      ttlElem.textContent = `Key TTL: ${(data.ttl_ms / 1000).toFixed(1)}s`;
    }

    // Render stored items timeline
    const itemsContainer = document.getElementById('sw-items-list');
    if (itemsContainer) {
      if (data.items && data.items.length > 0) {
        itemsContainer.innerHTML = data.items.map(it => `
          <div class="timeline-pill">
            <span class="flex items-center gap-1.5 truncate">
              <span class="w-1.5 h-1.5 rounded-full bg-blue-400"></span>
              <span class="text-gray-300">req_${it.member.slice(0, 6)}</span>
            </span>
            <span class="text-blue-300 font-semibold">${it.age_sec.toFixed(1)}s ago</span>
            <span class="text-gray-500 text-[10px]">score: ${Math.round(it.score)}</span>
          </div>
        `).join('');
      } else {
        itemsContainer.innerHTML = `<div class="text-xs text-gray-600 italic py-2 text-center">No active requests logged in the current window. Click "Send Request" to record calls.</div>`;
      }
    }
  },

  async fetchSlidingStatus() {
    try {
      const res = await fetch('/api/ratelimit/status');
      const data = await res.json();
      this.updateSlidingUI(data);
    } catch (e) {
      console.error('Failed to fetch sliding status', e);
    }
  },

  async fireSlidingRequest(reqNum) {
    const start = performance.now();
    try {
      const res = await fetch('/api/ping');
      const latency = Math.round(performance.now() - start);
      const data = await res.json();
      this.updateTelemetry('GET', '/api/ping', res.status, latency, res.headers);

      if (res.status === 429) {
        logLine('rl-log', `<span class="text-red-400 font-bold">429 TOO MANY REQUESTS</span> <span class="text-xs text-gray-500 font-mono">[ZSET]</span> — Call #${reqNum}: ${data.message} <span class="text-gray-500 text-[11px]">(${latency}ms)</span>`);
      } else {
        logLine('rl-log', `<span class="text-emerald-400 font-bold">200 OK</span> <span class="text-xs text-gray-500 font-mono">[ZSET]</span> — Call #${reqNum}: Allowed (${data.remaining} remaining, resets in ${data.reset_in_seconds}s) <span class="text-gray-500 text-[11px]">(${latency}ms)</span>`);
      }
      return data;
    } catch (e) {
      logLine('rl-log', `<span class="text-red-500">Call #${reqNum} Error: ${e.message}</span>`);
    }
  },

  async sendOne() {
    const btn = document.getElementById('btn-sw-send');
    if (btn) btn.disabled = true;
    try {
      await this.fireSlidingRequest(1);
      await this.fetchSlidingStatus();
    } finally {
      if (btn) btn.disabled = false;
    }
  },

  async spam() {
    logLine('rl-log', `<span class="text-yellow-400 font-semibold">⚡ PARALLEL SPAM INITIATED</span> — Firing 12 concurrent requests to exceed sliding window limit (10)...`);
    const tasks = Array.from({ length: 12 }, (_, i) => this.fireSlidingRequest(i + 1));
    await Promise.all(tasks);
    await this.fetchSlidingStatus();
  },

  async reset() {
    try {
      const res = await fetch('/api/ratelimit/reset', { method: 'DELETE' });
      const data = await res.json();
      await this.fetchSlidingStatus();
      logLine('rl-log', `<span class="text-blue-400 font-bold">RESET</span> <span class="text-xs text-gray-500 font-mono">[ZSET]</span> — Sorted-set key cleared. 10 requests available.`);
    } catch (e) {
      logLine('rl-log', `<span class="text-red-500">Reset error: ${e.message}</span>`);
    }
  },

  // ── TOKEN BUCKET METHODS ──
  startLocalRefillAnimation() {
    if (this.tbInterval) clearInterval(this.tbInterval);
    this.tbInterval = setInterval(() => {
      if (this.tbState.tokens < this.tbState.capacity) {
        const nowUs = Date.now() * 1000;
        const elapsedSec = (nowUs - this.tbState.lastUs) / 1000000.0;
        this.tbState.tokens = Math.min(this.tbState.capacity, this.tbState.tokens + elapsedSec * this.tbState.rate);
        this.tbState.lastUs = nowUs;
        this.renderBucketState();
      }
    }, 250);
  },

  renderBucketState() {
    const tokens = this.tbState.tokens;
    const capacity = this.tbState.capacity || 10;

    const valElem = document.getElementById('tb-tokens-val');
    if (valElem) valElem.textContent = tokens.toFixed(1);

    const bar = document.getElementById('tb-bar');
    if (bar) {
      const pct = Math.min(100, Math.max(0, (tokens / capacity) * 100));
      bar.style.width = pct + '%';
      bar.className = 'h-3 rounded-full transition-all duration-300 ' +
        (pct > 50 ? 'bg-amber-500' : pct > 20 ? 'bg-orange-500' : 'bg-red-500');
    }

    // Render coin visualizer (10 coins)
    for (let i = 1; i <= 10; i++) {
      const coin = document.getElementById(`coin-${i}`);
      if (coin) {
        if (i <= Math.floor(tokens)) {
          coin.className = 'token-coin token-coin-active';
        } else {
          coin.className = 'token-coin token-coin-empty';
        }
      }
    }

    const badge = document.getElementById('tb-status-badge');
    if (badge) {
      if (tokens < 1.0) {
        badge.textContent = 'EMPTY (Refilling)';
        badge.className = 'px-2.5 py-0.5 rounded-full text-xs font-semibold bg-red-950 text-red-400 border border-red-800';
      } else {
        badge.textContent = `${Math.floor(tokens)} AVAILABLE`;
        badge.className = 'px-2.5 py-0.5 rounded-full text-xs font-semibold bg-emerald-950 text-emerald-400 border border-emerald-800';
      }
    }

    const tokensStateElem = document.getElementById('tb-redis-tokens');
    if (tokensStateElem) tokensStateElem.textContent = `${tokens.toFixed(2)} / ${capacity}`;
  },

  async fetchTokenBucketStatus() {
    try {
      const res = await fetch('/api/ratelimit/token-bucket/status');
      const data = await res.json();
      this.tbState.tokens = data.tokens;
      this.tbState.capacity = data.capacity || 10;
      this.tbState.rate = data.rate_per_second || 2.0;
      this.tbState.lastUs = data.last_us || (Date.now() * 1000);
      this.renderBucketState();

      if (data.key) {
        const keyElem = document.getElementById('tb-redis-key');
        if (keyElem) {
          keyElem.textContent = data.key;
          keyElem.title = data.key;
        }
      }
      const ttlElem = document.getElementById('tb-redis-ttl');
      if (ttlElem && data.ttl_ms !== undefined) {
        ttlElem.textContent = `Key TTL: ${(data.ttl_ms / 1000).toFixed(1)}s`;
      }
      const lastUsElem = document.getElementById('tb-last-us');
      if (lastUsElem) lastUsElem.textContent = data.last_us;

      const elapsedElem = document.getElementById('tb-elapsed');
      if (elapsedElem) elapsedElem.textContent = `${data.elapsed_ms || 0} ms`;
    } catch (e) {
      console.error('Failed to fetch token bucket status', e);
    }
  },

  async fireTokenBucketRequest(reqNum) {
    const start = performance.now();
    try {
      const res = await fetch('/api/ratelimit/token-bucket/ping');
      const latency = Math.round(performance.now() - start);
      const data = await res.json();
      this.updateTelemetry('GET', '/api/ratelimit/token-bucket/ping', res.status, latency, res.headers);

      this.tbState.tokens = data.remaining;
      this.tbState.lastUs = data.last_us;
      this.renderBucketState();

      if (res.status === 429) {
        logLine('rl-log', `<span class="text-red-400 font-bold">429 BUCKET EMPTY</span> <span class="text-xs text-amber-500 font-mono">[HASH]</span> — Call #${reqNum}: ${data.message} <span class="text-gray-500 text-[11px]">(${latency}ms)</span>`);
      } else {
        logLine('rl-log', `<span class="text-emerald-400 font-bold">200 OK</span> <span class="text-xs text-amber-500 font-mono">[HASH]</span> — Call #${reqNum}: 1 Token Consumed (${data.remaining.toFixed(1)} left) <span class="text-gray-500 text-[11px]">(${latency}ms)</span>`);
      }
      return data;
    } catch (e) {
      logLine('rl-log', `<span class="text-red-500">Call #${reqNum} Error: ${e.message}</span>`);
    }
  },

  async sendTokenBucketOne() {
    const btn = document.getElementById('btn-tb-send');
    if (btn) btn.disabled = true;
    try {
      await this.fireTokenBucketRequest(1);
    } finally {
      if (btn) btn.disabled = false;
    }
  },

  async burstTokenBucket(count = 5) {
    logLine('rl-log', `<span class="text-amber-400 font-semibold">💥 BURST INITIATED</span> — Firing ${count} parallel requests simultaneously...`);
    const tasks = Array.from({ length: count }, (_, i) => this.fireTokenBucketRequest(i + 1));
    await Promise.all(tasks);
    await this.fetchTokenBucketStatus();
  },

  async spamTokenBucket(count = 15) {
    logLine('rl-log', `<span class="text-orange-400 font-semibold">🌊 SPAM INITIATED</span> — Firing ${count} parallel requests simultaneously to exceed 10-token capacity...`);
    const tasks = Array.from({ length: count }, (_, i) => this.fireTokenBucketRequest(i + 1));
    await Promise.all(tasks);
    await this.fetchTokenBucketStatus();
  },

  async resetTokenBucket() {
    try {
      const res = await fetch('/api/ratelimit/token-bucket/reset', { method: 'DELETE' });
      const data = await res.json();
      this.tbState.tokens = 10;
      this.renderBucketState();
      await this.fetchTokenBucketStatus();
      logLine('rl-log', `<span class="text-blue-400 font-bold">RESET</span> <span class="text-xs text-amber-500 font-mono">[HASH]</span> — Token bucket replenished to 10 tokens.`);
    } catch (e) {
      logLine('rl-log', `<span class="text-red-500">Reset error: ${e.message}</span>`);
    }
  },

  async runBenchmark() {
    const total = parseInt(document.getElementById('bm-total').value) || 100000;
    const workers = parseInt(document.getElementById('bm-workers').value) || 150;
    const rateLimit = parseInt(document.getElementById('bm-rate').value) || 50000;
    const btn = document.getElementById('bm-btn');
    const stats = document.getElementById('bm-stats');

    btn.disabled = true;
    btn.innerHTML = `<span class="animate-spin inline-block mr-2">⚙️</span> Running Benchmark...`;
    logLine('rl-log', `<span class="text-yellow-400 font-bold">🚀 BENCHMARK STARTED</span> — Firing ${total.toLocaleString()} operations with ${workers} concurrent goroutines...`);

    const start = performance.now();
    try {
      const res = await fetch('/api/ratelimit/benchmark', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ total_requests: total, workers: workers, rate_limit: rateLimit })
      });
      const latency = Math.round(performance.now() - start);
      const data = await res.json();
      this.updateTelemetry('POST', '/api/ratelimit/benchmark', res.status, latency, res.headers);

      stats.classList.remove('hidden');
      document.getElementById('bm-rps').textContent = (data.rps || 0).toLocaleString() + ' ops/s';
      document.getElementById('bm-allowed').textContent = (data.allowed || 0).toLocaleString();
      document.getElementById('bm-denied').textContent = (data.denied || 0).toLocaleString();
      document.getElementById('bm-duration').textContent = data.duration_ms + ' ms';

      logLine('rl-log', `<span class="text-emerald-400 font-bold">✅ BENCHMARK COMPLETE</span> — <strong>${(data.rps || 0).toLocaleString()} RPS</strong> (${data.allowed.toLocaleString()} allowed, ${data.denied.toLocaleString()} limited in ${data.duration_ms}ms)`);
    } catch (e) {
      logLine('rl-log', `<span class="text-red-500">Benchmark error: ${e.message}</span>`);
    } finally {
      btn.disabled = false;
      btn.innerHTML = `<span>🚀 Run 100,000 RPS Stress Benchmark</span>`;
    }
  },

  clearLog() {
    document.getElementById('rl-log').innerHTML = '';
    logEntryCount = 0;
    const countBadge = document.getElementById('log-count');
    if (countBadge) countBadge.textContent = '0 logs';
  }
};

// ═══════════════ DISTRIBUTED LOCK ═══════════════
const Lock = {
  tokens: { A: null, B: null },

  async acquire(worker) {
    const resource = document.getElementById('lock-resource').value;
    const ttl = parseInt(document.getElementById('lock-ttl').value);
    try {
      const res = await fetch('/api/lock/acquire', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ resource, worker: 'Worker ' + worker, ttl_ms: ttl })
      });
      const data = await res.json();
      if (data.acquired) {
        this.tokens[worker] = data.token;
        this.setWorkerUI(worker, true, data.token);
        logLine('lock-log', `<span class="text-emerald-400 font-bold">ACQUIRED</span> — Worker ${worker} locked <code>${resource}</code> (TTL: ${ttl}ms)`);
        setTimeout(() => {
          if (this.tokens[worker] === data.token) {
            this.setWorkerUI(worker, false, null);
            logLine('lock-log', `<span class="text-gray-500">EXPIRED</span> — Worker ${worker} lock on <code>${resource}</code> expired naturally`);
          }
        }, ttl);
      } else {
        logLine('lock-log', `<span class="text-amber-400 font-bold">REJECTED</span> — Worker ${worker} failed: ${data.message}`);
      }
    } catch (e) {
      logLine('lock-log', `<span class="text-red-500">Error: ${e.message}</span>`);
    }
  },

  async release(worker) {
    const resource = document.getElementById('lock-resource').value;
    const token = this.tokens[worker];
    try {
      const res = await fetch('/api/lock/release', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ resource, worker: 'Worker ' + worker, token })
      });
      const data = await res.json();
      if (data.released) {
        this.tokens[worker] = null;
        this.setWorkerUI(worker, false, null);
        logLine('lock-log', `<span class="text-blue-400 font-bold">RELEASED</span> — Worker ${worker} safely released <code>${resource}</code>`);
      } else {
        logLine('lock-log', `<span class="text-red-400 font-bold">RELEASE FAILED</span> — ${data.message}`);
      }
    } catch (e) {
      logLine('lock-log', `<span class="text-red-500">Error: ${e.message}</span>`);
    }
  },

  async race() {
    logLine('lock-log', `<span class="text-yellow-400 font-bold">⚡ RACE TRIGGERED</span> — firing Worker A & B simultaneously...`);
    await Promise.all([this.acquire('A'), this.acquire('B')]);
  },

  setWorkerUI(w, held, token) {
    const lcw = w.toLowerCase();
    const status = document.getElementById(`w${lcw}-status`);
    const tokSpan = document.getElementById(`w${lcw}-token`);
    const acqBtn = document.getElementById(`w${lcw}-acquire`);
    const relBtn = document.getElementById(`w${lcw}-release`);
    if (held) {
      status.textContent = '🔒 locked';
      status.className = 'status-badge status-held';
      tokSpan.textContent = token ? token.substring(0, 12) + '...' : '—';
      acqBtn.disabled = true;
      relBtn.disabled = false;
      acqBtn.classList.add('opacity-50', 'cursor-not-allowed');
      relBtn.classList.remove('opacity-50', 'cursor-not-allowed');
    } else {
      status.textContent = '🔓 free';
      status.className = 'status-badge status-free';
      tokSpan.textContent = '—';
      acqBtn.disabled = false;
      relBtn.disabled = true;
      acqBtn.classList.remove('opacity-50', 'cursor-not-allowed');
      relBtn.classList.add('opacity-50', 'cursor-not-allowed');
    }
  }
};

// ═══════════════ LEADERBOARD ═══════════════
const LB = {
  renderTable(entries) {
    const tbody = document.getElementById('lb-table-body');
    if (!entries || entries.length === 0) {
      tbody.innerHTML = `<tr><td colspan="3" class="px-4 py-8 text-center text-gray-600 text-xs">No data</td></tr>`;
      return;
    }
    tbody.innerHTML = entries.map(e => `
      <tr class="border-b border-gray-800/50 hover:bg-gray-800/30 transition-colors">
        <td class="px-4 py-2.5 font-bold ${e.rank === 1 ? 'text-amber-400' : e.rank === 2 ? 'text-gray-300' : e.rank === 3 ? 'text-amber-600' : 'text-gray-500'}">#${e.rank}</td>
        <td class="px-4 py-2.5 font-medium text-gray-200">${e.player}</td>
        <td class="px-4 py-2.5 text-right font-mono text-emerald-400 font-semibold">${e.score.toLocaleString()}</td>
      </tr>
    `).join('');
  },

  async updateScore() {
    const player = document.getElementById('lb-player').value.trim();
    const score = parseInt(document.getElementById('lb-score').value);
    if (!player || isNaN(score)) return alert('Enter player and score');
    try {
      const res = await fetch('/api/leaderboard/score', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ player, score })
      });
      const data = await res.json();
      this.renderTable(data.top);
      document.getElementById('lb-rank-card').classList.remove('hidden');
      document.getElementById('lb-my-rank').textContent = data.rank;
      document.getElementById('lb-total').textContent = data.total_players;
      document.getElementById('lb-my-score').textContent = data.score.toLocaleString();
      document.getElementById('lb-you-name').textContent = player;
      const above = data.neighbors ? data.neighbors.find(n => n.rank === data.rank - 1) : null;
      const below = data.neighbors ? data.neighbors.find(n => n.rank === data.rank + 1) : null;
      document.getElementById('lb-above').textContent = above ? `${above.player} (${above.score})` : '—';
      document.getElementById('lb-below').textContent = below ? `${below.player} (${below.score})` : '—';
    } catch (e) {
      alert('Error: ' + e.message);
    }
  },

  async seed() {
    await fetch('/api/leaderboard/seed', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ count: 20 }) });
    this.refresh();
  },

  async runBenchmark() {
    const total = parseInt(document.getElementById('bm-total').value) || 100000;
    const workers = parseInt(document.getElementById('bm-workers').value) || 150;
    const rateLimit = parseInt(document.getElementById('bm-rate').value) || 50000;
    const btn = document.getElementById('bm-btn');
    const stats = document.getElementById('bm-stats');

    btn.disabled = true;
    btn.innerHTML = `<span class="animate-spin inline-block mr-2">⚙️</span> Running 100K Benchmark...`;
    logLine('rl-log', `<span class="text-yellow-400 font-bold">🚀 BENCHMARK STARTED</span> — Firing ${total.toLocaleString()} operations with ${workers} concurrent goroutines...`);

    try {
      const res = await fetch('/api/ratelimit/benchmark', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ total_requests: total, workers: workers, rate_limit: rateLimit })
      });
      const data = await res.json();

      stats.classList.remove('hidden');
      document.getElementById('bm-rps').textContent = (data.rps || 0).toLocaleString() + ' ops/s';
      document.getElementById('bm-allowed').textContent = (data.allowed || 0).toLocaleString();
      document.getElementById('bm-denied').textContent = (data.denied || 0).toLocaleString();
      document.getElementById('bm-duration').textContent = data.duration_ms + ' ms';

      logLine('rl-log', `<span class="text-emerald-400 font-bold">✅ BENCHMARK COMPLETE</span> — <strong>${(data.rps || 0).toLocaleString()} RPS</strong> (${data.allowed.toLocaleString()} allowed, ${data.denied.toLocaleString()} limited in ${data.duration_ms}ms)`);
    } catch (e) {
      logLine('rl-log', `<span class="text-red-500">Benchmark error: ${e.message}</span>`);
    } finally {
      btn.disabled = false;
      btn.innerHTML = `<span>🚀 Run 100,000 RPS Stress Benchmark</span>`;
    }
  },

  async reset() {
    await fetch('/api/leaderboard/reset', { method: 'DELETE' });
    document.getElementById('lb-rank-card').classList.add('hidden');
    this.renderTable([]);
  },

  async refresh() {
    const res = await fetch('/api/leaderboard/top?n=10');
    const data = await res.json();
    this.renderTable(data.entries);
  },

  initSSE() {
    const es = new EventSource('/api/leaderboard/stream');
    const dot = document.getElementById('sse-dot');
    const label = document.getElementById('sse-label');
    es.onopen = () => {
      dot.className = 'w-2 h-2 rounded-full bg-emerald-500 animate-pulse';
      label.textContent = 'SSE connected (live)';
      label.className = 'text-xs text-emerald-400';
    };
    es.onerror = () => {
      dot.className = 'w-2 h-2 rounded-full bg-red-500';
      label.textContent = 'SSE reconnecting...';
      label.className = 'text-xs text-red-400';
    };
    es.onmessage = (event) => {
      try {
        const payload = JSON.parse(event.data);
        if (payload.top) LB.renderTable(payload.top);
      } catch (_) {}
    };
  }
};

// ═══════════════ FLASH SALE ═══════════════
const FS = {
  maxStock: 10,
  updateStockUI(stock) {
    const num = document.getElementById('fs-stock-num');
    num.textContent = stock >= 0 ? stock : 0;
    num.className = 'text-6xl font-bold tabular-nums transition-all duration-300 ' +
      (stock === 0 ? 'text-red-500' : stock <= 3 ? 'text-amber-400' : 'text-emerald-400');
    const bar = document.getElementById('fs-bar');
    const pct = this.maxStock > 0 ? Math.min(100, (stock / this.maxStock) * 100) : 0;
    bar.style.width = pct + '%';
    bar.className = 'h-4 rounded-full transition-all duration-500 ' +
      (pct === 0 ? 'bg-red-500' : pct < 30 ? 'bg-amber-500' : 'bg-emerald-500');
  },

  async init() {
    const stock = parseInt(document.getElementById('fs-stock-input').value) || 10;
    this.maxStock = stock;
    const res = await fetch('/api/flash-sale/init', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ stock })
    });
    const data = await res.json();
    this.updateStockUI(data.stock);
    document.getElementById('fs-log').innerHTML = '';
    document.getElementById('fs-stats').classList.add('hidden');
    logLine('fs-log', `<span class="text-blue-400 font-bold">INIT</span> — Sale ready with <strong>${stock}</strong> units`);
  },

  async fetchStock() {
    const res = await fetch('/api/flash-sale/stock');
    const data = await res.json();
    this.updateStockUI(data.stock);
  },

  async buyOne() {
    const uid = 'buyer_' + Math.floor(Math.random() * 900 + 100);
    const res = await fetch('/api/flash-sale/buy', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ user_id: uid, qty: 1 })
    });
    const data = await res.json();
    if (data.success) {
      this.updateStockUI(data.remaining);
      logLine('fs-log', `<span class="text-emerald-400 font-bold">SUCCESS</span> — <strong>${uid}</strong> bought 1 (${data.remaining} left)`);
    } else {
      logLine('fs-log', `<span class="text-red-400 font-bold">FAILED</span> — <strong>${uid}</strong>: ${data.message}`);
    }
  },

  async stress() {
    const buyers = parseInt(document.getElementById('fs-buyers').value) || 50;
    logLine('fs-log', `<span class="text-yellow-400 font-bold">⚡ STRESS TEST</span> — firing ${buyers} concurrent goroutines...`);
    const res = await fetch('/api/flash-sale/stress', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ buyers })
    });
    const data = await res.json();
    this.fetchStock();

    document.getElementById('fs-stats').classList.remove('hidden');
    document.getElementById('fs-succeeded').textContent = data.succeeded;
    document.getElementById('fs-failed').textContent = data.failed;
    document.getElementById('fs-duration').textContent = data.duration;

    data.purchases.forEach(p => {
      if (p.success) {
        logLine('fs-log', `<span class="text-emerald-400 font-semibold">✅ ${p.user_id}</span> bought 1 unit (${p.remaining} remaining)`);
      } else {
        logLine('fs-log', `<span class="text-gray-500">❌ ${p.user_id}</span> — ${p.message}`);
      }
    });
    logLine('fs-log', `<span class="text-white font-bold">SUMMARY</span>: ${data.succeeded} bought, ${data.failed} rejected in ${data.duration}`);
  }
};

// ═══════════════ WALLET ═══════════════
const Wallet = {
  async fetchBalances() {
    for (const id of ['A', 'B']) {
      const res = await fetch('/api/wallet/balance/' + id);
      const data = await res.json();
      document.getElementById(`wallet-${id.toLowerCase()}-bal`).textContent = data.balance.toLocaleString();
    }
  },

  async topup(id) {
    const amt = parseInt(document.getElementById(`w${id.toLowerCase()}-topup`).value) || 500;
    const res = await fetch('/api/wallet/topup', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ wallet_id: id, amount: amt })
    });
    const data = await res.json();
    document.getElementById(`wallet-${id.toLowerCase()}-bal`).textContent = data.balance.toLocaleString();
    logLine('wallet-log', `<span class="text-emerald-400 font-bold">TOP UP</span> — Wallet ${id} credited ₹${amt} (New Balance: ₹${data.balance})`);
  },

  async transfer() {
    const from = document.getElementById('w-from').value;
    const to = document.getElementById('w-to').value;
    const amt = parseInt(document.getElementById('w-amount').value) || 0;
    if (from === to) return alert('Source and destination wallets must differ');
    try {
      const res = await fetch('/api/wallet/transfer', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ from, to, amount: amt })
      });
      const data = await res.json();
      if (data.success) {
        this.fetchBalances();
        logLine('wallet-log', `<span class="text-emerald-400 font-bold">TRANSFER SUCCESS</span> — ₹${amt} from ${from} → ${to} [${data.txn_id}]`);
      } else {
        logLine('wallet-log', `<span class="text-red-400 font-bold">TRANSFER REJECTED</span> — ${data.message} (Wallet ${from} balance: ₹${data.from_balance})`);
      }
    } catch (e) {
      logLine('wallet-log', `<span class="text-red-500">Error: ${e.message}</span>`);
    }
  },

  async overdraft() {
    document.getElementById('w-amount').value = '99999';
    await this.transfer();
  }
};

// ═══════════════ INITIALIZATION ═══════════════
window.addEventListener('DOMContentLoaded', () => {
  updateBannerUrl();
  RL.init();
  LB.refresh();
  LB.initSSE();
  FS.fetchStock();
  Wallet.fetchBalances();
});
