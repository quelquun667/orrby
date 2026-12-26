import { describe, expect, it } from 'vitest';
import type { PendingSource } from '#lib/forms/pending.svelte.ts';
import { createPendingGroup } from './pending-group.svelte.ts';

function form(answer: boolean | void): PendingSource {
	let left = 1;
	return {
		get count() {
			return left;
		},
		async save() {
			left = 0;
			return answer;
		},
		discard() {}
	};
}

describe('createPendingGroup', () => {
	it('says false when one of its forms refused, even with nothing left pending (1.13.1)', async () => {
		const group = createPendingGroup();
		const offs = [group.register(form(undefined)), group.register(form(false))];
		expect(await group.source.save()).toBe(false);
		expect(group.source.count).toBe(0);
		offs.forEach((off) => off());
	});

	it('says true when no form refused', async () => {
		const group = createPendingGroup();
		const offs = [group.register(form(true)), group.register(form(undefined))];
		expect(await group.source.save()).toBe(true);
		offs.forEach((off) => off());
	});
});
