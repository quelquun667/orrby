import { flushSync, mount, unmount } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import { buttonNamed, status } from '#lib/directory/entra-testkit.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Panel from './DirectorySyncPanel.svelte';

vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/*
 * "Sync now" of Entra ID answers 202 and the sync runs on: the panel reads
 * the status every 2 seconds while it runs, and stops when it is done.
 */
let instance: object | null = null;
let reads: ReturnType<typeof vi.spyOn>;

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	vi.useFakeTimers();
	vi.spyOn(api.directory, 'heldSync').mockResolvedValue(null);
});
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.useRealTimers();
	vi.restoreAllMocks();
});

async function tick(ms: number) {
	await vi.advanceTimersByTimeAsync(ms);
	flushSync();
}
async function open() {
	instance = mount(Panel, { target: document.body, props: { addon: 'entra' } });
	await tick(0);
}

describe('the sync of Entra ID', () => {
	it('starts a sync, then reads the status every 2 s until it is done', async () => {
		reads = vi
			.spyOn(api.directory, 'entraStatus')
			.mockResolvedValueOnce(status())
			.mockResolvedValueOnce(status({ running: true }))
			.mockResolvedValueOnce(status({ running: true }))
			.mockResolvedValue(status({ lastSync: '2026-12-15T10:00:00Z' }));
		const sync = vi.spyOn(api.directory, 'entraSync').mockResolvedValue({ running: true });
		await open();
		buttonNamed(m.addon_ldap_sync_now())!.click();
		await tick(0);
		expect(sync).toHaveBeenCalledOnce();
		expect(toast.success).toHaveBeenCalledWith(m.addon_entra_sync_started());
		expect(document.body.textContent).toContain(m.addon_ldap_sync_running());
		const before = reads.mock.calls.length;
		for (let i = 0; i < 3; i++) {
			await tick(2000);
			await tick(0);
		}
		expect(reads.mock.calls.length).toBeGreaterThanOrEqual(before + 2);
	});

	it('stops polling once running is false', async () => {
		reads = vi
			.spyOn(api.directory, 'entraStatus')
			.mockResolvedValueOnce(status({ running: true }))
			.mockResolvedValue(status({ running: false, lastSync: '2026-12-15T10:00:00Z' }));
		await open();
		await tick(2000);
		const done = reads.mock.calls.length;
		await tick(10000);
		expect(reads.mock.calls.length).toBe(done);
		expect(buttonNamed(m.addon_ldap_sync_now())).toBeDefined();
	});

	it('stops polling when the status was never running', async () => {
		reads = vi.spyOn(api.directory, 'entraStatus').mockResolvedValue(status());
		await open();
		await tick(10000);
		expect(reads).toHaveBeenCalledOnce();
	});

	it('does not poll for the AD/LDAP directory', async () => {
		const ldap = vi.spyOn(api.directory, 'ldapStatus').mockResolvedValue({
			passwordSet: true,
			lastSync: null,
			lastError: '',
			failures: 0,
			report: null,
			history: []
		});
		instance = mount(Panel, { target: document.body, props: {} });
		await tick(0);
		await tick(6000);
		expect(ldap).toHaveBeenCalledOnce();
	});

	it.each([
		['addon_entra_sync_running', () => m.addon_ldap_sync_busy()],
		['addon_entra_not_configured', () => m.addon_entra_sync_not_configured()],
		['addon_entra_secret_expired', () => m.entra_problem_secret_expired()]
	] as const)('tells the refusal %s', async (code, words) => {
		const text = words();
		vi.spyOn(api.directory, 'entraStatus').mockResolvedValue(status());
		vi.spyOn(api.directory, 'entraSync').mockRejectedValue(new ApiError(409, code, 'no'));
		await open();
		buttonNamed(m.addon_ldap_sync_now())!.click();
		await tick(0);
		expect(toast.error).toHaveBeenCalledWith(text);
	});

	it('says why a sync failed, with the time of the next try after a 429', async () => {
		vi.spyOn(api.directory, 'entraStatus').mockResolvedValue(
			status({ lastError: 'entra_throttled', retryAt: '2026-12-15T10:10:00Z', failures: 2 })
		);
		await open();
		const error = document.querySelector('[data-last-error]')!.textContent!;
		expect(error).toContain(m.addon_entra_sync_last_error({ reason: '' }).split(':')[0]);
		expect(error).toContain('Microsoft Graph');
		expect(error).not.toContain('{time}');
	});

	it('shows the groups read, with those not found', async () => {
		vi.spyOn(api.directory, 'entraStatus').mockResolvedValue(
			status({ groups: [{ id: 'g', name: 'Vieux groupe', people: 0, missing: true }] })
		);
		await open();
		expect(document.querySelector('[data-groups-read]')!.textContent).toContain(
			m.addon_entra_groups_read_missing()
		);
	});
});
