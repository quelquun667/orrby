import { flushSync } from 'svelte';
import { vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { EntraSettings, EntraStatus } from '#lib/api/types.ts';

/* What the Entra ID screens' tests share: a settled DOM, a status, spies on the client. */

export async function settle(rounds = 8) {
	for (let i = 0; i < rounds; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

export function type(id: string, value: string) {
	const input = document.getElementById(id) as HTMLInputElement;
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

export const buttonNamed = (name: string) =>
	[...document.querySelectorAll<HTMLButtonElement>('button')].find(
		(button) => button.textContent?.trim() === name
	);

export const TENANT = '0d6b8f3e-52a1-4c9e-9f0b-7a31c4e8d215';
export const CLIENT = '9c1e47b2-3d5a-4f68-8b02-e6a7f3d90c14';
export const G1 = '5b1f6c2a-0e47-4d93-8a15-c2d7e9f40b61';
export const G2 = '7e3a9d10-6b2c-4f58-91ce-3a8f05d2b7c4';

export const SAVED: EntraSettings = {
	cloud: 'global',
	tenantId: TENANT,
	clientId: CLIENT,
	secretExpiresOn: '',
	groups: [G1, G2],
	adminGroup: '',
	includeGuests: false,
	intervalMinutes: 60
};

export function status(fields: Partial<EntraStatus> = {}): EntraStatus {
	return {
		secretSet: true,
		secretExpiresOn: '',
		secretExpiry: '',
		running: false,
		lastSync: null,
		lastError: '',
		failures: 0,
		report: null,
		history: [],
		groups: [
			{ id: G1, name: 'Équipe', people: 12, missing: false },
			{ id: G2, name: 'Direction', people: 4, missing: false }
		],
		adminGroup: null,
		guestsSkipped: 0,
		...fields
	};
}

/** The client as the form finds it: saved settings (`{}` for a component never set), a status, no held sync. */
export function spyClient(
	settings: Partial<EntraSettings> = SAVED,
	fields: Partial<EntraStatus> = {}
) {
	vi.spyOn(api, 'addonSettings').mockResolvedValue({ id: 'entra', settings } as never);
	const entraStatus = vi.spyOn(api.directory, 'entraStatus').mockResolvedValue(status(fields));
	vi.spyOn(api.directory, 'heldSync').mockResolvedValue(null);
	return {
		entraStatus,
		saveSettings: vi.spyOn(api, 'saveAddonSettings'),
		setSecret: vi.spyOn(api.directory, 'setEntraSecret').mockResolvedValue(undefined),
		clearSecret: vi.spyOn(api.directory, 'clearEntraSecret').mockResolvedValue(undefined),
		test: vi.spyOn(api.directory, 'testEntra'),
		search: vi.spyOn(api.directory, 'searchEntraGroups'),
		sync: vi.spyOn(api.directory, 'entraSync')
	};
}
