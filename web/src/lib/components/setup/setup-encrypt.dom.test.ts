import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { ApiError, retryAfterConfirm } from '#lib/api/client.ts';
import { confirmation } from '#lib/auth/confirm.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { defaultForm, buildRequest, type SetupForm } from '#lib/setup/model.ts';
import { check, enc, keyFile } from '../storage/crypt/crypt-fixtures.ts';
import { button, click, settle } from '../storage/move/move-fixtures.ts';
import EncryptDone from './EncryptDone.svelte';
import ReadyActions from './ReadyActions.svelte';
import StorageStep from './StorageStep.svelte';
import SummaryStep from './SummaryStep.svelte';

/*
 * The installation and the encryption of the files (A-M3): the box of the S3
 * step is ticked by default and absent for the local disk; the end of the
 * installation makes "Encrypt and go to Orrby" wait for the downloaded key
 * and its box, and starts nothing for "Encrypt later".
 */
let mounted: object[] = [];

beforeEach(() => {
	vi.spyOn(api, 'filesCryptCheck').mockResolvedValue(check());
	vi.spyOn(api, 'filesCryptKey').mockResolvedValue(keyFile());
	vi.spyOn(api, 'filesCryptStart').mockResolvedValue({ encryption: enc({ state: 'on' }) });
	URL.createObjectURL = vi.fn(() => 'blob:test');
	URL.revokeObjectURL = vi.fn();
	vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
});
afterEach(() => {
	confirmation.settle(false);
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

const box = () => document.querySelector<HTMLInputElement>('[data-testid="setup-encrypt"]');
const go = () => document.querySelector<HTMLButtonElement>('[data-testid="setup-encrypt-go"]')!;
const later = () =>
	document.querySelector<HTMLButtonElement>('[data-testid="setup-encrypt-later"]')!;
const stored = () => document.querySelector<HTMLInputElement>('[data-testid="crypt-stored"]');

function step(form: SetupForm) {
	mounted.push(
		mount(StorageStep, {
			target: document.body,
			props: {
				form,
				mountList: { status: 'ready', items: [] },
				loadMounts: vi.fn(),
				testStorage: vi.fn(),
				errorFor: () => null,
				touch: vi.fn(),
				edit: vi.fn()
			}
		})
	);
	flushSync();
}

describe('the box of the storage step', () => {
	it('is ticked by default for S3', () => {
		step({ ...defaultForm(), backend: 's3' });
		expect(box()).not.toBeNull();
		expect(box()!.checked).toBe(true);
		expect(document.body.textContent).toContain(m.setup_s3_encrypt());
	});

	it('is absent for the local disk', () => {
		step({ ...defaultForm(), backend: 'local' });
		expect(box()).toBeNull();
	});

	it('is in the request for S3, and only there', () => {
		const s3 = { ...defaultForm(), backend: 's3' as const };
		expect(buildRequest(s3).storage.encrypt).toBe(true);
		expect(buildRequest({ ...s3, encrypt: false }).storage.encrypt).toBe(false);
		expect(buildRequest({ ...defaultForm(), backend: 'local' }).storage).not.toHaveProperty(
			'encrypt'
		);
	});

	it('is said in the summary of the installation', () => {
		const form = { ...defaultForm(), backend: 's3' as const };
		mounted.push(
			mount(SummaryStep, {
				target: document.body,
				props: {
					form,
					goTo: vi.fn(),
					error: null,
					checkup: { status: 'idle', findings: [], checkedAt: '' },
					runCheckup: vi.fn()
				}
			})
		);
		flushSync();
		expect(document.querySelector('[data-testid="summary-encrypt"]')).not.toBeNull();
	});
});

describe('the end of the installation', () => {
	function done() {
		const onopen = vi.fn();
		mounted.push(mount(EncryptDone, { target: document.body, props: { onopen } }));
		return onopen;
	}

	it('keeps "Encrypt and go to Orrby" off until the key is downloaded and the box ticked', async () => {
		done();
		await settle();
		expect(go().disabled).toBe(true);
		click(document.querySelector('[data-testid="crypt-download"]'));
		await settle();
		expect(api.filesCryptKey).toHaveBeenCalledOnce();
		expect(go().disabled).toBe(true);
		click(stored());
		await settle();
		expect(go().disabled).toBe(false);
	});

	it('does not start without the key even if nothing else is asked', async () => {
		done();
		await settle();
		click(go());
		await settle();
		expect(api.filesCryptStart).not.toHaveBeenCalled();
	});

	it('starts the encryption with the key made, then opens Orrby', async () => {
		const onopen = done();
		await settle();
		click(document.querySelector('[data-testid="crypt-download"]'));
		await settle();
		click(stored());
		await settle();
		click(go());
		await settle();
		expect(api.filesCryptStart).toHaveBeenCalledWith({
			keyId: '3f9a1c7d52be08a4',
			keyStored: true,
			acceptPlainCopies: false
		});
		expect(onopen).toHaveBeenCalledOnce();
	});

	it('asks for the second box too when the bucket has a warning', async () => {
		vi.mocked(api.filesCryptCheck).mockResolvedValue(check({ warnings: ['versions_history'] }));
		done();
		await settle();
		click(document.querySelector('[data-testid="crypt-download"]'));
		await settle();
		click(stored());
		await settle();
		expect(go().disabled).toBe(true);
	});

	it('"Encrypt later" opens Orrby and starts nothing', async () => {
		const onopen = done();
		await settle();
		click(later());
		expect(onopen).toHaveBeenCalledOnce();
		expect(api.filesCryptStart).not.toHaveBeenCalled();
		expect(button(m.setup_summary_encrypt_later())).toBeDefined();
	});

	it('says why the start failed and stays', async () => {
		const { ApiError } = await import('#lib/api/client.ts');
		vi.mocked(api.filesCryptStart).mockRejectedValue(
			new ApiError(409, 'writes_running', 'busy')
		);
		const onopen = done();
		await settle();
		click(document.querySelector('[data-testid="crypt-download"]'));
		await settle();
		click(stored());
		await settle();
		click(go());
		await settle();
		expect(document.body.textContent).toContain(m.crypt_refused_writes());
		expect(onopen).not.toHaveBeenCalled();
	});
});

describe('the end of the installation, a long time after the last confirmation (review M3)', () => {
	const PASSWORD = { method: 'password' as const, needsCode: false };
	const refused = () => new ApiError(403, 'confirm_required', 'confirm', { confirm: PASSWORD });

	async function ready() {
		const onopen = vi.fn();
		mounted.push(mount(EncryptDone, { target: document.body, props: { onopen } }));
		await settle();
		click(document.querySelector('[data-testid="crypt-download"]'));
		await settle();
		click(stored());
		await settle();
		return onopen;
	}

	/** The start goes through the real handling of `confirm_required`, as the HTTP client does. */
	function startRefusedOnce() {
		let calls = 0;
		vi.mocked(api.filesCryptStart).mockImplementation(() =>
			retryAfterConfirm(async () => {
				if (++calls === 1) throw refused();
				return { encryption: enc({ state: 'on' }) };
			})
		);
	}

	it('opens the confirmation window, then starts and opens Orrby once confirmed', async () => {
		startRefusedOnce();
		const confirm = vi.spyOn(api, 'confirm').mockResolvedValue(undefined);
		vi.spyOn(api.directory, 'ssoInfo').mockResolvedValue({ enabled: false, label: '' });
		const onopen = await ready();
		click(go());
		await settle();
		expect(document.querySelector('[data-reauth]')).not.toBeNull();
		expect(onopen).not.toHaveBeenCalled();
		const input = document.getElementById('reauth-password') as HTMLInputElement;
		expect(document.activeElement).toBe(input);
		input.value = 'Tr0ub4dor&3xyz';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		document.querySelector<HTMLFormElement>('[data-reauth] form')!.requestSubmit();
		await settle();
		expect(confirm).toHaveBeenCalledExactlyOnceWith({ password: 'Tr0ub4dor&3xyz' });
		expect(api.filesCryptStart).toHaveBeenCalledOnce();
		expect(onopen).toHaveBeenCalledOnce();
		expect(document.querySelector('[data-testid="setup-recovery"]')?.textContent).not.toContain(
			m.err_generic()
		);
	});

	it('says the confirmation was given up, not a generic error, and stays', async () => {
		startRefusedOnce();
		vi.spyOn(api.directory, 'ssoInfo').mockResolvedValue({ enabled: false, label: '' });
		const onopen = await ready();
		click(go());
		await settle();
		confirmation.settle(false);
		await settle();
		expect(document.body.textContent).toContain(m.confirm_cancelled_note());
		expect(document.body.textContent).not.toContain(m.err_generic());
		expect(onopen).not.toHaveBeenCalled();
	});
});

describe('a bucket that does not answer, or refuses (review F1)', () => {
	function done() {
		const onopen = vi.fn();
		mounted.push(mount(EncryptDone, { target: document.body, props: { onopen } }));
		return onopen;
	}

	it('counts the guards as unknown, as the server does, so the second box shows', async () => {
		vi.mocked(api.filesCryptCheck).mockRejectedValue(new ApiError(429, 'rate_limited', 'slow'));
		done();
		await settle();
		const warnings = [...document.querySelectorAll('[data-warning]')].map((item) =>
			item.getAttribute('data-warning')
		);
		expect(warnings).toEqual(['versions_unknown', 'object_lock', 'replication']);
		click(document.querySelector('[data-testid="crypt-download"]'));
		await settle();
		click(stored());
		await settle();
		expect(go().disabled).toBe(true);
		click(document.querySelector('[data-testid="crypt-accept-plain"]'));
		await settle();
		expect(go().disabled).toBe(false);
	});

	it('shows the refusal of the check, no key box, and leaves "Encrypt later"', async () => {
		vi.mocked(api.filesCryptCheck).mockResolvedValue(
			check({ refusal: 'storage_move_running' })
		);
		const onopen = done();
		await settle();
		const text = document.querySelector('[data-testid="setup-encrypt-refusal"]')?.textContent;
		expect(text).toContain(m.crypt_refused_move());
		expect(text).toContain(m.setup_encrypt_refused_later());
		expect(document.querySelector('[data-testid="crypt-key-box"]')).toBeNull();
		expect(go().disabled).toBe(true);
		click(later());
		expect(onopen).toHaveBeenCalledOnce();
		expect(api.filesCryptStart).not.toHaveBeenCalled();
	});
});

describe('the ready screen when the code of the key cannot be fetched (review F2)', () => {
	it('offers "Open Orrby" once the fetch failed, and not before', async () => {
		const onopen = vi.fn();
		const load = vi.fn().mockRejectedValue(new Error('offline'));
		mounted.push(
			mount(ReadyActions, { target: document.body, props: { encrypt: true, onopen, load } })
		);
		flushSync();
		expect(document.querySelector('[data-testid="setup-open-fallback"]')).toBeNull();
		await settle();
		expect(load).toHaveBeenCalled();
		const open = document.querySelector<HTMLButtonElement>(
			'[data-testid="setup-open-fallback"]'
		);
		expect(open?.textContent).toContain(m.setup_ready_open());
		click(open);
		expect(onopen).toHaveBeenCalledOnce();
	});

	it('shows only "Open Orrby" when nothing is encrypted', () => {
		const onopen = vi.fn();
		const load = vi.fn();
		mounted.push(
			mount(ReadyActions, { target: document.body, props: { encrypt: false, onopen, load } })
		);
		flushSync();
		expect(load).not.toHaveBeenCalled();
		click(button(m.setup_ready_open()));
		expect(onopen).toHaveBeenCalledOnce();
	});
});
