import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createMockDevicesApi } from './mock.ts';
import SendToDialog from './SendToDialog.svelte';
import { DevicesStore } from './store.svelte.ts';

/*
 * "Send to...", with a long list of devices (a household that never forgets
 * one): the list scrolls inside the dialog, and the title and the buttons
 * stay in the window. jsdom does not lay out, so these tests check the
 * structure that makes it so (a bounded form, a scrolling list, the buttons
 * outside of it); the screenshots of the pull request show it at work.
 */

let mounted: object[] = [];
let stores: DevicesStore[] = [];

// The offline devices were seen 3, 10 and 17 hours ago: after midnight the
// three moments all read "yesterday". The clock stays at 3 pm, so they read
// apart whatever the hour of the run; only Date is faked, the timers of
// settle() keep running.
beforeEach(() => {
	vi.useFakeTimers({ toFake: ['Date'] });
	vi.setSystemTime(new Date(2026, 10, 23, 15, 0, 0));
});

afterEach(() => {
	vi.useRealTimers();
	for (const instance of mounted) void unmount(instance);
	for (const store of stores) store.stop();
	mounted = [];
	stores = [];
	document.body.innerHTML = '';
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

let opener: HTMLButtonElement | null = null;
let closed = 0;

function key(target: EventTarget, name: string) {
	target.dispatchEvent(
		new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })
	);
}

async function open(many: number) {
	closed = 0;
	opener = document.createElement('button');
	opener.type = 'button';
	document.body.append(opener);
	opener.focus();
	const store = new DevicesStore(createMockDevicesApi({ uploadStepMs: 0, many }), {
		idStorage: { read: () => undefined, write: () => {} },
		userAgent: () => 'Mozilla/5.0 (X11; Linux) Gecko/20100101 Firefox/130.0'
	});
	stores.push(store);
	store.start();
	// The shell runs the store before anyone opens a menu: the list is there when the dialog opens.
	await settle();
	mounted.push(
		mount(SendToDialog, {
			target: document.body,
			props: {
				entries: [{ id: 'n1', name: 'report.pdf' }],
				store,
				onclosed: () => closed++
			}
		})
	);
	await settle();
	return store;
}

describe('the "Send to..." dialog with twenty devices', () => {
	it('keeps the list in its own scrolling area, with the title and the buttons outside of it', async () => {
		const store = await open(20);
		const dialog = document.querySelector<HTMLElement>('[role="dialog"]')!;
		expect(store.others.length).toBeGreaterThan(20);
		const list = dialog.querySelector<HTMLElement>('[role="radiogroup"]')!;
		expect(list.querySelectorAll('input[type="radio"]').length).toBe(store.others.length);
		// The list scrolls...
		expect(list.className).toContain('overflow-y-auto');
		expect(list.className).toContain('min-h-0');
		// ...inside a form that cannot outgrow the window...
		const form = list.closest('form')!;
		expect(form.className).toMatch(/max-h-\[calc\(100dvh-/);
		expect(form.className).toContain('flex-col');
		// ...and the title and the buttons are not in the list.
		const send = [...dialog.querySelectorAll('button')].find((b) => b.type === 'submit')!;
		expect(form.contains(send)).toBe(true);
		expect(list.contains(send)).toBe(false);
		expect(list.contains(dialog.querySelector('[data-slot="dialog-title"]'))).toBe(false);
	});

	it('tells the offline devices apart by when they were seen, the online ones first', async () => {
		await open(3);
		const rows = [...document.querySelectorAll('[role="radiogroup"] label')].map((row) =>
			row.textContent?.replace(/\s+/g, ' ').trim()
		);
		expect(rows[0]).toContain('iPhone');
		expect(rows[0]).toContain('Online');
		const chrome = rows.filter((row) => row?.includes('Chrome on Linux'));
		expect(chrome).toHaveLength(3);
		// Three browsers with the same name, three different moments.
		expect(chrome.every((row) => /Offline, seen /.test(row!))).toBe(true);
		expect(new Set(chrome).size).toBe(3);
	});

	it('leaves room for the close button, which is 44 px wide on a touch screen', async () => {
		await open(2);
		const header = document.querySelector('[data-slot="dialog-header"]')!;
		const content = document.querySelector('[data-slot="dialog-content"]')!;
		const close = document.querySelector(
			'[data-slot="dialog-content"] > button[class*="absolute"]'
		)!;
		// Close button: 12 px from the edge, up to 44 px wide (size-11); the dialog pads 20 px (p-5).
		// The header keeps the room, once for every dialog, when the content shows the button.
		expect(close.className).toContain('pointer-coarse:size-11');
		expect(content.hasAttribute('data-close-button')).toBe(true);
		const coarse = /group-data-\[close-button\]\/dialog:pointer-coarse:pe-(\d+)(?:\s|$)/;
		const padding = Number(coarse.exec(header.className)?.[1] ?? 0) * 4;
		expect(padding).toBeGreaterThanOrEqual(12 + 44 - 20);
	});
});

describe('the "Send to..." dialog, as a dialog', () => {
	it('puts the focus on the chosen device when it opens', async () => {
		const store = await open(5);
		const dialog = document.querySelector<HTMLElement>('[role="dialog"]')!;
		const active = document.activeElement as HTMLInputElement;
		expect(dialog.contains(active)).toBe(true);
		expect(active.type).toBe('radio');
		expect(active.checked).toBe(true);
		expect(active.value).toBe(store.others[0].id);
	});

	it('keeps Tab inside: from the last control it wraps, and focus cannot leave', async () => {
		await open(5);
		const dialog = document.querySelector<HTMLElement>('[role="dialog"]')!;
		const controls = [...dialog.querySelectorAll<HTMLElement>('button:not([disabled]), input')];
		controls.at(-1)!.focus();
		key(controls.at(-1)!, 'Tab');
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
		opener!.focus();
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
	});

	it('is one group of native radios with one name, which arrow keys walk through', async () => {
		await open(5);
		const group = document.querySelector<HTMLElement>('[role="radiogroup"]')!;
		const radios = [...group.querySelectorAll<HTMLInputElement>('input')];
		expect(radios.length).toBeGreaterThan(5);
		expect(radios.every((radio) => radio.type === 'radio')).toBe(true);
		expect(new Set(radios.map((radio) => radio.name)).size).toBe(1);
		// A name for a screen reader, from a visible-or-hidden label of the group.
		const labelledby = group.getAttribute('aria-labelledby');
		const name = labelledby
			? document.getElementById(labelledby)?.textContent
			: group.getAttribute('aria-label');
		expect(name?.trim()).toBe('Device');
	});

	it('sends with the one submit button, and every other button does not submit', async () => {
		await open(2);
		const dialog = document.querySelector<HTMLElement>('[role="dialog"]')!;
		const buttons = [...dialog.querySelectorAll<HTMLButtonElement>('button')];
		expect(buttons.filter((button) => button.type === 'submit')).toHaveLength(1);
		buttons.find((button) => button.type === 'submit')!.click();
		await settle();
		expect(closed).toBe(1);
		expect(document.querySelector('[role="dialog"]')).toBeNull();
	});

	it('closes on Escape and gives the focus back to the button that opened it', async () => {
		await open(2);
		const dialog = document.querySelector<HTMLElement>('[role="dialog"]')!;
		key(document.activeElement ?? dialog, 'Escape');
		await settle();
		expect(document.querySelector('[role="dialog"]')).toBeNull();
		expect(closed).toBe(1);
		expect(document.activeElement).toBe(opener);
	});
});
