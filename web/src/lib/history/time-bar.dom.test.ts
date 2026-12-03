import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import TimeBar from './TimeBar.svelte';
import { timeMachine } from './mode.svelte.ts';
import { CHANGES, DAY, FLOOR, fakeApi } from './fake-api.ts';
import { PastView } from './view.svelte.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';
import { badgeDate } from './timeline.ts';

/*
 * The time bar as a person meets it: a slider with its value said aloud, the
 * keys, the pointer, the badge and the two ways out.
 */
const NOW_S = FLOOR + 5 * DAY;

let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	timeMachine.close();
});

async function settle() {
	for (let i = 0; i < 4; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

async function setup(options: { phone?: boolean; canRestore?: boolean } = {}) {
	const { api } = fakeApi();
	const view = new PastView(api as never, 1, () => NOW_S);
	await view.open(null);
	timeMachine.open = true;
	const onclose = vi.fn();
	const onrestore = vi.fn();
	mounted.push(
		mount(TimeBar, {
			target: document.body,
			props: {
				view,
				phone: options.phone ?? false,
				canRestore: options.canRestore ?? true,
				onrestore,
				onclose
			}
		})
	);
	await settle();
	const slider = document.querySelector<HTMLElement>('[role="slider"]')!;
	return { view, slider, onclose, onrestore };
}

function key(target: Element, name: string, init: KeyboardEventInit = {}) {
	target.dispatchEvent(
		new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true, ...init })
	);
}

const buttonNamed = (name: string) =>
	[...document.querySelectorAll('button')].find(
		(b) => b.textContent?.trim() === name || b.getAttribute('aria-label') === name
	);

describe('the slider', () => {
	it('is a slider whose stops are the floor, each change and the present', async () => {
		const { slider, view } = await setup();
		expect(view.stops).toHaveLength(4);
		expect(slider.getAttribute('aria-valuemin')).toBe('0');
		expect(slider.getAttribute('aria-valuemax')).toBe('4');
		expect(slider.getAttribute('aria-valuenow')).toBe('4');
		expect(slider.getAttribute('aria-valuetext')).toBe(m.history_now());
		expect(slider.getAttribute('aria-label')).toBe(m.history_slider_label());
	});

	it('moves with the arrows, Home and End, and says the date and the changes of the stop', async () => {
		const { slider, view } = await setup();
		key(slider, 'Home');
		await settle();
		expect(view.position).toBe(0);
		expect(slider.getAttribute('aria-valuenow')).toBe('0');
		key(slider, 'ArrowRight');
		await settle();
		expect(view.position).toBe(1);
		expect(slider.getAttribute('aria-valuetext')).toContain(m.history_changes({ count: 2 }));
		key(slider, 'ArrowLeft');
		await settle();
		expect(view.position).toBe(0);
		key(slider, 'End');
		await settle();
		expect(view.position).toBe(view.stops.length);
		expect(timeMachine.past).toBe(false);
	});

	it('goes by day with Shift and the arrows (the changes of one day are one jump)', async () => {
		const { slider, view } = await setup();
		key(slider, 'Home');
		await settle();
		key(slider, 'ArrowRight', { shiftKey: true });
		await settle();
		// Day 1 holds the stops 1 and 2: the jump lands on the first of the next day with changes, here day 1's first.
		expect(view.position).toBe(1);
		key(slider, 'ArrowRight', { shiftKey: true });
		await settle();
		expect(view.position).toBe(3);
	});

	it('closes on Escape', async () => {
		const { slider, onclose } = await setup();
		key(slider, 'Escape');
		expect(onclose).toHaveBeenCalledOnce();
	});

	it('follows the pointer to the nearest stop', async () => {
		const { view } = await setup();
		const track = document.querySelector<HTMLElement>('[role="presentation"]')!;
		track.getBoundingClientRect = () =>
			({
				left: 0,
				width: 1000,
				top: 0,
				height: 40,
				right: 1000,
				bottom: 40,
				x: 0,
				y: 0
			}) as DOMRect;
		track.dispatchEvent(
			new MouseEvent('pointerdown', { bubbles: true, clientX: 0, button: 0 })
		);
		await settle();
		expect(view.position).toBe(0);
		track.dispatchEvent(new MouseEvent('pointerup', { bubbles: true }));
		track.dispatchEvent(
			new MouseEvent('pointerdown', { bubbles: true, clientX: 1000, button: 0 })
		);
		await settle();
		expect(view.position).toBe(view.stops.length);
	});
});

describe('the badge and the ways out', () => {
	it('says "Now" at the present and "Viewing <date>" in the past', async () => {
		const { slider, view } = await setup();
		const badge = () =>
			document.querySelector('[data-testid="time-badge"]')!.textContent!.trim();
		expect(badge()).toBe(m.history_now());
		key(slider, 'Home');
		await settle();
		expect(badge()).toBe(m.history_viewing({ date: expectedDate(view.stops[0]) }));
	});

	it('offers "Back to the present" only in the past, and it comes back', async () => {
		const { slider, view } = await setup();
		expect(buttonNamed(m.history_back_to_present())).toBeUndefined();
		key(slider, 'Home');
		await settle();
		buttonNamed(m.history_back_to_present())!.click();
		await settle();
		expect(view.position).toBe(view.stops.length);
		expect(buttonNamed(m.history_back_to_present())).toBeUndefined();
	});

	it('restores the whole folder only from the past, and only for those who may write', async () => {
		const { slider, onrestore } = await setup();
		const restore = () => buttonNamed(m.history_restore_folder())!;
		expect(restore().disabled).toBe(true);
		key(slider, 'Home');
		await settle();
		expect(restore().disabled).toBe(false);
		restore().click();
		expect(onrestore).toHaveBeenCalledOnce();
	});

	it('hides the restore button from a reader', async () => {
		await setup({ canRestore: false });
		expect(buttonNamed(m.history_restore_folder())).toBeUndefined();
	});

	it('shows the days and the times as chips on a phone', async () => {
		const { view } = await setup({ phone: true });
		const days = document.querySelectorAll(`[aria-label="${m.history_day_label()}"] button`);
		expect(days).toHaveLength(2);
		(days[1] as HTMLButtonElement).click();
		await settle();
		expect(view.position).toBe(3);
	});

	it('reaches the day and time chips with the keyboard on a phone and keeps focus where it was', async () => {
		const { view } = await setup({ phone: true });
		const days = [
			...document.querySelectorAll<HTMLButtonElement>(
				`[aria-label="${m.history_day_label()}"] button`
			)
		];
		const times = () => [
			...document.querySelectorAll<HTMLButtonElement>(
				`[aria-label="${m.history_day_label()}"] ~ div button`
			)
		];
		// Real buttons, in the tab order: no tabindex taking them out of it.
		for (const chip of [...days, ...times()]) {
			expect(chip.tagName).toBe('BUTTON');
			expect(chip.disabled).toBe(false);
			expect(chip.tabIndex).toBeGreaterThanOrEqual(0);
		}
		// Enter or Space on a focused button is a click: day chip first, the focus stays on it.
		days[0].focus();
		expect(document.activeElement).toBe(days[0]);
		days[0].click();
		await settle();
		expect(document.activeElement).toBe(days[0]);
		expect(days[0].getAttribute('aria-pressed')).toBe('true');
		expect(days[1].getAttribute('aria-pressed')).toBe('false');
		// Then the times of that day: the first day has two changes.
		const first = times();
		expect(first).toHaveLength(2);
		first[0].focus();
		first[0].click();
		await settle();
		expect(view.position).toBe(1);
		expect(times()[0].getAttribute('aria-pressed')).toBe('true');
		expect(times()[1].getAttribute('aria-pressed')).toBe('false');
		expect(document.activeElement).toBe(times()[0]);
	});
});

const expectedDate = (at: number) => badgeDate(at, getLocale(), NOW_S);

void CHANGES;
