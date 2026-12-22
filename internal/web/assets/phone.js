// The small-screen limits page (/limits), which an installed dashd opens on.
//
// The server renders the figures. This keeps them current while the page is on
// screen, and when a phone brings the app back from the background, by fetching
// the page again and swapping them in. Nothing is stored: when dashd cannot be
// reached the last figures stay, marked with their time.

import { setupTheme } from './theme.js';

const PHONE_REFRESH_MS = 60000;

function setupPhoneRefresh() {
    const figures = document.getElementById('phone-figures');
    const stale = document.getElementById('phone-stale');
    const button = document.getElementById('phone-refresh');
    let loading = false;

    async function refresh() {
        if (loading) return;
        loading = true;
        button.disabled = true;
        try {
            const resp = await fetch('/limits', { headers: { Accept: 'text/html' }, cache: 'no-store' });
            // The sign-in ended: go to the sign-in page, which returns here.
            if (resp.redirected) { location.reload(); return; }
            if (!resp.ok) throw new Error('status ' + resp.status);
            const next = new DOMParser().parseFromString(await resp.text(), 'text/html').getElementById('phone-figures');
            if (!next) throw new Error('unexpected page');
            figures.replaceChildren(...next.childNodes);
            figures.dataset.updated = next.dataset.updated;
            stale.hidden = true;
        } catch (_) {
            stale.textContent = 'Can’t reach dashd. These figures are from ' + figures.dataset.updated + '.';
            stale.hidden = false;
        } finally {
            loading = false;
            button.disabled = false;
        }
    }

    button.addEventListener('click', refresh);
    window.addEventListener('online', refresh);
    document.addEventListener('visibilitychange', () => {
        if (document.visibilityState === 'visible') refresh();
    });
    setInterval(() => {
        if (document.visibilityState === 'visible') refresh();
    }, PHONE_REFRESH_MS);
}

setupTheme();
setupPhoneRefresh();
