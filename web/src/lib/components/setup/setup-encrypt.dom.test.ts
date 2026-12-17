import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import { defaultForm, buildRequest, type SetupForm } from '#lib/setup/model.ts';
import { check, enc, keyFile } from '../storage/crypt/crypt-fixtures.ts';
import { button, click, settle } from '../storage/move/move-fixtures.ts';
import EncryptDone from './EncryptDone.svelte';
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
