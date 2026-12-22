// Flags new data on the Refresh button.

export function setupFreshness() {
    // Subtle /healthz check every 60s while visible to flag new data on Refresh
    let initialCalls = null; // the first answer, whatever the filter shows
    const reloadBtn = document.querySelector ? document.querySelector('.topbar [data-reload]') : null;
    if (reloadBtn && typeof fetch === 'function' && typeof setInterval === 'function') {
        setInterval(() => {
            if (document.visibilityState && document.visibilityState !== 'visible') return;
            fetch('/healthz', { cache: 'no-store' })
                .then(r => r.ok ? r.json() : null)
                .then(h => {
                    if (!h || typeof h.calls !== 'number') return;
                    if (initialCalls === null) initialCalls = h.calls;
                    if (h.calls > initialCalls) {
                        reloadBtn.textContent = 'Refresh (new data)';
                        reloadBtn.classList.add('has-new-data');
                    }
                })
                .catch(() => {});
        }, 60000);
    }
}
