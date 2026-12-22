// Dismissing and snoozing insight cards.

export function setupInsights() {
    // Dismissible info/tip insight cards (persisted in localStorage)
    let dismissedInsights = [];
    try {
        dismissedInsights = JSON.parse(localStorage.getItem('dashd:dismissed-insights') || '[]') || [];
    } catch (_) {}
    // Warnings come back: they are snoozed for a week, never dismissed for good.
    let snoozed = {};
    try { snoozed = JSON.parse(localStorage.getItem('dashd:snoozed-insights') || '{}') || {}; } catch (_) {}
    function hideInsights() {
        if (!document.querySelectorAll) return;
        document.querySelectorAll('[data-insight-id]').forEach(card => {
            const id = card.dataset.insightId;
            if (dismissedInsights.indexOf(id) !== -1 || Number(snoozed[id]) > Date.now()) {
                card.classList.add('is-hidden');
            }
        });
    }
    hideInsights();
    window.dashdHideInsights = hideInsights;
    if (document.addEventListener) {
        document.addEventListener('click', event => {
            const snooze = event.target.closest('[data-snooze-insight]');
            if (snooze) {
                snoozed[snooze.dataset.snoozeInsight] = Date.now() + 7 * 86400e3;
                try { localStorage.setItem('dashd:snoozed-insights', JSON.stringify(snoozed)); } catch (_) {}
                hideInsights();
                if (typeof window.showDashdToast === 'function') window.showDashdToast('Snoozed for 7 days');
                return;
            }
            const btn = event.target.closest('[data-dismiss-insight]');
            if (!btn) return;
            const id = btn.dataset.dismissInsight;
            if (id && dismissedInsights.indexOf(id) === -1) {
                dismissedInsights.push(id);
                try { localStorage.setItem('dashd:dismissed-insights', JSON.stringify(dismissedInsights)); } catch (_) {}
            }
            if (document.querySelectorAll) {
                document.querySelectorAll('[data-insight-id]').forEach(card => {
                    if (card.dataset.insightId === id) card.classList.add('is-hidden');
                });
            }
        });
    }
}
