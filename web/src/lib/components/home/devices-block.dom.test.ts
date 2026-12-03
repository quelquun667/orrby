import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { createMockDevicesApi } from '#lib/addons/devices/mock.ts';
import { DevicesStore } from '#lib/addons/devices/store.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import DevicesBlock from './DevicesBlock.svelte';

/*
 * The Devices block of the home page in a DOM, with the in-memory Devices
 * API: Alex's iPhone (online), a laptop and a tablet (offline), and this
 * browser, the Firefox on Linux that registers.
 */
const realMatchMedia = window.matchMedia;
let mounted: object[] = [];

function windowWith(reducedMotion: boolean): void {
	window.matchMedia = ((query: string) => ({
		matches: reducedMotion && query.includes('prefers-reduced-motion'),
		media: query,
		addEventListener() {},
		removeEventListener() {},
		addListener() {},
		removeListener() {},
		dispatchEvent: () => false,
		onchange: null
	})) as unknown as typeof window.matchMedia;
}

async function settle(rounds = 6): Promise<void> {
	for (let i = 0; i < rounds; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function show(
	options: { reduced?: boolean; uploadStepMs?: number; extraDevices?: number } = {}
) {
	windowWith(options.reduced ?? false);
	const api = createMockDevicesApi({ uploadStepMs: options.uploadStepMs ?? 0 });
	const extra = options.extraDevices ?? 0;
	if (extra > 0) {
		// More devices than the ring shows: the hello of the server lists them too.
		const connect = api.connect.bind(api);
		api.connect = (deviceId, onMessage, onClose) =>
			connect(
				deviceId,
				(message) => {
					if (message.type === 'hello') {
						const self = message.device;
						const more = Array.from({ length: extra }, (_, i) => ({
							...self,
							id: `dev-extra-${i}`,
							name: `Extra ${i}`
						}));
						message = { ...message, devices: [...message.devices, ...more] };
					}
					onMessage(message);
				},
				onClose
			);
	}
	const store = new DevicesStore(api, {
		idStorage: { read: () => undefined, write: () => {} },
		userAgent: () => 'Mozilla/5.0 (X11; Linux) Gecko/20100101 Firefox/130.0'
	});
	store.start();
	mounted.push(mount(DevicesBlock, { target: document.body, props: { store } }));
	await settle();
	return store;
}

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	window.matchMedia = realMatchMedia;
	vi.restoreAllMocks();
});

const buttonOf = (id: string) =>
	document.querySelector<HTMLButtonElement>(`[data-device-button="${id}"]`);
const modelOf = (id: string) => document.querySelector<HTMLElement>(`[data-device="${id}"]`);
const foot = () => document.querySelector('[data-devices-foot]')?.textContent ?? '';
const orbit = () => document.querySelector<HTMLElement>('.orbit');

function fileDrop(file: File): Event {
	const drop = new Event('drop', { bubbles: true, cancelable: true });
	Object.defineProperty(drop, 'dataTransfer', { value: { files: [file], types: ['Files'] } });
	return drop;
}

describe('the devices around the server', () => {
	it('shows this device, marked, and the others, online ones first', async () => {
		const store = await show();
		const me = store.me!;
		const mine = buttonOf(me.id)!;
		expect(mine.getAttribute('aria-label')).toBe(m.home_devices_this_label({ name: me.name }));
		expect(mine.getAttribute('aria-disabled')).toBe('true');
		expect(mine.textContent).toContain(m.addon_devices_this());
		const buttons = [...document.querySelectorAll('[data-device-button]')].map((b) =>
			b.getAttribute('data-device-button')
		);
		expect(buttons).toEqual([me.id, 'dev-iphone', 'dev-laptop', 'dev-tablet']);
	});

	it('tells online from offline devices, in the words and in the model', async () => {
		await show();
		expect(buttonOf('dev-iphone')!.textContent).toContain(m.addon_devices_online());
		expect(modelOf('dev-iphone')!.classList.contains('off')).toBe(false);
		const laptop = buttonOf('dev-laptop')!;
		expect(laptop.textContent).toContain(m.addon_devices_last_seen({ when: '' }).split(' ')[0]);
		expect(laptop.textContent).not.toContain(m.addon_devices_online());
		expect(modelOf('dev-laptop')!.classList.contains('off')).toBe(true);
		// Each model is drawn for what the name says.
		expect(modelOf('dev-iphone')!.dataset['kind']).toBe('phone');
		expect(modelOf('dev-laptop')!.dataset['kind']).toBe('laptop');
		expect(modelOf('dev-tablet')!.dataset['kind']).toBe('tab');
	});

	it('draws nothing but the server while this browser is not registered yet', async () => {
		windowWith(false);
		const store = new DevicesStore(createMockDevicesApi());
		mounted.push(mount(DevicesBlock, { target: document.body, props: { store } }));
		await settle();
		expect(document.querySelectorAll('[data-device-button]')).toHaveLength(0);
		expect(foot()).toBe(m.addon_devices_connecting());
	});
});

describe('sending a file from the block', () => {
	it('sends a file dropped on a device, as the Devices list does', async () => {
		const store = await show();
		const drop = fileDrop(new File(['hello'], 'note.txt', { type: 'text/plain' }));
		modelOf('dev-iphone')!.dispatchEvent(drop);
		await settle();
		expect(drop.defaultPrevented).toBe(true);
		expect(store.outgoing[0]).toMatchObject({
			name: 'note.txt',
			toName: 'iPhone',
			phase: 'waiting'
		});
		expect(foot()).toContain('note.txt');
	});

	it('names the target while a file is dragged over it', async () => {
		await show();
		const over = new Event('dragover', { bubbles: true, cancelable: true });
		Object.defineProperty(over, 'dataTransfer', { value: { files: [], types: ['Files'] } });
		modelOf('dev-iphone')!.dispatchEvent(over);
		await settle(2);
		expect(over.defaultPrevented).toBe(true);
		expect(foot()).toBe(m.addon_devices_drop_here({ name: 'iPhone' }));
		expect(modelOf('dev-iphone')!.classList.contains('target')).toBe(true);
	});

	it('does not send to this device', async () => {
		const store = await show();
		const drop = fileDrop(new File(['x'], 'self.txt'));
		modelOf(store.me!.id)!.dispatchEvent(drop);
		await settle();
		expect(drop.defaultPrevented).toBe(false);
		expect(store.outgoing).toHaveLength(0);
	});

	it('a device is a button: Enter (a click) opens the choice of a file, and the file chosen is sent', async () => {
		const store = await show();
		const picker = document.querySelector<HTMLInputElement>('input[type="file"]')!;
		const opened = vi.spyOn(picker, 'click');
		const button = buttonOf('dev-laptop')!;
		expect(button.tagName).toBe('BUTTON');
		expect(button.type).toBe('button');
		expect(button.tabIndex).toBeGreaterThanOrEqual(0);
		button.focus();
		expect(document.activeElement).toBe(button);
		button.click();
		expect(opened).toHaveBeenCalledOnce();
		Object.defineProperty(picker, 'files', {
			configurable: true,
			value: [new File(['abc'], 'plan.pdf', { type: 'application/pdf' })]
		});
		picker.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
		expect(store.outgoing[0]).toMatchObject({ name: 'plan.pdf', toName: 'Laptop (work)' });
	});

	it("this device's own button opens nothing", async () => {
		const store = await show();
		const picker = document.querySelector<HTMLInputElement>('input[type="file"]')!;
		const opened = vi.spyOn(picker, 'click');
		buttonOf(store.me!.id)!.click();
		expect(opened).not.toHaveBeenCalled();
	});

	it('shows a send going through the server: the route, the dot, the line under the scene', async () => {
		const store = await show({ uploadStepMs: 120 });
		expect(document.querySelector('[data-route]')).toBeNull();
		const drop = fileDrop(new File(['0123456789'], 'film.mov', { type: 'video/quicktime' }));
		modelOf('dev-iphone')!.dispatchEvent(drop);
		await settle(2);
		expect(store.outgoing[0]?.phase).toBe('sending');
		const route = document.querySelector('[data-route]')!;
		expect(route).not.toBeNull();
		expect(route.classList.contains('wait')).toBe(false);
		// From this device to the server, then on to the target.
		expect(route.querySelectorAll('line')).toHaveLength(2);
		expect(document.querySelector('[data-pulse]')!.classList.contains('go')).toBe(true);
		expect(foot()).toContain('film.mov');
		expect(foot()).toContain('iPhone');
		// Once the server has it whole, the file waits there: the route stays, grey, the dot still.
		await settle(80);
		expect(store.outgoing[0]?.phase).toBe('waiting');
		expect(document.querySelector('[data-route]')!.classList.contains('wait')).toBe(true);
		expect(document.querySelector('[data-pulse]')!.classList.contains('go')).toBe(false);
	});
});

describe('the line under the scene', () => {
	const live = () => document.querySelector('[aria-live]');

	it('keeps the percentage out of the live region: only the start of a send is announced', async () => {
		await show({ uploadStepMs: 120 });
		modelOf('dev-iphone')!.dispatchEvent(fileDrop(new File(['0123456789'], 'film.mov')));
		await settle(2);
		const progress = document.querySelector('[data-devices-progress]')!;
		expect(progress.textContent).toMatch(/\d\s?%/);
		expect(live()!.contains(progress)).toBe(false);
		expect(live()!.textContent).not.toMatch(/%/);
		expect(live()!.textContent).toContain('film.mov');
		const before = live()!.textContent;
		await settle(3);
		expect(live()!.textContent).toBe(before);
	});

	it('follows the send the route shows, not the last row of the list', async () => {
		const store = await show({ uploadStepMs: 120 });
		modelOf('dev-iphone')!.dispatchEvent(fileDrop(new File(['0123456789'], 'film.mov')));
		await settle(2);
		const sending = store.outgoing[0]!;
		expect(sending.phase).toBe('sending');
		store.outgoing = [
			...store.outgoing,
			{ ...sending, key: 99, name: 'old.txt', phase: 'saved' }
		];
		await settle(1);
		expect(foot()).toContain('film.mov');
		expect(foot()).not.toContain('old.txt');
	});

	it('gives the line back to the help once a send is over', async () => {
		const store = await show();
		modelOf('dev-iphone')!.dispatchEvent(fileDrop(new File(['hello'], 'note.txt')));
		await settle();
		expect(foot()).toContain('note.txt');
		for (const phase of ['saved', 'declined', 'expired'] as const) {
			store.outgoing = store.outgoing.map((r) => ({ ...r, phase }));
			await settle(1);
			expect(foot()).toBe(m.home_devices_hint());
		}
	});
});

describe('more devices than the ring shows', () => {
	it('offers "See the N devices", which opens the Devices dialog', async () => {
		const store = await show({ extraDevices: 6 });
		const more = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) =>
			b.textContent?.includes(m.home_devices_more({ count: 10 }))
		);
		expect(more).toBeDefined();
		expect(document.querySelectorAll('[data-device-button]')).toHaveLength(6);
		expect(store.dialogOpen).toBe(false);
		more!.click();
		await settle(1);
		expect(store.dialogOpen).toBe(true);
	});
});

describe('sending to a device that is offline', () => {
	it('goes up at once and waits on the server for the device to come back', async () => {
		const store = await show();
		expect(store.others.find((d) => d.id === 'dev-laptop')!.online).toBe(false);
		modelOf('dev-laptop')!.dispatchEvent(fileDrop(new File(['abc'], 'plan.pdf')));
		await settle();
		expect(store.outgoing[0]).toMatchObject({
			name: 'plan.pdf',
			toName: 'Laptop (work)',
			phase: 'waiting'
		});
		expect(foot()).toContain('plan.pdf');
		expect(document.querySelector('[data-route]')!.classList.contains('wait')).toBe(true);
	});
});

describe('turning the ring', () => {
	it('turns with its buttons, and the devices keep facing the viewer', async () => {
		await show();
		const right = document.querySelector<HTMLButtonElement>(
			`button[aria-label="${m.home_turn_right()}"]`
		)!;
		right.click();
		await settle(2);
		expect(orbit()!.style.transform).toBe('rotateZ(45deg)');
		expect(document.querySelector<HTMLElement>('.ctr')!.style.transform).toBe(
			'rotateZ(-45deg)'
		);
	});

	it('with reduced motion it stays still: no turn buttons, no dragging, nothing travels', async () => {
		await show({ reduced: true, uploadStepMs: 120 });
		expect(document.querySelector(`button[aria-label="${m.home_turn_right()}"]`)).toBeNull();
		const scene = document.querySelector<HTMLElement>('[role="group"]')!;
		scene.dispatchEvent(
			new PointerEvent('pointerdown', { button: 0, clientX: 10, clientY: 10, bubbles: true })
		);
		scene.dispatchEvent(
			new PointerEvent('pointermove', { clientX: 200, clientY: 40, bubbles: true })
		);
		await settle(2);
		expect(orbit()!.style.transform).toBe('rotateZ(0deg)');
		// A send still shows its route, but the dot does not travel.
		modelOf('dev-iphone')!.dispatchEvent(fileDrop(new File(['0123456789'], 'film.mov')));
		await settle(2);
		expect(document.querySelector('[data-route]')).not.toBeNull();
		expect(document.querySelector('[data-pulse]')!.classList.contains('go')).toBe(false);
	});

	it('turns when dragged on the scene, but not when a device button is pressed', async () => {
		const store = await show();
		const scene = document.querySelector<HTMLElement>('[role="group"]')!;
		const press = (target: Element) =>
			target.dispatchEvent(
				new PointerEvent('pointerdown', {
					button: 0,
					clientX: 10,
					clientY: 10,
					bubbles: true
				})
			);
		const dragTo = (x: number) =>
			scene.dispatchEvent(
				new PointerEvent('pointermove', { clientX: x, clientY: 10, bubbles: true })
			);
		press(buttonOf(store.me!.id)!);
		dragTo(110);
		await settle(2);
		expect(orbit()!.style.transform).toBe('rotateZ(0deg)');
		press(scene);
		dragTo(110);
		await settle(2);
		expect(orbit()!.style.transform).toBe('rotateZ(50deg)');
	});
});
