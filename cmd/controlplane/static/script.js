// File: cmd/controlplane/static/script.js
//
// Front-end polling and rendering for the ACATS Control Plane.
//
// Three independent loops:
//   - pollState (1s) — top-strip state pill + 8848 saga ladder + agent panel
//   - pollFeed  (1s) — right-rail XTDB write feed (incremental, cursor)
//   - pollBitemp (1.5s) — 8847 hero's two settlement-row lenses

const transferID = window.TRANSFER_ID;
const mode = window.MODE; // "8847" | "8848" | "none"

let lastFeedCursor = null;

// ─── Top strip pulse ────────────────────────────────────────────────────

setInterval(() => {
    const p = document.getElementById('pulse');
    if (!p) return;
    p.classList.add('pulse-on');
    setTimeout(() => p.classList.remove('pulse-on'), 220);
}, 1000);

// ─── /state polling ────────────────────────────────────────────────────

async function pollState() {
    if (!transferID) return;
    try {
        const r = await fetch(`api/transfer/${encodeURIComponent(transferID)}/state`);
        if (!r.ok) return;
        const data = await r.json();

        const stateEl = document.getElementById('current-state');
        if (stateEl) stateEl.textContent = data.current_state || 'PENDING';

        if (mode === '8848') {
            renderLadder(data);
            renderAgentPanel(data.agent_decision);
        }
    } catch (e) { /* swallow */ }
}

function renderLadder(data) {
    const ladder = document.getElementById('ladder');
    if (!ladder) return;

    const items = [];
    for (const p of (data.policy_evaluations || [])) {
        items.push({
            time: p.time,
            name: p.evaluated_by,
            kind: p.policy_code,
            detail: outcomeLabel(p.outcome) + ' · ' + p.policy_code,
            outcome: p.outcome,
        });
    }
    for (const t of (data.transitions || [])) {
        items.push({
            time: t.time,
            name: t.caused_by,
            kind: 'STATE',
            detail: `${t.prior_state} → ${t.new_state}`,
            outcome: t.caused_by === 'workflow-compensation' ? 'COMPENSATION' : 'PASS',
        });
    }
    items.sort((a, b) => new Date(a.time) - new Date(b.time));

    if (items.length === 0) {
        ladder.innerHTML = '<li class="ladder-empty">awaiting workflow…</li>';
        return;
    }
    ladder.innerHTML = items.map(it => {
        const cls = it.outcome === 'PASS' ? 'ladder-pass'
            : it.outcome === 'REJECTED' ? 'ladder-rejected'
                : it.outcome === 'COMPENSATION' ? 'ladder-compensation'
                    : '';
        const icon = it.outcome === 'PASS' ? '✓'
            : it.outcome === 'REJECTED' ? '✗'
                : it.outcome === 'COMPENSATION' ? '↺'
                    : '·';
        return `<li class="ladder-item ${cls}">
      <span class="ladder-icon">${icon}</span>
      <span class="ladder-name">${escapeHTML(it.name)}</span>
      <span class="ladder-kind">${escapeHTML(it.kind)}</span>
      <span class="ladder-detail">${escapeHTML(it.detail)}</span>
      <span class="ladder-time">${formatTime(it.time)}</span>
    </li>`;
    }).join('');
}

function renderAgentPanel(decision) {
    const panel = document.getElementById('agent-panel');
    if (!panel) return;
    if (!decision) {
        panel.hidden = true;
        return;
    }

    const setText = (id, text) => {
        const el = document.getElementById(id);
        if (el) el.textContent = text;
    };

    setText('agent-action', decision.action || '');
    setText('agent-target', decision.escalation_target ? '→ ' + decision.escalation_target : '');
    setText('agent-rationale', decision.rationale || '');

    const conf = (decision.confidence != null) ? Math.round(decision.confidence * 100) : null;
    setText('agent-confidence', conf != null ? `confidence ${conf}%` : '');

    const evidenceEl = document.getElementById('agent-evidence');
    if (evidenceEl) {
        evidenceEl.innerHTML = (decision.evidence || []).map(
            e => `<li>${escapeHTML(e)}</li>`
        ).join('');
    }

    const foot = `model: ${decision.model_id || 'unknown'}` +
        ` · prompt: ${decision.prompt_version || 'n/a'}` +
        ` · ${decision.tokens_in || 0} → ${decision.tokens_out || 0} tokens` +
        ` · ${decision.latency_ms || 0}ms`;
    setText('agent-foot', foot);

    panel.hidden = false;
}

// ─── /feed polling ─────────────────────────────────────────────────────

async function pollFeed() {
    if (!transferID) return;
    try {
        const params = new URLSearchParams({ transfer: transferID });
        if (lastFeedCursor) params.set('since', lastFeedCursor);
        const r = await fetch(`api/feed?${params.toString()}`);
        if (!r.ok) return;
        const data = await r.json();

        const feed = document.getElementById('feed');
        if (!feed) return;

        if (data.items && data.items.length > 0) {
            const sorted = [...data.items].sort((a, b) => new Date(a.system_time) - new Date(b.system_time));
            for (const it of sorted) {
                feed.insertBefore(renderFeedItem(it), feed.firstChild);
            }
            while (feed.children.length > 100) {
                feed.removeChild(feed.lastChild);
            }
        }
        if (data.cursor) lastFeedCursor = data.cursor;
    } catch (e) { /* swallow */ }
}

function renderFeedItem(it) {
    const li = document.createElement('li');
    const outcomeCls = (it.outcome === 'REJECTED') ? ' feed-rejected' : '';
    li.className = `feed-item feed-${it.source}${outcomeCls}`;
    li.innerHTML = `
    <span class="feed-time">${formatTime(it.system_time)}</span>
    <span class="feed-source-tag">${sourceLabel(it.source)}</span>
    <span class="feed-label">${escapeHTML(it.label)}</span>
    <span class="feed-detail">${escapeHTML(it.detail || '')}</span>
  `;
    return li;
}

function sourceLabel(s) {
    if (s === 'policy_evaluation') return 'POLICY';
    if (s === 'state_transition') return 'STATE';
    if (s === 'agent_decision') return 'AGENT';
    return s.toUpperCase();
}

// ─── /bitemporal polling ───────────────────────────────────────────────

async function pollBitemp() {
    if (mode !== '8847') return;
    try {
        const r = await fetch(`api/transfer/${encodeURIComponent(transferID)}/bitemporal`);
        if (!r.ok) return;
        const data = await r.json();

        if (!data.settled_at) return;
        renderBitempTable('systemtime-tbl', data.system_time_view);
        renderBitempTable('validtime-tbl', data.valid_time_view);
        updateSQLTimestamp(data.settled_at);
    } catch (e) { /* swallow */ }
}

const BITEMP_FIELDS = [
    ['rule', 'rule'],
    ['position_count', 'positions'],
    ['settlement_method', 'method'],
    ['cost_basis_total', 'cost basis'],
    ['amendment_reason', 'amendment reason'],
];
const HIGHLIGHT_FIELDS = new Set(['cost_basis_total', 'amendment_reason']);

function renderBitempTable(id, view) {
    const tbl = document.getElementById(id);
    if (!tbl) return;
    if (!view || !view.details) {
        tbl.innerHTML = '<tbody><tr><td class="bitemp-empty">awaiting settlement…</td></tr></tbody>';
        return;
    }
    const tbody = document.createElement('tbody');
    let dividerInserted = false;
    for (const [key, label] of BITEMP_FIELDS) {
        if (!(key in view.details)) continue;
        const isAmended = HIGHLIGHT_FIELDS.has(key);

        if (isAmended && !dividerInserted) {
            const dr = document.createElement('tr');
            dr.className = 'amendment-divider';
            const dtd = document.createElement('td');
            dtd.colSpan = 2;
            dtd.innerHTML =
                '<span class="amendment-pill">AMENDED</span>' +
                '<span class="amendment-cap">backdated to settlement</span>';
            dr.appendChild(dtd);
            tbody.appendChild(dr);
            dividerInserted = true;
        }

        const tr = document.createElement('tr');
        if (isAmended) tr.classList.add('highlight');
        const th = document.createElement('th');
        th.textContent = label;
        const td = document.createElement('td');
        td.textContent = formatVal(view.details[key]);
        tr.appendChild(th);
        tr.appendChild(td);
        tbody.appendChild(tr);
    }
    tbl.replaceChildren(tbody);
}

function formatVal(v) {
    if (v == null) return '';
    if (typeof v === 'number') {
        if (Number.isInteger(v) && Math.abs(v) < 1000) return String(v);
        return v.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
    }
    return String(v);
}

function updateSQLTimestamp(iso) {
    const targets = document.querySelectorAll('.sql-ts');
    if (!targets.length) return;
    const d = new Date(iso);
    const pad = (n, w = 2) => String(n).padStart(w, '0');
    const ms = pad(d.getUTCMilliseconds(), 3) + '000';
    const ts = `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())} ${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}:${pad(d.getUTCSeconds())}.${ms}`;
    targets.forEach(el => { el.textContent = ts; });
}

// ─── helpers ───────────────────────────────────────────────────────────

function formatTime(iso) {
    const d = new Date(iso);
    const pad = (n, w = 2) => String(n).padStart(w, '0');
    return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}.${pad(d.getMilliseconds(), 3)}`;
}

function outcomeLabel(o) { return o || ''; }

function escapeHTML(s) {
    if (s == null) return '';
    return String(s).replace(/[&<>"']/g, c => ({
        '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
    }[c]));
}

// ─── boot ──────────────────────────────────────────────────────────────

if (transferID) {
    pollState();
    pollFeed();
    pollBitemp();
    setInterval(pollState, 1000);
    setInterval(pollFeed, 1000);
    setInterval(pollBitemp, 1500);
}