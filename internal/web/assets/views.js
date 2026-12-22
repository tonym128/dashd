// The view tabs and the Breakdown view's sub-tabs.

import { loadBudgets } from './budgets.js';
import { loadCommits } from './commits.js';
import { loadCompare } from './compare.js';
import { loadLeaderboard } from './leaderboard.js';
import { loadTeam } from './team.js';
import { loadPlanAdvice } from './planadvice.js';

// View tabs (overview, sessions, breakdown, system, all)
const validViews = new Set(['overview', 'insights', 'sessions', 'breakdown', 'leaderboard', 'compare', 'planning', 'team', 'system', 'admin', 'all']);
export function setActiveView(view) {
    const viewTabsEl = document.getElementById('view-tabs');
    if (!validViews.has(view)) view = 'overview';
    // The Team view exists only on a server with developers.
    if (view === 'team' && !document.getElementById('team-section')) view = 'overview';
    if (view === 'admin' && !document.getElementById('admin-console')) view = 'overview';
    if (viewTabsEl && viewTabsEl.querySelectorAll) {
        viewTabsEl.querySelectorAll('[data-view-tab]').forEach(tab => {
            const active = tab.dataset.viewTab === view;
            tab.classList.toggle('is-active', active);
            tab.setAttribute('aria-selected', active ? 'true' : 'false');
            tab.setAttribute('tabindex', active ? '0' : '-1');
            if (active && tab.id) {
                const panel = document.getElementById('main-panel');
                if (panel) panel.setAttribute('aria-labelledby', tab.id);
            }
        });
    }
    if (document.querySelectorAll) {
        document.querySelectorAll('[data-view-section]').forEach(sec => {
            const targets = (sec.dataset.viewSection || '').split(/\s+/);
            const visible = view === 'all' || targets.includes(view);
            sec.classList.toggle('is-hidden', !visible);
        });
    }
    if (view === 'team' || view === 'all') loadTeam();
    if ((view === 'admin' || view === 'all') && typeof window.dashdLoadAdmin === 'function') window.dashdLoadAdmin();
    if (view === 'planning' || view === 'all') loadPlanAdvice();
    if (view === 'admin' || view === 'all') loadBudgets();
    if (view === 'leaderboard' || view === 'all') loadLeaderboard();
    if (view === 'planning' || view === 'all') loadCommits();
    if (view === 'compare' || view === 'all') loadCompare();
    try { localStorage.setItem('dashd:view', view); } catch (_) {}
    if (typeof history !== 'undefined' && history.replaceState) {
        history.replaceState(null, '', '#' + view);
    }
}

export function setupViews() {
    const viewTabsEl = document.getElementById('view-tabs');
    let initialView = 'overview';
    const viewParam = typeof location !== 'undefined'
        ? new URLSearchParams(location.search).get('view') : null;
    if (viewParam && validViews.has(viewParam)) {
        initialView = viewParam;
    } else if (typeof location !== 'undefined' && location.hash) {
        const h = location.hash.slice(1);
        if (validViews.has(h)) initialView = h;
    } else {
        try {
            const stored = localStorage.getItem('dashd:view');
            if (stored && validViews.has(stored)) initialView = stored;
        } catch (_) {}
    }
    setActiveView(initialView);
    window.dashdSetView = setActiveView;

    if (viewTabsEl && viewTabsEl.addEventListener) {
        viewTabsEl.addEventListener('click', event => {
            const tab = event.target.closest('[data-view-tab]');
            if (tab) setActiveView(tab.dataset.viewTab);
        });
        // WAI-ARIA tabs: arrow keys, Home and End move between tabs.
        viewTabsEl.addEventListener('keydown', event => {
            const keys = ['ArrowLeft', 'ArrowRight', 'Home', 'End'];
            if (!keys.includes(event.key) || !viewTabsEl.querySelectorAll) return;
            const tabs = Array.from(viewTabsEl.querySelectorAll('[data-view-tab]'));
            const idx = tabs.findIndex(t => t.classList.contains('is-active'));
            let next = idx;
            if (event.key === 'ArrowLeft') next = (idx - 1 + tabs.length) % tabs.length;
            if (event.key === 'ArrowRight') next = (idx + 1) % tabs.length;
            if (event.key === 'Home') next = 0;
            if (event.key === 'End') next = tabs.length - 1;
            event.preventDefault();
            setActiveView(tabs[next].dataset.viewTab);
            if (tabs[next].focus) tabs[next].focus();
        });
    }
    if (document.addEventListener) {
        document.addEventListener('click', event => {
            const btn = event.target.closest('[data-open-view]');
            if (btn) setActiveView(btn.dataset.openView);
        });
    }
}

// Breakdown sub-tabs (all, models, providers, projects, tools)
export function setupBreakdownTabs() {
    const breakdownTabsEl = document.getElementById('breakdown-tabs');
    const validBreakdowns = new Set(['all', 'models', 'providers', 'projects', 'machines', 'tools', 'tags']);
    function setActiveBreakdown(sub) {
        if (!validBreakdowns.has(sub)) sub = 'all';
        if (breakdownTabsEl && breakdownTabsEl.querySelectorAll) {
            breakdownTabsEl.querySelectorAll('[data-breakdown-tab]').forEach(tab => {
                const active = tab.dataset.breakdownTab === sub;
                tab.classList.toggle('is-active', active);
                tab.setAttribute('aria-selected', active ? 'true' : 'false');
            });
        }
        if (document.querySelectorAll) {
            document.querySelectorAll('[data-breakdown-panel]').forEach(panel => {
                const visible = sub === 'all' || panel.dataset.breakdownPanel === sub;
                // Its own class: the view tabs own is-hidden on these same
                // sections, and sharing it un-hid them on other tabs.
                panel.classList.toggle('is-sub-hidden', !visible);
            });
        }
        try { localStorage.setItem('dashd:breakdown', sub); } catch (_) {}
    }
    let initialBreakdown = 'all';
    const subParam = typeof location !== 'undefined'
        ? new URLSearchParams(location.search).get('sub') : null;
    try {
        const storedSub = localStorage.getItem('dashd:breakdown');
        if (storedSub && validBreakdowns.has(storedSub)) initialBreakdown = storedSub;
    } catch (_) {}
    if (subParam && validBreakdowns.has(subParam)) initialBreakdown = subParam;
    setActiveBreakdown(initialBreakdown);
    window.dashdSetBreakdown = setActiveBreakdown;
    if (breakdownTabsEl && breakdownTabsEl.addEventListener) {
        breakdownTabsEl.addEventListener('click', event => {
            const tab = event.target.closest('[data-breakdown-tab]');
            if (tab) setActiveBreakdown(tab.dataset.breakdownTab);
        });
    }
}
