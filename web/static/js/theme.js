// ===================================================================
// theme.js — Dark/light theme, shared by every page
// ===================================================================
// The chosen theme is kept in localStorage. Pages with a Monaco editor
// define setEditorTheme (editor.js); it's called when it exists.
// ===================================================================

const THEME_KEY = 'pyplayground_theme';

/** Apply a theme ('dark' or 'light') to the page, its icons and the editor. */
function applyTheme(theme) {
    document.documentElement.setAttribute('data-theme', theme);

    const darkIcon = document.getElementById('theme-icon-dark');
    const lightIcon = document.getElementById('theme-icon-light');
    if (darkIcon) darkIcon.style.display = theme === 'dark' ? 'block' : 'none';
    if (lightIcon) lightIcon.style.display = theme === 'light' ? 'block' : 'none';

    if (typeof setEditorTheme === 'function') setEditorTheme(theme);
}

function toggleTheme() {
    const current = document.documentElement.getAttribute('data-theme');
    const next = current === 'dark' ? 'light' : 'dark';
    applyTheme(next);
    try {
        localStorage.setItem(THEME_KEY, next);
    } catch (err) {
        // Storage can be blocked (e.g. in some iframes); the theme still changes.
    }
}

/** Apply the saved theme, if any. */
function restoreTheme() {
    let saved = null;
    try {
        saved = localStorage.getItem(THEME_KEY);
    } catch (err) {
        // No saved theme available
    }
    if (saved === 'dark' || saved === 'light') applyTheme(saved);
}

/** Wire the navbar's theme button. */
function initThemeToggle() {
    const button = document.getElementById('theme-toggle');
    if (button) button.addEventListener('click', toggleTheme);
}
