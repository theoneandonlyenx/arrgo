// Import this once, first, in the dashboard entry so the page never flashes.
const KEY = 'arrgo-theme';
export type Theme = 'light' | 'dark';

export function currentTheme(): Theme {
    let saved: string | null = null;
    try { saved = window.localStorage.getItem(KEY); } catch { /* storage blocked: follow the OS */ }
    if (saved === 'light' || saved === 'dark') return saved;
    return typeof matchMedia === 'function' && matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

export function applyTheme(theme: Theme) {
    document.documentElement.dataset.theme = theme;
}

export function setTheme(theme: Theme) {
    try { window.localStorage.setItem(KEY, theme); } catch { /* still applies for this visit */ }
    applyTheme(theme);
    window.dispatchEvent(new CustomEvent('theme-change', { detail: theme }));
}

applyTheme(currentTheme());
