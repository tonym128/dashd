// Keyboard shortcuts. The dialog that lists them is app.js's.

import { setActiveView } from './views.js';

export function setupShortcuts() {
    const filterToggle = document.getElementById('filter-toggle');
    const filterPanel = document.getElementById('filter-panel');
    const themeBtn = document.getElementById('theme-toggle');

    // Keyboard shortcuts: '/' focuses session search, 'r' refreshes, 'Esc' closes filter drawer
    if (document.addEventListener) {
        document.addEventListener('keydown', event => {
            const tag = (event.target && event.target.tagName || '').toLowerCase();
            if (tag === 'input' || tag === 'textarea' || tag === 'select') {
                if (event.key === 'Escape' && event.target.blur) event.target.blur();
                return;
            }
            if (event.metaKey || event.ctrlKey || event.altKey) return;
            if (event.key === '/') {
                event.preventDefault();
                setActiveView('sessions');
                const search = document.getElementById('sessions-search');
                if (search && search.focus) search.focus();
            } else if (event.key === 'r') {
                location.reload();
            } else if (['1', '2', '3', '4', '5', '6'].includes(event.key)) {
                setActiveView(['overview', 'insights', 'sessions', 'breakdown', 'planning', 'system'][Number(event.key) - 1]);
            } else if (event.key === 'f' && filterToggle && filterToggle.click) {
                filterToggle.click();
            } else if (event.key === 't' && themeBtn && themeBtn.click) {
                themeBtn.click();
            } else if (event.key === '?' && typeof window !== 'undefined' && typeof window.showDashdShortcuts === 'function') {
                window.showDashdShortcuts();
            } else if (event.key === 'Escape' && filterPanel && !filterPanel.classList.contains('is-collapsed')) {
                filterPanel.classList.add('is-collapsed');
                if (filterToggle) filterToggle.setAttribute('aria-expanded', 'false');
            }
        });
    }
}
