import { beforeEach, describe, expect, test } from 'bun:test';
import { applyTheme, currentTheme, setTheme } from './theme';

describe('theme', () => {
    beforeEach(() => { window.localStorage.clear(); delete document.documentElement.dataset.theme; });

    test('a saved choice wins and is applied to the page', () => {
        setTheme('dark');
        expect(window.localStorage.getItem('arrgo-theme')).toBe('dark');
        expect(document.documentElement.dataset.theme).toBe('dark');
        expect(currentTheme()).toBe('dark');
    });

    test('applyTheme alone does not save anything', () => {
        applyTheme('dark');
        expect(window.localStorage.getItem('arrgo-theme')).toBeNull();
    });

    test('toggling back to light persists too', () => {
        setTheme('dark');
        setTheme('light');
        expect(currentTheme()).toBe('light');
    });
});
