import { mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/index.ts';
import { settle, spyClient, type as typeInto } from '#lib/directory/entra-testkit.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Form from './EntraSettingsForm.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/* The search of groups by name: one call after a pause, the answer, the empty answer, the refusals. */
let instance: object | null = null;
const wait = { timeout: 2000 };

async function open() {
	const client = spyClient();
	instance = mount(Form, { target: document.body, props: { addonId: 'entra' } });
	await settle();
	return client;
}
const zone = () => document.querySelector('[data-group-picker="entra-groups"]')!;

beforeEach(() => overwriteGetLocale(() => 'fr'));
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the search of groups', () => {
	it('asks once, for the whole word typed, and lists what is found with its kind', async () => {
		const client = await open();
		client.search.mockResolvedValue({
			groups: [
				{
					id: 'a4d0e65c-1f87-42b9-9c3d-5e2b8f71a096',
					name: 'Tout le monde',
					kind: 'microsoft365'
				}
			]
		});
		for (const text of ['t', 'to', 'tou']) typeInto('entra-groups-search', text);
		await vi.waitFor(() => expect(zone().querySelector('[data-hits]')).not.toBeNull(), wait);
		expect(client.search).toHaveBeenCalledTimes(1);
		expect(client.search).toHaveBeenCalledWith('tou');
		expect(zone().querySelector('[data-hits]')!.textContent).toContain(
			m.addon_entra_group_microsoft365()
		);
	});

	it('says when nothing is found', async () => {
		const client = await open();
		client.search.mockResolvedValue({ groups: [] });
		typeInto('entra-groups-search', 'zzz');
		await vi.waitFor(
			() => expect(zone().querySelector('[data-search-empty]')).not.toBeNull(),
			wait
		);
	});

	it.each([
		[
			new ApiError(409, 'addon_entra_not_configured', 'no'),
			() => m.addon_entra_search_not_configured()
		],
		[new ApiError(429, 'rate_limited', 'busy'), () => m.addon_entra_search_busy()],
		[new ApiError(502, 'internal', 'bad'), () => m.addon_entra_search_error()]
	])('tells a refusal in words', async (error, words) => {
		const text = words();
		const client = await open();
		client.search.mockRejectedValue(error);
		typeInto('entra-groups-search', 'eq');
		await vi.waitFor(
			() => expect(zone().querySelector('[data-search-problem]')?.textContent).toBe(text),
			wait
		);
	});

	it('sends nothing for an empty box', async () => {
		const client = await open();
		typeInto('entra-groups-search', '   ');
		await new Promise((resolve) => setTimeout(resolve, 450));
		expect(client.search).not.toHaveBeenCalled();
	});
});
