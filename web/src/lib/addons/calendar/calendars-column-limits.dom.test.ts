import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import CalendarsColumn from './CalendarsColumn.svelte';
import { calendarStubs } from './mock.ts';
import type { CalendarApi, CalendarInfo } from './types';

vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/*
 * What the column of calendars refuses before the server has to: the ceiling
 * of 50 of one's own (the button is off and says why), and the only calendar
 * (its "Delete" is off and says why).
 */

const cal = (id: string, over: Partial<CalendarInfo> = {}): CalendarInfo => ({
	id,
	name: id,
	legacy: false,
	colour: 'teal',
	level: 'owner',
	owner: null,
	hidden: false,
	myColour: null,
	ordering: 0,
	shared: 0,
	...over
});

const api = {
	...calendarStubs(),
	deleteCalendar: vi.fn(async () => {})
} as unknown as CalendarApi;

let instance: object | null = null;
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function column(items: CalendarInfo[]) {
	instance = mount(CalendarsColumn, {
		target: document.body,
		props: { items, api, onreload: vi.fn() }
	});
	await settle();
}

const named = (name: string) =>
	[...document.querySelectorAll<HTMLButtonElement>('button')].find(
		(b) => b.textContent?.trim() === name
	)!;

describe("the ceiling of 50 calendars of one's own", () => {
	it('turns "New calendar" off at 50 and says why', async () => {
		await column(Array.from({ length: 50 }, (_, i) => cal(`c${i}`, { ordering: i })));
		expect(named(m.calendars_new()).disabled).toBe(true);
		expect(document.body.textContent).toContain(m.calendars_max());
	});

	it("keeps it on at 49, and counts only the calendars of one's own", async () => {
		const own = Array.from({ length: 49 }, (_, i) => cal(`c${i}`, { ordering: i }));
		const theirs = cal('x', { level: 'read', owner: { id: 2, name: 'sam' }, ordering: 99 });
		await column([...own, theirs]);
		expect(named(m.calendars_new()).disabled).toBe(false);
		expect(document.body.textContent).not.toContain(m.calendars_max());
	});
});

describe('the only calendar', () => {
	async function deleteItem(id: string) {
		const trigger = document.querySelector<HTMLElement>(
			`[data-collection="${id}"] button[aria-haspopup="menu"]`
		)!;
		trigger.dispatchEvent(
			new MouseEvent('pointerdown', { bubbles: true, cancelable: true, button: 0 })
		);
		await settle();
		return [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find(
			(i) => i.textContent?.trim() === m.calendars_menu_delete()
		)!;
	}

	it('has its "Delete" off, with the words of the server\'s refusal', async () => {
		await column([cal('c1')]);
		const item = await deleteItem('c1');
		expect(item.getAttribute('aria-disabled')).toBe('true');
		expect(document.body.textContent).toContain(m.calendars_last());
		item.click();
		await settle();
		expect(document.querySelector('[role="alertdialog"], [role="dialog"]')).toBeNull();
	});

	it('has its "Delete" on once there are two', async () => {
		await column([cal('c1'), cal('c2', { ordering: 1 })]);
		const item = await deleteItem('c1');
		expect(item.getAttribute('aria-disabled')).not.toBe('true');
		expect(document.body.textContent).not.toContain(m.calendars_last());
	});
});

describe('the window opened from a menu item', () => {
	it('gives the focus back to the button of the menu when it closes', async () => {
		await column([cal('c1'), cal('c2', { ordering: 1 })]);
		const trigger = document.querySelector<HTMLElement>(
			'[data-collection="c2"] button[aria-haspopup="menu"]'
		)!;
		trigger.focus();
		trigger.dispatchEvent(
			new MouseEvent('pointerdown', { bubbles: true, cancelable: true, button: 0 })
		);
		await settle();
		const rename = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find(
			(i) => i.textContent?.trim() === m.action_rename()
		)!;
		rename.click();
		await settle();
		expect(document.querySelector('[role="dialog"]')).not.toBeNull();
		document.activeElement!.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
		);
		await settle();
		expect(document.querySelector('[role="dialog"]')).toBeNull();
		expect(document.activeElement).toBe(trigger);
	});
});
