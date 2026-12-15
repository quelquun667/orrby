import { mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/index.ts';
import type { EntraTestReport } from '#lib/api/types.ts';
import {
	buttonNamed,
	G1,
	G2,
	settle,
	spyClient,
	type as typeInto
} from '#lib/directory/entra-testkit.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Form from './EntraSettingsForm.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/* "Test the connection" of Entra ID: each of the four steps and its sentence; nothing is saved by it. */
let instance: object | null = null;
const report = (fields: Partial<EntraTestReport>): EntraTestReport => ({
	ok: false,
	step: 1,
	key: '',
	people: 0,
	peopleAtLeast: false,
	groups: [],
	warnings: [],
	...fields
});

async function run(answer: EntraTestReport | ApiError) {
	const client = spyClient();
	if (answer instanceof ApiError) client.test.mockRejectedValue(answer);
	else client.test.mockResolvedValue(answer);
	instance = mount(Form, { target: document.body, props: { addonId: 'entra' } });
	await settle();
	buttonNamed(m.addon_directory_test())!.click();
	await settle();
	return client;
}
const result = () =>
	document.querySelector('[data-test-result]')!.textContent!.replace(/\s+/g, ' ');

beforeEach(() => overwriteGetLocale(() => 'fr'));
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('Test the connection', () => {
	it('test saves nothing: no settings, no secret, only the test', async () => {
		const client = await run(
			report({
				ok: true,
				step: 0,
				people: 16,
				groups: [
					{ id: G1, name: 'Équipe', people: 12 },
					{ id: G2, name: 'Direction', people: 4 }
				]
			})
		);
		expect(client.test).toHaveBeenCalledOnce();
		expect(client.saveSettings).not.toHaveBeenCalled();
		expect(client.setSecret).not.toHaveBeenCalled();
		expect(client.clearSecret).not.toHaveBeenCalled();
	});

	it('says the test worked, with the people and the groups, and "at least" after a first page', async () => {
		await run(
			report({
				ok: true,
				step: 0,
				people: 16,
				groups: [
					{ id: G1, name: 'Équipe', people: 12 },
					{ id: G2, name: 'Direction', people: 4 }
				]
			})
		);
		expect(result()).toContain(m.addon_entra_test_ok({ people: 16, groups: 2 }));
		expect(document.querySelector('[data-test-groups]')!.textContent).toContain('Équipe');
		document.body.innerHTML = '';
		await run(
			report({
				ok: true,
				step: 0,
				people: 999,
				peopleAtLeast: true,
				groups: [{ id: G1, name: 'Équipe', people: 999 }]
			})
		);
		expect(result()).toContain(m.addon_entra_test_ok_at_least({ people: 999, groups: 1 }));
	});

	it('step 1: the secret is refused', async () => {
		await run(report({ step: 1, key: 'entra_secret_wrong' }));
		expect(result()).toContain(m.entra_problem_secret_wrong());
		expect(result()).toContain(m.addon_entra_test_step({ step: 1 }));
	});

	it('step 2: the permission that is missing is named', async () => {
		await run(
			report({ step: 2, key: 'entra_permission_missing', permission: 'User.Read.All' })
		);
		expect(result()).toContain(
			m.entra_problem_permission_missing({ permission: 'User.Read.All' })
		);
	});

	it('step 3: the group that is not found is named', async () => {
		await run(
			report({ step: 3, key: 'entra_group_not_found', group: { id: G1, name: 'Équipe' } })
		);
		expect(result()).toContain(m.entra_problem_group_not_found({ group: 'Équipe' }));
	});

	it('step 3: an administrators group that is open is refused', async () => {
		await run(
			report({
				step: 3,
				key: 'entra_admin_group_open',
				group: { id: G1, name: 'Tout le monde' }
			})
		);
		expect(result()).toContain(m.entra_problem_admin_group_open({ group: 'Tout le monde' }));
	});

	it('step 4: the single sign-on of another tenant names the issuer it must have', async () => {
		await run(
			report({
				step: 4,
				key: 'entra_sso_other_tenant',
				issuer: 'https://login.microsoftonline.com/t/v2.0'
			})
		);
		expect(result()).toContain(
			m.entra_problem_sso_other_tenant({ issuer: 'https://login.microsoftonline.com/t/v2.0' })
		);
	});

	it('warns without failing when a synced group is public', async () => {
		await run(
			report({
				ok: true,
				step: 0,
				people: 3,
				groups: [{ id: G1, name: 'Équipe', people: 3 }],
				warnings: [{ key: 'entra_group_public', group: { id: G1, name: 'Équipe' } }]
			})
		);
		expect(result()).toContain(m.addon_entra_test_ok({ people: 3, groups: 1 }));
		expect(document.querySelector('[data-test-warning]')!.textContent).toContain(
			m.addon_entra_warning_group_public({ group: 'Équipe' })
		);
	});

	it('says when too many tests were made', async () => {
		await run(new ApiError(429, 'addon_entra_test_busy', 'busy'));
		expect(result()).toContain(m.addon_entra_test_busy());
	});
});
