import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import * as m from '#lib/paraglide/messages.js';
import { createMockDevicesApi } from './mock.ts';
import SendToDialog from './SendToDialog.svelte';
import { DevicesStore } from './store.svelte.ts';

vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

/*
 * "Send to..." an offline device: the file waits on the server, so the
 * toast says it waits ("Waiting for ..."), and "Sent" is for a device that
 * is online.
 */

let mounted: object[] = [];
let stores: DevicesStore[] = [];

afterEach(() => {
	for (const instance of mounted) void unmount(instance);
	for (const store of stores) store.stop();
	mounted = [];
	stores = [];
	document.body.innerHTML = '';
	vi.clearAllMocks();
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function sendTo(deviceName: string) {
	const store = new DevicesStore(createMockDevicesApi({ uploadStepMs: 0 }), {
		idStorage: { read: () => undefined, write: () => {} },
		userAgent: () => 'Mozilla/5.0 (X11; Linux) Gecko/20100101 Firefox/130.0'
	});
	stores.push(store);
	store.start();
	await settle();
	mounted.push(
		mount(SendToDialog, {
			target: document.body,
			props: { entries: [{ id: 'n1', name: 'report.pdf' }], store, onclosed: () => {} }
		})
	);
	await settle();
	const radio = [...document.querySelectorAll<HTMLInputElement>('input[type="radio"]')].find(
		(input) => input.closest('label')?.textContent?.includes(deviceName)
	)!;
	radio.click();
	await settle();
	document.querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
	await settle();
}

describe('the toast after "Send to..."', () => {
	it('says the file waits when the device is offline', async () => {
		await sendTo('Laptop (work)');
		expect(toast.success).toHaveBeenCalledExactlyOnceWith(
			m.addon_devices_state_waiting({ device: 'Laptop (work)' })
		);
	});

	it('says "Sent" when the device is online', async () => {
		await sendTo('iPhone');
		expect(toast.success).toHaveBeenCalledExactlyOnceWith(
			m.addon_devices_sent({ device: 'iPhone' })
		);
	});
});
