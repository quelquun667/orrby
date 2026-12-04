import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AdminAddon } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import AddonRemoveDialog from './AddonRemoveDialog.svelte';
import {
	setPersonalExport,
	emptyPending,
	countChanges,
	planSteps
} from '../../forms/users-pending.ts';

/*
 * The window that removes a component says that everyone can first export
 * their data from the component's screen, or, when the exports are off, that
 * nobody can. And the pending list carries the export switch as one step.
 */
let instance: object | null = null;

beforeEach(() => {
	vi.spyOn(api, 'addonImpact').mockResolvedValue({ counts: [], warnings: [] } as never);
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	session.canExport = false;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

function open() {
	const addon = { id: 'notes', nameKey: 'addon_notes_name' } as unknown as AdminAddon;
	instance = mount(AddonRemoveDialog, {
		target: document.body,
		props: { open: true, addon, onconfirm: () => {} }
	});
	flushSync();
	return document.querySelector('[data-export-note]')?.textContent?.trim();
}

describe('the removal window and the exports', () => {
	it('says that everyone can export first when the exports are on', () => {
		session.canExport = true;
		expect(open()).toBe(m.addons_remove_export_on());
	});

	it('tells the administrator when the exports are off', () => {
		session.canExport = false;
		expect(open()).toBe(m.addons_remove_export_off());
	});
});

describe('the export switch in the pending list', () => {
	it('is one change, one settings step, and nothing when back to the saved value', () => {
		const changed = setPersonalExport(emptyPending(), false, true);
		expect(countChanges(changed)).toBe(1);
		expect(planSteps([], changed)).toEqual([
			{ key: 'settings:personal-export', kind: 'settings', personalExport: false }
		]);
		expect(countChanges(setPersonalExport(changed, true, true))).toBe(0);
	});
});
