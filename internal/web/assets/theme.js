// Theme toggle (dark default, light optional).

// The browser's own bars, and an installed app's, take the page's background:
// --bg-primary in dashboard.css.
const THEME_COLORS = { dark: '#0d1117', light: '#f6f8fa' };

export function setupTheme() {
    const themeBtn = document.getElementById('theme-toggle');
    function applyTheme(theme) {
        if (document.documentElement && document.documentElement.setAttribute) {
            if (theme === 'light') {
                document.documentElement.setAttribute('data-theme', 'light');
            } else {
                document.documentElement.removeAttribute('data-theme');
            }
        }
        const meta = document.querySelector ? document.querySelector('meta[name="theme-color"]') : null;
        if (meta && meta.setAttribute) meta.setAttribute('content', THEME_COLORS[theme === 'light' ? 'light' : 'dark']);
        if (themeBtn) {
            themeBtn.textContent = theme === 'light' ? '☾' : '☀';
            themeBtn.title = theme === 'light' ? 'Switch to dark theme' : 'Switch to light theme';
        }
    }
    let savedTheme = 'dark';
    try {
        savedTheme = localStorage.getItem('dashd:theme') || 'dark';
    } catch (_) {}
    applyTheme(savedTheme);
    if (themeBtn && themeBtn.addEventListener) {
        themeBtn.addEventListener('click', () => {
            savedTheme = savedTheme === 'light' ? 'dark' : 'light';
            try { localStorage.setItem('dashd:theme', savedTheme); } catch (_) {}
            applyTheme(savedTheme);
        });
    }
}
