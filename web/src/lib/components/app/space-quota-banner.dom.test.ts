import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Space } from '#lib/api/types.ts';
import { explorer } from '#lib/files/explorer.svelte.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import SpaceBanner from './SpaceBanner.svelte';

vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));

/*
 * The banner of a team space near, at or over its quota (#298): the end-to-end
 * run of v0.6 found that in "warn" mode the person sending files heard
 * nothing. One notice for each state, and none for "ok" or a personal space.
 */
const MB = 1024 * 1024;
const team = (state: Space['quotaState'], used: number): Space => ({
	id: 7,
	kind: 'shared',
	name: 'Accounting',
	readOnly: false,
	access: 'write',
	usedBytes: used,
	quotaBytes: 5 * MB,
	quotaState: state,
	quotaUsedBytes: used,
	history: false
});

let instance: object | null = null;

function show(space: Space | null) {
	explorer.space = space;
	instance = mount(SpaceBanner, { target: document.body });
	flushSync();
}
const banner = () => document.querySelector('[data-slot="space-quota-banner"]');

beforeEach(() => overwriteGetLocale(() => 'fr'));
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	explorer.space = null;
	document.body.innerHTML = '';
});

describe('the quota banner of a team space', () => {
	it('says nothing while the space is within its quota', () => {
		show(team('ok', MB));
		expect(banner()).toBeNull();
	});

	it('warns near the threshold, with the figures', () => {
		show(team('alert', 4.6 * MB));
		expect(banner()?.getAttribute('data-state')).toBe('alert');
		expect(banner()?.textContent).toContain(
			m.space_quota_alert({
				used: formatBytes(4.6 * MB, 'fr'),
				limit: formatBytes(5 * MB, 'fr')
			})
		);
		expect(banner()?.textContent).toContain('4,6');
	});

	it('says new files are refused at the limit in "block" mode', () => {
		show(team('full', 5 * MB));
		expect(banner()?.getAttribute('data-state')).toBe('full');
		expect(banner()?.textContent).toContain(m.space_quota_full());
		expect(banner()?.textContent).toContain('refusés');
	});

	it('says uploads go on over the limit in "warn" mode, with the figures', () => {
		show(team('over', 7 * MB));
		expect(banner()?.getAttribute('data-state')).toBe('over');
		expect(banner()?.textContent).toContain('Les envois continuent');
		expect(banner()?.textContent).toContain(formatBytes(7 * MB, 'fr'));
		expect(banner()?.textContent).toContain(formatBytes(5 * MB, 'fr'));
	});

	it('says nothing in a personal space (the Home gauge does)', () => {
		show({ ...team('over', 7 * MB), kind: 'personal' });
		expect(banner()).toBeNull();
	});

	it('says where the space stands in words to a person who reaches only part of it', () => {
		show({ ...team('over', 7 * MB), quotaUsedBytes: undefined });
		expect(banner()?.getAttribute('data-state')).toBe('over');
		expect(banner()?.textContent).toContain(m.space_quota_over_short());
		expect(banner()?.textContent).not.toContain(formatBytes(5 * MB, 'fr'));
	});

	it('is a status near the threshold and an alert at or over the limit', () => {
		show({ ...team('alert', 4.6 * MB), quotaUsedBytes: undefined });
		expect(banner()?.getAttribute('role')).toBe('status');
		expect(banner()?.textContent).toContain(m.space_quota_alert_short());
		void unmount(instance!);
		document.body.innerHTML = '';
		show(team('full', 5 * MB));
		expect(banner()?.getAttribute('role')).toBe('alert');
		void unmount(instance!);
		document.body.innerHTML = '';
		show(team('over', 7 * MB));
		expect(banner()?.getAttribute('role')).toBe('alert');
	});
});
