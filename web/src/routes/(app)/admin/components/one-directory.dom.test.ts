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

vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
	beforeNavigate: vi.fn(),
	replaceState: vi.fn()
}));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/admin/components') } }));

/* Adding Entra ID next to the AD/LDAP directory: greyed out with its reason, and still refused whole by the server (409 addon_one_directory), said in words, choices kept. */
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
const notAdded = { state: null, addedAt: null } as const;
/** The two directory components, in the given states: the list the page reads. */
const list = (
	ldap: Partial<AdminAddon> = notAdded,
	entra: Partial<AdminAddon> = notAdded
): AdminAddonsResponse => ({
	addons: [addon('ldap', ldap), addon('entra', entra)],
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

/** The page over a list read in these states. */
async function open(response: AdminAddonsResponse) {
	if (instance) void unmount(instance);
	document.body.innerHTML = '';
	vi.spyOn(api, 'adminAddons').mockResolvedValue(response);
	instance = mount(Page, { target: document.body });
	await settle();
}

const card = (id: string) => document.querySelector<HTMLElement>(`[data-addon="${id}"]`)!;
const addButton = (id: string) => card(id).querySelector<HTMLButtonElement>('button')!;
/** The sentence the Add button of a card points at. */
const reasonOf = (id: string) => {
	const ref = addButton(id).getAttribute('aria-describedby');
	return ref ? document.getElementById(ref)?.textContent?.trim() : undefined;
};

beforeEach(async () => {
	overwriteGetLocale(() => 'fr');
	session.user = { id: 1, username: 'admin', isAdmin: true } as User;
	vi.spyOn(session, 'refreshAddons').mockResolvedValue(true);
	// Neither directory component is added: the list the page reads has no directory.
	await open(list());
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

	// Adapted (1.13.0): the button is greyed while the directory is added, so the refusal is the case of
	// another administrator who added the directory between the read of the list and the save.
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

	it('greys Add on Entra ID while the directory is added, says why, and sends nothing', async () => {
		await open(list({}, notAdded));
		const button = addButton('entra');
		expect(button.disabled).toBe(true);
		expect(reasonOf('entra')).toBe(m.addons_catalog_not_with_ldap());
		button.click();
		await settle();
		expect(pending.count).toBe(0);
		expect(card('entra').dataset.status).toBe('available');
	});

	it('greys Add on the directory while Entra ID is added, and says why', async () => {
		await open(list(notAdded, {}));
		expect(addButton('ldap').disabled).toBe(true);
		expect(reasonOf('ldap')).toBe(m.addons_catalog_not_with_entra());
		addButton('ldap').click();
		await settle();
		expect(pending.count).toBe(0);
	});

	it('greys the other one as soon as one of them is chosen, and frees it when the choice is undone', async () => {
		expect(addButton('ldap').disabled).toBe(false);
		expect(addButton('entra').disabled).toBe(false);
		expect(reasonOf('entra')).toBeUndefined();
		addButton('ldap').click();
		await settle();
		expect(pending.count).toBe(1);
		expect(addButton('entra').disabled).toBe(true);
		expect(reasonOf('entra')).toBe(m.addons_catalog_not_with_ldap());
		// The chosen one stays a live Cancel button.
		expect(addButton('ldap').disabled).toBe(false);
		addButton('ldap').click();
		await settle();
		expect(addButton('entra').disabled).toBe(false);
		addButton('entra').click();
		await settle();
		expect(addButton('ldap').disabled).toBe(true);
		expect(reasonOf('ldap')).toBe(m.addons_catalog_not_with_entra());
	});
});
