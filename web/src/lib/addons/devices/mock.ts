/*
 * The in-memory Devices API (types.ts) for `npm run dev:mock` and the tests:
 * Alex's devices, two files waiting, and the rules of the server that the
 * screens rely on (own devices only, 24-hour expiry, 410 for a send that is
 * over, 404 for what does not exist). The socket is simulated: `hello` at
 * once, then each change as the server would tell it. Fictional data only.
 */
import { ApiError } from '#lib/api/client.ts';
import type {
	CreateSendRequest,
	Device,
	DevicesApi,
	DevicesServerMessage,
	Send,
	SendState
} from './types';
import { DEVICES_MAX } from './types';

const HOUR = 60 * 60 * 1000;

export interface MockOptions {
	/** The clock of the mock; the real time by default. */
	now?: () => number;
	/** How long each fifth of an upload takes, in ms (the demo shows the progress); 0 in tests. */
	uploadStepMs?: number;
	/** Starts with this device only, nothing waiting. */
	empty?: boolean;
	/** Adds this many browsers that all call themselves "Chrome on Linux", offline, seen a little earlier each (a long list for the screens). */
	many?: number;
}

const PREVIEW = `data:image/svg+xml,${encodeURIComponent(
	'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 56 56"><rect width="56" height="56" fill="#bfe3ea"/><circle cx="40" cy="16" r="7" fill="#f6d365"/><path d="M0 56 22 26l14 18 8-9 12 21z" fill="#0e7490"/></svg>'
)}`;

const over: SendState[] = ['saved', 'declined', 'cancelled', 'expired'];

export function createMockDevicesApi(options: MockOptions = {}): DevicesApi {
	const now = options.now ?? Date.now;
	const iso = (ms: number) => new Date(ms).toISOString();
	const t0 = now();
	const device = (id: string, name: string, online: boolean, seen = 0): Device => ({
		id,
		name,
		online,
		lastSeenAt: iso(t0 - seen),
		createdAt: iso(t0 - 30 * 24 * HOUR)
	});
	const devices: Device[] = options.empty
		? []
		: [
				device('dev-iphone', 'iPhone', true),
				device('dev-laptop', 'Laptop (work)', false, 5 * HOUR),
				device('dev-tablet', 'Tablette du salon', false, 26 * HOUR),
				...Array.from({ length: options.many ?? 0 }, (_, i) =>
					device(`dev-chrome-${i + 1}`, 'Chrome on Linux', false, (3 + 7 * i) * HOUR)
				)
			];
	const sends: Send[] = [];
	const listeners = new Map<string, (message: DevicesServerMessage) => void>();
	let next = 1;

	function newSend(fromId: string, toId: string, name: string, size: number, mime: string): Send {
		const from = mine(fromId);
		const to = mine(toId);
		const created = now();
		return {
			id: `send-${next++}`,
			from: { id: from.id, name: from.name },
			to: { id: to.id, name: to.name },
			name,
			size,
			mime,
			hasPreview: /^image\/(png|jpeg|gif|webp)$/.test(mime),
			state: 'pending',
			createdAt: iso(created),
			expiresAt: iso(created + 24 * HOUR),
			savedAs: null
		};
	}

	function mine(id: string): Device {
		const d = devices.find((x) => x.id === id);
		if (!d) throw new ApiError(404, 'not_found', 'No such device.');
		return d;
	}

	function live(id: string): Send {
		const send = sends.find((s) => s.id === id);
		if (!send) throw new ApiError(404, 'not_found', 'No such send.');
		if (send.state !== 'expired' && Date.parse(send.expiresAt) <= now()) send.state = 'expired';
		if (over.includes(send.state)) {
			throw new ApiError(410, 'devices_send_gone', 'This send is over.');
		}
		return send;
	}

	function tell(send: Send, type: 'send_pending' | 'send_updated' = 'send_updated') {
		for (const deviceId of [send.from.id, send.to.id]) {
			listeners.get(deviceId)?.({ type, send: structuredClone(send) });
		}
	}

	function presence() {
		for (const listen of listeners.values())
			listen({ type: 'presence', devices: structuredClone(devices) });
	}

	return {
		async listDevices() {
			return { devices: structuredClone(devices) };
		},
		async registerDevice({ id, name }) {
			const known = id ? devices.find((d) => d.id === id) : undefined;
			if (known) return structuredClone(known);
			if (devices.length >= DEVICES_MAX) {
				throw new ApiError(409, 'devices_too_many', 'Too many devices.');
			}
			const d = device(`dev-${next++}`, name, true);
			devices.push(d);
			if (!options.empty && sends.length === 0) {
				// Two files wait for this browser: a photo and an invoice from the iPhone.
				sends.push(
					newSend('dev-iphone', d.id, 'Holiday photo.jpg', 2_400_000, 'image/jpeg')
				);
				sends.push(
					newSend(
						'dev-iphone',
						d.id,
						'Facture électricité.pdf',
						180_000,
						'application/pdf'
					)
				);
			}
			presence();
			return structuredClone(d);
		},
		async renameDevice(id, name) {
			const d = mine(id);
			d.name = name;
			presence();
			return structuredClone(d);
		},
		async forgetDevice(id) {
			mine(id);
			devices.splice(
				devices.findIndex((d) => d.id === id),
				1
			);
			presence();
		},
		connect(deviceId, onMessage, onClose) {
			listeners.set(deviceId, onMessage);
			const d = devices.find((x) => x.id === deviceId);
			queueMicrotask(() => {
				if (!d) return;
				d.online = true;
				onMessage({
					type: 'hello',
					device: structuredClone(d),
					devices: structuredClone(devices),
					pending: structuredClone(
						sends.filter((s) => s.to.id === deviceId && s.state === 'pending')
					)
				});
			});
			return {
				close() {
					listeners.delete(deviceId);
					if (d) d.online = false;
					presence();
					onClose?.(false);
				}
			};
		},
		async listSends(deviceId) {
			mine(deviceId);
			const waiting = sends.filter((s) => !over.includes(s.state));
			return {
				incoming: structuredClone(waiting.filter((s) => s.to.id === deviceId)),
				outgoing: structuredClone(waiting.filter((s) => s.from.id === deviceId))
			};
		},
		async createSend(request: CreateSendRequest) {
			if (request.from === request.to) {
				throw new ApiError(422, 'validation', 'Same device', { fields: { to: 'invalid' } });
			}
			const send =
				'nodeId' in request
					? newSend(request.from, request.to, `Fichier ${request.nodeId}`, 1_000_000, '')
					: newSend(request.from, request.to, request.name, request.size, request.mime);
			if (!('nodeId' in request)) send.state = 'uploading';
			sends.push(send);
			if (send.state === 'pending') tell(send, 'send_pending');
			return structuredClone(send);
		},
		async uploadSend(id, file, onProgress) {
			const send = live(id);
			if (file.size !== send.size) {
				throw new ApiError(400, 'devices_size_mismatch', 'The size does not match.');
			}
			const step = options.uploadStepMs ?? 150;
			for (let part = 1; part < 5 && step > 0; part++) {
				await new Promise((resolve) => setTimeout(resolve, step));
				onProgress?.(Math.floor((file.size * part) / 5));
			}
			onProgress?.(file.size);
			send.state = 'pending';
			tell(send, 'send_pending');
			return structuredClone(send);
		},
		// A small drawing instead of the file, so the notification shows a preview in the demo.
		sendPreviewUrl: () => PREVIEW,
		sendDownloadUrl: (id) => `#mock-send-download-${id}`,
		async saveSend(id, { folderId, name }) {
			const send = live(id);
			send.state = 'saved';
			send.savedAs = {
				id: `saved-${id}`,
				name: name ?? send.name,
				parentId: folderId === '' ? null : folderId,
				spaceId: 1
			};
			tell(send);
			return { node: send.savedAs };
		},
		async declineSend(id) {
			const send = live(id);
			send.state = 'declined';
			tell(send);
		},
		async cancelSend(id) {
			const send = live(id);
			send.state = 'cancelled';
			tell(send);
		}
	};
}
