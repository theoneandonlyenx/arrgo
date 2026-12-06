import { afterEach, expect, spyOn, test } from 'bun:test';
import { API } from '../../services/api';
import { parseDelay } from './Availability';
import type { SettingsAvailability } from './Availability';

await import('./Availability');

const spies: { mockRestore(): void }[] = [];
afterEach(() => { document.body.innerHTML = ''; spies.splice(0).forEach(s => s.mockRestore()); });

const settle = async (el: SettingsAvailability) => { for (let i = 0; i < 3; i++) { await new Promise(r => setTimeout(r, 0)); await el.updateComplete; } };

async function mount(load: () => Promise<{ delayDays: number }>) {
    spies.push(spyOn(API.settings, 'availability').mockImplementation(load));
    const el = document.createElement('settings-availability') as SettingsAvailability;
    document.body.appendChild(el);
    await settle(el);
    return el;
}

const input = (el: SettingsAvailability) => el.shadowRoot!.querySelector('input') as HTMLInputElement;
const type = async (el: SettingsAvailability, value: string) => {
    input(el).value = value;
    input(el).dispatchEvent(new Event('input'));
    await el.updateComplete;
};

test('parseDelay accepts whole days from 0 to 365', () => {
    expect(parseDelay(' 0 ')).toEqual({ days: 0 });
    expect(parseDelay('365')).toEqual({ days: 365 });
    expect(parseDelay('366')).toEqual({ error: 'Use 365 days or fewer.' });
    for (const bad of ['', '-1', '1.5', 'ten']) expect(parseDelay(bad)).toEqual({ error: 'Enter a whole number of days.' });
});

test('loads the delay, rejects out-of-range values without saving, then saves a valid one', async () => {
    const el = await mount(async () => ({ delayDays: 7 }));
    expect(input(el).value).toBe('7');
    const save = spyOn(API.settings, 'saveAvailability').mockImplementation(async delayDays => ({ delayDays }));
    spies.push(save);

    await type(el, '400');
    await el.save();
    await el.updateComplete;
    expect(save).not.toHaveBeenCalled();
    expect(el.shadowRoot!.querySelector('[role="alert"]')?.textContent).toBe('Use 365 days or fewer.');

    await type(el, '14');
    await el.save();
    await el.updateComplete;
    expect(save).toHaveBeenCalledWith(14);
    expect(el.shadowRoot!.querySelector('[role="status"]')?.textContent).toBe('Saved.');
    expect(el.dirty).toBe(false);
});

test('a failed load offers a retry, and a failed save says why', async () => {
    const el = await mount(async () => { throw new Error('down'); });
    const state = el.shadowRoot!.querySelector('ds-state')!;
    expect(state.getAttribute('kind')).toBe('error');
    expect(state.querySelector('button')?.textContent).toBe('Try again');

    (API.settings.availability as any).mockImplementation(async () => ({ delayDays: 0 }));
    state.querySelector('button')!.click();
    await settle(el);
    spies.push(spyOn(API.settings, 'saveAvailability').mockImplementation(async () => { throw new Error('{"message":"delayDays must be between 0 and 365"}'); }));
    await type(el, '3');
    await el.save();
    await el.updateComplete;
    expect(el.shadowRoot!.querySelector('[role="alert"]')?.textContent).toBe('delayDays must be between 0 and 365');
});
