// Notices data stored since the page was drawn, and refreshes it or says so.
//
// The server announces changes over the stream in live.js. Without one, /healthz
// is asked once a minute, as it was before there was a stream. What follows is
// the reader's auto-refresh choice: "live" redraws the page in place through
// app.js, and any other choice only marks the Refresh button.

import { dashboardData } from './data.js';
import { openLiveStream } from './live.js';
import { dashdRefreshers } from './util.js';

const REFRESH_SETTLE_MS = 1000;   // pushes come in batches
const REFRESH_GAP_MS = 15000;     // the least time between two refreshes
const REFRESH_BUSY_RETRY_MS = 2000;
const REFRESH_FAILED_RETRY_MS = 60000;
const FRESHNESS_POLL_MS = 60000;

let lastTouched = 0; // when the reader last did anything on the page

// newerVersion compares "<process>-<count>". Another process means the server
// restarted, and what it stored meanwhile was not counted.
function newerVersion(theirs, ours) {
    if (!theirs || !ours) return !!theirs;
    const [a, b] = [String(theirs).split('-'), String(ours).split('-')];
    return a[0] !== b[0] || Number(a[1]) > Number(b[1]);
}

// readerBusy is whether redrawing now would get in someone's way.
function readerBusy() {
    const idleFor = Date.now() - lastTouched;
    if (idleFor < 1500) return true;
    if (document.body.classList.contains('is-loading')) return true;
    const el = document.activeElement;
    if (el && el !== document.body && el.id !== 'auto-refresh') {
        const tag = (el.tagName || '').toLowerCase();
        const pressed = tag === 'input' && /^(checkbox|radio|button|submit|reset)$/.test(el.type || '');
        if (tag === 'textarea' || el.isContentEditable || (tag === 'input' && !pressed)) return true;
        // A closed list keeps the focus after a choice, so only for a while.
        if (tag === 'select' && idleFor < 10000) return true;
        // Someone moving through the page by keyboard would lose their place.
        // A mouse click also leaves focus behind, but not :focus-visible.
        if (tag !== 'select' && el.closest && el.closest('main') && el.matches(':focus-visible')) return true;
    }
    const selection = window.getSelection ? window.getSelection() : null;
    if (selection && !selection.isCollapsed) return true;
    return !!document.querySelector('details.multi-picker[open], .shortcuts-dialog:not([hidden]), #admin-token-secret:not([hidden])');
}

export function setupFreshness() {
    const reloadBtn = document.querySelector ? document.querySelector('.topbar [data-reload]') : null;
    if (!reloadBtn || typeof fetch !== 'function' || typeof setInterval !== 'function') return;
    const choice = document.getElementById('auto-refresh');
    const wantsLive = () => !!choice && choice.value === 'live';

    let announced = null; // the newest version the stream has named
    let polledNew = false; // /healthz showed a change
    let timer = null;
    let refreshing = false;
    let lastRefresh = 0;
    let gap = REFRESH_GAP_MS;
    let waitingSince = 0;

    const behind = () => polledNew || newerVersion(announced, dashboardData.dataVersion);
    function mark(on) {
        reloadBtn.textContent = on ? 'Refresh (new data)' : 'Refresh';
        reloadBtn.classList.toggle('has-new-data', on);
    }
    function schedule(ms) {
        if (timer || refreshing) return; // changes that keep coming do not put it off
        timer = setTimeout(attempt, ms);
    }
    function noticed() {
        if (!behind()) return;
        if (!wantsLive()) { mark(true); return; }
        // The random part keeps many open pages from asking in the same instant.
        schedule(Math.max(REFRESH_SETTLE_MS * (1 + Math.random()), lastRefresh + gap - Date.now()));
    }
    async function attempt() {
        timer = null;
        if (!behind()) return;
        if (!wantsLive()) { mark(true); return; }
        if (document.visibilityState === 'hidden') return; // noticed again when shown
        if (readerBusy()) {
            waitingSince = waitingSince || Date.now();
            if (Date.now() - waitingSince > 5000) mark(true);
            schedule(REFRESH_BUSY_RETRY_MS);
            return;
        }
        refreshing = true;
        const started = Date.now();
        let done = false;
        try {
            done = !!window.dashdRefresh && await window.dashdRefresh(() => !readerBusy());
        } catch (_) {}
        refreshing = false;
        if (done) {
            lastRefresh = Date.now();
            // A page that is slow to build is asked for less often.
            gap = Math.max(REFRESH_GAP_MS, (lastRefresh - started) * 10);
            noticed();
        } else {
            schedule(readerBusy() ? REFRESH_BUSY_RETRY_MS : REFRESH_FAILED_RETRY_MS);
        }
    }

    // Also run when a filter redraws the page: it is up to date either way.
    dashdRefreshers.push(() => {
        polledNew = false;
        waitingSince = 0;
        if (!behind()) mark(false);
    });
    ['keydown', 'pointerdown', 'pointermove', 'wheel', 'touchmove'].forEach(type => {
        document.addEventListener(type, () => { lastTouched = Date.now(); }, { passive: true, capture: true });
    });
    if (choice) choice.addEventListener('change', noticed);

    const stream = openLiveStream(version => {
        announced = version;
        noticed();
    });

    let knownCalls = null; // the first answer, whatever the filter shows
    setInterval(() => {
        if (stream.live()) { knownCalls = null; return; }
        if (document.visibilityState && document.visibilityState !== 'visible') return;
        fetch('/healthz', { cache: 'no-store' })
            .then(r => r.ok ? r.json() : null)
            .then(h => {
                if (!h || typeof h.calls !== 'number') return;
                if (knownCalls !== null && h.calls !== knownCalls) polledNew = true;
                knownCalls = h.calls;
                noticed();
            })
            .catch(() => {});
    }, FRESHNESS_POLL_MS);
}
