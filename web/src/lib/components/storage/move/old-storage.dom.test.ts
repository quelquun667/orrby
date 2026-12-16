import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { OldStorage, StorageMove } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import OldStorageCard from './OldStorageCard.svelte';
import { button, click, move, old, settle } from './move-fixtures.ts';

/*
 * The storage Orrby left behind: what it says, and that erasing it or
 * forgetting it asks first (the password may come on top of that).
 */
let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
});

function show(oldOver: Partial<OldStorage> = {}, last: StorageMove | null = null) {
	const actions = { onerase: vi.fn(), onforget: vi.fn(), onremind: vi.fn() };
	mounted.push(
		mount(OldStorageCard, {
			target: document.body,
			props: { old: old(oldOver), move: last, ...actions }
		})
	);
	flushSync();
	return actions;
}

const dialogText = () => document.querySelector('[data-slot="dialog-content"]')?.textContent ?? '';

describe('what it says', () => {
	it('names the storage, its size and the date, and warns about going back', () => {
		show();
		const text = document.body.textContent ?? '';
		expect(text).toMatch(/Old storage: Local storage, 112\sGB, kept since /);
		expect(text).toContain(m.move_old_warning());
	});

	it('says why an erase stopped, and the file that is missing', () => {
		show({}, move({ state: 'switched', reason: 'current_incomplete', reasonName: 'a.pdf' }));
		expect(document.body.textContent).toContain(
			m.move_reason_current_incomplete({ name: 'a.pdf' })
		);
	});

	it('says a file is missing, with no gap, when its name is not known', () => {
		show({}, move({ state: 'switched', reason: 'current_incomplete' }));
		expect(document.body.textContent).toContain(m.move_reason_current_incomplete_unnamed());
		expect(document.body.textContent).not.toContain('The file  is');
	});

	it('shows only the progress while the erase runs', () => {
		show({ erasedObjects: 14700 }, move({ state: 'old_deleting' }));
		expect(document.querySelector('[data-testid="old-erase-progress"]')?.textContent).toBe(
			'14,700 / 48,213 objects erased'
		);
		expect(button(m.move_old_erase())).toBeUndefined();
		expect(button(m.move_old_forget())).toBeUndefined();
	});
});

describe('erase asks', () => {
	it('asks first, says what is erased, and erases on the second answer only', async () => {
		const actions = show();
		click(button(m.move_old_erase()));
		await settle();
		expect(actions.onerase).not.toHaveBeenCalled();
		expect(dialogText()).toContain(m.move_old_erase_title());
		expect(dialogText()).toContain(
			m.move_old_erase_text({ where: 'Local storage', objects: '48,213' })
		);
		// A copy of Orrby restored elsewhere on this old storage stops working.
		expect(dialogText()).toContain(m.move_old_erase_restored());
		expect(dialogText()).toMatch(/restored elsewhere .* will stop working/);
		click(button(m.move_old_erase_button()));
		await settle();
		expect(actions.onerase).toHaveBeenCalledOnce();
	});
});

describe('forget asks', () => {
	it('asks first and says the files stay and must be emptied by hand', async () => {
		const actions = show();
		click(button(m.move_old_forget()));
		await settle();
		expect(actions.onforget).not.toHaveBeenCalled();
		expect(dialogText()).toContain('empty that storage by hand');
		click(button(m.move_old_forget_button()));
		await settle();
		expect(actions.onforget).toHaveBeenCalledOnce();
		expect(actions.onerase).not.toHaveBeenCalled();
	});
});

describe('forget after an erase that stopped on a missing file (#125)', () => {
	it('says again which file is missing, and to copy it back before emptying the old storage', async () => {
		show({}, move({ state: 'switched', reason: 'current_incomplete', reasonName: 'a.pdf' }));
		click(button(m.move_old_forget()));
		await settle();
		expect(dialogText()).toContain(m.move_old_forget_missing({ name: 'a.pdf' }));
		expect(dialogText()).toContain('a.pdf');
		expect(dialogText()).toMatch(/copy it back there before you empty the old storage/);
		// The usual words are still there.
		expect(dialogText()).toContain('empty that storage by hand');
	});

	it('says a file is missing even when no name is known', async () => {
		show({}, move({ state: 'switched', reason: 'current_incomplete' }));
		click(button(m.move_old_forget()));
		await settle();
		expect(dialogText()).toContain(m.move_old_forget_missing_unnamed());
	});

	it.each(['erase_failed', 'old_in_use', ''] as const)(
		'adds nothing for another reason (%j)',
		async (reason) => {
			show({}, move({ state: 'switched', reason }));
			click(button(m.move_old_forget()));
			await settle();
			expect(dialogText()).not.toMatch(/copy it back/);
		}
	);
});

describe('remind me', () => {
	it('is offered only after the 30 days', () => {
		show();
		expect(button(m.move_old_remind_later())).toBeUndefined();
	});

	it('asks again later when it is offered', () => {
		const actions = show({ remind: true });
		click(button(m.move_old_remind_later()));
		expect(actions.onremind).toHaveBeenCalledOnce();
	});
});
