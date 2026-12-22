// The live-update stream: a server-sent event stream (/api/events) that says
// which version of the stored data the server has. What to do about a new one
// is freshness.js's business.
//
// Only a tab someone can see holds a connection. A browser opens at most six to
// one server under HTTP/1.1, over all its tabs, so streams left open in
// background tabs would stop the dashboard loading at all.

const STREAM_SILENCE_MS = 70000; // the server is heard from every 25s
const STREAM_HIDDEN_MS = 10000;  // flicking between tabs keeps the stream
const STREAM_RETRY_MS = 5000;
const STREAM_RETRY_MAX_MS = 300000;

// A random name for this browser, so the server can leave it connections to
// load pages with. It identifies nobody and is not stored by the server.
function streamBrowserId() {
    const fresh = () => Math.random().toString(36).slice(2, 14);
    try {
        let id = localStorage.getItem('dashd:browser');
        if (!id) {
            id = fresh();
            localStorage.setItem('dashd:browser', id);
        }
        return id;
    } catch (_) {
        return fresh();
    }
}

// openLiveStream calls onVersion with the server's data version when connected,
// after every change and on each heartbeat. The returned live() is false while
// no stream is delivering: unsupported, refused, held back by a proxy, or down.
export function openLiveStream(onVersion) {
    if (typeof EventSource !== 'function') return { live: () => false };
    let source = null;
    let live = false;
    let silence = null;
    let retry = null;
    let hiding = null;
    let delay = STREAM_RETRY_MS;
    const hidden = () => document.visibilityState === 'hidden';

    function drop() {
        clearTimeout(silence);
        clearTimeout(retry);
        if (source) source.close();
        source = null;
        live = false;
    }
    function tryLater() {
        drop();
        if (hidden()) return; // reconnects when the tab is shown
        // Spread out, so a server that comes back is not met by everyone at once.
        retry = setTimeout(connect, delay * (1 + Math.random() / 2));
        delay = Math.min(delay * 2, STREAM_RETRY_MAX_MS);
    }
    function listen() {
        clearTimeout(silence);
        silence = setTimeout(tryLater, STREAM_SILENCE_MS);
    }
    function connect() {
        if (source || hidden()) return;
        clearTimeout(retry);
        source = new EventSource('/api/events?browser=' + encodeURIComponent(streamBrowserId()));
        source.onmessage = event => {
            live = true;
            delay = STREAM_RETRY_MS;
            listen();
            onVersion(event.data);
        };
        source.onerror = () => {
            live = false;
            // A dropped connection the browser reopens itself. Refused (signed
            // out, too many tabs, an error from a proxy), it gives up.
            if (source && source.readyState === 2) tryLater();
        };
        listen();
    }

    document.addEventListener('visibilitychange', () => {
        clearTimeout(hiding);
        if (hidden()) {
            hiding = setTimeout(drop, STREAM_HIDDEN_MS);
        } else if (!source) {
            delay = STREAM_RETRY_MS;
            connect();
        }
    });
    if (window.addEventListener) {
        // Closed before the next page needs the connection, and reopened when
        // the browser's back button revives this one.
        window.addEventListener('pagehide', drop);
        window.addEventListener('pageshow', event => { if (event.persisted) connect(); });
    }
    connect();
    return { live: () => live };
}
