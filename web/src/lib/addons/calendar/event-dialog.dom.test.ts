import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import type { Api } from '#lib/api/types.ts';
import EventDialogHost from './EventDialogHost.test-host.svelte';
import type { CalendarFiles } from './files-port.ts';
import { calendarStubs, STUB_CALENDAR } from './mock.ts';
import type { CalendarApi, CalendarInfo, CalendarEvent } from './types';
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
	calendarId: 'c1',
	level: 'owner',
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
		searchEvents: vi.fn(async () => ({ events: [] })),
		...calendarStubs()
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

async function open(
	target: DialogTarget,
	api = fakeApi(),
	calendars: CalendarInfo[] = [STUB_CALENDAR]
) {
	mounted.push(
		mount(EventDialogHost, {
			target: document.body,
			props: { api, files, target, now, calendars }
		})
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

describe('the end of a repeat', () => {
	it('has its date only for a repeating event and an end "On", and is sent in the rule for a new one', async () => {
		const { dialog, api } = await open({ kind: 'new', day: '2026-11-20' });
		expect(dialog.querySelector('#event-until')).toBeNull();
		const repeat = dialog.querySelector<HTMLSelectElement>('#event-repeat')!;
		repeat.value = 'weekly';
		repeat.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
		const until = dialog.querySelector<HTMLInputElement>('#event-until')!;
		// Never is the end until the person chooses another.
		expect(until.disabled).toBe(true);
		expect(until.min).toBe('2026-11-20');
		dialog.querySelectorAll<HTMLInputElement>('input[name="event-end"]')[1].click();
		await settle();
		expect(until.disabled).toBe(false);
		until.value = '2026-12-31';
		until.dispatchEvent(new Event('input', { bubbles: true }));
		const title = dialog.querySelector<HTMLInputElement>('#event-title')!;
		title.value = 'Revue';
		title.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		expect(api.createEvent.mock.calls[0][0]).toMatchObject({
			rule: { freq: 'weekly', interval: 1, days: ['FR'], until: '2026-12-31', count: null }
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
		expect(api.updateEvent.mock.calls[0][1]).not.toHaveProperty('rule');
		expect(api.updateEvent.mock.calls[0][1]).not.toHaveProperty('repeat');
		expect(api.updateEvent.mock.calls[0][2]).toBe('2026-10-29T09:00');
	});

	it('is sent with all from an occurrence, the series moved by nothing', async () => {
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
			rule: { freq: 'weekly', until: '2027-01-07' },
			start: { date: '2026-10-15', time: '09:00' }
		});
	});
});

describe('the repeat editor in the event box', () => {
	const choose = async (dialog: HTMLElement, freq: string) => {
		const repeat = dialog.querySelector<HTMLSelectElement>('#event-repeat')!;
		repeat.value = freq;
		repeat.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
	};
	const day = (dialog: HTMLElement, label: string) =>
		dialog.querySelector<HTMLButtonElement>(
			`[data-slot="repeat-days"] button[aria-label="${label}"]`
		)!;

	it('keeps Tab inside the box with the editor open, and Escape from it gives the focus back', async () => {
		const { opener, dialog } = await open({ kind: 'new', day: '2026-11-20' });
		await choose(dialog, 'weekly');
		const controls = tabbables(dialog);
		const inEditor = controls.filter((c) => c.closest('[data-slot="repeat-editor"]'));
		expect(inEditor.length).toBeGreaterThan(6);
		controls.at(-1)!.focus();
		key(controls.at(-1)!, 'Tab');
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
		day(dialog, 'Monday').focus();
		key(document.activeElement!, 'Escape');
		await settle();
		expect(openDialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});

	it('says the rule under its fields and the error of a day not ticked on its field', async () => {
		const { dialog } = await open({ kind: 'new', day: '2026-11-20' });
		await choose(dialog, 'weekly');
		// 2026-11-20 is a Friday, ticked at once.
		expect(day(dialog, 'Friday').getAttribute('aria-pressed')).toBe('true');
		expect(dialog.querySelector('[data-slot="repeat-summary"]')?.textContent).toBe(
			'Weekly on Friday'
		);
		day(dialog, 'Monday').click();
		day(dialog, 'Friday').click();
		await settle();
		const alert = dialog.querySelector('[data-slot="repeat-days"] ~ [role="alert"]');
		expect(alert?.textContent).toBe('The start must fall on one of the chosen days.');
		expect(dialog.querySelector('[data-slot="repeat-summary"]')?.textContent).toBe('');
		// Save waits for a rule that holds.
		expect(dialog.querySelector<HTMLButtonElement>('button[type="submit"]')!.disabled).toBe(
			true
		);
		day(dialog, 'Friday').click();
		await settle();
		expect(dialog.querySelector('[data-slot="repeat-days"] ~ [role="alert"]')).toBeNull();
	});

	it('offers "the 3rd Friday" and "the last Friday" for a start in the last week', async () => {
		const { dialog } = await open({ kind: 'new', day: '2026-11-27' });
		await choose(dialog, 'monthly');
		const labels = [...dialog.querySelectorAll<HTMLOptionElement>('#event-monthly option')].map(
			(o) => o.textContent
		);
		expect(labels).toEqual(['On day 27', 'On the fourth Friday', 'On the last Friday']);
	});
});

describe('what the device sent', () => {
	const device: CalendarEvent = {
		...series,
		occurrence: null,
		repeat: 'none',
		until: null,
		exceptions: undefined,
		rule: null,
		ruleForeign: 'FREQ=MONTHLY;BYDAY=MO,TU;BYSETPOS=1',
		truncated: ['description'],
		kept: ['alarms', 'attendees']
	};
	const withDevice = (over: Partial<CalendarEvent> = {}) => {
		const api = fakeApi();
		api.getEvent.mockImplementation(async () => ({ ...device, ...over }));
		return api;
	};
	const edit: DialogTarget = { kind: 'edit', id: '7', occurrence: null };

	it('turns the repeat fields off for a rule Orrby does not edit, and sends nothing of it', async () => {
		const { dialog, api } = await open(edit, withDevice());
		const editor = dialog.querySelector('[data-slot="repeat-editor"]')!;
		expect(editor.textContent).toContain(
			'Repeat set on your device: only the first date shows here.'
		);
		expect(dialog.querySelector<HTMLSelectElement>('#event-repeat')!.disabled).toBe(true);
		dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		const input = api.updateEvent.mock.calls[0][1];
		expect(input).not.toHaveProperty('rule');
		expect(input).not.toHaveProperty('replaceRule');
	});

	it('replaces the rule only after the question, and then says so with replaceRule', async () => {
		const { dialog, api } = await open(edit, withDevice());
		const replace = [...dialog.querySelectorAll<HTMLButtonElement>('button')].find(
			(b) => b.textContent?.trim() === 'Replace the rule'
		)!;
		replace.click();
		await settle();
		const box = [
			...document.querySelectorAll<HTMLElement>('[role="dialog"][data-state="open"]')
		].find((d) => d.textContent?.includes('on all your devices'))!;
		expect(box.textContent).toContain('Replace the rule?');
		// Nothing changed yet.
		expect(dialog.querySelector<HTMLSelectElement>('#event-repeat')!.disabled).toBe(true);
		[...box.querySelectorAll<HTMLButtonElement>('button')]
			.find((b) => b.textContent?.trim() === 'Replace')!
			.click();
		await settle();
		const select = dialog.querySelector<HTMLSelectElement>('#event-repeat')!;
		expect(select.disabled).toBe(false);
		select.value = 'daily';
		select.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
		dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		expect(api.updateEvent.mock.calls[0][1]).toMatchObject({
			rule: { freq: 'daily' },
			replaceRule: true
		});
	});

	it('shows a field cut on the device as read-only, with the line that says so', async () => {
		const { dialog } = await open(edit, withDevice());
		expect(dialog.querySelector<HTMLTextAreaElement>('#event-description')!.readOnly).toBe(
			true
		);
		expect(dialog.querySelector<HTMLInputElement>('#event-title')!.readOnly).toBe(false);
		const notes = dialog.querySelector('[data-slot="device-notes"]')!.textContent;
		expect(notes).toContain('Full text on your device: editable there only.');
		expect(notes).toContain('Kept for your devices: alarms, guests');
	});

	it('shows "Untitled" for an event with no title, and saves it without one', async () => {
		const { dialog, api } = await open(
			edit,
			withDevice({ title: '', untitled: true, truncated: [] })
		);
		const title = dialog.querySelector<HTMLInputElement>('#event-title')!;
		expect(title.placeholder).toBe('Untitled');
		expect(title.required).toBe(false);
		expect(dialog.querySelector<HTMLButtonElement>('button[type="submit"]')!.disabled).toBe(
			false
		);
		dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		expect(api.updateEvent).toHaveBeenCalledTimes(1);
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

describe('what the review of the web asked for (REV160)', () => {
	const base: CalendarEvent = {
		...series,
		occurrence: null,
		repeat: 'none',
		until: null,
		exceptions: undefined,
		rule: null
	};
	const withEvent = (over: Partial<CalendarEvent>) => {
		const api = fakeApi();
		api.getEvent.mockImplementation(async () => ({ ...base, ...over }));
		return api;
	};
	const edit: DialogTarget = { kind: 'edit', id: '7', occurrence: null };
	const browser = Intl.DateTimeFormat().resolvedOptions().timeZone;
	const save = (dialog: HTMLElement) =>
		dialog.querySelector<HTMLButtonElement>('button[type="submit"]')!;
	const choose = async (dialog: HTMLElement, freq: string) => {
		await setValue(dialog.querySelector<HTMLSelectElement>('#event-repeat')!, freq);
	};
	const endRadio = (dialog: HTMLElement, index: number) =>
		dialog.querySelectorAll<HTMLInputElement>('input[name="event-end"]')[index];

	it('does not send the title of an event that has none until one is typed', async () => {
		const api = withEvent({ title: '', untitled: true });
		const { dialog } = await open(edit, api);
		dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		expect(api.updateEvent.mock.calls[0][1]).not.toHaveProperty('title');
	});

	it('sends the title of an untitled event once one is typed', async () => {
		const api = withEvent({ title: '', untitled: true });
		const { dialog } = await open(edit, api);
		await setValue(dialog.querySelector<HTMLInputElement>('#event-title')!, 'Dentist');
		dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		expect(api.updateEvent.mock.calls[0][1]).toMatchObject({ title: 'Dentist' });
	});

	it('keeps Save off for an end "On" without a date and for "After" without a number, and says why', async () => {
		const { dialog } = await open({ kind: 'new', day: '2026-11-20' });
		await setValue(dialog.querySelector<HTMLInputElement>('#event-title')!, 'Dentist');
		await choose(dialog, 'daily');
		expect(save(dialog).disabled).toBe(false);
		endRadio(dialog, 1).click();
		await settle();
		const until = dialog.querySelector<HTMLInputElement>('#event-until')!;
		await setValue(until, '');
		expect(save(dialog).disabled).toBe(true);
		expect(until.getAttribute('aria-invalid')).toBe('true');
		expect(dialog.querySelector('#event-until-error')?.textContent).not.toBe('');
		await setValue(until, '2026-12-01');
		expect(save(dialog).disabled).toBe(false);
		endRadio(dialog, 2).click();
		await settle();
		const count = dialog.querySelector<HTMLInputElement>('#event-count')!;
		await setValue(count, '');
		expect(save(dialog).disabled).toBe(true);
		expect(count.getAttribute('aria-invalid')).toBe('true');
		endRadio(dialog, 0).click();
		await settle();
		expect(save(dialog).disabled).toBe(false);
	});

	it('keeps Save off when the end of a series already saved is emptied, in each mode, and keeps the mode', async () => {
		const rule = {
			freq: 'weekly' as const,
			interval: 1,
			days: ['TU' as const, 'TH' as const],
			monthly: null
		};
		// After [n] times, on a rule that has a count.
		const counted = withEvent({
			repeat: 'weekly',
			rule: { ...rule, until: null, count: 6 },
			exceptions: 0
		});
		const first = await open(edit, counted);
		const count = first.dialog.querySelector<HTMLInputElement>('#event-count')!;
		expect(endRadio(first.dialog, 2).checked).toBe(true);
		await setValue(count, '');
		expect(save(first.dialog).disabled).toBe(true);
		expect(endRadio(first.dialog, 2).checked).toBe(true);
		expect(endRadio(first.dialog, 0).checked).toBe(false);
		expect(count.disabled).toBe(false);
		expect(count.getAttribute('aria-invalid')).toBe('true');
		await setValue(count, '4');
		expect(save(first.dialog).disabled).toBe(false);
		// On [date], on a rule that has a last day.
		document.body.innerHTML = '';
		const dated = withEvent({
			repeat: 'weekly',
			rule: { ...rule, until: '2026-12-31', count: null },
			until: '2026-12-31',
			exceptions: 0
		});
		const second = await open(edit, dated);
		const until = second.dialog.querySelector<HTMLInputElement>('#event-until')!;
		expect(endRadio(second.dialog, 1).checked).toBe(true);
		await setValue(until, '');
		expect(save(second.dialog).disabled).toBe(true);
		expect(endRadio(second.dialog, 1).checked).toBe(true);
		expect(endRadio(second.dialog, 0).checked).toBe(false);
		expect(until.disabled).toBe(false);
		expect(until.getAttribute('aria-invalid')).toBe('true');
	});

	it('keeps Save off for a repeat the check refuses', async () => {
		const { dialog } = await open({ kind: 'new', day: '2026-11-20' });
		await setValue(dialog.querySelector<HTMLInputElement>('#event-title')!, 'Dentist');
		await choose(dialog, 'daily');
		await setValue(dialog.querySelector<HTMLInputElement>('#event-interval')!, '0');
		expect(save(dialog).disabled).toBe(true);
	});

	it('shows a title cut on the device as read-only', async () => {
		const { dialog } = await open(edit, withEvent({ truncated: ['title'] }));
		expect(dialog.querySelector<HTMLInputElement>('#event-title')!.readOnly).toBe(true);
	});

	it('says the zone of an event written in another zone', async () => {
		const { dialog } = await open(edit, withEvent({ tz: 'America/New_York' }));
		expect(dialog.querySelector('[data-slot="event-zone"]')?.textContent?.trim()).toBe(
			'New York time (America/New_York)'
		);
	});

	it('keeps quiet about the zone of an event written in the browser zone', async () => {
		const { dialog } = await open(edit, withEvent({ tz: browser }));
		expect(dialog.querySelector('[data-slot="event-zone"]')).toBeNull();
	});

	it('sends the zone of the browser apart, as homeTz', async () => {
		const { dialog, api } = await open({ kind: 'new', day: '2026-11-20' });
		await setValue(dialog.querySelector<HTMLInputElement>('#event-title')!, 'Dentist');
		dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		expect(api.createEvent.mock.calls[0][0]).toMatchObject({ homeTz: browser });
	});

	it('puts the focus on the repeat choice once the device rule is replaced', async () => {
		const api = withEvent({ ruleForeign: 'FREQ=MONTHLY;BYDAY=MO,TU;BYSETPOS=1' });
		const { dialog } = await open(edit, api);
		[...dialog.querySelectorAll<HTMLButtonElement>('button')]
			.find((b) => b.textContent?.trim() === 'Replace the rule')!
			.click();
		await settle();
		const box = [
			...document.querySelectorAll<HTMLElement>('[role="dialog"][data-state="open"]')
		].find((d) => d.textContent?.includes('on all your devices'))!;
		[...box.querySelectorAll<HTMLButtonElement>('button')]
			.find((b) => b.textContent?.trim() === 'Replace')!
			.click();
		await settle();
		await new Promise((resolve) => setTimeout(resolve, 100));
		expect(document.activeElement).toBe(dialog.querySelector('#event-repeat'));
	});
});

describe('the calendars of the box (1.9.0)', () => {
	const own = STUB_CALENDAR;
	const work: CalendarInfo = { ...own, id: 'c2', name: 'Travail', legacy: false };
	const club: CalendarInfo = {
		...own,
		id: 'c4',
		name: 'Club',
		legacy: false,
		level: 'edit',
		owner: { id: 3, name: 'kim' }
	};
	const family: CalendarInfo = {
		...own,
		id: 'c3',
		name: 'Famille',
		legacy: false,
		level: 'read',
		owner: { id: 2, name: 'sam' }
	};
	const options = (dialog: HTMLElement) =>
		[...dialog.querySelectorAll<HTMLOptionElement>('#event-calendar option')].map(
			(o) => o.value
		);

	beforeEach(() => localStorage.clear());

	it('offers a new event only the calendars it may be added to (calendar choice)', async () => {
		const { dialog } = await open({ kind: 'new', day: '2026-11-20' }, fakeApi(), [
			own,
			work,
			family,
			club
		]);
		expect(options(dialog)).toEqual(['c1', 'c2', 'c4']);
	});

	it('starts on the calendar used last, and sends the choice with the new event', async () => {
		localStorage.setItem('orrby.calendar.lastCalendar', 'c2');
		const { dialog, api } = await open({ kind: 'new', day: '2026-11-20' }, fakeApi(), [
			own,
			work
		]);
		expect(dialog.querySelector<HTMLSelectElement>('#event-calendar')!.value).toBe('c2');
		const title = dialog.querySelector<HTMLInputElement>('#event-title')!;
		title.value = 'Revue';
		title.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		dialog.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		expect(api.createEvent.mock.calls[0][0]).toMatchObject({ calendarId: 'c2', colour: null });
		expect(localStorage.getItem('orrby.calendar.lastCalendar')).toBe('c2');
	});

	it('moves an existing event only among the calendars of the same owner (calendar choice)', async () => {
		const { dialog } = await open({ kind: 'edit', id: '7', occurrence: null }, fakeApi(), [
			own,
			work,
			family,
			club
		]);
		expect(options(dialog)).toEqual(['c1', 'c2']);
	});

	it('opens an event of a calendar shared to read in read-only, with who shares it (read only)', async () => {
		const api = fakeApi();
		api.getEvent.mockResolvedValue({ ...series, level: 'read', calendarId: 'c3' });
		const { dialog } = await open({ kind: 'edit', id: '7', occurrence: null }, api, [
			own,
			family
		]);
		expect(dialog.querySelector('[data-slot="event-read-only"]')?.textContent).toBe(
			m.calendars_read_only({ owner: 'sam' })
		);
		expect(
			dialog.querySelector<HTMLFieldSetElement>('[data-slot="event-form"]')!.disabled
		).toBe(true);
		const labels = [...dialog.querySelectorAll('button')].map((b) => b.textContent?.trim());
		expect(labels).not.toContain(m.action_save());
		expect(labels).not.toContain(m.calendar_delete());
		expect(dialog.querySelector('button[type="submit"]')).toBeNull();
	});

	it('opens an event of your own modifiable, with Save and Delete (read only)', async () => {
		const { dialog } = await open({ kind: 'edit', id: '7', occurrence: null });
		expect(dialog.querySelector('[data-slot="event-read-only"]')).toBeNull();
		expect(dialog.querySelector('button[type="submit"]')).not.toBeNull();
	});

	it('offers to link a file to the owner only (link owner only)', async () => {
		const link = (d: HTMLElement) =>
			[...d.querySelectorAll('button')].some(
				(b) => b.textContent?.trim() === m.calendar_links_add()
			);
		const mine = await open({ kind: 'edit', id: '7', occurrence: null });
		expect(link(mine.dialog)).toBe(true);
		document.body.innerHTML = '';
		const api = fakeApi();
		api.getEvent.mockResolvedValue({ ...series, level: 'edit', calendarId: 'c4' });
		const theirs = await open({ kind: 'edit', id: '7', occurrence: null }, api, [own, club]);
		expect(link(theirs.dialog)).toBe(false);
	});
});
