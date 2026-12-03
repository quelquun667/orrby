import { ApiError } from '#lib/api/client.ts';
import type { Send } from './types';

/*
 * The small rules of the Devices screens, as pure functions: how long to wait
 * before reconnecting, how a send's expiry is told, what name a browser gets,
 * and which refusal of the server says what.
 */

/** The longest wait between two tries to reconnect. */
export const RECONNECT_MAX_MS = 30_000;

/** The wait before the `attempt`-th try (0 first): 1 s, 2 s, 4 s ... up to 30 s. */
export function reconnectDelay(attempt: number): number {
	return Math.min(RECONNECT_MAX_MS, 1000 * 2 ** Math.max(0, attempt));
}

/** How long a send still lives: whole hours, else minutes, else "soon", else over. */
export type Expiry =
	| { kind: 'hours'; hours: number }
	| { kind: 'minutes'; minutes: number }
	| { kind: 'soon' }
	| { kind: 'over' };

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

/** Hours are rounded up, a minute apart: a send just made lasts "24 h", not 25. */
export function expiryOf(expiresAt: string, now: number): Expiry {
	const left = Date.parse(expiresAt) - now;
	if (!(left > 0)) return { kind: 'over' };
	if (left >= HOUR)
		return { kind: 'hours', hours: Math.max(1, Math.ceil((left - MINUTE) / HOUR)) };
	if (left >= MINUTE) return { kind: 'minutes', minutes: Math.ceil(left / MINUTE) };
	return { kind: 'soon' };
}

/** What the sender sees of a send once it left this device. */
export type Fate = 'waiting' | 'downloaded' | 'saved' | 'declined' | 'expired' | 'cancelled';

export function fateOf(state: Send['state']): Fate {
	switch (state) {
		case 'downloaded':
		case 'saved':
		case 'declined':
		case 'expired':
		case 'cancelled':
			return state;
		default:
			return 'waiting';
	}
}

/** A send the target may still act on. */
export function actionable(send: Pick<Send, 'state'>): boolean {
	return send.state === 'pending' || send.state === 'downloaded';
}

/** The share of an upload that is sent, 0 to 100 (100 for an empty file). */
export function percent(sent: number, size: number): number {
	if (size <= 0) return 100;
	return Math.min(100, Math.max(0, Math.floor((sent / size) * 100)));
}

export type Refusal = 'quota' | 'disk_full' | 'gone' | 'stalled' | 'network' | 'other';

/** What a failed call says, from the code of the server's answer. */
export function refusalOf(error: unknown): Refusal {
	if (!(error instanceof ApiError)) return 'other';
	if (error.status === 0) return 'network';
	if (error.status === 413 || error.code === 'quota_exceeded') return 'quota';
	if (error.status === 507 || error.code === 'devices_disk_full') return 'disk_full';
	if (error.status === 410 || error.code === 'devices_send_gone') return 'gone';
	if (error.code === 'devices_upload_stalled') return 'stalled';
	return 'other';
}

const MAX_NAME = 60;

/** The words of a guessed device name, in the language of the interface. */
export interface NameWords {
	/** "Chrome on Linux" / "Chrome sur Linux". */
	on(browser: string, system: string): string;
	/** What a browser nobody recognises is called. */
	browser: string;
}

const ENGLISH: NameWords = {
	on: (browser, system) => `${browser} on ${system}`,
	browser: 'Browser'
};

/**
 * The name a browser gets when it registers, guessed from its user agent:
 * "Firefox on Windows", "Chrome on Android", or the device itself for a
 * phone or a tablet of Apple ("iPhone", "iPad"). `words` puts it in the
 * language of the interface (English without it).
 */
export function guessDeviceName(userAgent: string, words: NameWords = ENGLISH): string {
	const ua = userAgent;
	if (/iPhone/.test(ua)) return 'iPhone';
	if (/iPad/.test(ua)) return 'iPad';
	const browser = /Edg(e|A|iOS)?\//.test(ua)
		? 'Edge'
		: /OPR\/|Opera/.test(ua)
			? 'Opera'
			: /Firefox\/|FxiOS\//.test(ua)
				? 'Firefox'
				: /Chrome\/|CriOS\//.test(ua)
					? 'Chrome'
					: /Safari\//.test(ua)
						? 'Safari'
						: words.browser;
	const system = /Android/.test(ua)
		? 'Android'
		: /Windows/.test(ua)
			? 'Windows'
			: /CrOS/.test(ua)
				? 'ChromeOS'
				: /Mac OS X|Macintosh/.test(ua)
					? 'macOS'
					: /Linux|X11/.test(ua)
						? 'Linux'
						: '';
	return (system ? words.on(browser, system) : browser).slice(0, MAX_NAME);
}

/**
 * Whether "Save here" may save in this place: in a folder always; at the root
 * of the person's own space too (the server takes `folderId: ""` for it); at
 * the root of any other space never.
 */
export function maySaveAt(
	space: { kind: string } | null | undefined,
	folderId: string | null
): boolean {
	if (folderId !== null) return true;
	return space?.kind === 'personal';
}

/** A device name as the server accepts it: trimmed, 1 to 60 characters; null otherwise. */
export function cleanName(name: string): string | null {
	const trimmed = name.trim();
	return trimmed.length >= 1 && [...trimmed].length <= MAX_NAME ? trimmed : null;
}
