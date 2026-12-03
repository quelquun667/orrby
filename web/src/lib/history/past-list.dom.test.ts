import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { HistoryItem } from './contract.ts';
import PastList from './PastList.svelte';
import { fadeMs } from './motion.ts';
import { rowOf, rowsOf, liveRows, canRestoreRow } from './past-rows.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';
import { dayLabel } from './timeline.ts';

/*
 * A folder as it was: what was deleted since comes back with its note, what
 * was renamed since says its new name, and only an item that is no longer as
 * it was (and can be brought back) has a "Restore".
 */
const item = (id: string, name: string, over: Partial<HistoryItem> = {}): HistoryItem => ({
	id,
	spaceId: 1,
	parentId: null,
	name,
	isDir: false,
	size: 2048,
	mime: 'text/plain',
	createdAt: '2026-11-01T10:00:00Z',
	modifiedAt: '2026-11-10T10:00:00Z',
	thumbnail: 'none',
	now: 'same',
	restorable: true,
	...over
});

const AT = Date.UTC(2026, 10, 16, 12) / 1000;
const DAY = dayLabel(AT, getLocale());
let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.unstubAllGlobals();
});

function render(items: HistoryItem[], props: { canRestore?: boolean } = {}) {
	const onrestore = vi.fn();
	const onopen = vi.fn();
	mounted.push(
		mount(PastList, {
			target: document.body,
			props: {
				at: AT,
				rows: rowsOf({ at: AT, floor: 0, folder: null, path: [], items, addedSince: [] }),
				canRestore: props.canRestore ?? true,
				onrestore,
				onopen
			}
		})
	);
	flushSync();
	return { onrestore, onopen };
}

const rows = () => [...document.querySelectorAll<HTMLElement>('[data-testid="past-row"]')];
const note = (row: HTMLElement) =>
	row.querySelector('[data-testid="past-state"]')?.textContent?.trim();
const restoreButton = (row: HTMLElement) =>
	row.querySelector<HTMLButtonElement>(
		'button[aria-label^="' + m.history_restore_named({ name: '' }).slice(0, 5) + '"]'
	);

describe('an item that is elsewhere now', () => {
	it('says it is out of reach, tells no current name, and offers no restore of its own', () => {
		render([item('x', 'secret-then.txt', { now: 'elsewhere' })]);
		const [row] = rows();
		expect(note(row)).toBe(m.history_state_elsewhere());
		expect(restoreButton(row)).toBeNull();
	});
});

describe('the rows of a past', () => {
	const items = [
		item('a', 'kept.txt'),
		item('b', 'back.txt', { now: 'trashed' }),
		item('c', 'new-name.txt', { now: 'renamed', nowName: 'newer.txt' }),
		item('d', 'lost.txt', { now: 'gone', restorable: false }),
		item('e', 'gone-but-kept.txt', { now: 'gone' }),
		item('f', 'edited.txt', { now: 'content' })
	];

	it('writes under each item what it has become', () => {
		render(items);
		const [a, b, c, d, e, f] = rows();
		expect(note(a)).toBeUndefined();
		expect(note(b)).toBe(m.history_state_trashed({ date: DAY }));
		expect(note(c)).toBe(m.history_state_renamed({ date: DAY, name: 'newer.txt' }));
		expect(note(d)).toBe(m.history_state_gone_lost());
		expect(note(e)).toBe(m.history_state_gone());
		expect(note(f)).toBe(m.history_state_content({ date: DAY }));
		expect(c.textContent).toContain('new-name.txt');
	});

	it('greys an item whose content is gone and gives it no Restore', () => {
		render(items);
		const [, , , lost] = rows();
		expect(lost.className).toContain('opacity-60');
		expect(lost.querySelector('button')).toBeNull();
	});

	it('has a Restore only on items that changed and can come back', () => {
		render(items);
		const withButton = rows().map((row) => row.querySelector('button') !== null);
		expect(withButton).toEqual([false, true, true, false, true, true]);
	});

	it('leaves Restore out for a reader', () => {
		render(items, { canRestore: false });
		expect(rows().every((row) => row.querySelector('button') === null)).toBe(true);
	});

	it('asks to restore the row it was clicked on', () => {
		const { onrestore } = render(items);
		rows()[1].querySelector('button')!.click();
		expect(onrestore).toHaveBeenCalledOnce();
		expect(onrestore.mock.calls[0][0].entry.id).toBe('b');
	});

	it('opens a folder from its name', () => {
		const { onopen } = render([item('x', 'Projets', { isDir: true, mime: '', size: 0 })]);
		rows()[0].querySelector<HTMLButtonElement>('button')!.click();
		expect(onopen.mock.calls[0][0].entry.id).toBe('x');
	});

	it('says so when the folder was empty', () => {
		render([]);
		expect(document.body.textContent).toContain(m.history_empty_at());
	});
});

describe('the pure side of the rows', () => {
	it('knows which rows can be restored and which are live', () => {
		expect(canRestoreRow(rowOf(item('a', 'a', { now: 'same' })))).toBe(false);
		expect(canRestoreRow(rowOf(item('a', 'a', { now: 'trashed' })))).toBe(true);
		expect(canRestoreRow(rowOf(item('a', 'a', { now: 'gone', restorable: false })))).toBe(
			false
		);
		const live = liveRows([rowOf(item('a', 'a')).entry]);
		expect(live[0]).toMatchObject({ now: 'same', restorable: true });
	});
});

describe('motion', () => {
	it('fades for 0 ms when the person asked for less motion, or the list is long', () => {
		expect(fadeMs(false)).toBe(0);
		vi.stubGlobal('matchMedia', (query: string) => ({ matches: query.includes('reduce') }));
		expect(fadeMs(true)).toBe(0);
		vi.stubGlobal('matchMedia', () => ({ matches: false }));
		expect(fadeMs(true)).toBeGreaterThan(0);
	});
});

void restoreButton;

describe('the words of what an item has become', () => {
	it('gives the day in both languages, with no stray gap', () => {
		const fr = { locale: 'fr' } as const;
		const en = { locale: 'en' } as const;
		expect(m.history_state_content({ date: '16 nov.' }, fr)).toBe('Modifié depuis le 16 nov.');
		expect(m.history_state_moved({ date: '16 nov.' }, fr)).toBe('Déplacé depuis le 16 nov.');
		expect(m.history_state_trashed({ date: '16 nov.' }, fr)).toBe(
			'À la corbeille depuis le 16 nov.'
		);
		expect(m.history_state_renamed({ date: '16 nov.', name: 'a.txt' }, fr)).toBe(
			'Renommé depuis le 16 nov. : « a.txt »'
		);
		expect(m.history_state_content({ date: 'Nov 16' }, en)).toBe('Changed since Nov 16');
		expect(m.history_state_moved({ date: 'Nov 16' }, en)).toBe('Moved since Nov 16');
		expect(m.history_state_trashed({ date: 'Nov 16' }, en)).toBe('In the trash since Nov 16');
		expect(m.history_state_renamed({ date: 'Nov 16', name: 'a.txt' }, en)).toBe(
			'Renamed since Nov 16: “a.txt”'
		);
	});
});
