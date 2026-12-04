import { describe, expect, it } from 'vitest';
import { ADMIN_TABS, adminTabGuard, adminTabShown, shownAdminTabs } from './tabs.ts';

describe('the tabs of Administration', () => {
	it('lists every tab once, each page under /admin', () => {
		const ids = ADMIN_TABS.map((tab) => tab.id);
		expect(new Set(ids).size).toBe(ids.length);
		for (const tab of ADMIN_TABS) {
			expect(tab.href).toBe(`/admin/${tab.id}`);
			expect(tab.route).toBe(`/(app)/admin/${tab.id}`);
		}
	});

	it('shows the tabs in the order of ADMIN_TABS', () => {
		const order = ADMIN_TABS.map((tab) => tab.id);
		const shown = shownAdminTabs().map((tab) => order.indexOf(tab.id));
		expect(shown).toEqual([...shown].sort((a, b) => a - b));
	});

	it('keeps the tabs of v0.5 shown', () => {
		for (const id of ['users', 'storage', 'components', 'about'] as const) {
			expect(adminTabShown(id)).toBe(true);
		}
	});

	/*
	 * One test per tab of v0.6, each on its own lines (owner's decision,
	 * 2026-11-25): the issue that turns its tab on changes its own `false`
	 * to `true` here, and no other issue touches those lines.
	 */

	it('shows Overview, turned on by #278', () => {
		expect(adminTabShown('overview')).toBe(true);
	});

	it('shows Groups, turned on by #272', () => {
		expect(adminTabShown('groups')).toBe(true);
	});

	it('shows Team spaces, turned on by #272', () => {
		expect(adminTabShown('spaces')).toBe(true);
	});

	it('shows Quotas and filtering (#274)', () => {
		expect(adminTabShown('quotas')).toBe(true);
	});

	it('shows Security, turned on by #275 (#276 never does)', () => {
		expect(adminTabShown('security')).toBe(true);
	});

	it('shows Journal, turned on by #277', () => {
		expect(adminTabShown('journal')).toBe(true);
	});

	it('answers 404 for the page of a hidden tab, and nothing for a shown one', () => {
		for (const tab of ADMIN_TABS) {
			if (tab.shown) {
				expect(adminTabShown(tab.id)).toBe(true);
				expect(() => adminTabGuard(tab.id)).not.toThrow();
			} else {
				expect(adminTabShown(tab.id)).toBe(false);
				expect(() => adminTabGuard(tab.id)).toThrow(
					expect.objectContaining({ status: 404 })
				);
			}
		}
	});

	it('shows no tab that the tests above do not name', () => {
		const named = ['users', 'storage', 'components', 'about', 'backup'];
		const v06 = ['overview', 'groups', 'spaces', 'quotas', 'security', 'journal'];
		expect(ADMIN_TABS.map((tab) => tab.id).sort()).toEqual([...named, ...v06].sort());
	});

	it('shows Backup (1.4, #23), before About', () => {
		expect(adminTabShown('backup')).toBe(true);
		const ids = shownAdminTabs().map((tab) => tab.id);
		expect(ids.indexOf('backup')).toBe(ids.indexOf('about') - 1);
	});
});
