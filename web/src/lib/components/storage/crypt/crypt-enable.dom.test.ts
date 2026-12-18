import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import { api } from '#lib/api/index.ts';
import type { FilesCryptWarning } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { button, click, settle } from '../move/move-fixtures.ts';
import { check, enc, keyFile } from './crypt-fixtures.ts';
import Host from './CryptHost.test-host.svelte';

/*
 * The window that turns the encryption on, in two steps: the warnings and the
 * recovery key first, then the boxes. "Start the encryption" stays off until
 * the key was downloaded AND the box is ticked (AND the second box when the
 * bucket has a warning); and the window is a dialog (focus in, Tab kept
 * inside, Escape closes, focus goes back to the opener).
 */
const ALL: FilesCryptWarning[] = [
	'versions_kept',
	'versions_history',
	'versions_unknown',
	'object_lock',
	'replication',
	'old_storage_plain',
	'offsite_unprotected'
];

let mounted: object[] = [];
const onstarted = vi.fn();

beforeEach(() => {
	onstarted.mockReset();
	vi.spyOn(api, 'filesCryptCheck').mockResolvedValue(check());
	vi.spyOn(api, 'filesCryptKey').mockResolvedValue(keyFile());
	vi.spyOn(api, 'filesCryptStart').mockResolvedValue({
		encryption: enc({ state: 'encrypting' })
	});
	URL.createObjectURL = vi.fn(() => 'blob:test');
	URL.revokeObjectURL = vi.fn();
	vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
});
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

const dialog = () => document.querySelector<HTMLElement>('[data-slot="dialog-content"]');
const box = (id: string) =>
	document.querySelector<HTMLInputElement>(`[data-testid="${id}"]`) ?? undefined;

async function opened(encryption = enc()) {
	mounted.push(
		mount(Host, {
			target: document.body,
			props: { kind: 'enable', encryption, onconfirm: vi.fn(), onstarted }
		})
	);
	flushSync();
	const opener = document.querySelector<HTMLButtonElement>('[data-testid="opener"]')!;
	opener.focus();
	click(opener);
	await settle();
	return opener;
}

const start = () => document.querySelector<HTMLButtonElement>('[data-testid="crypt-start"]')!;
const download = () => document.querySelector<HTMLButtonElement>('[data-testid="crypt-download"]')!;

describe('the two steps', () => {
	it('asks for the download first and shows no box before it', async () => {
		await opened();
		expect(dialog()?.textContent).toContain(m.crypt_enable_step1());
		expect(box('crypt-stored')).toBeUndefined();
		expect(start().disabled).toBe(true);
	});

	it('keeps the button off after the download until the box is ticked', async () => {
		await opened();
		click(download());
		await settle();
		expect(box('crypt-stored')).toBeDefined();
		expect(start().disabled).toBe(true);
		click(box('crypt-stored'));
		await settle();
		expect(start().disabled).toBe(false);
		click(start());
		await settle();
		expect(api.filesCryptStart).toHaveBeenCalledWith({
			keyId: '3f9a1c7d52be08a4',
			keyStored: true,
			acceptPlainCopies: false
		});
		expect(onstarted).toHaveBeenCalledOnce();
		expect(dialog()).toBeNull();
	});

	it('has no second box when the bucket has no warning', async () => {
		await opened();
		click(download());
		await settle();
		expect(box('crypt-accept-plain')).toBeUndefined();
	});

	it('also asks for the second box with a warning, and sends acceptPlainCopies', async () => {
		vi.mocked(api.filesCryptCheck).mockResolvedValue(
			check({ warnings: ['versions_history', 'replication'] })
		);
		await opened();
		click(download());
		await settle();
		click(box('crypt-stored'));
		await settle();
		expect(start().disabled).toBe(true);
		click(box('crypt-accept-plain'));
		await settle();
		expect(start().disabled).toBe(false);
		click(start());
		await settle();
		expect(vi.mocked(api.filesCryptStart).mock.calls[0][0].acceptPlainCopies).toBe(true);
	});

	it('does not start with only the second box ticked', async () => {
		vi.mocked(api.filesCryptCheck).mockResolvedValue(check({ warnings: ['object_lock'] }));
		await opened();
		click(download());
		await settle();
		click(box('crypt-accept-plain'));
		await settle();
		expect(start().disabled).toBe(true);
	});

	it('says each warning in its own words', async () => {
		vi.mocked(api.filesCryptCheck).mockResolvedValue(
			check({ warnings: ALL, oldBucket: 'orrby-old' })
		);
		await opened();
		const text = dialog()?.textContent ?? '';
		expect(text).toContain(m.crypt_warn_versions_kept());
		expect(text).toContain(m.crypt_warn_versions_history());
		expect(text).toContain(m.crypt_warn_versions_unknown());
		expect(text).toContain(m.crypt_warn_object_lock());
		expect(text).toContain(m.crypt_warn_replication());
		expect(text).toContain(m.crypt_warn_old_storage({ bucket: 'orrby-old' }));
		expect(text).toContain(m.crypt_warn_offsite());
		expect(document.querySelectorAll('[data-warning]')).toHaveLength(ALL.length);
	});

	it('says how many files will be encrypted in the background', async () => {
		await opened();
		expect(dialog()?.querySelector('[data-testid="crypt-enable-files"]')?.textContent).toMatch(
			/48,213 files \(.*\) already in the bucket will be encrypted in the background/
		);
	});

	it('shows the boxes at once when the key was already downloaded (a prepared encryption)', async () => {
		await opened(enc({ keyId: '3f9a1c7d52be08a4', recoveryShownAt: 1_797_000_000 }));
		expect(box('crypt-stored')).toBeDefined();
		expect(start().disabled).toBe(true);
		click(box('crypt-stored'));
		await settle();
		expect(start().disabled).toBe(false);
		click(start());
		await settle();
		expect(vi.mocked(api.filesCryptStart).mock.calls[0][0].keyId).toBe('3f9a1c7d52be08a4');
	});

	it('gives the downloaded file the name the server chose, with its text', async () => {
		const clicked: string[] = [];
		vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
			this: HTMLAnchorElement
		) {
			clicked.push(this.download);
		});
		await opened();
		click(download());
		await settle();
		expect(clicked).toEqual(['orrby-recovery-key-3f9a1c7d52be08a4.txt']);
		const blob = vi.mocked(URL.createObjectURL).mock.calls[0][0] as Blob;
		expect(await blob.text()).toBe('made-up recovery file for a test\n');
		// The text of the file is never put on the page.
		expect(dialog()?.textContent).not.toContain('made-up recovery file');
	});

	it('says why the recovery key could not be given, and offers no box', async () => {
		vi.mocked(api.filesCryptKey).mockRejectedValue(
			new ApiError(409, 'vault_locked', 'The vault is locked')
		);
		await opened();
		click(download());
		await settle();
		expect(dialog()?.textContent).toContain(m.move_err_vault());
		expect(box('crypt-stored')).toBeUndefined();
	});

	it('says a refusal of the check and nothing else', async () => {
		vi.mocked(api.filesCryptCheck).mockResolvedValue(
			check({ refusal: 'storage_move_running' })
		);
		await opened();
		expect(dialog()?.textContent).toContain(m.crypt_refused_move());
		expect(download()).toBeNull();
		expect(start()).toBeNull();
	});

	it('says a refusal of the start and stays open', async () => {
		vi.mocked(api.filesCryptStart).mockRejectedValue(
			new ApiError(409, 'writes_running', 'Files are being sent')
		);
		await opened();
		click(download());
		await settle();
		click(box('crypt-stored'));
		await settle();
		click(start());
		await settle();
		expect(dialog()?.textContent).toContain(m.crypt_refused_writes());
		expect(onstarted).not.toHaveBeenCalled();
	});

	it('is unticked each time it opens', async () => {
		const opener = await opened();
		click(download());
		await settle();
		click(box('crypt-stored'));
		await settle();
		document.activeElement?.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		await settle();
		click(opener);
		await settle();
		// The key was made on the server meanwhile, but nothing is ticked in advance.
		expect(box('crypt-stored')?.checked ?? false).toBe(false);
		expect(start().disabled).toBe(true);
		expect(button(m.crypt_start())?.disabled).toBe(true);
	});
});

describe('the window as a dialog', () => {
	it('puts the focus on its first control', async () => {
		await opened();
		// The first control when it opens: the bucket is not read yet, so only "Cancel" is there.
		expect(dialog()?.contains(document.activeElement)).toBe(true);
		expect((document.activeElement as HTMLElement).textContent?.trim()).toBe(m.action_cancel());
	});

	it('keeps Tab inside the window', async () => {
		await opened();
		const controls = [...dialog()!.querySelectorAll<HTMLElement>('button:not(:disabled)')];
		const last = controls.at(-1)!;
		last.focus();
		last.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true }));
		await settle();
		expect(dialog()?.contains(document.activeElement)).toBe(true);
		expect(document.activeElement).not.toBe(document.body);
	});

	it('closes on Escape and gives the focus back to the button that opened it', async () => {
		const opener = await opened();
		document.activeElement?.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});
});
