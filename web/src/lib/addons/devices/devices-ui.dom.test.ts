import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import type { AddedAddon } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { shellParts, useFrontends } from '../registry.ts';
import { canOfferSendTo } from './menu.ts';
import DevicesButton from './DevicesButton.svelte';
import DevicesHost from './DevicesHost.svelte';
import { createMockDevicesApi } from './mock.ts';
import { DevicesStore } from './store.svelte.ts';

/*
 * The Devices screens in a DOM: the notification of a received file and the
 * Devices dialog (focus, Tab, Escape), with the in-memory API, whose browser
 * has two files waiting from the iPhone.
 */

let mounted: object[] = [];

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function start() {
	const store = new DevicesStore(createMockDevicesApi({ uploadStepMs: 0 }), {
		idStorage: { read: () => undefined, write: () => {} },
		userAgent: () => 'Mozilla/5.0 (X11; Linux) Gecko/20100101 Firefox/130.0'
	});
	const opener = document.createElement('button');
	opener.textContent = 'opener';
	document.body.append(opener);
	mounted.push(mount(DevicesHost, { target: document.body, props: { store } }));
	await settle();
	return { store, opener };
}

const key = (target: EventTarget, name: string) =>
	target.dispatchEvent(
		new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })
	);
const region = () =>
	document.querySelector<HTMLElement>(
		`[role="region"][aria-label="${m.addon_devices_incoming_label()}"]`
	);
const cards = () => [...(region()?.querySelectorAll<HTMLElement>('section[role="group"]') ?? [])];
const controls = (root: Element) => [
	...root.querySelectorAll<HTMLElement>('button:not([disabled]), a[href]')
];
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');

afterEach(() => {
	for (const instance of mounted) void unmount(instance);
	mounted = [];
	document.body.innerHTML = '';
});

describe('the notification of a received file', () => {
	it('names the file, its size, its origin and when it is deleted, and offers the three actions', async () => {
		await start();
		expect(cards()).toHaveLength(2);
		const first = cards()[0];
		expect(first.textContent).toContain('Holiday photo.jpg');
		expect(first.textContent).toContain(m.addon_devices_incoming_from({ device: 'iPhone' }));
		expect(first.textContent).toContain(m.addon_devices_expires_hours({ hours: 24 }));
		expect(first.querySelector('img')?.getAttribute('src')).toMatch(/^data:image\/svg/);
		// Tab reaches, in this order: Save to, Download, Decline, Later.
		expect(controls(first).map((c) => c.textContent?.trim())).toEqual([
			m.addon_devices_save_to(),
			m.action_download(),
			m.addon_devices_decline(),
			m.addon_devices_later()
		]);
		expect(
			controls(first).every(
				(c) => c.tagName !== 'BUTTON' || (c as HTMLButtonElement).type === 'button'
			)
		).toBe(true);
	});

	it('is put off by Escape inside a card, and the focus goes on to the next card', async () => {
		const { store } = await start();
		const [first, second] = cards();
		controls(first)[1].focus();
		key(document.activeElement!, 'Escape');
		await settle();
		expect(cards()).toHaveLength(1);
		expect(cards()[0]).toBe(second);
		expect(second.contains(document.activeElement)).toBe(true);
		// The file still waits: it is in the dialog's list.
		expect(store.incoming).toHaveLength(2);
		expect(store.notified).toHaveLength(1);
	});

	it('leaves the focus on the Devices button when the last card goes', async () => {
		const { store } = await start();
		const button = document.createElement('button');
		button.setAttribute('data-devices-button', '');
		document.body.append(button);
		for (const send of [...store.incoming]) {
			controls(cards()[0])[0].focus();
			key(document.activeElement!, 'Escape');
			await settle();
			expect(store.hidden).toContain(send.id);
		}
		expect(region()).toBeNull();
		expect(document.activeElement).toBe(button);
	});

	it('opens "Save to..." as a dialog with the focus inside, Tab kept in, Escape closing it', async () => {
		const { store } = await start();
		controls(cards()[0])[0].click();
		await settle();
		expect(store.saving?.name).toBe('Holiday photo.jpg');
		const box = dialog()!;
		expect(box).not.toBeNull();
		expect(box.contains(document.activeElement)).toBe(true);
		const inside = controls(box);
		inside.at(-1)!.focus();
		key(inside.at(-1)!, 'Tab');
		await settle();
		expect(box.contains(document.activeElement)).toBe(true);
		key(document.activeElement!, 'Escape');
		await settle();
		expect(dialog()).toBeNull();
		expect(store.saving).toBeNull();
	});
});

describe('the Devices dialog', () => {
	it('opens from the button with the focus inside, lists this device and the others, and closes on Escape', async () => {
		const { store, opener } = await start();
		mounted.push(mount(DevicesButton, { target: document.body, props: { store } }));
		await settle();
		const button = document.querySelector<HTMLButtonElement>('[data-devices-button]')!;
		expect(button.getAttribute('aria-label')).toBe(
			m.addon_devices_button_waiting({ count: 2 })
		);
		opener.focus();
		button.focus();
		button.click();
		await settle();
		const box = dialog()!;
		expect(box.contains(document.activeElement)).toBe(true);
		expect(box.textContent).toContain('Firefox on Linux');
		expect(box.textContent).toContain(m.addon_devices_this());
		expect(box.textContent).toContain('iPhone');
		expect(box.textContent).toContain('Laptop (work)');
		expect(box.textContent).toContain(m.addon_devices_offline_hint());
		// Tab stays inside.
		const inside = controls(box);
		inside.at(-1)!.focus();
		key(inside.at(-1)!, 'Tab');
		await settle();
		expect(box.contains(document.activeElement)).toBe(true);
		key(document.activeElement!, 'Escape');
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(button);
	});

	it('renames this device on Enter, and Escape in the field only cancels the rename', async () => {
		const { store } = await start();
		store.dialogOpen = true;
		await settle();
		const open = () =>
			document.querySelector<HTMLButtonElement>(
				`button[aria-label="${m.addon_devices_rename()}"]`
			)!;
		open().click();
		await settle();
		const field = document.querySelector<HTMLInputElement>('input[maxlength="60"]')!;
		expect(document.activeElement).toBe(field);
		key(field, 'Escape');
		await settle();
		expect(dialog()).not.toBeNull();
		expect(document.querySelector('input[maxlength="60"]')).toBeNull();
		open().click();
		await settle();
		const input = document.querySelector<HTMLInputElement>('input[maxlength="60"]')!;
		input.value = 'Bureau';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		input.form!.requestSubmit();
		await settle();
		expect(store.me?.name).toBe('Bureau');
		expect(dialog()!.textContent).toContain('Bureau');
	});

	it('sends a file dropped on a device and shows what became of it', async () => {
		const { store } = await start();
		store.dialogOpen = true;
		await settle();
		const row = document.querySelector('[data-device="dev-iphone"]')!;
		const file = new File(['hello'], 'note.txt', { type: 'text/plain' });
		const drop = new Event('drop', { bubbles: true, cancelable: true });
		Object.defineProperty(drop, 'dataTransfer', { value: { files: [file], types: ['Files'] } });
		row.dispatchEvent(drop);
		await settle();
		expect(drop.defaultPrevented).toBe(true);
		expect(store.outgoing[0]).toMatchObject({
			name: 'note.txt',
			phase: 'waiting',
			toName: 'iPhone'
		});
		expect(dialog()!.textContent).toContain('note.txt');
	});
});

describe('forgetting a device', () => {
	const forgetButton = (name: string) =>
		document.querySelector<HTMLButtonElement>(
			`button[aria-label="${m.addon_devices_forget_label({ name })}"]`
		);

	const top = () =>
		[...document.querySelectorAll<HTMLElement>('[role="dialog"][data-state="open"]')].at(-1)!;

	it('is offered for a device that is offline only, and asks first', async () => {
		const { store } = await start();
		store.dialogOpen = true;
		await settle();
		expect(forgetButton('iPhone')).toBeNull();
		expect(forgetButton('Laptop (work)')).not.toBeNull();
		forgetButton('Laptop (work)')!.click();
		await settle();
		const box = top();
		expect(box.textContent).toContain(m.addon_devices_forget_title({ name: 'Laptop (work)' }));
		expect(box.textContent).toContain(m.addon_devices_forget_description());
		// Nothing is forgotten before the confirmation.
		expect(store.devices.map((d) => d.name)).toContain('Laptop (work)');
		expect(box.contains(document.activeElement)).toBe(true);
	});

	it('forgets the device on confirmation, and not when cancelled', async () => {
		const { store } = await start();
		store.dialogOpen = true;
		await settle();
		forgetButton('Laptop (work)')!.click();
		await settle();
		key(document.activeElement!, 'Escape');
		await settle();
		expect(store.devices.map((d) => d.name)).toContain('Laptop (work)');
		forgetButton('Laptop (work)')!.click();
		await settle();
		const confirm = [...top().querySelectorAll<HTMLButtonElement>('button')].find(
			(b) => b.textContent?.trim() === m.addon_devices_forget_confirm()
		)!;
		confirm.click();
		await settle();
		expect(store.devices.map((d) => d.name)).not.toContain('Laptop (work)');
		expect(forgetButton('Laptop (work)')).toBeNull();
	});
});

describe('what the shell knows of the component', () => {
	const added = (state: AddedAddon['state']): AddedAddon[] => [
		{ id: 'devices', state, menu: [] }
	];

	it('offers its parts only while it runs', () => {
		const frontend = {
			id: 'devices',
			menuLabels: {},
			topBar: async () => ({ default: DevicesButton }),
			host: async () => ({ default: DevicesHost })
		};
		const restore = useFrontends([frontend as never]);
		expect(shellParts(added('added'), 'topBar').map((p) => p.id)).toEqual(['devices']);
		expect(shellParts(added('added'), 'host').map((p) => p.id)).toEqual(['devices']);
		for (const state of ['error', 'waiting_tools'] as const) {
			expect(shellParts(added(state), 'host'), state).toEqual([]);
		}
		expect(shellParts([], 'topBar')).toEqual([]);
		restore();
	});

	it('offers "Send to..." for files only, while the component runs', () => {
		expect(canOfferSendTo([{ kind: 'file' }], added('added'))).toBe(true);
		expect(canOfferSendTo([{ kind: 'file' }, { kind: 'folder' }], added('added'))).toBe(false);
		expect(canOfferSendTo([{ kind: 'file' }], added('error'))).toBe(false);
		expect(canOfferSendTo([{ kind: 'file' }], [])).toBe(false);
		expect(canOfferSendTo([], added('added'))).toBe(false);
	});
});
