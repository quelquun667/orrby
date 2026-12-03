/*
 * The Devices component's API contract (#247), under /api/v1/addons/devices,
 * behind a session. The routes, their rules and the server's side are in
 * internal/addons/devices/devices.go (package comment); every route answers
 * 501 `not_implemented` until the server issue fills it.
 *
 * A device is one browser signed in to the account and open on Orrby. It
 * registers once (POST /devices) and keeps its id in localStorage
 * (DEVICE_STORAGE_KEY), then opens its WebSocket (GET /ws?device=<id>). A
 * file sent to a device waits on the server, outside the person's files and
 * counted in their quota, until the target saves it, downloads it, declines
 * it, or it expires 24 hours after it was sent.
 *
 * Errors: the core's (ApiError), plus `devices_too_many` (409),
 * `devices_send_gone` (410), `devices_size_mismatch` (400) and
 * `devices_disk_full` (507); 413 `quota_exceeded` at POST /sends.
 * 429 `rate_limited` at POST /sends past 200 files waiting, and at GET /ws
 * past 20 sockets per account; 409 `conflict` at PUT /sends/{id}/content
 * while another PUT of the same send is receiving its bytes.
 */

/** Where a browser keeps its device id. */
export const DEVICE_STORAGE_KEY = 'orrby.device';

/** How many devices one account may keep (409 `devices_too_many` past it). */
export const DEVICES_MAX = 50;

/** One of the caller's devices. */
export interface Device {
	id: string;
	/** Guessed by the browser at registration ("Firefox on Windows", "iPhone"), then renamed at will; 1 to 60 characters. */
	name: string;
	/** A socket of this device is open now. */
	online: boolean;
	/** The last time a socket of this device was open; now while online. */
	lastSeenAt: string;
	createdAt: string;
}

/**
 * Where a send stands.
 * - `uploading`: created from a file of the device, its bytes not all sent yet;
 * - `pending`: waiting for the target;
 * - `downloaded`: the target downloaded it; it stays until it expires, so a
 *   cut download can be taken again;
 * - `saved`, `declined`, `cancelled` (by the sender), `expired`: over, the
 *   pending copy is deleted.
 */
export type SendState =
	'uploading' | 'pending' | 'downloaded' | 'saved' | 'declined' | 'cancelled' | 'expired';

/** One file sent from a device to another. */
export interface Send {
	id: string;
	from: { id: string; name: string };
	to: { id: string; name: string };
	name: string;
	size: number;
	mime: string;
	/** GET /sends/{id}/content shows it (an image: PNG, JPEG, GIF or WebP). */
	hasPreview: boolean;
	state: SendState;
	createdAt: string;
	/** 24 hours after it was created. */
	expiresAt: string;
	/** After `saved`: the file in the folder. */
	savedAs: { id: string; name: string; parentId: string | null; spaceId: number } | null;
}

/** POST /devices: `id` from localStorage when there is one. */
export interface RegisterDeviceRequest {
	id?: string;
	name: string;
}

/**
 * POST /sends: a file already in Orrby (`nodeId`, read access) or a file of
 * this device (`name`, `size`, `mime`, then PUT /sends/{id}/content with its
 * bytes). `from` is this device, `to` another of the caller's (404 otherwise,
 * 422 `to` when it is `from`).
 */
export type CreateSendRequest =
	| { from: string; to: string; nodeId: string }
	| { from: string; to: string; name: string; size: number; mime: string };

/**
 * POST /sends/{id}/save: `name` defaults to the send's; a taken name becomes "name (2).ext".
 * `folderId` is a folder, or "" for the root of the caller's own space ("My
 * files"); the root of any other space is refused.
 */
export interface SaveSendRequest {
	folderId: string;
	name?: string;
}

/** GET /sends?device=: the sends of that device still waiting, oldest first. */
export interface SendsResponse {
	incoming: Send[];
	outgoing: Send[];
}

/**
 * Messages the server sends on the WebSocket, one JSON object per frame.
 * The socket only tells: every action (save, download, decline, cancel)
 * is an HTTP call, whose outcome then reaches the other device here.
 *
 * - `hello`: first message after the upgrade: this device, all the
 *   account's devices, and the sends waiting for this one (a device that
 *   was offline gets them now);
 * - `presence`: a device came online, went offline, was renamed, added or
 *   forgotten: the whole list again;
 * - `send_pending`: a new file waits for this device (the notification);
 * - `send_updated`: a send of this device, either way, changed state
 *   (downloaded, saved, declined, cancelled, expired): the sender learns
 *   that its file was taken or refused, the target that it is gone;
 * - `replaced`: another socket of the same device took over; this one is
 *   closed right after (the tab stops reconnecting).
 */
export type DevicesServerMessage =
	| { type: 'hello'; device: Device; devices: Device[]; pending: Send[] }
	| { type: 'presence'; devices: Device[] }
	| { type: 'send_pending'; send: Send }
	| { type: 'send_updated'; send: Send }
	| { type: 'replaced' };

/** An open socket of this device: `close` ends its presence. */
export interface DevicesSocket {
	close(): void;
}

/** The Devices API, the real one (client.ts) and the in-memory one (mock.ts). */
export interface DevicesApi {
	listDevices(): Promise<{ devices: Device[] }>;
	registerDevice(request: RegisterDeviceRequest): Promise<Device>;
	renameDevice(id: string, name: string): Promise<Device>;
	forgetDevice(id: string): Promise<void>;
	/** Opens the WebSocket of `deviceId`; `onClose` gets whether to reconnect (false after `replaced`). */
	connect(
		deviceId: string,
		onMessage: (message: DevicesServerMessage) => void,
		onClose?: (reconnect: boolean) => void
	): DevicesSocket;
	listSends(deviceId: string): Promise<SendsResponse>;
	createSend(request: CreateSendRequest): Promise<Send>;
	/** PUT /sends/{id}/content; `onProgress` gets the bytes sent so far. */
	uploadSend(id: string, file: Blob, onProgress?: (sent: number) => void): Promise<Send>;
	/** Links (GET), not JSON calls. */
	sendPreviewUrl(id: string): string;
	sendDownloadUrl(id: string): string;
	saveSend(id: string, request: SaveSendRequest): Promise<{ node: NonNullable<Send['savedAs']> }>;
	declineSend(id: string): Promise<void>;
	cancelSend(id: string): Promise<void>;
}
