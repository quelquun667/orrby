import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { AdminAddon, AdminAddonsResponse, User } from '#lib/api/types.ts';
import { saveFailure } from '#lib/addons/model.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Page from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/admin/components') } }));

/* Adding Entra ID next to the AD/LDAP directory: refused whole (409 addon_one_directory), said in words, choices kept. */
let instance: object | null = null;

const addon = (id: string, patch: Partial<AdminAddon> = {}): AdminAddon => ({
	id,
	nameKey: `addon_${id}_name`,
	descriptionKey: `addon_${id}_description`,
	version: '1.0.0',
	state: 'added',
	lastError: null,
	idleCost: { memoryBytes: 0, tasks: 0 },
	needsTools: false,
	addedAt: '2026-12-01T10:00:00Z',
	audience: 'server',
	access: null,
	...patch
});
const list = (): AdminAddonsResponse => ({
	addons: [addon('ldap'), addon('entra', { state: null, addedAt: null })],
	toolsAvailable: true,
	toolsChecking: false,
	toolsUnneeded: false
});

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

beforeEach(async () => {
	overwriteGetLocale(() => 'fr');
	session.user = { id: 1, username: 'admin', isAdmin: true } as User;
	vi.spyOn(api, 'adminAddons').mockResolvedValue(list());
	vi.spyOn(session, 'refreshAddons').mockResolvedValue(true);
	instance = mount(Page, { target: document.body });
	await settle();
});
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.discard();
	pending.settleWaiting(false);
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

describe('one directory at a time', () => {
	it('reads the refusal as its own kind', () => {
		expect(saveFailure(new ApiError(409, 'addon_one_directory', 'x'))).toEqual({
			kind: 'one_directory'
		});
	});

	it('says why adding Entra ID was refused, and keeps the choice', async () => {
		const apply = vi
			.spyOn(api, 'applyAddons')
			.mockRejectedValue(new ApiError(409, 'addon_one_directory', 'no'));
		document
			.querySelector<HTMLElement>('[data-addon="entra"]')!
			.querySelector<HTMLButtonElement>('button')!
			.click();
		await settle();
		await pending.save();
		await settle();
		expect(apply).toHaveBeenCalledOnce();
		const failure = document.querySelector('[data-failure="one_directory"]')!;
		expect(failure.textContent).toContain(m.addon_one_directory());
		expect(document.querySelector('[data-failure="other"]')).toBeNull();
	});
});
