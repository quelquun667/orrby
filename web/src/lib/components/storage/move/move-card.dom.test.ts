import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import { api } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import MoveCard from './MoveCard.svelte';
import { button, check, click, settle, storage } from './move-fixtures.ts';

/*
 * The card "Change storage": which targets it offers, that it asks the
 * server nothing before "Test the connection", and what a test shows.
 */
let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

function open(over: Parameters<typeof storage>[0] = {}) {
	vi.spyOn(api, 'checkStorageMove').mockResolvedValue(check());
	vi.spyOn(api, 'startStorageMove');
	mounted.push(
		mount(MoveCard, {
			target: document.body,
			props: { storage: storage(over), onstarted: vi.fn() }
		})
	);
	flushSync();
}

function type(id: string, value: string) {
	const input = document.getElementById(id) as HTMLInputElement;
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

const radios = () => [...document.querySelectorAll<HTMLInputElement>('input[type="radio"]')];

describe('targets', () => {
	it('offers only S3 from the local disk: no "Another S3", no choice to make', () => {
		open();
		expect(radios()).toHaveLength(0);
		expect(document.body.textContent).not.toContain(m.move_target_other_s3());
		expect(document.getElementById('move-s3-endpoint')).not.toBeNull();
	});

	it('offers the local disk and "Another S3" from S3, with the S3 form after a choice', async () => {
		open({
			backend: 's3',
			s3: {
				endpoint: 'https://s3.example.org',
				region: 'eu-west-3',
				bucket: 'orrby-files',
				prefix: 'orrby/',
				pathStyle: false,
				accessKeySet: true,
				secretKeySet: true
			}
		});
		const labels = radios().map((r) => r.closest('label')?.textContent?.trim());
		expect(labels).toEqual([m.move_target_local(), m.move_target_other_s3()]);
		// The local disk: no S3 field.
		click(radios()[0]);
		await settle();
		expect(document.getElementById('move-s3-endpoint')).toBeNull();
	});
});

describe('the test of the connection', () => {
	it('asks the server nothing before the button, whatever is typed', async () => {
		open();
		type('move-s3-endpoint', 'https://s3.example.org');
		type('move-s3-bucket', 'orrby-files');
		await settle();
		expect(api.checkStorageMove).not.toHaveBeenCalled();
		expect(api.startStorageMove).not.toHaveBeenCalled();
	});

	it('flags an empty folder without asking the server', async () => {
		open();
		type('move-s3-endpoint', 'https://s3.example.org');
		type('move-s3-bucket', 'orrby-files');
		type('move-s3-access-key', 'AKIA');
		type('move-s3-secret-key', 'secret');
		type('move-s3-prefix', '');
		click(button(m.move_check()));
		await settle();
		expect(api.checkStorageMove).not.toHaveBeenCalled();
		expect(document.body.textContent).toContain(m.move_err_prefix());
	});

	it('says why the server refused a folder (thumbs, an ID, . or ..)', async () => {
		open();
		vi.spyOn(api, 'checkStorageMove').mockRejectedValueOnce(
			new ApiError(422, 'validation', 'invalid', {
				fields: { 'target.s3.prefix': 'invalid' }
			})
		);
		type('move-s3-endpoint', 'https://s3.example.org');
		type('move-s3-bucket', 'orrby-files');
		type('move-s3-access-key', 'AKIA');
		type('move-s3-secret-key', 'secret');
		type('move-s3-prefix', 'x/thumbs/');
		click(button(m.move_check()));
		await settle();
		expect(document.body.textContent).toContain(m.move_err_prefix_invalid());
		expect(document.body.textContent).not.toContain(m.move_err_prefix());
	});

	it('shows the size and the time after a test, and drops them when a field changes', async () => {
		open();
		type('move-s3-endpoint', 'https://s3.example.org');
		type('move-s3-bucket', 'orrby-files');
		type('move-s3-access-key', 'AKIA');
		type('move-s3-secret-key', 'secret');
		click(button(m.move_check()));
		await settle();
		expect(api.checkStorageMove).toHaveBeenCalledOnce();
		expect(document.querySelector('[data-testid="move-estimate-text"]')?.textContent).toMatch(
			/48,213 files, 112\sGB\. About 25m at this speed\./
		);
		expect(button(m.move_start())?.disabled).toBe(false);
		type('move-s3-bucket', 'other');
		await settle();
		expect(document.querySelector('[data-testid="move-estimate"]')).toBeNull();
	});

	it('keeps the button off with the refusal in words, and the repair text when the storage is down', async () => {
		open({ state: 'vault_locked' });
		vi.mocked(api.checkStorageMove).mockResolvedValue(check({ refusal: 'old_storage_kept' }));
		type('move-s3-endpoint', 'https://s3.example.org');
		type('move-s3-bucket', 'orrby-files');
		type('move-s3-access-key', 'AKIA');
		type('move-s3-secret-key', 'secret');
		click(button(m.move_check()));
		await settle();
		expect(button(m.move_start())?.disabled).toBe(true);
		expect(document.body.textContent).toContain(m.move_refusal_old_storage_kept_unavailable());
	});

	it('says the room of a local disk instead of a speed', async () => {
		open({ backend: 's3', s3: undefined });
		vi.mocked(api.checkStorageMove).mockResolvedValue(
			check({
				estimate: {
					objects: 10,
					bytes: 1024 ** 3,
					freeBytes: 5 * 1024 ** 3,
					needBytes: 1024 ** 3
				}
			})
		);
		click(radios()[0]);
		await settle();
		click(button(m.move_check()));
		await settle();
		expect(document.querySelector('[data-testid="move-estimate-text"]')?.textContent).toMatch(
			/Free space: 5\sGB; space needed: 1\sGB/
		);
	});
});

describe('encrypted files', () => {
	const s3 = {
		endpoint: 'https://s3.example.org',
		region: 'eu-west-3',
		bucket: 'orrby-files',
		prefix: 'orrby/',
		pathStyle: false,
		accessKeySet: true,
		secretKeySet: true
	};
	const encryption = (state: 'off' | 'on' | 'encrypting') =>
		({
			state,
			paused: false,
			waitingForBackup: false,
			objectsTotal: 0,
			objectsDone: 0,
			bytesTotal: 0,
			bytesDone: 0,
			problems: 0,
			blockingProblems: 0,
			versionsRemoved: 0,
			versionsKept: 0
		}) as const;
	const locked = () => document.getElementById('move-local-locked');

	it('on: the local disk is off and not ticked, another S3 is ticked, and the reason is written', () => {
		open({ backend: 's3', s3, encryption: encryption('on') });
		const [local, other] = radios();
		expect(local.disabled).toBe(true);
		expect(local.checked).toBe(false);
		expect(other.checked).toBe(true);
		expect(document.getElementById('move-s3-endpoint')).not.toBeNull();
		expect(locked()?.textContent).toBe(m.move_target_local_locked());
		expect(local.getAttribute('aria-describedby')).toBe('move-local-locked');
		expect(document.activeElement).not.toBe(local);
	});

	it('on: a click on the disabled local disk changes nothing', async () => {
		open({ backend: 's3', s3, encryption: encryption('on') });
		click(radios()[0]);
		await settle();
		expect(radios()[1].checked).toBe(true);
		expect(document.getElementById('move-s3-endpoint')).not.toBeNull();
	});

	it("off: today's behaviour, the local disk is offered and ticked first", () => {
		open({ backend: 's3', s3, encryption: encryption('off') });
		const [local, other] = radios();
		expect(local.disabled).toBe(false);
		expect(local.checked).toBe(true);
		expect(other.checked).toBe(false);
		expect(locked()).toBeNull();
	});

	it('on the local disk: unchanged, no reason shown', () => {
		open({ encryption: null });
		expect(radios()).toHaveLength(0);
		expect(locked()).toBeNull();
	});

	it('says the files_encrypted refusal in words', async () => {
		open({ backend: 's3', s3, encryption: encryption('encrypting') });
		// While a pass runs the local disk stays offered: the server answers with the refusal.
		expect(radios()[0].disabled).toBe(false);
		expect(locked()).toBeNull();
		vi.mocked(api.checkStorageMove).mockResolvedValue(check({ refusal: 'files_encrypted' }));
		click(button(m.move_check()));
		await settle();
		expect(document.body.textContent).toContain(m.move_refusal_files_encrypted());
		expect(document.body.textContent).not.toContain('files_encrypted');
	});
});
