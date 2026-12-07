import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Api } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import type { RemindersFiles } from './files-port.ts';
import { openLinkReminderDialog } from './link-reminder.ts';
import { createMockRemindersApi } from './mock.ts';
import Host from './RemindersHost.test-host.svelte';
import type { Due, RemindersApi } from './types';

/*
 * The Reminders screens mounted for real over the in-memory API, on a fixed
 * clock. The in-memory API reads a due date as a UTC wall clock, so `dueOf`
 * writes each moment that way: the tests pass in any time zone.
 */
const NOW = new Date(2026, 10, 19, 10, 0);
const HOUR = 3600_000;

function dueOf(at: Date): Due {
	const iso = at.toISOString();
	return { date: iso.slice(0, 10), time: iso.slice(11, 16), tz: 'UTC' };
}

let api: RemindersApi;
let instance: object | null = null;
const files: RemindersFiles = { api: {} as Api, open: async () => {} };

async function settle(ms = 0) {
	for (let i = 0; i < 4; i++) {
		await new Promise((resolve) => setTimeout(resolve, ms));
		flushSync();
	}
}

async function open(initial = '') {
	instance = mount(Host, {
		target: document.body,
		props: { api, files, now: () => NOW, initial }
	});
	await settle();
}

beforeEach(async () => {
	api = createMockRemindersApi({ now: () => NOW, empty: true });
	await api.createReminder({
		title: 'En retard',
		due: dueOf(new Date(NOW.getTime() - 48 * HOUR))
	});
	await api.createReminder({ title: 'Plus tard', due: dueOf(new Date(NOW.getTime() + HOUR)) });
	await api.createReminder({
		title: 'Dans un mois',
		due: dueOf(new Date(NOW.getTime() + 30 * 24 * HOUR))
	});
	await api.createReminder({ title: 'Sans date' });
});
afterEach(async () => {
	if (instance) await unmount(instance);
	instance = null;
	document.body.innerHTML = '';
});

const titles = () =>
	[...document.querySelectorAll<HTMLElement>('[data-reminder]')].map((b) =>
		b.querySelector('span')!.textContent!.trim()
	);
const listButton = (id: string) =>
	document.querySelector<HTMLButtonElement>(`[data-list="${id}"]`)!;
const buttonNamed = (name: string) =>
	[...document.querySelectorAll<HTMLButtonElement>('button')].find(
		(b) => b.textContent?.trim() === name || b.getAttribute('aria-label') === name
	)!;
const openDialog = () =>
	document.querySelector<HTMLElement>('[data-slot="dialog-content"][data-state="open"]');
const CONTROLS =
	'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), a[href]';
const key = (target: EventTarget, name: string) =>
	target.dispatchEvent(
		new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })
	);

describe('the lists', () => {
	it('shows what is to do, the overdue first, and counts each list', async () => {
		await open();
		expect(titles()).toEqual(['En retard', 'Plus tard', 'Dans un mois', 'Sans date']);
		expect(document.querySelector('[data-group="overdue"]')).not.toBeNull();
		expect(listButton('todo').textContent).toContain('4');
		expect(listButton('today').textContent).toContain('2');
		expect(listButton('scheduled').textContent).toContain('3');
	});

	it('Today holds the overdue reminders and those due before the end of the day', async () => {
		await open();
		listButton('today').click();
		await settle();
		expect(titles()).toEqual(['En retard', 'Plus tard']);
		expect(listButton('today').getAttribute('aria-current')).toBe('page');
	});

	it('marking a reminder done moves it to Done', async () => {
		await open();
		buttonNamed(m.reminders_mark_done({ title: 'En retard' })).click();
		await settle();
		expect(titles()).not.toContain('En retard');
		listButton('done').click();
		await settle();
		expect(titles()).toEqual(['En retard']);
	});

	it('a repeating reminder marked done comes back later and stays to do', async () => {
		await api.createReminder({
			title: 'Chaque jour',
			due: dueOf(new Date(NOW.getTime() - HOUR)),
			repeat: 'daily'
		});
		await open();
		buttonNamed(m.reminders_mark_done({ title: 'Chaque jour' })).click();
		await settle();
		expect(titles()).toContain('Chaque jour');
		const { reminders } = await api.listReminders({ list: 'done' });
		expect(reminders).toEqual([]);
	});

	it('searches the title and the note', async () => {
		await open();
		const box = document.querySelector<HTMLInputElement>('input[type="search"]')!;
		box.value = 'retard';
		box.dispatchEvent(new Event('input', { bubbles: true }));
		await settle(100);
		await settle(200);
		expect(titles()).toEqual(['En retard']);
	});

	it('moves between rows with the arrows, Home and End', async () => {
		await open();
		const rows = [...document.querySelectorAll<HTMLElement>('[data-reminder]')];
		rows[0].focus();
		key(rows[0], 'ArrowDown');
		expect(document.activeElement).toBe(rows[1]);
		key(rows[1], 'End');
		expect(document.activeElement).toBe(rows.at(-1));
		key(rows.at(-1)!, 'ArrowDown');
		expect(document.activeElement).toBe(rows.at(-1));
		key(rows.at(-1)!, 'Home');
		expect(document.activeElement).toBe(rows[0]);
		key(rows[0], 'ArrowUp');
		expect(document.activeElement).toBe(rows[0]);
	});

	it('opens a reminder from its row', async () => {
		await open();
		const row = document.querySelector<HTMLButtonElement>('[data-reminder]')!;
		row.click();
		await settle();
		expect(document.querySelector('[data-slot="reminder-detail"]')).not.toBeNull();
		expect(document.querySelector<HTMLInputElement>('#edit-title')!.value).toBe('En retard');
	});
});

describe('the New reminder dialog', () => {
	async function openNew() {
		await open();
		const opener = buttonNamed(m.reminders_new());
		opener.focus();
		opener.click();
		await settle(10);
		return opener;
	}

	it('puts the focus on its first control, the title', async () => {
		await openNew();
		expect(openDialog()).not.toBeNull();
		expect(document.activeElement).toBe(document.getElementById('new-title'));
	});

	it('keeps Tab inside', async () => {
		const opener = await openNew();
		const dialog = openDialog()!;
		const controls = [...dialog.querySelectorAll<HTMLElement>(CONTROLS)];
		controls.at(-1)!.focus();
		key(controls.at(-1)!, 'Tab');
		await settle(10);
		expect(dialog.contains(document.activeElement)).toBe(true);
		opener.focus();
		await settle(10);
		expect(dialog.contains(document.activeElement)).toBe(true);
	});

	it('gives the focus back to the button when it closes', async () => {
		const opener = await openNew();
		key(document.activeElement!, 'Escape');
		await settle(10);
		expect(openDialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});

	it('creates the reminder and opens it', async () => {
		await openNew();
		const title = document.getElementById('new-title') as HTMLInputElement;
		title.value = 'Appeler Alex';
		title.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		openDialog()!.querySelector('form')!.requestSubmit();
		await settle(10);
		expect(openDialog()).toBeNull();
		expect(titles()).toContain('Appeler Alex');
		expect(document.querySelector<HTMLInputElement>('#edit-title')!.value).toBe('Appeler Alex');
	});
});

describe('the New reminder dialog, with a date and no time', () => {
	it('sends the date with a time of null, not an empty one', async () => {
		const create = vi.spyOn(api, 'createReminder');
		await open();
		const opener = buttonNamed(m.reminders_new());
		opener.click();
		await settle(10);
		const set = async (id: string, value: string) => {
			const input = document.getElementById(id) as HTMLInputElement;
			input.value = value;
			input.dispatchEvent(new Event('input', { bubbles: true }));
			input.dispatchEvent(new Event('change', { bubbles: true }));
			await settle();
		};
		await set('new-title', 'Renouveler le passeport');
		await set('new-time', '');
		openDialog()!.querySelector('form')!.requestSubmit();
		await settle(10);
		expect(create).toHaveBeenCalledTimes(1);
		const due = create.mock.calls[0][0].due;
		expect(due).not.toBeNull();
		expect(due!.time).toBeNull();
		expect(due!.date).toMatch(/^\d{4}-\d{2}-\d{2}$/);
	});
});

describe('Link a reminder, from a file', () => {
	async function openLink() {
		const opener = document.createElement('button');
		opener.textContent = '+ Lier';
		document.body.append(opener);
		opener.focus();
		const closed = openLinkReminderDialog({ nodeId: 'doc', name: 'plan.txt' }, api);
		await settle(10);
		return { opener, closed };
	}

	it('puts the focus on its first control', async () => {
		await openLink();
		const dialog = openDialog()!;
		expect(document.activeElement).toBe(dialog.querySelector(CONTROLS));
	});

	it('keeps Tab inside', async () => {
		const { opener } = await openLink();
		const dialog = openDialog()!;
		const controls = [...dialog.querySelectorAll<HTMLElement>(CONTROLS)];
		controls.at(-1)!.focus();
		key(controls.at(-1)!, 'Tab');
		await settle(10);
		expect(dialog.contains(document.activeElement)).toBe(true);
		opener.focus();
		await settle(10);
		expect(dialog.contains(document.activeElement)).toBe(true);
	});

	it('gives the focus back to the button when it closes, and links a pick', async () => {
		const { opener, closed } = await openLink();
		const row = openDialog()!.querySelector<HTMLButtonElement>('[data-reminder]')!;
		row.click();
		await closed;
		await settle(10);
		expect(openDialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
		const { reminders } = await api.listReminders({ node: 'doc' });
		expect(reminders.map((r) => r.id)).toEqual([row.dataset.reminder]);
	});
});

describe('the Export button of the screen', () => {
	afterEach(() => {
		session.canExport = false;
	});

	it('links to the reminders export', async () => {
		session.canExport = true;
		await open();
		const link = document.querySelector<HTMLAnchorElement>('a[data-export]');
		expect(link?.getAttribute('href')).toBe('/api/v1/addons/reminders/export');
	});
});
