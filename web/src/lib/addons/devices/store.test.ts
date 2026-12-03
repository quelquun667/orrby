import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import { createMockDevicesApi } from './mock.ts';
import { DevicesStore, type IdStorage } from './store.svelte.ts';
import type { Device, DevicesApi, DevicesServerMessage, Send, SendsResponse } from './types';

/*
 * The Devices store: nothing opened before `start` or after `stop`, the
 * socket's wait that grows, `replaced` that stops the tries, and the messages
 * turned into state (a fake clock drives every wait).
 */

const me: Device = {
	id: 'me',
	name: 'Firefox on Linux',
	online: true,
	lastSeenAt: '2026-11-22T10:00:00Z',
	createdAt: '2026-11-01T10:00:00Z'
};
const other: Device = { ...me, id: 'phone', name: 'iPhone' };
const send = (id: string, state: Send['state'] = 'pending', to = me, from = other): Send => ({
	id,
	from: { id: from.id, name: from.name },
	to: { id: to.id, name: to.name },
	name: `${id}.jpg`,
	size: 10,
	mime: 'image/jpeg',
	hasPreview: true,
	state,
	createdAt: '2026-11-22T10:00:00Z',
	expiresAt: '2026-11-23T10:00:00Z',
	savedAs: null
});

function memory(): IdStorage {
	let id: string | undefined;
	return { read: () => id, write: (value) => (id = value) };
}

/** An API whose socket the test drives. */
function fake() {
	const sockets: {
		message: (m: DevicesServerMessage) => void;
		close: (reconnect: boolean) => void;
		closed: ReturnType<typeof vi.fn>;
	}[] = [];
	const base = createMockDevicesApi({ uploadStepMs: 0, empty: true });
	const api: DevicesApi = {
		...base,
		createSend: vi.fn(base.createSend),
		uploadSend: vi.fn(base.uploadSend),
		registerDevice: vi.fn(async () => me),
		connect: vi.fn((_id, onMessage, onClose) => {
			const closed = vi.fn();
			sockets.push({ message: onMessage, close: (r) => onClose?.(r), closed });
			return { close: closed };
		})
	};
	return { api, sockets };
}

const flush = () => vi.advanceTimersByTimeAsync(0);
const hello = (pending: Send[] = []): DevicesServerMessage => ({
	type: 'hello',
	device: me,
	devices: [me, other],
	pending
});

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe('opening and closing', () => {
	it('opens nothing before start, and registers then connects at start', async () => {
		const { api, sockets } = fake();
		const store = new DevicesStore(api, {
			idStorage: memory(),
			userAgent: () => 'x Firefox/1 Linux'
		});
		await vi.advanceTimersByTimeAsync(5000);
		expect(api.registerDevice).not.toHaveBeenCalled();
		expect(api.connect).not.toHaveBeenCalled();
		store.start();
		expect(store.link).toBe('connecting');
		await flush();
		expect(api.registerDevice).toHaveBeenCalledWith({
			id: undefined,
			name: 'Firefox on Linux'
		});
		expect(api.connect).toHaveBeenCalledTimes(1);
		sockets[0].message(hello());
		expect(store.link).toBe('online');
		store.stop();
	});

	it('closes the socket and every timer at stop: no try follows', async () => {
		const { api, sockets } = fake();
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello());
		sockets[0].close(true);
		expect(store.link).toBe('reconnecting');
		store.stop();
		await vi.advanceTimersByTimeAsync(120_000);
		expect(api.connect).toHaveBeenCalledTimes(1);
		expect(vi.getTimerCount()).toBe(0);
		expect(store.link).toBe('idle');
	});

	it('remembers its id in the storage and sends it back', async () => {
		const { api } = fake();
		const idStorage = memory();
		idStorage.write('me');
		const store = new DevicesStore(api, { idStorage });
		store.start();
		await flush();
		expect(api.registerDevice).toHaveBeenCalledWith(expect.objectContaining({ id: 'me' }));
		store.stop();
	});
});

describe('reconnecting', () => {
	it('waits 1 s, then 2 s, then 4 s while it keeps failing, and starts again after a hello', async () => {
		const { api, sockets } = fake();
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello());
		sockets[0].close(true);
		await vi.advanceTimersByTimeAsync(999);
		expect(api.connect).toHaveBeenCalledTimes(1);
		await vi.advanceTimersByTimeAsync(1);
		expect(api.connect).toHaveBeenCalledTimes(2);
		// No hello: the second drop waits twice as long.
		sockets[1].close(true);
		await vi.advanceTimersByTimeAsync(1999);
		expect(api.connect).toHaveBeenCalledTimes(2);
		await vi.advanceTimersByTimeAsync(1);
		expect(api.connect).toHaveBeenCalledTimes(3);
		sockets[2].close(true);
		await vi.advanceTimersByTimeAsync(3999);
		expect(api.connect).toHaveBeenCalledTimes(3);
		await vi.advanceTimersByTimeAsync(1);
		expect(api.connect).toHaveBeenCalledTimes(4);
		// A hello: back to one second.
		sockets[3].message(hello());
		expect(store.link).toBe('online');
		sockets[3].close(true);
		await vi.advanceTimersByTimeAsync(1000);
		expect(api.connect).toHaveBeenCalledTimes(5);
		store.stop();
	});

	it('tries again when the registration itself fails, with the same growing wait', async () => {
		const { api } = fake();
		vi.mocked(api.registerDevice).mockRejectedValueOnce(new Error('down'));
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		expect(store.link).toBe('reconnecting');
		expect(api.connect).not.toHaveBeenCalled();
		await vi.advanceTimersByTimeAsync(1000);
		expect(api.connect).toHaveBeenCalledTimes(1);
		store.stop();
	});

	it('stops trying when another tab took the device, and resumes when asked', async () => {
		const { api, sockets } = fake();
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello());
		sockets[0].message({ type: 'replaced' });
		sockets[0].close(false);
		expect(store.link).toBe('replaced');
		await vi.advanceTimersByTimeAsync(120_000);
		expect(api.connect).toHaveBeenCalledTimes(1);
		store.resume();
		await flush();
		expect(api.connect).toHaveBeenCalledTimes(2);
		store.stop();
	});
});

describe('the messages of the socket', () => {
	async function online(pending: Send[] = []) {
		const { api, sockets } = fake();
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello(pending));
		return { store, socket: sockets[0], api };
	}

	it('shows the files that waited while this device was offline', async () => {
		const { store } = await online([send('a'), send('b')]);
		expect(store.incoming.map((s) => s.id)).toEqual(['a', 'b']);
		expect(store.notified).toHaveLength(2);
		expect(store.others.map((d) => d.id)).toEqual(['phone']);
		store.stop();
	});

	it('adds a new file, and drops one that is over', async () => {
		const { store, socket } = await online();
		socket.message({ type: 'send_pending', send: send('a') });
		expect(store.incoming).toHaveLength(1);
		socket.message({ type: 'send_updated', send: send('a', 'downloaded') });
		expect(store.incoming[0].state).toBe('downloaded');
		socket.message({ type: 'send_updated', send: send('a', 'expired') });
		expect(store.incoming).toHaveLength(0);
		store.stop();
	});

	it('puts a notification off without forgetting the file', async () => {
		const { store } = await online([send('a')]);
		store.dismiss(store.incoming[0]);
		expect(store.notified).toHaveLength(0);
		expect(store.incoming).toHaveLength(1);
		store.stop();
	});

	it('learns of a rename from the presence list', async () => {
		const { store, socket } = await online();
		socket.message({ type: 'presence', devices: [{ ...me, name: 'Bureau' }, other] });
		expect(store.me?.name).toBe('Bureau');
		store.stop();
	});
});

describe('the name this browser gets', () => {
	it('is guessed in the language of the interface', async () => {
		const { api } = fake();
		const store = new DevicesStore(api, {
			idStorage: memory(),
			userAgent: () => 'Mozilla/5.0 (X11; Linux x86_64) Chrome/130 Safari/537',
			nameWords: () => ({ on: (b, s) => `${b} sur ${s}`, browser: 'Navigateur' })
		});
		store.start();
		await flush();
		expect(api.registerDevice).toHaveBeenCalledWith({
			id: undefined,
			name: 'Chrome sur Linux'
		});
		store.stop();
	});

	it('follows the language set in the interface by default', async () => {
		const { api } = fake();
		overwriteGetLocale(() => 'fr');
		try {
			const store = new DevicesStore(api, {
				idStorage: memory(),
				userAgent: () => 'Mozilla/5.0 (X11; Linux x86_64) Chrome/130 Safari/537'
			});
			store.start();
			await flush();
			expect(api.registerDevice).toHaveBeenCalledWith({
				id: undefined,
				name: 'Chrome sur Linux'
			});
			store.stop();
		} finally {
			overwriteGetLocale(() => 'en');
		}
	});
});

describe('forgetting a device', () => {
	it('asks the server, drops the device and the files this one was sending to it', async () => {
		const { api, sockets } = fake();
		const forgetDevice = vi.spyOn(api, 'forgetDevice').mockResolvedValue(undefined);
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello());
		const gone: Device = { ...other, online: false };
		await store.sendFiles(gone, [new File(['x'], 'a.txt')]);
		expect(store.outgoing).toHaveLength(1);
		await store.forget(gone);
		expect(forgetDevice).toHaveBeenCalledWith('phone');
		expect(store.devices.map((d) => d.id)).toEqual(['me']);
		expect(store.outgoing).toHaveLength(0);
		store.stop();
	});

	it('never forgets this device', async () => {
		const { api, sockets } = fake();
		const forgetDevice = vi.spyOn(api, 'forgetDevice');
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello());
		await store.forget(me);
		expect(forgetDevice).not.toHaveBeenCalled();
		store.stop();
	});

	it('keeps the device when the server refuses', async () => {
		const { api, sockets } = fake();
		vi.spyOn(api, 'forgetDevice').mockRejectedValueOnce(new Error('down'));
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello());
		await expect(store.forget(other)).rejects.toThrow();
		expect(store.devices.map((d) => d.id)).toContain('phone');
		store.stop();
	});
});

describe('sending a file of this computer', () => {
	it('shows its progress, then what became of it at the other end', async () => {
		const { api, sockets } = fake();
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello());
		vi.mocked(api.createSend).mockImplementation(async () =>
			send('s1', 'uploading', other, me)
		);
		vi.mocked(api.uploadSend).mockImplementation(async (_id, _file, onProgress) => {
			onProgress?.(5);
			return send('s1', 'pending', other, me);
		});
		await store.sendFiles(other, [
			new File([new Uint8Array(10)], 'photo.jpg', { type: 'image/jpeg' })
		]);
		expect(api.createSend).toHaveBeenCalledWith({
			from: 'me',
			to: 'phone',
			name: 'photo.jpg',
			size: 10,
			mime: 'image/jpeg'
		});
		expect(store.outgoing[0]).toMatchObject({ name: 'photo.jpg', sent: 10, phase: 'waiting' });
		sockets[0].message({ type: 'send_updated', send: send('s1', 'saved', other, me) });
		expect(store.outgoing[0].phase).toBe('saved');
		store.stop();
	});

	it('says why a file could not be sent', async () => {
		const { api, sockets } = fake();
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello());
		const { ApiError } = await import('#lib/api/client.ts');
		vi.mocked(api.createSend).mockRejectedValue(new ApiError(413, 'quota_exceeded', 'full'));
		await store.sendFiles(other, [new File(['x'], 'big.bin')]);
		expect(store.outgoing[0]).toMatchObject({ phase: 'failed', refusal: 'quota' });
		store.stop();
	});
});

describe('the files this device sent, after a reload', () => {
	const waiting = (id: string, state: Send['state'] = 'pending') => send(id, state, other, me);

	async function loaded(outgoing: Send[]) {
		const { api, sockets } = fake();
		api.listSends = vi.fn(async () => ({ incoming: [], outgoing }));
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello());
		await flush();
		return { api, sockets, store };
	}

	it('lists the sends of this device that still wait on the server, with their state', async () => {
		const { api, store } = await loaded([
			waiting('s1'),
			waiting('s2', 'downloaded'),
			waiting('s3', 'uploading')
		]);
		expect(api.listSends).toHaveBeenCalledWith('me');
		// "uploading": a PUT of a page that left, which the expiry ends; it is not a file that waits.
		expect(store.outgoing.map((row) => [row.sendId, row.phase, row.toName])).toEqual([
			['s1', 'waiting', 'iPhone'],
			['s2', 'downloaded', 'iPhone']
		]);
		expect(store.outgoing[0]).toMatchObject({
			name: 's1.jpg',
			size: 10,
			sent: 10,
			toId: 'phone'
		});
		store.stop();
	});

	it('does not list a send twice when a new socket says hello again', async () => {
		const { sockets, store } = await loaded([waiting('s1')]);
		sockets[0].message(hello());
		await flush();
		expect(store.outgoing).toHaveLength(1);
		store.stop();
	});

	it('does not bring back a send that ended while the list was on its way', async () => {
		const { api, sockets } = fake();
		let answer: (value: SendsResponse) => void = () => {};
		api.listSends = vi.fn(() => new Promise<SendsResponse>((resolve) => (answer = resolve)));
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello());
		sockets[0].message({ type: 'send_updated', send: waiting('s1', 'declined') });
		answer({ incoming: [], outgoing: [waiting('s1')] });
		await flush();
		expect(store.outgoing).toHaveLength(0);
		store.stop();
	});

	it('does not ask again at each reconnection, but once the gap has passed', async () => {
		const { api, sockets, store } = await loaded([waiting('s1')]);
		expect(api.listSends).toHaveBeenCalledTimes(1);
		// A socket that drops every few seconds: one registration each time, one list in 30 s.
		for (let i = 0; i < 4; i++) {
			await vi.advanceTimersByTimeAsync(5_000);
			sockets[0].message(hello());
			await flush();
		}
		expect(api.listSends).toHaveBeenCalledTimes(1);
		await vi.advanceTimersByTimeAsync(31_000);
		sockets[0].message(hello());
		await flush();
		expect(api.listSends).toHaveBeenCalledTimes(2);
		store.stop();
	});

	it('does not bring back a file the person cleared away', async () => {
		const { api, sockets, store } = await loaded([waiting('s1', 'downloaded')]);
		expect(store.outgoing).toHaveLength(1);
		store.hide(store.outgoing[0]);
		await vi.advanceTimersByTimeAsync(31_000);
		sockets[0].message(hello());
		await flush();
		expect(api.listSends).toHaveBeenCalledTimes(2);
		expect(store.outgoing).toHaveLength(0);
		store.stop();
	});

	it('does not double a row of this page that is going up or has just gone up', async () => {
		const { api, sockets } = fake();
		api.listSends = vi.fn(async () => ({ incoming: [], outgoing: [waiting('s9')] }));
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello());
		await flush();
		const row = {
			key: 99,
			sendId: 's9',
			name: 's9.jpg',
			size: 10,
			toId: 'phone',
			toName: 'iPhone',
			sent: 10,
			phase: 'waiting' as const,
			refusal: null
		};
		store.outgoing = [row];
		await vi.advanceTimersByTimeAsync(31_000);
		sockets[0].message(hello());
		await flush();
		expect(store.outgoing).toEqual([row]);
		store.stop();
	});

	it('keeps working when the list cannot be read', async () => {
		const { api, sockets } = fake();
		api.listSends = vi.fn(async () => {
			throw new Error('offline');
		});
		const store = new DevicesStore(api, { idStorage: memory() });
		store.start();
		await flush();
		sockets[0].message(hello());
		await flush();
		expect(store.link).toBe('online');
		expect(store.outgoing).toHaveLength(0);
		store.stop();
	});
});
