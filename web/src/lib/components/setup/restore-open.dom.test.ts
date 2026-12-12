import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import type { RestoreManifestResponse, RestoreRequest } from '#lib/serverbackup/types.ts';
import RestoreFlow from './RestoreFlow.svelte';

/*
 * The restore of an archive made without a passphrase (1.8, #94): the
 * archive is first read with an empty passphrase; one without a passphrase
 * opens and the step is skipped, the others ask for it as before. And the
 * question of the address (Q3): asked only when the backup keeps an address
 * that is not the page's, the backup's by default, the page's when chosen.
 */
let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

const answer = (protection: 'passphrase' | 'none', baseUrl: string): RestoreManifestResponse => ({
	protection,
	manifest: {
		format: 1,
		protection,
		base_url: baseUrl,
		orrby_version: '1.8.0',
		schema: 40,
		created_at: '2026-12-10T03:00:00Z',
		storage: { kind: 'local' },
		accounts: 2,
		spaces: 3,
		objects: 10,
		object_bytes: 1000,
		database_bytes: 100,
		mounts: [],
		components: []
	},
	mounts: [],
	will_migrate: false
});

/** The restore at the source stage, with one file in the folder; `open` says what the manifest answers. */
async function mountFlow(
	read: (request: RestoreRequest) => RestoreManifestResponse,
	started: RestoreRequest[] = []
) {
	vi.spyOn(api.serverBackup, 'restoreState').mockResolvedValue({
		folder: {
			path: '/data/backups',
			archives: [{ name: 'a.orrby', size: 10, created_at: '2026-12-10T03:00:00Z' }]
		},
		upload: null,
		job: null
	});
	const manifest = vi
		.spyOn(api.serverBackup, 'restoreManifest')
		.mockImplementation(async (_c, r) => read(r));
	vi.spyOn(api.serverBackup, 'restoreStart').mockImplementation(async (_c, r) => {
		started.push(r);
	});
	instance = mount(RestoreFlow, {
		target: document.body,
		props: { run: (call) => call('ABCD-EFGH-JKLM'), onback: () => {}, onready: () => {} }
	});
	await settle();
	document.querySelector<HTMLInputElement>('input[name="restore-source"]')!.click();
	flushSync();
	return manifest;
}

const next = async () => {
	document.querySelector<HTMLButtonElement>('[data-restore-continue]')!.click();
	await settle();
};
const title = () => document.getElementById('restore-title')?.textContent?.trim();

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('Restore: an archive without a passphrase', () => {
	it('opens it with an empty passphrase, skips the step and says why', async () => {
		const manifest = await mountFlow(() => answer('none', ''));
		await next();
		expect(manifest).toHaveBeenCalledOnce();
		expect(manifest.mock.calls[0][1].passphrase).toBe('');
		expect(title()).toBe(m.restore_summary_title());
		expect(document.querySelector('[data-restore-open-archive]')?.textContent).toContain(
			m.restore_no_passphrase_done()
		);
		expect(document.getElementById('restore-passphrase')).toBeNull();
	});

	it('A4: warns that nothing proves who made it, instead of a neutral line', async () => {
		await mountFlow(() => answer('none', ''));
		await next();
		const warning = document.querySelector('[data-restore-open-archive]')!;
		expect(warning.textContent).toContain(m.restore_no_passphrase_done());
		expect(m.restore_no_passphrase_done()).toMatch(/seulement|only/);
		expect(warning.className).toContain('bg-warning-soft');
		expect(warning.className).not.toContain('bg-secondary');
	});

	it('C5: the thread says "not needed" for the passphrase step it skipped, with no check', async () => {
		await mountFlow(() => answer('none', ''));
		await next();
		const items = [...document.querySelectorAll('ol[aria-label] > li')];
		expect(items).toHaveLength(4);
		expect(items[0].querySelector('svg.lucide-check')).not.toBeNull();
		expect(items[1].querySelector('svg.lucide-check')).toBeNull();
		expect(items[1].querySelector('[data-step-skipped]')?.textContent?.trim()).toBe(
			m.restore_step_not_needed()
		);
		expect(items[0].querySelector('[data-step-skipped]')).toBeNull();
	});

	it('C5: an archive that has a passphrase keeps its check on the passphrase step', async () => {
		await mountFlow((request) => {
			if (request.passphrase === '') {
				throw new ApiError(
					400,
					'backup_passphrase_needed',
					'This backup needs its passphrase'
				);
			}
			return answer('passphrase', '');
		});
		await next();
		const input = document.getElementById('restore-passphrase') as HTMLInputElement;
		input.value = 'a quiet river at dawn';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		document.querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
		await settle();
		expect(title()).toBe(m.restore_summary_title());
		const items = [...document.querySelectorAll('ol[aria-label] > li')];
		expect(items[1].querySelector('svg.lucide-check')).not.toBeNull();
		expect(document.querySelector('[data-step-skipped]')).toBeNull();
	});

	it('goes back to the choice of the file, not to a passphrase it never asked', async () => {
		await mountFlow(() => answer('none', ''));
		await next();
		const back = [...document.querySelectorAll<HTMLButtonElement>('button')].find(
			(b) => b.textContent?.trim() === m.action_back()
		)!;
		back.click();
		await settle();
		expect(title()).toBe(m.restore_source_title());
	});

	it('asks for the passphrase of an archive that has one (backup_passphrase_needed)', async () => {
		await mountFlow((request) => {
			if (request.passphrase === '') {
				throw new ApiError(
					400,
					'backup_passphrase_needed',
					'This backup needs its passphrase'
				);
			}
			return answer('passphrase', '');
		});
		await next();
		expect(title()).toBe(m.restore_passphrase_title());
		expect(document.querySelector('[data-restore-open-archive]')).toBeNull();
	});

	it('asks for it too when an older server answers without saying it is open', async () => {
		await mountFlow(() => ({ ...answer('passphrase', ''), protection: undefined as never }));
		await next();
		expect(title()).toBe(m.restore_passphrase_title());
	});

	it('says another refusal on the source stage and stays there', async () => {
		await mountFlow(() => {
			throw new ApiError(400, 'backup_invalid', 'Not a backup');
		});
		await next();
		expect(title()).toBe(m.restore_source_title());
		expect(document.querySelector('[data-restore-problem]')?.textContent).toContain(
			m.restore_err_invalid()
		);
	});
});

describe('Restore: the address to keep', () => {
	const other = 'https://files.example.org';

	it('asks when the backup keeps another address: the backup by default, nothing extra sent', async () => {
		const started: RestoreRequest[] = [];
		await mountFlow(() => answer('none', other), started);
		await next();
		const group = document.querySelector('[data-restore-address]')!;
		expect(group.textContent).toContain(other);
		expect(group.textContent).toContain(location.origin);
		expect(
			document.querySelector<HTMLInputElement>('[data-restore-address-keep]')!.checked
		).toBe(true);
		document.querySelector<HTMLButtonElement>('[data-restore-run]')!.click();
		await settle();
		document.querySelector<HTMLButtonElement>('[data-restore-confirm-button]')!.click();
		await settle();
		expect(started).toHaveLength(1);
		expect(started[0]).not.toHaveProperty('baseUrl');
	});

	it('C1: says where the address comes from and asks nothing when ORRBY_BASE_URL is set', async () => {
		const started: RestoreRequest[] = [];
		await mountFlow(() => ({ ...answer('none', other), base_url_from_env: true }), started);
		await next();
		expect(document.querySelector('[data-restore-address]')).toBeNull();
		expect(document.querySelector('[data-restore-address-keep]')).toBeNull();
		const note = document.querySelector('[data-restore-address-env]')!;
		expect(note.textContent).toContain('ORRBY_BASE_URL');
		expect(note.textContent).toContain(location.origin);
		document.querySelector<HTMLButtonElement>('[data-restore-run]')!.click();
		await settle();
		document.querySelector<HTMLButtonElement>('[data-restore-confirm-button]')!.click();
		await settle();
		expect(started[0]).not.toHaveProperty('baseUrl');
	});

	it('C1: without the variable it still asks, and says nothing of it', async () => {
		await mountFlow(() => ({ ...answer('none', other), base_url_from_env: false }));
		await next();
		expect(document.querySelector('[data-restore-address]')).not.toBeNull();
		expect(document.querySelector('[data-restore-address-env]')).toBeNull();
	});

	it('shows each reset command as a block on the whole width, above its Copy button', async () => {
		await mountFlow(() => answer('none', other));
		await next();
		const blocks = [
			...document.querySelectorAll('[data-restore-address-hint] [data-command-block]')
		];
		expect(blocks).toHaveLength(2);
		for (const block of blocks) {
			const code = block.querySelector('code')!;
			expect(code.className).toMatch(/\bw-full\b/);
			expect(code.className).toMatch(/\bwhitespace-nowrap\b/);
			expect(code.className).not.toMatch(/break-all|break-words/);
			expect(block.firstElementChild).toBe(code);
			expect(block.querySelector('button')).not.toBeNull();
		}
		// The hint is not inside the label of the radio: a button in a label would toggle it.
		expect(document.querySelector('label [data-restore-address-hint]')).toBeNull();
		const keep = document.querySelector('[data-restore-address-keep]')!;
		expect(document.getElementById(keep.getAttribute('aria-describedby')!)).toBe(
			document.querySelector('[data-restore-address-hint]')
		);
	});

	it("sends the page's address when it is chosen", async () => {
		const started: RestoreRequest[] = [];
		await mountFlow(() => answer('none', other), started);
		await next();
		document.querySelector<HTMLInputElement>('[data-restore-address-page]')!.click();
		flushSync();
		document.querySelector<HTMLButtonElement>('[data-restore-run]')!.click();
		await settle();
		document.querySelector<HTMLButtonElement>('[data-restore-confirm-button]')!.click();
		await settle();
		expect(started[0].baseUrl).toBe(location.origin);
	});

	it('does not ask when the backup has no address', async () => {
		await mountFlow(() => answer('none', ''));
		await next();
		expect(document.querySelector('[data-restore-address]')).toBeNull();
	});

	it('does not ask when the address is the page itself', async () => {
		await mountFlow(() => answer('none', location.origin));
		await next();
		expect(title()).toBe(m.restore_summary_title());
		expect(document.querySelector('[data-restore-address]')).toBeNull();
	});
});
