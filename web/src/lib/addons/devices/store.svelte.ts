import { SvelteSet } from 'svelte/reactivity';
import { ApiError } from '#lib/api/client.ts';
import {
	actionable,
	cleanName,
	fateOf,
	guessDeviceName,
	reconnectDelay,
	refusalOf,
	type Fate,
	type NameWords,
	type Refusal
} from './rules.ts';
import { nameWords } from './texts.ts';
import {
	DEVICE_STORAGE_KEY,
	type CreateSendRequest,
	type Device,
	type DevicesApi,
	type DevicesServerMessage,
	type DevicesSocket,
	type Send
} from './types';

/*
 * What this browser knows of its account's devices: itself, the others,
 * the files waiting for it, and the files it is sending. One store lives
 * while the component is added (DevicesHost starts it and stops it): it
 * registers the browser, keeps the WebSocket open (a longer wait before each
 * try when it drops, none when another tab took the device over), and turns
 * the messages of the server into state. Every action is an HTTP call: the
 * socket only tells what happened.
 */

/** Where the store stands with the server. */
export type Link = 'idle' | 'connecting' | 'online' | 'reconnecting' | 'replaced' | 'failed';

/** A file this device sends (a row of the "Sending" list). */
export interface Outgoing {
	key: number;
	/** Known once the server created the send. */
	sendId: string | null;
	name: string;
	size: number;
	toId: string;
	toName: string;
	sent: number;
	/** `sending`: bytes still going up; then what became of it at the other end. */
	phase: 'sending' | 'failed' | Exclude<Fate, 'cancelled'>;
	refusal: Refusal | null;
}

/** How a browser keeps its device id; fails soft (private windows, blocked storage). */
export interface IdStorage {
	read(): string | undefined;
	write(id: string): void;
}

export function browserIdStorage(): IdStorage {
	return {
		read() {
			try {
				return localStorage.getItem(DEVICE_STORAGE_KEY) ?? undefined;
			} catch {
				return undefined;
			}
		},
		write(id) {
			try {
				localStorage.setItem(DEVICE_STORAGE_KEY, id);
			} catch {
				// Without storage the browser registers again next time: one more device, no harm.
			}
		}
	};
}

export interface StoreOptions {
	idStorage?: IdStorage;
	userAgent?: () => string;
	/** The words of the guessed name, read when the browser registers (the language then). */
	nameWords?: () => NameWords;
	now?: () => number;
}

/** How often the "deleted in ... h" texts are told the time again. */
const TICK_MS = 30_000;
/** The least time between two readings of the sends of this device: a socket that reconnects often must not ask each time. */
const OUTGOING_GAP_MS = 30_000;

export class DevicesStore {
	link = $state<Link>('idle');
	/** Why the store gave up (`devices_too_many`), null otherwise. */
	failure = $state<'too_many' | null>(null);
	me = $state.raw<Device | null>(null);
	devices = $state.raw<Device[]>([]);
	/** The files waiting for this device (pending or downloaded), oldest first. */
	incoming = $state.raw<Send[]>([]);
	outgoing = $state.raw<Outgoing[]>([]);
	/** Notifications the person put off: the file still waits, in the dialog. */
	hidden = $state.raw<string[]>([]);
	dialogOpen = $state(false);
	/** The file whose "Save to..." dialog is open. */
	saving = $state.raw<Send | null>(null);
	now = $state(0);

	readonly api: DevicesApi;
	readonly #idStorage: IdStorage;
	readonly #userAgent: () => string;
	readonly #nameWords: () => NameWords;
	readonly #clock: () => number;
	#running = false;
	#socket: DevicesSocket | null = null;
	#attempt = 0;
	#timer: ReturnType<typeof setTimeout> | undefined;
	#tick: ReturnType<typeof setInterval> | undefined;
	#round = 0;
	#key = 0;
	/** The sends this page was told are over: a list fetched before the news must not bring them back. */
	#over = new SvelteSet<string>();
	/** When the sends of this device were last asked for. */
	#listedAt = Number.NEGATIVE_INFINITY;

	constructor(api: DevicesApi, options: StoreOptions = {}) {
		this.api = api;
		this.#idStorage = options.idStorage ?? browserIdStorage();
		this.#userAgent = options.userAgent ?? (() => globalThis.navigator?.userAgent ?? '');
		this.#nameWords = options.nameWords ?? nameWords;
		this.#clock = options.now ?? Date.now;
		this.now = this.#clock();
	}

	/** The other devices of the account, online ones first. */
	others = $derived(
		this.devices
			.filter((device) => device.id !== this.me?.id)
			.sort(
				(a, b) =>
					Number(b.online) - Number(a.online) ||
					a.name.localeCompare(b.name) ||
					// Same name (often "Chrome on Linux"): the most recently seen first.
					b.lastSeenAt.localeCompare(a.lastSeenAt)
			)
	);

	/** What the notification shows: the files waiting that were not put off. */
	notified = $derived(this.incoming.filter((send) => !this.hidden.includes(send.id)));

	/** Registers this browser and opens its socket. Nothing is open before this, nor after `stop`. */
	start(): void {
		if (this.#running) return;
		this.#running = true;
		this.#attempt = 0;
		this.now = this.#clock();
		this.#tick = setInterval(() => (this.now = this.#clock()), TICK_MS);
		void this.#open();
	}

	/** Closes the socket and every timer; the state stays for the next `start`. */
	stop(): void {
		this.#running = false;
		this.#round++;
		clearTimeout(this.#timer);
		clearInterval(this.#tick);
		this.#timer = this.#tick = undefined;
		const socket = this.#socket;
		this.#socket = null;
		socket?.close();
		this.link = 'idle';
	}

	/** After `replaced`: takes the device back for this tab. */
	resume(): void {
		if (!this.#running || this.link !== 'replaced') return;
		this.#attempt = 0;
		void this.#open();
	}

	async #open(): Promise<void> {
		const round = ++this.#round;
		clearTimeout(this.#timer);
		this.link = this.#attempt === 0 && this.link !== 'online' ? 'connecting' : 'reconnecting';
		try {
			// Registering again each time finds the device by its id, and makes a new one
			// when the account forgot it meanwhile.
			const device = await this.api.registerDevice({
				id: this.#idStorage.read(),
				name: guessDeviceName(this.#userAgent(), this.#nameWords())
			});
			if (round !== this.#round || !this.#running) return;
			this.#idStorage.write(device.id);
			this.me = device;
			this.failure = null;
			this.#socket = this.api.connect(
				device.id,
				(message) => round === this.#round && this.#onMessage(message),
				(reconnect) => round === this.#round && this.#onClose(reconnect)
			);
		} catch (error) {
			if (round !== this.#round || !this.#running) return;
			if (error instanceof ApiError && error.code === 'devices_too_many') {
				this.failure = 'too_many';
				this.link = 'failed';
				return;
			}
			this.#retry();
		}
	}

	#retry(): void {
		this.link = 'reconnecting';
		this.#timer = setTimeout(() => void this.#open(), reconnectDelay(this.#attempt++));
	}

	#onClose(reconnect: boolean): void {
		this.#socket = null;
		if (!this.#running) return;
		if (!reconnect) {
			this.link = 'replaced';
			return;
		}
		this.#retry();
	}

	#onMessage(message: DevicesServerMessage): void {
		switch (message.type) {
			case 'hello': {
				this.#attempt = 0;
				this.link = 'online';
				this.me = message.device;
				this.devices = message.devices;
				this.incoming = message.pending.filter((send) => send.to.id === message.device.id);
				const at = this.#clock();
				if (at - this.#listedAt >= OUTGOING_GAP_MS) {
					this.#listedAt = at;
					void this.#loadOutgoing(message.device.id);
				}
				break;
			}
			case 'presence': {
				this.devices = message.devices;
				const me = message.devices.find((device) => device.id === this.me?.id);
				if (me) this.me = me;
				break;
			}
			case 'send_pending': {
				if (message.send.to.id === this.me?.id) {
					this.incoming = [
						...this.incoming.filter((send) => send.id !== message.send.id),
						message.send
					];
				}
				this.#updateOutgoing(message.send);
				break;
			}
			case 'send_updated': {
				const { send } = message;
				if (send.to.id === this.me?.id) {
					this.incoming = actionable(send)
						? this.incoming.map((known) => (known.id === send.id ? send : known))
						: this.incoming.filter((known) => known.id !== send.id);
				}
				this.#updateOutgoing(send);
				break;
			}
			case 'replaced':
				this.link = 'replaced';
				break;
		}
	}

	/**
	 * The files this device sent that still wait, as the server knows them: after a reload (or a new
	 * socket) the rows of this page are gone, but the files are still there. A row already on the
	 * page is kept as it is.
	 */
	async #loadOutgoing(deviceId: string): Promise<void> {
		const round = this.#round;
		try {
			const { outgoing } = await this.api.listSends(deviceId);
			if (round !== this.#round || !this.#running) return;
			const known = new SvelteSet(this.outgoing.map((row) => row.sendId));
			const rows = outgoing
				// A send still "uploading" is a PUT of this page (it has its row) or of a page that left.
				.filter(
					(send) => actionable(send) && !known.has(send.id) && !this.#over.has(send.id)
				)
				.map((send): Outgoing => ({
					key: ++this.#key,
					sendId: send.id,
					name: send.name,
					size: send.size,
					toId: send.to.id,
					toName: send.to.name,
					sent: send.size,
					phase: fateOf(send.state) as Outgoing['phase'],
					refusal: null
				}));
			if (rows.length > 0) this.outgoing = [...rows, ...this.outgoing];
		} catch {
			// The socket tells the rest; a later `hello` asks again.
		}
	}

	#updateOutgoing(send: Send): void {
		if (send.from.id !== this.me?.id) return;
		const fate = fateOf(send.state);
		if (fate !== 'waiting' && fate !== 'downloaded') this.#over.add(send.id);
		this.outgoing = this.outgoing.flatMap((row) => {
			if (row.sendId !== send.id) return [row];
			if (fate === 'cancelled') return [];
			// A send that is not "uploading" any more was received by the server whole.
			return [{ ...row, phase: send.state === 'uploading' ? row.phase : fate }];
		});
	}

	// --- What the person does ---

	/** Renames this device; the server tells the others in a `presence`. Throws what the server refused. */
	async rename(name: string): Promise<boolean> {
		const clean = cleanName(name);
		if (!this.me || clean === null) return false;
		this.me = await this.api.renameDevice(this.me.id, clean);
		return true;
	}

	/** Forgets a device of the account (the server also erases its waiting sends); the others learn it by `presence`. */
	async forget(device: Device): Promise<void> {
		if (device.id === this.me?.id) return;
		await this.api.forgetDevice(device.id);
		this.devices = this.devices.filter((known) => known.id !== device.id);
		this.outgoing = this.outgoing.filter((row) => row.toId !== device.id);
	}

	/** Sends files of this computer to `to`, each as a row with its progress. */
	sendFiles(to: Device, files: readonly File[]): Promise<void[]> {
		return Promise.all(files.map((file) => this.#sendFile(to, file)));
	}

	async #sendFile(to: Device, file: File): Promise<void> {
		const me = this.me;
		if (!me) return;
		const key = ++this.#key;
		const row: Outgoing = {
			key,
			sendId: null,
			name: file.name,
			size: file.size,
			toId: to.id,
			toName: to.name,
			sent: 0,
			phase: 'sending',
			refusal: null
		};
		this.outgoing = [...this.outgoing, row];
		const patch = (changes: Partial<Outgoing>) =>
			(this.outgoing = this.outgoing.map((r) => (r.key === key ? { ...r, ...changes } : r)));
		try {
			const send = await this.api.createSend({
				from: me.id,
				to: to.id,
				name: file.name,
				size: file.size,
				mime: file.type || 'application/octet-stream'
			});
			patch({ sendId: send.id });
			const done = await this.api.uploadSend(send.id, file, (sent) => patch({ sent }));
			// The target may already have taken it: its `send_updated` can come before this answer.
			const current = this.outgoing.find((r) => r.key === key);
			if (current && current.phase === 'sending') {
				const fate = fateOf(done.state);
				patch({ sent: file.size, phase: fate === 'cancelled' ? 'failed' : fate });
			}
		} catch (error) {
			if (this.outgoing.some((r) => r.key === key)) {
				patch({ phase: 'failed', refusal: refusalOf(error) });
			}
		}
	}

	/** Sends files already in Orrby to `to`; resolves with how many the server refused, first refusal included. */
	async sendNodes(
		to: Device,
		nodeIds: readonly string[]
	): Promise<{ sent: number; refusal: Refusal | null }> {
		const me = this.me;
		if (!me) return { sent: 0, refusal: 'other' };
		let sent = 0;
		let refusal: Refusal | null = null;
		for (const nodeId of nodeIds) {
			const request: CreateSendRequest = { from: me.id, to: to.id, nodeId };
			try {
				await this.api.createSend(request);
				sent++;
			} catch (error) {
				refusal ??= refusalOf(error);
			}
		}
		return { sent, refusal };
	}

	/** Takes back a send of this device that waits (or is going up). */
	async cancel(row: Outgoing): Promise<void> {
		if (row.sendId) {
			try {
				await this.api.cancelSend(row.sendId);
			} catch {
				// Already over: the row goes either way.
			}
		}
		this.hide(row);
	}

	/** Takes a row off the list (a send that ended, or that failed). */
	hide(row: Outgoing): void {
		// A file the person cleared away, still waiting on the server, must not come back with the next list.
		if (row.sendId) this.#over.add(row.sendId);
		this.outgoing = this.outgoing.filter((r) => r.key !== row.key);
	}

	/** Declines a file received. Throws what the server refused, except that it is gone. */
	async decline(send: Send): Promise<void> {
		try {
			await this.api.declineSend(send.id);
		} catch (error) {
			if (refusalOf(error) !== 'gone') throw error;
		}
		this.#forget(send.id);
	}

	/** Saves a file received in a folder ("" for the root of the person's own space); the answer is the file created. */
	async save(send: Send, folderId: string) {
		const { node } = await this.api.saveSend(send.id, { folderId });
		this.#forget(send.id);
		return node;
	}

	/** The server says the file is not there any more: it leaves the list. */
	gone(send: Send): void {
		this.#forget(send.id);
	}

	/** Puts the notification off; the file stays in the Devices dialog. */
	dismiss(send: Send): void {
		if (!this.hidden.includes(send.id)) this.hidden = [...this.hidden, send.id];
	}

	#forget(id: string): void {
		this.incoming = this.incoming.filter((send) => send.id !== id);
		this.hidden = this.hidden.filter((known) => known !== id);
	}
}
