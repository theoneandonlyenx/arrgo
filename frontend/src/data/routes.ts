// Views build links only through these, never by hand.
export const routes = {
    home: '#home',
    library: (kind: 'movies' | 'shows' = 'movies') => `#library/${kind}`,
    libraryImport: '#library/import',
    movie: (id: number) => `#movie/${id}`,
    show: (id: number) => `#show/${id}`,
    activity: '#activity',
    logs: '#activity/logs',
    settings: (section = '') => (section ? `#settings/${section}` : '#settings'),
} as const;

export type Destination = 'home' | 'library' | 'activity' | 'settings';

export function destinationOf(route: string): Destination {
    const head = route.split('/')[0];
    if (head === 'library' || head === 'movie' || head === 'show') return 'library';
    if (head === 'activity') return 'activity';
    if (head === 'settings') return 'settings';
    return 'home';
}
