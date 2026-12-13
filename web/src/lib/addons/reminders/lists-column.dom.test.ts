import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Api } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import type { RemindersFiles } from './files-port.ts';
import { openLinkReminderDialog } from './link-reminder.ts';
import { createMockRemindersApi } from './mock.ts';
import Host from './RemindersHost.test-host.svelte';
import type { ReminderListInfo, RemindersApi } from './types';

vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/*
 * The column of lists of the Reminders screen, over the in-memory API: the two
 * groups, a click on a list that filters by it, the box that hides one, the
 * choice of list in the forms, a reminder of a list shared to read, and the
 * reminders a file can be linked to.
 */
const NOW = new Date(2026, 10, 19, 10, 0);
const files: RemindersFiles = { api: {} as Api, open: async () => {} };

let api: RemindersApi;
let instance: object | null = null;
const realMatchMedia = window.matchMedia;

/** A wide window (1024 px): the column sits at the left instead of in a drawer. */
beforeEach(() => {
	window.matchMedia = ((query: string) => ({
		matches: query.includes('min-width: 1024px'),
		media: query,
		addEventListener: () => {},
		removeEventListener: () => {},
		addListener: () => {},
		removeListener: () => {},
		dispatchEvent: () => false,
		onchange: null
	})) as unknown as typeof window.matchMedia;
});

async function settle(ms = 0) {
	for (let i = 0; i < 4; i++) {
		await new Promise((resolve) => setTimeout(resolve, ms));
		flushSync();
	}
}

async function show(initial = '') {
	instance = mount(Host, {
		target: document.body,
		props: { api, files, now: () => NOW, initial }
	});
	await settle(5);
}

afterEach(async () => {
	window.matchMedia = realMatchMedia;
	if (instance) await unmount(instance);
	instance = null;
	document.body.innerHTML = '';
});

const titles = () =>
	[...document.querySelectorAll<HTMLElement>('[data-reminder]')].map((b) =>
		b.querySelector('span')!.textContent!.trim()
	);
const row = (id: string) => document.querySelector<HTMLElement>(`[data-collection="${id}"]`)!;
const buttonNamed = (root: ParentNode, name: string) =>
	[...root.querySelectorAll<HTMLButtonElement>('button')].find(
		(b) => b.textContent?.trim() === name || b.getAttribute('aria-label') === name
	);
const nameButton = (id: string) =>
	row(id).querySelector<HTMLButtonElement>('button[aria-current], button.min-h-9')!;

describe('the column of lists', () => {
	beforeEach(async () => {
		api = createMockRemindersApi({ now: () => NOW, empty: true });
		await api.createReminder({ title: 'Appeler' });
		await api.createReminder({ title: 'Pain', listId: 'l2' });
	});

	it('has "My lists" and "Shared with me", the owner under a shared one', async () => {
		await show();
		const mine = document.querySelector('[aria-labelledby="collections-mine-list"]')!;
		const shared = document.querySelector('[aria-labelledby="collections-shared-list"]')!;
		expect(mine.textContent).toContain(m.lists_mine());
		expect(mine.textContent).toContain('Courses');
		// The list of before 1.9.0, never named, shows "Reminders".
		expect(row('l1').textContent).toContain(m.lists_default_name());
		expect(shared.textContent).toContain('Maison');
		expect(row('l3').textContent).toContain('sam');
	});

	it('filters by a list when its name is clicked, and goes back with "All lists"', async () => {
		await show();
		expect(titles().sort()).toEqual(['Appeler', 'Pain']);
		const spy = vi.spyOn(api, 'listReminders');
		nameButton('l2').click();
		await settle(5);
		expect(spy.mock.calls.at(-1)![0]).toMatchObject({ listId: 'l2' });
		expect(titles()).toEqual(['Pain']);
		buttonNamed(document.body, m.lists_all())!.click();
		await settle(5);
		expect(spy.mock.calls.at(-1)![0]).not.toHaveProperty('listId');
		expect(titles().sort()).toEqual(['Appeler', 'Pain']);
	});

	it('counts the list looked at, and every list again with "All lists"', async () => {
		await show();
		const todo = () => document.querySelector('[data-list="todo"] span')!.textContent!.trim();
		expect(todo()).toBe('2');
		const spy = vi.spyOn(api, 'summary');
		nameButton('l2').click();
		await settle(5);
		expect(spy.mock.calls.at(-1)![1]).toBe('l2');
		expect(todo()).toBe('1');
		buttonNamed(document.body, m.lists_all())!.click();
		await settle(5);
		expect(spy.mock.calls.at(-1)![1]).toBeUndefined();
		expect(todo()).toBe('2');
	});

	it('drops the reminders of a list hidden with its box, at once', async () => {
		await show();
		row('l2').querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
		await settle(5);
		expect(titles()).toEqual(['Appeler']);
	});

	it('offers a new reminder the lists it may be added to, on the one looked at', async () => {
		await show();
		nameButton('l2').click();
		await settle(5);
		buttonNamed(document.body, m.reminders_new())!.click();
		await settle(5);
		const select = document.querySelector<HTMLSelectElement>('#new-list')!;
		expect([...select.options].map((o) => o.value)).toEqual(['l1', 'l2']);
		expect(select.value).toBe('l2');
	});
});

describe('a reminder of a list shared to read', () => {
	beforeEach(() => {
		api = createMockRemindersApi({ now: () => NOW });
	});

	it('opens in read-only, with who shares it, and without Save, Delete or "Link a file"', async () => {
		const [shared] = (await api.listReminders({ listId: 'l3' })).reminders;
		await show(shared.id);
		const detail = document.querySelector<HTMLElement>('[data-slot="reminder-detail"]')!;
		expect(detail.querySelector('[data-slot="reminder-read-only"]')?.textContent).toBe(
			m.lists_read_only({ owner: 'sam' })
		);
		expect(detail.querySelector<HTMLFieldSetElement>('fieldset')!.disabled).toBe(true);
		expect(buttonNamed(detail, m.action_save())).toBeUndefined();
		expect(buttonNamed(detail, m.reminders_delete())).toBeUndefined();
		expect(buttonNamed(detail, m.reminders_links_add())).toBeUndefined();
	});

	it('opens one of your own with its buttons', async () => {
		const [own] = (await api.listReminders({ listId: 'l1' })).reminders;
		await show(own.id);
		const detail = document.querySelector<HTMLElement>('[data-slot="reminder-detail"]')!;
		expect(detail.querySelector('[data-slot="reminder-read-only"]')).toBeNull();
		expect(buttonNamed(detail, m.action_save())).toBeDefined();
		expect(buttonNamed(detail, m.reminders_links_add())).toBeDefined();
	});

	it('is not offered to link a file to: only the owner may', async () => {
		const mine = (await api.listReminders({ listId: 'l1' })).reminders.map((r) => r.title);
		const theirs = (await api.listReminders({ listId: 'l3' })).reminders.map((r) => r.title);
		expect(theirs.length).toBeGreaterThan(0);
		void openLinkReminderDialog({ nodeId: 'doc', name: 'plan.txt' }, api);
		await settle(10);
		const dialog = document.querySelector<HTMLElement>(
			'[data-slot="dialog-content"][data-state="open"]'
		)!;
		const offered = [...dialog.querySelectorAll<HTMLElement>('[data-reminder]')].map((b) =>
			b.textContent!.trim()
		);
		for (const title of theirs) expect(offered.join('|')).not.toContain(title);
		expect(offered.join('|')).toContain(mine[0]);
	});
});

describe('the done circle of a reminder', () => {
	beforeEach(() => {
		api = createMockRemindersApi({ now: () => NOW });
	});

	const circle = (title: string) =>
		[...document.querySelectorAll<HTMLButtonElement>('button[role="checkbox"]')].find((b) =>
			(
				[m.reminders_mark_done({ title }), m.reminders_mark_todo({ title })] as string[]
			).includes(b.getAttribute('aria-label') ?? '')
		)!;

	it('is off for a reminder of a list shared to read: the server would refuse it', async () => {
		const [shared] = (await api.listReminders({ listId: 'l3' })).reminders;
		const [own] = (await api.listReminders({ listId: 'l1' })).reminders;
		const update = vi.spyOn(api, 'updateReminder');
		await show();
		expect(circle(shared.title).disabled).toBe(true);
		circle(shared.title).click();
		await settle(5);
		expect(update).not.toHaveBeenCalled();
		expect(circle(own.title).disabled).toBe(false);
		circle(own.title).click();
		await settle(5);
		expect(update).toHaveBeenCalledTimes(1);
	});
});

describe('the list of a reminder that may be moved', () => {
	it('offers only the lists of the same owner, where the person may add', async () => {
		const base = createMockRemindersApi({ now: () => NOW });
		const edit = (r: { listId: string }) =>
			r.listId === 'l3' ? { level: 'edit' as const } : {};
		const listOf = (id: string, owner: { id: number; name: string }): ReminderListInfo => ({
			id,
			name: id,
			legacy: false,
			colour: 'blue',
			level: 'edit' as const,
			owner,
			hidden: false,
			myColour: null,
			ordering: 5,
			shared: 0
		});
		api = {
			...base,
			lists: async () => {
				const { lists } = await base.lists();
				return {
					lists: [
						...lists.map((l) => (l.id === 'l3' ? { ...l, level: 'edit' as const } : l)),
						listOf('l4', { id: 2, name: 'sam' }),
						listOf('l5', { id: 3, name: 'kim' })
					]
				};
			},
			getReminder: async (id) => {
				const r = await base.getReminder(id);
				return { ...r, ...edit(r) };
			}
		};
		const [shared] = (await base.listReminders({ listId: 'l3' })).reminders;
		await show(shared.id);
		const select = document.querySelector<HTMLSelectElement>('[data-slot="reminder-list"]')!;
		expect([...select.options].map((o) => o.value)).toEqual(['l3', 'l4']);
	});
});
