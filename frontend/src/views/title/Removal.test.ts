import { afterEach, expect, test } from 'bun:test';
import { buttonWith, deepOne, deepText, mockFetch, plain, restoreFetch, settle } from './test-helpers';

const { MovieRemoval, optionsOf, DEFAULT_CHOICE, effectText } = await import('./Removal');
type El = InstanceType<typeof MovieRemoval>;

console.error = () => {};
let el: El | undefined;
afterEach(() => { el?.remove(); el = undefined; restoreFetch(); });

const preview = { id: 9, confirmationToken: 'tok-123', state: 'previewed', effects: [{ effect: 'unmonitor', state: 'pending' }, { effect: 'delete_library_file', state: 'pending' }, { effect: 'tombstone_movie', state: 'pending' }] };

async function open(routes: Parameters<typeof mockFetch>[0]) {
    const calls = mockFetch(routes);
    el = document.createElement('movie-removal') as El;
    el.movieId = 12;
    document.body.append(el);
    await settle(el);
    el.show();
    await settle(el);
    return calls;
}

test('defaults remove everything: ArrGo, files and Seerr', () => {
    expect(optionsOf(DEFAULT_CHOICE)).toEqual({
        cancelSeerrRequest: true, cancelFulfillment: true, unmonitor: true, stopAttempt: true, tombstoneMovie: true, deletePartialData: true, deleteLibraryFile: true,
    });
    expect(optionsOf({ seerr: false, forget: true, files: true }).cancelSeerrRequest).toBe(false);
    expect(effectText('delete_library_file')).toBe('Delete the movie file and its download, freeing the disk space.');
});

test('review shows the server preview, and only the confirm sends its token', async () => {
    const calls = await open([
        ['POST', /\/movie\/12\/removal-preview$/, preview],
        ['POST', /removal-operations\/9\/execute$/, { ...preview, state: 'completed', effects: preview.effects.map(e => ({ ...e, state: 'complete' })) }],
    ]);
    let removed = 0;
    el!.addEventListener('removed', () => removed++);
    buttonWith(el!.shadowRoot!, 'Review')!.click();
    await settle(el);
    expect(calls.find(c => c.url.endsWith('removal-preview'))?.body).toMatchObject({ deleteLibraryFile: true, cancelSeerrRequest: true });
    expect(deepText(el!.shadowRoot!)).toContain('Delete the movie file and its download, freeing the disk space.');
    expect(calls.some(c => c.url.includes('execute'))).toBe(false);
    buttonWith(el!.shadowRoot!, 'Remove')!.click();
    await settle(el);
    expect(calls.find(c => c.url.includes('execute'))?.body).toEqual({ confirmationToken: 'tok-123' });
    expect(removed).toBe(1);
});

test('remote effects still pending are reported, not assumed done', async () => {
    await open([
        ['POST', /removal-preview$/, preview],
        ['POST', /execute$/, { ...preview, state: 'executing', effects: [{ effect: 'unmonitor', state: 'complete' }, { effect: 'cancel_seerr_request', state: 'pending' }] }],
    ]);
    buttonWith(el!.shadowRoot!, 'Review')!.click();
    await settle(el);
    buttonWith(el!.shadowRoot!, 'Remove')!.click();
    await settle(el);
    const text = deepText(el!.shadowRoot!);
    expect(text).toContain('Remove it from Seerr. Waiting');
    expect(text).toContain('still waiting and will be retried');
});

test('failures say nothing was assumed, and an empty choice cannot be reviewed', async () => {
    await open([['POST', /removal-preview$/, plain('boom', 500)]]);
    buttonWith(el!.shadowRoot!, 'Review')!.click();
    await settle(el);
    expect(deepText(el!.shadowRoot!)).toContain('Could not prepare the removal. Nothing was changed.');
    for (const box of el!.shadowRoot!.querySelectorAll('input[type="checkbox"]') as NodeListOf<HTMLInputElement>) {
        if (box.checked) { box.checked = false; box.dispatchEvent(new Event('change')); }
    }
    await settle(el);
    expect((buttonWith(el!.shadowRoot!, 'Review') as HTMLButtonElement).disabled).toBe(true);
    expect(deepOne(el!.shadowRoot!, 'ds-sheet')).not.toBeNull();
});

test('an execute failure keeps the review open for another try', async () => {
    await open([['POST', /removal-preview$/, preview], ['POST', /execute$/, plain('nope', 500)]]);
    buttonWith(el!.shadowRoot!, 'Review')!.click();
    await settle(el);
    buttonWith(el!.shadowRoot!, 'Remove')!.click();
    await settle(el);
    expect(deepText(el!.shadowRoot!)).toContain('The removal did not finish.');
    expect(buttonWith(el!.shadowRoot!, 'Remove')).toBeDefined();
});
