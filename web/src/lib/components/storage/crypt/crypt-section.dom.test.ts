import { mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AdminStorage, FilesEncryption } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { button, click, settle, storage } from '../move/move-fixtures.ts';
import { check, enc, keyFile, pass } from './crypt-fixtures.ts';
import CryptSection from './CryptSection.svelte';

/*
 * The section of Administration > Storage: each state of the encryption (off,
 * prepared and not started, a pass, each pause, on), what a page opened on a
 * paused pass shows (the state comes from the database, so the pause is there
 * after a restart), and the buttons of each state.
 */
let mounted: object[] = [];
const onchanged = vi.fn();

function show(encryption: FilesEncryption | null | undefined, over: Partial<AdminStorage> = {}) {
	const props = { storage: storage({ backend: 's3', encryption, ...over }), onchanged };
	mounted.push(mount(CryptSection, { target: document.body, props }));
	return settle();
}

beforeEach(() => {
	onchanged.mockReset();
	vi.spyOn(api, 'adminStorage').mockResolvedValue(storage({ backend: 's3' }));
	vi.spyOn(api, 'filesCryptCheck').mockResolvedValue(check());
	vi.spyOn(api, 'filesCryptProblems').mockResolvedValue({ problems: [], next: '' });
	vi.spyOn(api, 'filesCryptKey').mockResolvedValue(keyFile());
	URL.createObjectURL = vi.fn(() => 'blob:test');
	URL.revokeObjectURL = vi.fn();
	vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
	Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true });
});
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

/** The windows are loaded when first asked for: waits until `ready` is true (at most 3 s). */
async function until(ready: () => unknown) {
	for (let i = 0; i < 60 && !ready(); i++) await settle();
}

const text = () => document.body.textContent ?? '';
const testid = (id: string) => document.querySelector(`[data-testid="${id}"]`);

describe('what the section shows', () => {
	it('shows nothing on the local disk', async () => {
		await show(null);
		expect(testid('crypt-section')).toBeNull();
		await unmount(mounted.pop()!);
		await show(undefined);
		expect(testid('crypt-section')).toBeNull();
	});

	it('off: says what it protects and does not, the loss in bold, and offers Turn on', async () => {
		await show(enc());
		expect(text()).toContain(m.crypt_title());
		expect(text()).toContain(m.crypt_text());
		expect(text()).toContain(m.crypt_loss());
		expect(button(m.crypt_enable())).toBeDefined();
		expect(button(m.crypt_finish_enable())).toBeUndefined();
		expect(testid('crypt-pending')).toBeNull();
	});

	it('prepared, not started: says so and offers Finish turning on (A-M3)', async () => {
		await show(enc({ keyId: '3f9a1c7d52be08a4', recoveryShownAt: 1_797_000_000 }));
		expect(testid('crypt-pending')?.textContent).toBe(m.crypt_pending());
		expect(button(m.crypt_finish_enable())).toBeDefined();
		expect(button(m.crypt_enable())).toBeUndefined();
	});

	it('Finish turning on opens the window of the activation, at its second step when the key was downloaded', async () => {
		await show(enc({ keyId: '3f9a1c7d52be08a4', recoveryShownAt: 1_797_000_000 }));
		click(button(m.crypt_finish_enable()));
		await until(() => document.querySelector('[data-testid="crypt-stored"]'));
		expect(document.querySelector('[data-testid="crypt-enable"]')).not.toBeNull();
		expect(document.querySelector('[data-testid="crypt-stored"]')).not.toBeNull();
	});

	it('on: the key, the date of the last download of the recovery key, and the two buttons', async () => {
		await show(
			enc({
				state: 'on',
				keyId: '3f9a1c7d52be08a4',
				recoveryShownAt: Date.UTC(2026, 11, 15, 12) / 1000
			})
		);
		expect(testid('crypt-on')?.textContent).toBe(m.crypt_on());
		expect(testid('crypt-key-id')?.textContent).toBe(
			m.crypt_key_id({ id: '3f9a1c7d52be08a4' })
		);
		expect(testid('crypt-recovery-date')?.textContent).toMatch(
			/Recovery key last downloaded on .*2026/
		);
		expect(button(m.crypt_recovery_again())).toBeDefined();
		expect(button(m.crypt_disable())).toBeDefined();
	});

	it('on, key never downloaded (after a restore): says so', async () => {
		await show(enc({ state: 'on', keyId: '3f9a1c7d52be08a4' }));
		expect(testid('crypt-recovery-date')?.textContent).toBe(m.crypt_recovery_never());
	});

	it('downloads the recovery key again, through the server', async () => {
		await show(enc({ state: 'on', keyId: '3f9a1c7d52be08a4', recoveryShownAt: 1_797_000_000 }));
		click(button(m.crypt_recovery_again()));
		await settle();
		expect(api.filesCryptKey).toHaveBeenCalledOnce();
		expect(URL.createObjectURL).toHaveBeenCalledOnce();
	});

	it('says how many old versions in the clear were removed', async () => {
		await show(enc({ state: 'on', keyId: 'k', versionsRemoved: 12 }));
		expect(text()).toContain(m.crypt_versions_removed({ count: 12 }));
	});
});

describe('the old versions in the clear kept at the provider', () => {
	const kept = () => testid('crypt-versions-kept')?.textContent;

	it.each([
		['on', 'the section'],
		['encrypting', 'the progress']
	] as const)('shows nothing for 0 on %s', async (state) => {
		await show(state === 'on' ? enc({ state, keyId: 'k' }) : pass({ versionsKept: 0 }));
		expect(kept()).toBeUndefined();
		expect(text()).not.toContain(m.crypt_versions_kept({ count: 1 }));
	});

	it.each([1, 2])('says %i of them on a page that is on', async (count) => {
		await show(enc({ state: 'on', keyId: 'k', versionsKept: count }));
		expect(kept()).toBe(m.crypt_versions_kept({ count }));
		expect(kept()).toContain(String(count));
	});

	it.each([1, 2])('says %i of them while a pass runs', async (count) => {
		await show(pass({ versionsKept: count }));
		expect(kept()).toBe(m.crypt_versions_kept({ count }));
	});

	it('says one and several in different words', () => {
		expect(m.crypt_versions_kept({ count: 1 })).not.toBe(m.crypt_versions_kept({ count: 2 }));
		expect(m.crypt_versions_kept({ count: 2 }, { locale: 'fr' })).toContain('versions');
		expect(m.crypt_versions_kept({ count: 1 }, { locale: 'fr' })).toContain('version en clair');
	});
});

describe('a pass, and a page opened on a pause', () => {
	it('shows the progress of a pass that moves', async () => {
		await show(pass());
		expect(testid('crypt-progress')).not.toBeNull();
		expect(button(m.crypt_pause())).toBeDefined();
		expect(button(m.crypt_enable())).toBeUndefined();
	});

	it.each([
		['admin', 'crypt-paused-by-admin', m.crypt_reason_admin()],
		['service_down', 'crypt-pause-reason', m.crypt_reason_service_down()],
		['key_locked', 'crypt-pause-reason', m.crypt_reason_key_locked()]
	] as const)(
		'after a reload on a pause for %s, the pause and its reason are there',
		async (reason, id, sentence) => {
			await show(pass({ paused: true, reason }));
			expect(testid(id)?.textContent).toContain(sentence);
			expect(button(m.crypt_resume())).toBeDefined();
		}
	);

	it('after a reload on a pause for problems, says the count and lists the way out', async () => {
		await show(pass({ paused: true, reason: 'problems', problems: 3, blockingProblems: 2 }));
		expect(testid('crypt-pause-reason')?.textContent).toContain(
			m.crypt_reason_problems({ count: 3 })
		);
		expect(button(m.crypt_retry())).toBeDefined();
		expect(button(m.crypt_disable())).toBeDefined();
	});

	it('pauses through the server and shows the answer', async () => {
		vi.spyOn(api, 'filesCryptPause').mockResolvedValue({
			encryption: pass({ paused: true, reason: 'admin' })
		});
		await show(pass());
		click(button(m.crypt_pause()));
		await settle();
		expect(api.filesCryptPause).toHaveBeenCalledOnce();
		expect(button(m.crypt_resume())).toBeDefined();
	});

	it('tells the page when the pass ended, so it reads the storage again', async () => {
		vi.spyOn(api, 'filesCryptResume').mockResolvedValue({
			encryption: enc({ state: 'on', keyId: 'k' })
		});
		await show(pass({ paused: true, reason: 'admin' }));
		click(button(m.crypt_resume()));
		await settle();
		expect(onchanged).toHaveBeenCalledOnce();
		expect(testid('crypt-on')).not.toBeNull();
	});

	it('says a refused action and reads the state again', async () => {
		const { ApiError } = await import('#lib/api/client.ts');
		vi.spyOn(api, 'filesCryptPause').mockRejectedValue(new ApiError(409, 'not_running', 'no'));
		// What the server says now: the pass is paused already.
		vi.mocked(api.adminStorage).mockResolvedValue(
			storage({ backend: 's3', encryption: pass({ paused: true, reason: 'admin' }) })
		);
		await show(pass());
		click(button(m.crypt_pause()));
		await settle();
		expect(text()).toContain(m.crypt_err_state());
		expect(api.adminStorage).toHaveBeenCalled();
	});

	it('turns off from a pause for problems through the window, then the server', async () => {
		vi.spyOn(api, 'filesCryptDisable').mockResolvedValue({
			encryption: pass({ state: 'decrypting' })
		});
		await show(pass({ paused: true, reason: 'problems', problems: 3, blockingProblems: 2 }));
		click(button(m.crypt_disable()));
		await until(() => button(m.crypt_disable_confirm()));
		expect(api.filesCryptDisable).not.toHaveBeenCalled();
		click(button(m.crypt_disable_confirm()));
		await settle();
		expect(api.filesCryptDisable).toHaveBeenCalledOnce();
		expect(testid('crypt-state')?.textContent).toBe(m.crypt_state_decrypting());
	});

	it('accepts the files of a turning off with the number seen', async () => {
		vi.spyOn(api, 'filesCryptApprove').mockResolvedValue({ encryption: enc({ keyId: 'k' }) });
		await show(
			pass({
				state: 'decrypting',
				paused: true,
				reason: 'problems',
				problems: 2,
				blockingProblems: 0
			})
		);
		click(button(m.crypt_approve()));
		await settle();
		expect(api.filesCryptApprove).toHaveBeenCalledWith(2);
	});

	it('Encrypt again opens the window of the activation', async () => {
		await show(
			pass({
				state: 'decrypting',
				paused: true,
				reason: 'problems',
				problems: 2,
				blockingProblems: 0
			})
		);
		click(button(m.crypt_enable_again()));
		await until(() => document.querySelector('[data-testid="crypt-enable"]'));
		expect(document.querySelector('[data-testid="crypt-enable"]')).not.toBeNull();
	});
});

describe('turning off from on', () => {
	it('asks first, without the old-storage sentence when none is kept', async () => {
		await show(enc({ state: 'on', keyId: 'k' }));
		click(button(m.crypt_disable()));
		await until(() => button(m.crypt_disable_confirm()));
		expect(document.body.textContent).toContain(m.crypt_disable_text());
		expect(document.body.textContent).not.toContain(m.crypt_disable_old_storage());
	});

	it('adds the sentence when an old S3 storage is kept (B-B15)', async () => {
		await show(enc({ state: 'on', keyId: 'k' }), {
			old: {
				side: {
					backend: 's3',
					s3: {
						endpoint: 'https://s3.example.org',
						region: 'x',
						bucket: 'orrby-old',
						prefix: 'o/',
						pathStyle: false
					}
				},
				objects: 1,
				bytes: 1,
				keptSince: '2026-12-10T00:00:00Z',
				remind: false,
				erasedObjects: 0,
				encrypted: true
			}
		});
		click(button(m.crypt_disable()));
		await until(() => button(m.crypt_disable_confirm()));
		expect(document.body.textContent).toContain(m.crypt_disable_old_storage());
	});

	it('does not add it for an old S3 storage kept in the clear', async () => {
		await show(enc({ state: 'on', keyId: 'k' }), {
			old: {
				side: { backend: 's3' },
				objects: 1,
				bytes: 1,
				keptSince: '2026-12-10T00:00:00Z',
				remind: false,
				erasedObjects: 0,
				encrypted: false
			}
		});
		click(button(m.crypt_disable()));
		await until(() => button(m.crypt_disable_confirm()));
		expect(document.body.textContent).not.toContain(m.crypt_disable_old_storage());
	});

	it('does not add it for an old storage on the local disk', async () => {
		await show(enc({ state: 'on', keyId: 'k' }), {
			old: {
				side: { backend: 'local' },
				objects: 1,
				bytes: 1,
				keptSince: '2026-12-10T00:00:00Z',
				remind: false,
				erasedObjects: 0
			}
		});
		click(button(m.crypt_disable()));
		await until(() => button(m.crypt_disable_confirm()));
		expect(document.body.textContent).not.toContain(m.crypt_disable_old_storage());
	});
});
