import { describe, expect, it } from 'vitest';
import type { Outgoing } from '#lib/addons/devices/store.svelte.ts';
import type { Device } from '#lib/addons/devices/types.ts';
import type { HomeLayout } from '#lib/api/types.ts';
import { withBlocksKept } from './customize.ts';
import {
	CENTER,
	RING_MAX,
	deviceKind,
	isBehind,
	relayOf,
	ringOf,
	slotAngle,
	slotPoint
} from './devices.ts';
import { layoutOf, unavailableBlocks, withoutBlocks } from './layout.ts';

const device = (id: string, online = true): Device => ({
	id,
	name: id,
	online,
	lastSeenAt: '2026-11-22T10:00:00Z',
	createdAt: '2026-10-01T10:00:00Z'
});
const row = (key: number, phase: Outgoing['phase']): Outgoing => ({
	key,
	sendId: `s${key}`,
	name: `f${key}`,
	size: 10,
	toId: 'b',
	toName: 'B',
	sent: 0,
	phase,
	refusal: null
});

describe('deviceKind', () => {
	it('reads the model from the name, and falls back to a desktop computer', () => {
		expect(deviceKind("iPhone d'Alex")).toBe('phone');
		expect(deviceKind('Chrome on Android')).toBe('phone');
		expect(deviceKind("Tablette d'Alex")).toBe('tab');
		expect(deviceKind('Safari on iPad')).toBe('tab');
		expect(deviceKind("PC portable d'Alex")).toBe('laptop');
		expect(deviceKind('Safari on Mac')).toBe('laptop');
		expect(deviceKind('Firefox on Windows')).toBe('desk');
		expect(deviceKind('')).toBe('desk');
	});
});

describe('the ring', () => {
	it('puts this device first, then the others, and keeps RING_MAX of them', () => {
		const others = Array.from({ length: 8 }, (_, i) => device(`o${i}`));
		const ring = ringOf(device('me'), others);
		expect(ring.shown.map((d) => d.id)).toEqual(['me', 'o0', 'o1', 'o2', 'o3', 'o4']);
		expect(ring.shown).toHaveLength(RING_MAX);
		expect(ring.hidden).toBe(3);
		expect(ringOf(null, []).shown).toEqual([]);
	});

	it('spreads the devices evenly from the front left', () => {
		expect([0, 1, 2, 3].map((i) => slotAngle(i, 4))).toEqual([135, 225, 315, 45]);
		expect([0, 1].map((i) => slotAngle(i, 2))).toEqual([135, 315]);
		const { x, y } = slotPoint(135);
		expect(x).toBeCloseTo(CENTER - 91.9, 0);
		expect(y).toBeCloseTo(CENTER + 91.9, 0);
	});

	it('puts a label above the devices in the back half, whatever the turn', () => {
		expect(isBehind(225, 0)).toBe(true);
		expect(isBehind(135, 0)).toBe(false);
		// Turned by half a round, the two swap.
		expect(isBehind(225, 180)).toBe(false);
		expect(isBehind(135, 180)).toBe(true);
	});
});

describe('relayOf', () => {
	it('is the latest file going up, else the latest that waits, else nothing', () => {
		expect(relayOf([])).toBeNull();
		expect(relayOf([row(1, 'saved'), row(2, 'failed')])).toBeNull();
		expect(relayOf([row(1, 'waiting'), row(2, 'sending')])?.row.key).toBe(2);
		expect(relayOf([row(1, 'waiting'), row(2, 'sending')])?.moving).toBe(true);
		const waiting = relayOf([row(1, 'sending'), row(2, 'saved'), row(3, 'waiting')]);
		expect(waiting?.row.key).toBe(3);
		expect(waiting?.moving).toBe(false);
	});
});

describe('a block that belongs to a component', () => {
	const added = (state: 'added' | 'error') => [{ id: 'devices', state, menu: [] }];

	it('is left out until the component runs', () => {
		expect(unavailableBlocks([]).has('devices')).toBe(true);
		expect(unavailableBlocks(added('error')).has('devices')).toBe(true);
		expect(unavailableBlocks(added('added')).has('devices')).toBe(false);
	});

	it('is dropped from the layout drawn, not from the one the server has', () => {
		const data = { audience: 'personal' as const, layout: undefined };
		const drawn = layoutOf(data, unavailableBlocks([]));
		expect(drawn.blocks.map((b) => b.id)).not.toContain('devices');
		expect(layoutOf(data).blocks.map((b) => b.id)).toContain('devices');
	});

	it('is put back where it was in what is saved', () => {
		const whole: HomeLayout = {
			template: 'personal',
			blocks: [
				{ id: 'space', hidden: false },
				{ id: 'devices', hidden: true },
				{ id: 'recent', hidden: false },
				{ id: 'favorites', hidden: false }
			]
		};
		const draft = withoutBlocks(whole, new Set(['devices']));
		const moved: HomeLayout = { ...draft, blocks: [...draft.blocks].reverse() };
		expect(
			withBlocksKept(moved, whole).blocks.map((b) => `${b.id}${b.hidden ? '!' : ''}`)
		).toEqual(['favorites', 'recent', 'space', 'devices!']);
		// First in the whole layout: first again.
		const first: HomeLayout = {
			template: 'personal',
			blocks: [
				{ id: 'devices', hidden: false },
				{ id: 'recent', hidden: false }
			]
		};
		expect(
			withBlocksKept(
				{ template: 'personal', blocks: [{ id: 'recent', hidden: false }] },
				first
			).blocks[0]?.id
		).toBe('devices');
	});
});
