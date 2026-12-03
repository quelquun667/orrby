import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import { ApiError } from '#lib/api/client.ts';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import type { Api } from '#lib/api/types.ts';
import EventDialogHost from './EventDialogHost.test-host.svelte';
import type { CalendarFiles } from './files-port.ts';
import type { CalendarApi, CalendarEvent } from './types';
import type { DialogTarget } from './view.ts';

vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

/*
 * The checklist of the event box (the one of every dialog of the app, see
 * components/app/dialogs.dom.test.ts): the focus enters on the title, Tab
 * stays inside, Escape closes and gives the focus back to the button that
 * opened it, Enter in the title saves, and no button but Save submits. Its
 * buttons sit outside the part that scrolls. And the last day of a repeat.
 */

const series: CalendarEvent = {
	id: '7',
	occurrence: '2026-10-29T09:00',
	title: 'Point hebdo',
	place: '',
	description: '',
	colour: 'teal',
	allDay: false,
	start: { date: '2026-10-29', time: '09:00' },
	end: { date: '2026-10-29', time: '10:00' },
	tz: 'Europe/Paris',
	startAt: '2026-10-29T08:00:00.000Z',
	endAt: '2026-10-29T09:00:00.000Z',
	repeat: 'weekly',
	until: '2026-12-17',
	moved: false,
	exceptions: 3,
	created: '2026-10-01T00:00:00.000Z',
	updated: '2026-10-01T00:00:00.000Z'
};

function fakeApi() {
	const made = { ...series, id: '9', occurrence: null };
	return {
		occurrences: vi.fn(async () => ({ occurrences: [], more: false })),
		linkedEvents: vi.fn(async () => ({ events: [] })),
		createEvent: vi.fn<CalendarApi['createEvent']>(async () => made),
		getEvent: vi.fn(async (_id: string, occurrence?: string | null) =>
			occurrence
				? series
				: {
						...series,
						occurrence: null,
						start: { date: '2026-10-15', time: '09:00' },
						end: { date: '2026-10-15', time: '10:00' }
					}
		),
		updateEvent: vi.fn<CalendarApi['updateEvent']>(async () => series),
		deleteEvent: vi.fn(async () => {}),
		eventLinks: vi.fn(async () => ({ links: [] })),
		linkEvent: vi.fn(async () => {}),
		unlinkEvent: vi.fn(async () => {}),
		searchEvents: vi.fn(async () => ({ events: [] }))
	} satisfies CalendarApi;
}

const files: CalendarFiles = { api: {} as Api, open: async () => {} };
const now = () => new Date('2026-11-20T10:00:00Z');

let mounted: object[] = [];
afterEach(() => {
	for (const c of mounted) void unmount(c);
	mounted = [];
	document.body.innerHTML = '';
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

function key(target: EventTarget, name: string, init: KeyboardEventInit = {}) {
	target.dispatchEvent(
		new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true, ...init })
	);
}

const openDialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');

const tabbables = (root: HTMLElement) =>
	[
		...root.querySelectorAll<HTMLElement>(
			'button, input, select, textarea, a[href], [tabindex]'
		)
	].filter((node) => !node.hasAttribute('disabled') && node.getAttribute('tabindex') !== '-1');

async function open(target: DialogTarget, api = fakeApi()) {
	mounted.push(
		mount(EventDialogHost, { target: document.body, props: { api, files, target, now } })
	);
	const opener = document.getElementById('opener') as HTMLButtonElement;
	opener.focus();
	opener.click();
	await settle();
	return { opener, api, dialog: openDialog()! };
}

describe.each<[string, DialogTarget]>([
	['a new event', { kind: 'new', day: '2026-11-20' }],
	['an occurrence of a series', { kind: 'edit', id: '7', occurrence: '2026-10-29T09:00' }]
])('the event box, %s', (_name, target) => {
	it('puts the focus on the title when it opens', async () => {
		const { dialog } = await open(target);
		expect(dialog).not.toBeNull();
		expect(document.activeElement).toBe(dialog.querySelector('#event-title'));
	});

	it('keeps Tab inside: from the last control it wraps, and focus cannot leave', async () => {
		const { opener, dialog } = await open(target);
		const controls = tabbables(dialog);
		controls.at(-1)!.focus();
		key(controls.at(-1)!, 'Tab');
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
		opener.focus();
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
	});

	it('closes on Escape and gives the focus back to the button that opened it', async () => {
		const { opener, dialog } = await open(target);
		key(document.activeElement ?? dialog, 'Escape');
		await settle();
		expect(openDialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});

	it('has one submit button, Save, so that Enter in the title saves', async () => {
		const { dialog, api } = await open(target);
		const form = dialog.querySelector<HTMLFormElement>('form[data-slot="event-dialog"]')!;
		const title = dialog.querySelector<HTMLInputElement>('#event-title')!;
		expect(title.form).toBe(form);
		const buttons = [...dialog.querySelectorAll<HTMLButtonElement>('button')];
		const submits = buttons.filter((b) => b.type === 'submit');
		expect(submits).toHaveLength(1);
		expect(submits[0].form).toBe(form);
		title.value = 'Revue';
		title.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		// Implicit submission (Enter in a field) submits through that button.
		form.requestSubmit(submits[0]);
		await settle();
		const calls =
			target.kind === 'new' ? api.createEvent.mock.calls : api.updateEvent.mock.calls;
		expect(calls).toHaveLength(1);
		expect(calls[0][target.kind === 'new' ? 0 : 1]).toMatchObject({ title: 'Revue' });
	});

	it('keeps its buttons outside the part that scrolls', async () => {
		const { dialog } = await open(target);
		const fields = dialog.querySelector('[data-slot="event-fields"]')!;
		const actions = dialog.querySelector('[data-slot="event-actions"]')!;
		expect(fields.contains(dialog.querySelector('#event-title'))).toBe(true);
		expect(fields.contains(actions)).toBe(false);
		expect(actions.querySelector('button[type="submit"]')).not.toBeNull();
		expect(fields.className).toContain('overflow-y-auto');
		expect(dialog.className).not.toContain('overflow-y-auto');
	});
});

describe('the last day of a repeat', () => {
	it('shows only for a repeating event, and is sent for a new one', async () => {
		const { dialog, api } = await open({ kind: 'new', day: '2026-11-20' });
		expect(dialog.querySelector('#event-until')).toBeNull();
		const repeat = dialog.querySelector<HTMLSelectElement>('#event-repeat')!;
		repeat.value = 'weekly';
		repeat.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
		const until = dialog.querySelector<HTMLInputElement>('#event-until')!;
		expect(until.min).toBe('2026-11-20');
		until.value = '2026-12-31';
		until.dispatchEvent(new Event('input', { bubbles: true }));
		const title = dialog.querySelector<HTMLInputElement>('#event-title')!;
		title.value = 'Revue';
		title.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		expect(api.createEvent.mock.calls[0][0]).toMatchObject({
			repeat: 'weekly',
			until: '2026-12-31'
		});
	});

	it('is not sent for this one; with all from an occurrence it is, as written', async () => {
		const { dialog, api } = await open({
			kind: 'edit',
			id: '7',
			occurrence: '2026-10-29T09:00'
		});
		const until = dialog.querySelector<HTMLInputElement>('#event-until')!;
		expect(until.value).toBe('2026-12-17');
		expect(until.disabled).toBe(true);
		dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		expect(api.updateEvent.mock.calls[0][1]).not.toHaveProperty('until');
		expect(api.updateEvent.mock.calls[0][2]).toBe('2026-10-29T09:00');
	});

	it('is sent with all from an occurrence, as written, the series moved by nothing', async () => {
		const { dialog, api } = await open({
			kind: 'edit',
			id: '7',
			occurrence: '2026-10-29T09:00'
		});
		const all = dialog.querySelector<HTMLInputElement>(
			'input[name="event-scope"][value="all"]'
		)!;
		all.click();
		await settle();
		const until = dialog.querySelector<HTMLInputElement>('#event-until')!;
		expect(until.disabled).toBe(false);
		until.value = '2027-01-07';
		until.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		const [id, input, occurrence] = api.updateEvent.mock.calls[0];
		expect([id, occurrence]).toEqual(['7', undefined]);
		expect(input).toMatchObject({
			until: '2027-01-07',
			repeat: 'weekly',
			start: { date: '2026-10-15', time: '09:00' }
		});
	});
});

const setValue = async (el: HTMLInputElement | HTMLSelectElement, value: string) => {
	el.value = value;
	el.dispatchEvent(new Event('input', { bubbles: true }));
	el.dispatchEvent(new Event('change', { bubbles: true }));
	await settle();
};
const occurrence: DialogTarget = { kind: 'edit', id: '7', occurrence: '2026-10-29T09:00' };
const scopeAll = (dialog: HTMLElement) =>
	dialog.querySelector<HTMLInputElement>('input[name="event-scope"][value="all"]')!;
const warning = (dialog: HTMLElement) =>
	dialog.querySelector<HTMLElement>('[data-slot="exceptions-warning"]');

describe('the warning before changes on single dates are lost', () => {
	it('shows only for "all" with another start, all-day or repeat, and counts the dates', async () => {
		const { dialog } = await open(occurrence);
		const time = dialog.querySelector<HTMLInputElement>('#event-start-time')!;
		// This one only: what is changed here touches this date alone.
		await setValue(time, '11:00');
		expect(warning(dialog)).toBeNull();
		scopeAll(dialog).click();
		await settle();
		expect(warning(dialog)?.textContent).toContain('The changes made to 3 dates will be lost.');
		// Save stays possible.
		const save = dialog.querySelector<HTMLButtonElement>('button[type="submit"]')!;
		expect(save.disabled).toBe(false);
		// Back to the start it had: nothing is lost.
		await setValue(time, '09:00');
		expect(warning(dialog)).toBeNull();
		// A new repeat, then the all-day.
		await setValue(dialog.querySelector<HTMLSelectElement>('#event-repeat')!, 'daily');
		expect(warning(dialog)).not.toBeNull();
		await setValue(dialog.querySelector<HTMLSelectElement>('#event-repeat')!, 'weekly');
		expect(warning(dialog)).toBeNull();
		dialog.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
		await settle();
		expect(warning(dialog)).not.toBeNull();
	});

	it('keeps quiet for a new title, place, colour, end or last day', async () => {
		const { dialog } = await open(occurrence);
		scopeAll(dialog).click();
		await settle();
		await setValue(dialog.querySelector<HTMLInputElement>('#event-title')!, 'Autre titre');
		await setValue(dialog.querySelector<HTMLInputElement>('#event-end-time')!, '12:00');
		await setValue(dialog.querySelector<HTMLInputElement>('#event-until')!, '2027-01-07');
		expect(warning(dialog)).toBeNull();
	});

	it('agrees with one date in French and in English, and saves all the same', async () => {
		const api = fakeApi();
		api.getEvent.mockImplementation(async () => ({ ...series, exceptions: 1 }));
		const { dialog } = await open(occurrence, api);
		scopeAll(dialog).click();
		await setValue(dialog.querySelector<HTMLInputElement>('#event-start-time')!, '10:30');
		expect(warning(dialog)?.textContent).toContain('The change made to 1 date will be lost.');
		dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		expect(api.updateEvent).toHaveBeenCalledTimes(1);
	});

	it('has no warning for an event with no exception', async () => {
		const api = fakeApi();
		api.getEvent.mockImplementation(async () => ({ ...series, exceptions: 0 }));
		const { dialog } = await open(occurrence, api);
		scopeAll(dialog).click();
		await setValue(dialog.querySelector<HTMLInputElement>('#event-start-time')!, '10:30');
		expect(warning(dialog)).toBeNull();
	});
});

describe('the warning in French', () => {
	afterEach(() => overwriteGetLocale(() => 'en'));
	it('is plural and singular', async () => {
		overwriteGetLocale(() => 'fr');
		const { dialog } = await open(occurrence);
		scopeAll(dialog).click();
		await setValue(dialog.querySelector<HTMLInputElement>('#event-start-time')!, '10:30');
		expect(warning(dialog)?.textContent).toContain(
			'Les changements faits sur 3 dates seront perdus.'
		);
	});
	it('says one date in the singular', async () => {
		overwriteGetLocale(() => 'fr');
		const api = fakeApi();
		api.getEvent.mockImplementation(async () => ({ ...series, exceptions: 1 }));
		const { dialog } = await open(occurrence, api);
		scopeAll(dialog).click();
		await setValue(dialog.querySelector<HTMLInputElement>('#event-start-time')!, '10:30');
		expect(warning(dialog)?.textContent).toContain('Le changement fait sur 1 date sera perdu.');
	});
});

const deleteButton = (dialog: HTMLElement) =>
	dialog.querySelector<HTMLButtonElement>('[data-slot="event-actions"] button.text-destructive')!;
const confirmBox = () =>
	[...document.querySelectorAll<HTMLElement>('[role="dialog"][data-state="open"]')].find((d) =>
		d.querySelector(
			'[data-testid="confirm-extra"], button[class*="destructive"]:not(.text-destructive)'
		)
	);
const button = (root: HTMLElement, label: string) =>
	[...root.querySelectorAll<HTMLButtonElement>('button')].find(
		(b) => b.textContent?.trim() === label
	)!;

describe('the confirmation before a deletion', () => {
	it('asks before deleting the whole series, says it is final and counts the dates', async () => {
		const { dialog, api } = await open(occurrence);
		scopeAll(dialog).click();
		await settle();
		expect(deleteButton(dialog).textContent).toContain('Delete');
		deleteButton(dialog).click();
		await settle();
		expect(api.deleteEvent).not.toHaveBeenCalled();
		const box = confirmBox()!;
		expect(box.textContent).toContain('Delete the whole series?');
		expect(box.textContent).toContain('deleted for good');
		expect(box.textContent).toContain('The changes made to 3 dates go too.');
		button(box, 'Cancel').click();
		await settle();
		expect(api.deleteEvent).not.toHaveBeenCalled();
		deleteButton(dialog).click();
		await settle();
		button(confirmBox()!, 'Delete').click();
		await settle();
		expect(api.deleteEvent).toHaveBeenCalledTimes(1);
		expect(api.deleteEvent.mock.calls[0]).toEqual(['7', null]);
	});

	it('asks a shorter question for one date, and deletes that date only', async () => {
		const { dialog, api } = await open(occurrence);
		deleteButton(dialog).click();
		await settle();
		const box = confirmBox()!;
		expect(box.textContent).toContain('Delete this date?');
		expect(box.textContent).toContain('on Thursday, October 29 only');
		expect(box.querySelector('[data-testid="confirm-extra"]')).toBeNull();
		expect(api.deleteEvent).not.toHaveBeenCalled();
		button(box, 'Delete this one').click();
		await settle();
		expect(api.deleteEvent.mock.calls[0]).toEqual(['7', '2026-10-29T09:00']);
	});

	it('asks before deleting an event that does not repeat', async () => {
		const api = fakeApi();
		api.getEvent.mockImplementation(async () => ({
			...series,
			occurrence: null,
			repeat: 'none',
			until: null,
			exceptions: undefined
		}));
		const { dialog } = await open({ kind: 'edit', id: '7', occurrence: null }, api);
		deleteButton(dialog).click();
		await settle();
		expect(api.deleteEvent).not.toHaveBeenCalled();
		expect(confirmBox()!.textContent).toContain('Delete this event?');
		button(confirmBox()!, 'Delete').click();
		await settle();
		expect(api.deleteEvent).toHaveBeenCalledTimes(1);
	});
});

describe('the message of the server when the last day is before the first', () => {
	it('shows its own text when the browser check is bypassed', async () => {
		const api = fakeApi();
		api.updateEvent.mockRejectedValueOnce(
			new ApiError(422, 'validation', 'x', { fields: { until: 'before_start' } })
		);
		const { dialog } = await open(occurrence, api);
		scopeAll(dialog).click();
		await setValue(dialog.querySelector<HTMLInputElement>('#event-until')!, '2020-01-01');
		const form = dialog.querySelector<HTMLFormElement>('form')!;
		form.noValidate = true;
		form.requestSubmit();
		await settle();
		expect(toast.error).toHaveBeenCalledWith('The repeat stops before its first day.');
	});
});
