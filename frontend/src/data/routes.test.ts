import { expect, test } from 'bun:test';
import { destinationOf, routes } from './routes';

test('every route belongs to one nav destination', () => {
    expect(destinationOf('home')).toBe('home');
    expect(destinationOf('library/shows')).toBe('library');
    expect(destinationOf('movie/12')).toBe('library');
    expect(destinationOf('show/4')).toBe('library');
    expect(destinationOf('activity/logs')).toBe('activity');
    expect(destinationOf('settings/indexers')).toBe('settings');
});

test('unknown routes fall back to Now', () => {
    expect(destinationOf('nope')).toBe('home');
    expect(destinationOf('')).toBe('home');
});

test('route helpers build hash links', () => {
    expect(routes.movie(7)).toBe('#movie/7');
    expect(routes.library('shows')).toBe('#library/shows');
    expect(routes.libraryImport).toBe('#library/import');
    expect(routes.settings('indexers')).toBe('#settings/indexers');
    expect(routes.settings()).toBe('#settings');
});
