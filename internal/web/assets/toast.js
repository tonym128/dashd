// The toast. Everything else reaches it as window.showDashdToast.

export function setupToast() {
    const toastEl = document.getElementById('toast');
    let toastTimer = null;
    function showToast(msg) {
        if (!toastEl) return;
        toastEl.textContent = msg;
        toastEl.classList.add('is-visible');
        clearTimeout(toastTimer);
        toastTimer = setTimeout(() => toastEl.classList.remove('is-visible'), 2200);
    }
    if (typeof window !== 'undefined') {
        window.showDashdToast = showToast;
    }
}
