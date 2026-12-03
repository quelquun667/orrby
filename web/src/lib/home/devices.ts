import type { Outgoing } from '#lib/addons/devices/store.svelte.ts';
import type { Device } from '#lib/addons/devices/types.ts';

/*
 * The Devices block of the home page (#248), as pure functions: what a
 * device looks like in 3D, where each one stands around the server, and which
 * send the block shows going through the server. The block (DevicesBlock.svelte)
 * only draws what these say. Loaded with the block, never at the opening.
 */

/** The shape of the model standing for a device. */
export type DeviceKind = 'phone' | 'tab' | 'laptop' | 'desk';

/**
 * The model a device gets, guessed from its name ("iPhone d'Alex", "Chrome on
 * Android", "Firefox on Windows"): a browser tells little more. A name that
 * says nothing is a desktop computer.
 */
export function deviceKind(name: string): DeviceKind {
	const text = name.toLocaleLowerCase();
	if (/ipad|tablet|tablette|\btab\b/.test(text)) return 'tab';
	if (/iphone|android|phone|mobile|pixel|galaxy|téléphone/.test(text)) return 'phone';
	if (/macbook|laptop|portable|notebook|chromebook|\bmac\b|macintosh/.test(text)) return 'laptop';
	return 'desk';
}

/** How many devices stand around the server; the others are in the Devices dialog. */
export const RING_MAX = 6;

/** The ring of the plane, in px: the plane is 2 x CENTER wide, the devices stand on RADIUS. */
export const CENTER = 130;
export const RADIUS = 130;

/** This device first (at the front, on the left), then the others, online ones first. */
export function ringOf(
	me: Device | null,
	others: readonly Device[],
	max: number = RING_MAX
): { shown: Device[]; hidden: number } {
	const all = me ? [me, ...others] : [...others];
	return { shown: all.slice(0, max), hidden: Math.max(0, all.length - max) };
}

/** Where the `index`-th of `count` devices stands, in degrees on the plane: this device at 135 (front left). */
export function slotAngle(index: number, count: number): number {
	return (135 + (index * 360) / Math.max(1, count)) % 360;
}

/** The point of the plane at `angle` degrees (y grows towards the viewer), rounded to a tenth of a px. */
export function slotPoint(angle: number): { x: number; y: number } {
	const rad = (angle * Math.PI) / 180;
	const round = (v: number) => Math.round(v * 10) / 10;
	return { x: round(CENTER + RADIUS * Math.cos(rad)), y: round(CENTER + RADIUS * Math.sin(rad)) };
}

/**
 * Whether a device stands in the back half once the ring is turned by `turn`
 * degrees: its label goes above it, so the server's model never covers it.
 */
export function isBehind(angle: number, turn: number): boolean {
	return Math.sin(((angle + turn) * Math.PI) / 180) < -0.01;
}

/** The send the block shows going through the server, from this device to `toId`. */
export interface Relay {
	row: Outgoing;
	/** The bytes are still going up: the dot travels. Else the file waits on the server. */
	moving: boolean;
}

/** The latest file this device is sending, or that waits for its target; null when none. */
export function relayOf(rows: readonly Outgoing[]): Relay | null {
	for (let i = rows.length - 1; i >= 0; i--) {
		const row = rows[i];
		if (row?.phase === 'sending') return { row, moving: true };
		if (row?.phase === 'waiting') return { row, moving: false };
	}
	return null;
}
