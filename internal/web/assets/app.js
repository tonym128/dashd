// app.js — page features layered on dashboard.js.
//
// dashboard.js and the modules it sets up own the tables and charts; this file owns the controls around
// them: saved views, auto-refresh, the shortcuts dialog, the period comparison,
// the tags table, export links and the admin actions. It is an ES module that
// imports what it uses from data.js, links.js and util.js, and adds no inline
// handlers: the CSP forbids them.
import { escapeHtml, formatMoney, dashdRefreshers } from './util.js';
import { dashboardData } from './data.js';
import { currentFilterParams } from './links.js';

(function () {
    'use strict';
    if (typeof document === 'undefined') return;

    const data = window.dashboardData || {};
    const toast = msg => {
        if (typeof window.showDashdToast === 'function') window.showDashdToast(msg);
    };
    const store = {
        get(key, fallback) {
            try {
                const v = localStorage.getItem(key);
                return v === null ? fallback : v;
            } catch (_) { return fallback; }
        },
        set(key, value) {
            try { localStorage.setItem(key, value); } catch (_) {}
        },
    };
    const money = (v, digits) => formatMoney(v, digits);
    const filterQuery = () => currentFilterParams();

    // A state-changing request. The custom header is what a cross-site form
    // cannot send, and the server requires it for cookie-authenticated POSTs.
    async function dashdPost(url, body) {
        const resp = await fetch(url, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-Dashd-Request': '1' },
            body: JSON.stringify(body || {}),
        });
        const text = await resp.text();
        let payload = null;
        try { payload = JSON.parse(text); } catch (_) {}
        if (!resp.ok) {
            // The server's own reason, when it gave a short plain one.
            const said = (text || '').trim();
            const reason = said && said.length < 300 && !said.startsWith('<') ? said
                : resp.status === 403 ? 'admin access required' : 'status ' + resp.status;
            throw new Error(reason);
        }
        return payload || {};
    }
    window.dashdPost = dashdPost;

    // ------------------------------------------------------------ usage icon
    // Mirrors tray/icon.go and internal/web/icon.go: the gauge fills to the
    // tightest active plan-limit window and takes its level colour (green,
    // amber from 80%, red from 100%, grey when limits cannot be read).
    const ICON_COLORS = {
        unknown: '#8A8F99',
        ok: '#2FBF71',
        warn: '#F5A524',
        over: '#F0524A',
    };
    const ICON_BRAND_FILL = 0.85;
    const ICON_SPENT_MS = 24 * 3600 * 1000;
    const brandIcon = document.getElementById('brand-icon');
    const brandLink = document.getElementById('brand-link');
    const faviconLink = document.querySelector && document.querySelector('link[rel="icon"]');

    function formatIconReset(resetMs, nowMs) {
        const d = resetMs - nowMs;
        if (d <= 0) return 'now';
        const mins = Math.round(d / 60000);
        const days = Math.floor(mins / 1440);
        const h = Math.floor((mins % 1440) / 60);
        const m = mins % 60;
        const dur = days > 0 ? `${days}d ${h}h` : h > 0 ? `${h}h ${m}m` : `${m}m`;
        const dt = new Date(resetMs);
        const hh = String(dt.getHours()).padStart(2, '0');
        const mm = String(dt.getMinutes()).padStart(2, '0');
        if (d >= 24 * 3600 * 1000) {
            const wd = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'][dt.getDay()];
            return `in ${dur} (${wd} ${hh}:${mm})`;
        }
        return `in ${dur} (${hh}:${mm})`;
    }

    function iconStateFromLimits(windows, nowMs) {
        const list = [];
        (windows || []).forEach((w, idx) => {
            let pct = null;
            let resetStr = w.reset || '';
            if (w.provider && w.provider.utilization != null && Number.isFinite(Number(w.provider.utilization))) {
                pct = Number(w.provider.utilization);
                if (w.provider.resets_at) resetStr = w.provider.resets_at;
            } else if (w.percent != null && Number.isFinite(Number(w.percent))) {
                pct = Number(w.percent);
            }
            if (pct === null) return;
            const parsed = resetStr ? Date.parse(resetStr) : NaN;
            const resetMs = Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
            list.push({
                idx,
                name: `${w.account || ''} ${w.window || ''}`.trim(),
                pct,
                resetMs,
            });
        });
        list.sort((a, b) => (b.pct - a.pct) || (a.idx - b.idx));
        for (const w of list) {
            if (w.pct >= 100 && w.resetMs && (w.resetMs - nowMs) > ICON_SPENT_MS) continue;
            const level = w.pct >= 100 ? 'over' : w.pct >= 80 ? 'warn' : 'ok';
            let title = `${w.name}: ${Math.round(w.pct)}%`;
            if (w.resetMs) title += `, resets ${formatIconReset(w.resetMs, nowMs)}`;
            return {
                level,
                hasPct: true,
                percent: w.pct,
                fill: Math.max(0, Math.min(1, w.pct / 100)),
                color: ICON_COLORS[level],
                title,
            };
        }
        return {
            level: 'ok',
            hasPct: false,
            percent: 0,
            fill: ICON_BRAND_FILL,
            color: ICON_COLORS.ok,
            title: 'dashd',
        };
    }

    function buildIconSVG(st, tile) {
        const fill = Math.max(0, Math.min(1, Number(st && st.fill)));
        const safeFill = Number.isFinite(fill) ? fill : ICON_BRAND_FILL;
        const level = st && ICON_COLORS[st.level] ? st.level : 'ok';
        const color = ICON_COLORS[level];
        const startRad = 135 * Math.PI / 180;
        const sweep = 270 * safeFill;
        const endRad = (135 + sweep) * Math.PI / 180;
        const x1 = (27 + 15 * Math.cos(startRad)).toFixed(2);
        const y1 = (38 + 15 * Math.sin(startRad)).toFixed(2);
        const x2 = (27 + 15 * Math.cos(endRad)).toFixed(2);
        const y2 = (38 + 15 * Math.sin(endRad)).toFixed(2);
        const nx = (27 + 7.5 * Math.cos(endRad)).toFixed(2);
        const ny = (38 + 7.5 * Math.sin(endRad)).toFixed(2);
        let arc = '';
        if (safeFill > 0) {
            arc = sweep < 0.5
                ? `<circle cx="${x1}" cy="${y1}" r="4" fill="${color}"/>`
                : `<path d="M${x1} ${y1} A15 15 0 ${sweep > 180 ? 1 : 0} 1 ${x2} ${y2}" fill="none" stroke="${color}" stroke-width="8" stroke-linecap="round"/>`;
        }
        if (tile) {
            return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" width="64" height="64" role="img" aria-label="dashd">` +
                `<rect width="64" height="64" rx="14" fill="#111318"/>` +
                `<g transform="translate(6.4 6.4) scale(0.8)">` +
                `<rect x="44" y="6" width="10" height="52" rx="5" fill="#ECEFF4"/>` +
                `<circle cx="27" cy="38" r="15" fill="none" stroke="#ECEFF4" stroke-opacity="0.22" stroke-width="8"/>` +
                arc +
                `<line x1="27" y1="38" x2="${nx}" y2="${ny}" stroke="#ECEFF4" stroke-width="4" stroke-linecap="round"/>` +
                `<circle cx="27" cy="38" r="3.5" fill="#ECEFF4"/>` +
                `</g></svg>`;
        }
        return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" aria-hidden="true">` +
            `<rect x="44" y="6" width="10" height="52" rx="5" fill="currentColor"/>` +
            `<circle cx="27" cy="38" r="15" fill="none" stroke="currentColor" stroke-opacity="0.22" stroke-width="8"/>` +
            arc +
            `<line x1="27" y1="38" x2="${nx}" y2="${ny}" stroke="currentColor" stroke-width="4" stroke-linecap="round"/>` +
            `<circle cx="27" cy="38" r="3.5" fill="currentColor"/>` +
            `</svg>`;
    }

    function paintIcon(st) {
        if (!st) return;
        if (brandIcon) brandIcon.innerHTML = buildIconSVG(st, false);
        if (brandLink) brandLink.title = st.title || 'dashd';
        if (faviconLink) {
            faviconLink.setAttribute('href', 'data:image/svg+xml,' + encodeURIComponent(buildIconSVG(st, true)));
        }
    }

    let lastIconPoll = Date.now();
    async function pollIconLimits() {
        lastIconPoll = Date.now();
        try {
            const resp = await fetch('/api/limits', {
                headers: { Accept: 'application/json' },
                credentials: 'same-origin',
            });
            if (!resp.ok) throw new Error('status ' + resp.status);
            const payload = await resp.json();
            paintIcon(iconStateFromLimits(payload.windows, Date.now()));
        } catch (_) {
            paintIcon({
                level: 'unknown',
                hasPct: false,
                percent: 0,
                fill: ICON_BRAND_FILL,
                color: ICON_COLORS.unknown,
                title: 'dashd',
            });
        }
    }

    if (dashboardData.icon) paintIcon(dashboardData.icon);
    dashdRefreshers.push(() => { if (dashboardData.icon) paintIcon(dashboardData.icon); });
    if (faviconLink && typeof fetch === 'function') {
        setInterval(pollIconLimits, 60000);
        document.addEventListener('visibilitychange', () => {
            if (document.visibilityState === 'visible' && Date.now() - lastIconPoll >= 30000) {
                pollIconLimits();
            }
        });
    }

    // ------------------------------------------------------------ "Updated 2m ago"
    const meta = document.getElementById('generated-meta');
    function ago(seconds) {
        if (seconds < 45) return 'just now';
        if (seconds < 3600) return Math.round(seconds / 60) + 'm ago';
        if (seconds < 86400) return Math.round(seconds / 3600) + 'h ago';
        return Math.round(seconds / 86400) + 'd ago';
    }
    if (meta && meta.dataset && meta.dataset.epoch) {
        let epoch = Number(meta.dataset.epoch);
        const paint = () => { meta.textContent = 'Updated ' + ago(Date.now() / 1000 - epoch); };
        paint();
        setInterval(paint, 30000);
        dashdRefreshers.push(() => { epoch = dashboardData.generatedEpoch || epoch; paint(); });
    }

    // ------------------------------------------------------------ auto-refresh
    // The timed choices reload the page here. "live", the choice of anyone who
    // has not made one, refreshes when there is new data: see freshness.js.
    const auto = document.getElementById('auto-refresh');
    if (auto) {
        auto.value = store.get('dashd:autorefresh', 'live');
        let timer = null;
        const arm = () => {
            clearInterval(timer);
            const secs = Number(auto.value) || 0;
            if (secs > 0) {
                timer = setInterval(() => {
                    // Never reload a tab nobody is looking at, or under someone typing.
                    if (document.visibilityState && document.visibilityState !== 'visible') return;
                    const tag = (document.activeElement && document.activeElement.tagName || '').toLowerCase();
                    if (tag === 'input' || tag === 'textarea') return;
                    rememberScroll();
                    location.reload();
                }, secs * 1000);
            }
        };
        auto.addEventListener('change', () => {
            store.set('dashd:autorefresh', auto.value);
            arm();
            toast(auto.value === 'live' ? 'Refreshing when there is new data' : Number(auto.value) ? 'Auto-refresh every ' + auto.options[auto.selectedIndex].text.replace('Every ', '') : 'Auto-refresh off');
        });
        arm();
    }

    // ------------------------------------------------------------ scroll memory
    // Applying a filter is a navigation; remembering the scroll position makes
    // it feel like an in-place update rather than a jump to the top.
    function rememberScroll() {
        try { sessionStorage.setItem('dashd:scroll', String(window.scrollY || 0)); } catch (_) {}
    }
    try {
        const y = Number(sessionStorage.getItem('dashd:scroll'));
        sessionStorage.removeItem('dashd:scroll');
        if (y > 0 && window.scrollTo) {
            requestAnimationFrame(() => window.scrollTo(0, y));
        }
    } catch (_) {}
    // ------------------------------------------------------------ filter in place
    // Another filter is the same page with other data, so it is fetched and
    // swapped in: scroll, tab, open rows and the scripts' state stay put.
    // Anything unexpected falls back to an ordinary navigation.
    //
    // With mayDraw it is a refresh nobody asked for: the page is not dimmed, the
    // view and scroll are left alone, mayDraw is asked before anything is
    // replaced, and a failure leaves the page as it was. Reports whether the page
    // was redrawn.
    let navigation = 0;
    async function navigate(url, push, mayDraw) {
        const target = new URL(url, location.href);
        const id = ++navigation;
        const quiet = !!mayDraw;
        let drawing = false;
        if (!quiet) document.body.classList.add('is-loading');
        try {
            const resp = await fetch(target.pathname + target.search, { headers: { Accept: 'text/html' }, credentials: 'same-origin' });
            if (id !== navigation) return false;
            if (quiet && resp.redirected && new URL(resp.url).pathname === '/login') {
                // Signed out or access withdrawn: show that, not old figures.
                location.reload();
                return false;
            }
            if (!resp.ok || new URL(resp.url).pathname !== '/') throw new Error('unexpected response');
            const next = new DOMParser().parseFromString(await resp.text(), 'text/html');
            if (id !== navigation) return false;
            const script = next.getElementById('payload');
            const fresh = JSON.parse(script.textContent.replace(/^\s*window\.dashboardData = /, '').replace(/;\s*$/, ''));
            if (quiet && !mayDraw()) return false;
            drawing = true;
            const scrolled = window.scrollY;
            if (push) history.pushState(null, '', new URL(resp.url).search ? '/' + new URL(resp.url).search : '/');
            Object.keys(dashboardData).forEach(k => delete dashboardData[k]);
            Object.assign(dashboardData, fresh);
            document.querySelectorAll('[data-swap]').forEach(el => {
                const from = next.querySelector('[data-swap="' + el.dataset.swap + '"]');
                el.innerHTML = from ? from.innerHTML : '';
                if (from && from.title) el.title = from.title;
            });
            if (window.dashdMarkFilters) window.dashdMarkFilters();
            dashdRefreshers.forEach(fn => fn(quiet));
            if (window.dashdHideInsights) window.dashdHideInsights();
            if (quiet) {
                measureTopbar();
                if (window.scrollY !== scrolled) window.scrollTo(window.scrollX, scrolled);
                return true;
            }
            const q = new URLSearchParams(location.search);
            if (q.get('view') && window.dashdSetView) window.dashdSetView(q.get('view'));
            if (q.get('sub') && window.dashdSetBreakdown) window.dashdSetBreakdown(q.get('sub'));
            measureTopbar();
            return true;
        } catch (_) {
            if (id === navigation && (!quiet || drawing)) location.href = target.href;
            return false;
        } finally {
            if (id === navigation && !quiet) document.body.classList.remove('is-loading');
        }
    }
    window.dashdNavigate = url => navigate(url, true);
    window.dashdRefresh = mayDraw => navigate(location.href, false, mayDraw);
    if (window.addEventListener) window.addEventListener('popstate', () => navigate(location.href, false));
    document.addEventListener('click', e => {
        if (e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        const a = e.target && e.target.closest ? e.target.closest('a[href]') : null;
        const href = a && a.getAttribute('href');
        // ?sort= is read once at load, so those links still load the page.
        if (!href || !href.startsWith('/?') || a.target || a.hasAttribute('download') || /[?&]sort=/.test(href)) return;
        e.preventDefault();
        navigate(href, true);
    });

    const form = document.getElementById('filter-form');
    if (form && typeof FormData === 'function') {
        form.addEventListener('submit', e => {
            e.preventDefault();
            const q = new URLSearchParams();
            new FormData(form).forEach((v, k) => { if (v) q.append(k, v); });
            // Dates chosen by hand replace the preset.
            if (q.get('date_from') || q.get('date_to')) q.delete('range');
            const here = new URLSearchParams(location.search);
            ['aw', 'am', 'as'].forEach(k => { if (here.get(k)) q.set(k, here.get(k)); });
            // What the Compare view compares is not a filter; it survives one.
            ['compare', 'with'].forEach(k => here.getAll(k).forEach(v => q.append(k, v)));
            navigate('/?' + (q.toString() || 'range=all'), true);
        });
    }
    document.querySelectorAll('[data-auto-apply]').forEach(el => {
        el.addEventListener('change', () => {
            const range = document.getElementById('filter-range');
            if (range) range.value = '';
            if (form && form.requestSubmit) form.requestSubmit();
        });
    });
    const topbar = document.querySelector('.topbar');
    function measureTopbar() {
        if (topbar && topbar.offsetHeight) {
            document.documentElement.style.setProperty('--topbar-height', topbar.offsetHeight + 'px');
        }
    }
    measureTopbar();
    if (window.addEventListener) window.addEventListener('resize', measureTopbar);
    // Tables that do not fit scroll inside their card rather than spill out.
    function measureTables() {
        document.querySelectorAll('.section > table').forEach(t => {
            const box = t.parentNode;
            if (!t.offsetWidth || !box.classList) return;
            box.classList.toggle('is-wide', t.offsetWidth > box.clientWidth + 1);
        });
    }
    measureTables();
    if (window.addEventListener) window.addEventListener('resize', measureTables);
    document.addEventListener('click', () => setTimeout(measureTables, 0));
    dashdRefreshers.push(() => setTimeout(measureTables, 0));
    // ------------------------------------------------------------ saved views
    const savedSel = document.getElementById('saved-views');
    const saveBtn = document.getElementById('save-view');
    const delBtn = document.getElementById('delete-view');
    function loadViews() {
        try { return JSON.parse(store.get('dashd:views', '{}')) || {}; } catch (_) { return {}; }
    }
    function paintViews() {
        if (!savedSel) return;
        const views = loadViews();
        const here = location.search.replace(/^\?/, '');
        savedSel.innerHTML = '<option value="">Saved views…</option>' + Object.keys(views).sort().map(name =>
            `<option value="${escapeHtml(name)}"${views[name] === here ? ' selected' : ''}>${escapeHtml(name)}</option>`
        ).join('');
        if (delBtn) delBtn.hidden = !savedSel.value;
    }
    if (savedSel) {
        paintViews();
        savedSel.addEventListener('change', () => {
            const views = loadViews();
            if (!savedSel.value) { if (delBtn) delBtn.hidden = true; return; }
            const qs = views[savedSel.value] || '';
            navigate(qs ? '/?' + qs : '/?range=all', true);
        });
    }
    if (saveBtn) {
        saveBtn.addEventListener('click', () => {
            const name = (window.prompt('Name this view (filters and date range are saved in this browser):') || '').trim();
            if (!name) return;
            const views = loadViews();
            const q = new URLSearchParams(location.search);
            ['aw', 'am', 'as'].forEach(k => q.delete(k));
            views[name] = q.toString();
            store.set('dashd:views', JSON.stringify(views));
            paintViews();
            toast('Saved view “' + name + '”');
        });
    }
    if (delBtn) {
        delBtn.addEventListener('click', () => {
            const views = loadViews();
            if (!savedSel.value) return;
            delete views[savedSel.value];
            store.set('dashd:views', JSON.stringify(views));
            paintViews();
            toast('Deleted saved view');
        });
    }

    // ------------------------------------------------------------ export links
    // Every Export link carries the page's current filter, so a download is the
    // whole filtered set, not just the rows on screen.
    function paintExports() { document.querySelectorAll('[data-export]').forEach(a => {
        const params = filterQuery();
        params.set('kind', a.dataset.export);
        params.set('format', 'csv');
        a.setAttribute('href', '/api/export?' + params.toString());
        a.setAttribute('download', '');
    }); }
    paintExports();
    dashdRefreshers.push(paintExports);

    // ------------------------------------------------------------ column chooser
    // Columns are hidden by rule rather than per cell, so a re-render keeps them
    // hidden. The first column names the row and always stays.
    const columnTables = ['sessions-table', 'models-table', 'providers-table', 'projects-table', 'machines-table', 'tools-table'];
    let hiddenColumns = {};
    try { hiddenColumns = JSON.parse(store.get('dashd:columns', '{}')) || {}; } catch (_) {}
    const columnStyle = document.createElement('style');
    if (document.head && document.head.appendChild) document.head.appendChild(columnStyle);
    function paintColumns() {
        columnStyle.textContent = Object.keys(hiddenColumns).filter(id => columnTables.includes(id)).map(id =>
            (hiddenColumns[id] || []).map(n => Number(n)).filter(n => n > 1).map(n =>
                `#${id} thead th:nth-child(${n}), #${id} tbody td:nth-child(${n}) { display: none; }`).join('\n')).join('\n');
    }
    paintColumns();
    columnTables.forEach(id => {
        const table = document.getElementById(id);
        const section = table && table.closest ? table.closest('.section') : null;
        const header = section && section.querySelector('.section-header');
        if (!header) return;
        const picker = document.createElement('details');
        picker.className = 'multi-picker column-picker';
        const summary = document.createElement('summary');
        summary.textContent = 'Columns';
        picker.appendChild(summary);
        const menu = document.createElement('div');
        menu.className = 'multi-picker-menu';
        Array.from(table.querySelectorAll('thead th')).forEach((th, i) => {
            if (i === 0) return;
            const label = document.createElement('label');
            label.className = 'multi-picker-item';
            const cb = document.createElement('input');
            cb.type = 'checkbox';
            cb.checked = !(hiddenColumns[id] || []).includes(i + 1);
            cb.addEventListener('change', () => {
                const set = new Set(hiddenColumns[id] || []);
                if (cb.checked) set.delete(i + 1); else set.add(i + 1);
                hiddenColumns[id] = Array.from(set);
                store.set('dashd:columns', JSON.stringify(hiddenColumns));
                paintColumns();
            });
            const name = document.createElement('span');
            name.textContent = th.textContent.replace(/[▲▼]/g, '').trim();
            label.appendChild(cb);
            label.appendChild(name);
            menu.appendChild(label);
        });
        picker.appendChild(menu);
        header.appendChild(picker);
    });
    // A picker closes when the click lands elsewhere.
    document.addEventListener('click', e => {
        document.querySelectorAll('details.multi-picker[open]').forEach(d => {
            if (!d.contains(e.target)) d.removeAttribute('open');
        });
    });

    // ------------------------------------------------------------ timezone
    const tz = document.getElementById('tz-badge');
    if (tz && data.timezone) tz.textContent = data.timezone;

    // Days are the server's, so a reader at another offset sees "today" start
    // at the wrong hour and calls seem to go missing. Offsets are compared, not
    // names: two zones with the same clock agree on every day.
    function paintTimezoneWarning() {
        const box = document.getElementById('tz-warning');
        const text = document.getElementById('tz-warning-text');
        if (!box || !text || typeof data.utcOffset !== 'number') return;
        const at = data.generatedEpoch ? new Date(data.generatedEpoch * 1000) : new Date();
        const local = -at.getTimezoneOffset();
        if (local === data.utcOffset) return;
        const clock = mins => String(Math.floor(mins / 60)).padStart(2, '0') + ':' + String(mins % 60).padStart(2, '0');
        const offset = mins => 'UTC' + (mins < 0 ? '-' : '+') + clock(Math.abs(mins));
        const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || '';
        // Dismissed per pair of zones, so travelling or a server change warns again.
        const key = data.timezone + '|' + data.utcOffset + '|' + zone + '|' + local;
        if (store.get('dashd:tz-warning-dismissed', '') === key) return;
        const starts = clock((((local - data.utcOffset) % 1440) + 1440) % 1440);
        text.textContent = `Days on this dashboard start at ${starts} your time, so "Today" may not match yours. ` +
            `The server uses ${data.timezone} (${offset(data.utcOffset)}); this browser is at ${zone ? zone + ' (' + offset(local) + ')' : offset(local)}. ` +
            `To change it, start the server with ${zone ? 'DASHD_TZ=' + zone : 'DASHD_TZ set to your timezone'}, then reprice to move past calls to the right day.`;
        box.hidden = false;
        const dismiss = document.getElementById('tz-warning-dismiss');
        if (dismiss) {
            dismiss.addEventListener('click', () => {
                box.hidden = true;
                store.set('dashd:tz-warning-dismissed', key);
            });
        }
    }
    paintTimezoneWarning();

    // ------------------------------------------------------------ comparison
    function paintComparison() {
    const cmpEl = document.getElementById('comparison-content');
    const cmpBadge = document.getElementById('comparison-badge');
    const cmp = dashboardData.comparison;
    const cmpSection = document.getElementById('comparison-section');
    if (cmpSection) cmpSection.hidden = false;
    if (cmpEl && cmp && cmp.current && cmp.prior) {
        const delta = (cur, prior) => {
            if (!prior) return cur ? '<span class="burn-flat">new</span>' : '<span class="burn-flat">–</span>';
            const pct = (cur - prior) / prior * 100;
            const cls = pct > 0 ? 'burn-up' : pct < 0 ? 'burn-down' : 'burn-flat';
            return `<span class="${cls}">${pct > 0 ? '+' : ''}${pct.toFixed(0)}%</span>`;
        };
        if (cmpBadge) cmpBadge.textContent = `${cmp.currentFrom} → ${cmp.currentTo} vs ${cmp.priorFrom} → ${cmp.priorTo}`;
        const row = (label, key, fmt) => `<tr><td>${label}</td><td class="numeric">${fmt(cmp.current[key])}</td>` +
            `<td class="numeric">${fmt(cmp.prior[key])}</td><td class="numeric">${delta(cmp.current[key], cmp.prior[key])}</td></tr>`;
        const n = v => Number(v || 0).toLocaleString();
        const models = (cmp.models || []).map(m =>
            `<tr><td>${escapeHtml(m.name)}</td><td class="numeric">${money(m.current)}</td><td class="numeric">${money(m.prior)}</td>` +
            `<td class="numeric"><span class="${m.delta > 0 ? 'burn-up' : m.delta < 0 ? 'burn-down' : 'burn-flat'}">${m.delta > 0 ? '+' : ''}${money(m.delta)}</span></td></tr>`
        ).join('');
        cmpEl.innerHTML = `
            <div class="comparison-grid">
              <table class="comparison-table">
                <thead><tr><th>${escapeHtml(cmp.label)}</th><th class="numeric">This period</th><th class="numeric">Previous</th><th class="numeric">Change</th></tr></thead>
                <tbody>
                  ${row('Cost', 'cost', v => money(v))}
                  ${row('Calls', 'calls', n)}
                  ${row('Sessions', 'sessions', n)}
                  ${row('Tokens', 'tokens', n)}
                  ${row('Cost per call', 'per_call', v => money(v, 4))}
                </tbody>
              </table>
              ${models ? `<table class="comparison-table">
                <thead><tr><th>Biggest movers</th><th class="numeric">This period</th><th class="numeric">Previous</th><th class="numeric">Change</th></tr></thead>
                <tbody>${models}</tbody></table>` : ''}
            </div>`;
    } else if (cmpEl) {
        const section = document.getElementById('comparison-section');
        if (section) section.hidden = true;
    }
    }
    paintComparison();
    dashdRefreshers.push(paintComparison);

    // ------------------------------------------------------------ tags
    const tagsBody = document.getElementById('tags-tbody');
    function paintTags() {
    if (tagsBody) {
        const tags = dashboardData.tags || [];
        tagsBody.innerHTML = tags.length ? tags.map(t => {
            const link = t.tag === '(untagged)' ? escapeHtml(t.tag)
                : `<a href="/?tag=${encodeURIComponent(t.tag)}">${escapeHtml(t.tag)}</a>`;
            return `<tr><td>${link}</td><td class="numeric">${Number(t.projects).toLocaleString()}</td><td class="numeric">${Number(t.sessions).toLocaleString()}</td>` +
                `<td class="numeric">${Number(t.calls).toLocaleString()}</td><td class="numeric cost">${money(t.cost)}</td>` +
                `<td class="numeric">${money(t.per_session)}</td><td class="numeric">${Number(t.pct || 0).toFixed(1)}%</td></tr>`;
        }).join('') : '<tr><td colspan="7" class="empty-cell">No tagged projects in this view.</td></tr>';
    }
    }
    paintTags();
    dashdRefreshers.push(paintTags);

    // ------------------------------------------------------------ shortcuts dialog
    const dialog = document.getElementById('shortcuts-dialog');
    const helpBtn = document.getElementById('shortcuts-help');
    let lastFocus = null;
    function showShortcuts() {
        if (!dialog) return;
        lastFocus = document.activeElement;
        dialog.hidden = false;
        const close = dialog.querySelector('[data-close-shortcuts]');
        if (close && close.focus) close.focus();
    }
    function hideShortcuts() {
        if (!dialog || dialog.hidden) return;
        dialog.hidden = true;
        if (lastFocus && lastFocus.focus) lastFocus.focus();
    }
    window.showDashdShortcuts = showShortcuts;
    if (helpBtn) helpBtn.addEventListener('click', showShortcuts);
    if (dialog) {
        dialog.addEventListener('click', e => {
            if (e.target === dialog || (e.target.closest && e.target.closest('[data-close-shortcuts]'))) hideShortcuts();
        });
    }
    document.addEventListener('keydown', e => { if (e.key === 'Escape') hideShortcuts(); });

    // ------------------------------------------------------------ admin actions
    const reprice = document.getElementById('reprice-btn');
    if (reprice) {
        reprice.addEventListener('click', async () => {
            if (!window.confirm('Recompute the cost of every stored call from the current price table?')) return;
            reprice.disabled = true;
            const started = Date.now();
            const tick = setInterval(() => {
                reprice.textContent = 'Repricing… ' + Math.round((Date.now() - started) / 1000) + 's';
            }, 500);
            try {
                const res = await dashdPost('/api/reprice');
                toast('Repriced: ' + (res.repriced || 0) + ' calls changed');
                setTimeout(() => location.reload(), 900);
            } catch (err) {
                toast('Reprice failed: ' + err.message);
                reprice.disabled = false;
            } finally {
                clearInterval(tick);
                reprice.textContent = 'Reprice all calls';
            }
        });
    }
    const priceForm = document.getElementById('admin-price-form');
    async function savePrice(body, done) {
        try {
            const res = await dashdPost('/api/admin/price', body);
            toast(done + ': ' + (res.repriced || 0) + ' calls changed');
            setTimeout(() => location.reload(), 900);
        } catch (err) {
            toast('Price change failed: ' + err.message);
        }
    }
    if (priceForm) {
        priceForm.addEventListener('submit', e => {
            e.preventDefault();
            const num = id => Number(document.getElementById(id).value) || 0;
            savePrice({
                model: document.getElementById('price-model').value.trim(),
                input: num('price-input'), output: num('price-output'),
                cache_read: num('price-read'), cache_write: num('price-write'),
                all_history: document.getElementById('price-all').checked,
            }, 'Price set');
        });
        document.addEventListener('click', e => {
            const pick = e.target.closest && e.target.closest('[data-price-model]');
            if (pick) {
                document.getElementById('price-model').value = pick.dataset.priceModel;
                document.getElementById('price-input').focus();
            }
            const drop = e.target.closest && e.target.closest('[data-remove-price]');
            if (drop && window.confirm('Remove the price set for ' + drop.dataset.removePrice + '?')) {
                savePrice({ model: drop.dataset.removePrice, remove: true }, 'Price removed');
            }
        });
    }
    // ------------------------------------------------------------ planning
    const budgetForm = document.getElementById('budget-form');
    const here = () => location.pathname + location.search;
    async function savePlanning(url, body, done) {
        try {
            await dashdPost(url, body);
            toast(done);
            navigate(here(), false);
            return true;
        } catch (err) {
            toast('Could not save: ' + err.message);
            return false;
        }
    }
    if (budgetForm) {
        const scope = document.getElementById('budget-scope');
        const names = document.getElementById('budget-names');
        const fillNames = () => {
            const sel = document.getElementById(scope.value);
            names.innerHTML = Array.from(sel && sel.options || []).map(o => `<option value="${escapeHtml(o.value)}">`).join('');
        };
        scope.addEventListener('change', fillNames);
        fillNames();
        budgetForm.addEventListener('submit', async e => {
            e.preventDefault();
            const ok = await savePlanning('/api/admin/budget', {
                scope: scope.value,
                name: document.getElementById('budget-name').value.trim(),
                monthly: Number(document.getElementById('budget-amount').value),
            }, 'Budget set');
            if (ok) budgetForm.reset();
        });
    }
    const planForm = document.getElementById('plan-form');
    if (planForm) {
        planForm.addEventListener('submit', async e => {
            e.preventDefault();
            const ok = await savePlanning('/api/admin/plan', {
                name: document.getElementById('plan-name').value.trim(),
                agent: document.getElementById('plan-agent').value,
                monthly: Number(document.getElementById('plan-fee').value),
            }, 'Plan added');
            if (ok) planForm.reset();
        });
    }
    document.addEventListener('click', e => {
        const budget = e.target.closest && e.target.closest('[data-remove-budget]');
        if (budget) savePlanning('/api/admin/budget', { scope: budget.dataset.scope, name: budget.dataset.removeBudget, monthly: 0 }, 'Budget removed');
        const plan = e.target.closest && e.target.closest('[data-remove-plan]');
        if (plan) savePlanning('/api/admin/plan', { name: plan.dataset.removePlan, monthly: 0 }, 'Plan removed');
    });
    const whatif = document.getElementById('whatif-form');
    if (whatif) {
        whatif.addEventListener('submit', async e => {
            e.preventDefault();
            const out = document.getElementById('whatif-result');
            const q = filterQuery();
            q.set('target', document.getElementById('whatif-model').value.trim());
            out.textContent = 'Working…';
            try {
                const resp = await fetch('/api/whatif?' + q.toString(), { headers: { Accept: 'application/json' } });
                if (!resp.ok) throw new Error((await resp.text()).trim() || 'status ' + resp.status);
                const r = await resp.json();
                const pct = r.actual ? ' (' + (r.difference > 0 ? '+' : '') + (r.difference / r.actual * 100).toFixed(0) + '%)' : '';
                out.textContent = Number(r.calls).toLocaleString() + ' calls: ' + money(r.actual) + ' as recorded, ' + money(r.hypothetical) +
                    ' on ' + r.target + pct + '.' + (r.unpriced ? ' ' + r.unpriced + ' of the recorded calls have no price.' : '');
            } catch (err) {
                out.textContent = 'Could not compare: ' + err.message;
            }
        });
        dashdRefreshers.push(quiet => { if (!quiet) document.getElementById('whatif-result').textContent = ''; });
    }

    const pruneForm = document.getElementById('admin-prune-form');
    if (pruneForm) {
        pruneForm.addEventListener('submit', async e => {
            e.preventDefault();
            const before = document.getElementById('prune-before').value;
            const vacuum = document.getElementById('prune-vacuum').checked;
            if (!before || !window.confirm('Permanently delete every call before ' + before + '? Back up first: this cannot be undone.')) return;
            try {
                const res = await dashdPost('/api/admin/prune', { before, vacuum });
                toast('Pruned ' + (res.pruned || 0) + ' calls');
                setTimeout(() => location.reload(), 900);
            } catch (err) {
                toast('Prune failed: ' + err.message);
            }
        });
    }
    const renameForm = document.getElementById('admin-rename-form');
    if (renameForm) {
        renameForm.addEventListener('submit', async e => {
            e.preventDefault();
            const from = document.getElementById('rename-from').value;
            const to = document.getElementById('rename-to').value.trim();
            if (!from || !to || !window.confirm('Move every row from “' + from + '” to “' + to + '”?')) return;
            try {
                const res = await dashdPost('/api/admin/rename-machine', { from, to });
                toast('Renamed: ' + (res.calls || 0) + ' calls moved');
                setTimeout(() => location.reload(), 900);
            } catch (err) {
                toast('Rename failed: ' + err.message);
            }
        });
    }
})();
