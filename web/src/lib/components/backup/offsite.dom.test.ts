import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import { pending } from '#lib/forms/pending.svelte.ts';
import { offsiteOf } from '#lib/serverbackup/offsite.ts';
import type { BackupState, OffsiteLast, OffsiteState } from '#lib/serverbackup/types.ts';
import BackupPage from './BackupPage.svelte';
import OffsitePanel from './OffsitePanel.svelte';

/*
 * The "Off-site copy" section of Administration > Backup, mounted for real:
 * the form that is never sent empty or wrong, each state it shows (off, on,
 * running, done, failed, warnings, stopped), and the one "Save" of the two
 * forms of the page.
 */
let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

function type(id: string, value: string) {
	const input = document.getElementById(id) as HTMLInputElement;
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

const empty = offsiteOf({});

function savedOn(extra: Partial<OffsiteState> = {}): OffsiteState {
	return {
		...empty,
		enabled: true,
		keep: 14,
		s3: {
			endpoint: 'https://s3.example.org',
			region: '',
			bucket: 'alex-copies',
			prefix: 'orrby-backups/',
			pathStyle: false,
			accessKeySet: true,
			secretKeySet: true
		},
		...extra
	};
}

function last(extra: Partial<OffsiteLast> = {}): OffsiteLast {
	return {
		at: '2026-12-05T03:10:00Z',
		trigger: 'after_backup',
		ok: true,
		duration_ms: 4200,
		sent: ['orrby-backup-20261205T030000Z.orrby'],
		removed: [],
		warnings: [],
		error: null,
		...extra
	};
}

function backupWith(offsite: OffsiteState): BackupState {
	return {
		estimate: { database_bytes: 1024, objects: 2, object_bytes: 2048 },
		running: null,
		schedule: {
			enabled: false,
			frequency: 'daily',
			weekday: 0,
			time: '03:00',
			time_zone: 'UTC',
			keep: 7,
			passphrase_set: false,
			no_passphrase: false
		},
		folder: {
			path: '/data/server-backups',
			same_disk_as_data: false,
			free_bytes: 1 << 30,
			problem: ''
		},
		last: null,
		archives: [],
		offsite
	};
}

function mountPanel(offsite: OffsiteState, onstate: (state: BackupState) => void = () => {}) {
	instance = mount(OffsitePanel, {
		target: document.body,
		props: { state: backupWith(offsite), onstate }
	});
	flushSync();
}

const section = () => document.querySelector('[data-backup-offsite]')!;
const switchOf = () => section().querySelector<HTMLButtonElement>('[role="switch"]')!;
const text = () => section().textContent ?? '';
const runButton = () => section().querySelector<HTMLButtonElement>('[data-offsite-run]')!;
const invalid = (id: string) => document.getElementById(id)!.getAttribute('aria-invalid');

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('a form that is empty or wrong never leaves the browser', () => {
	it('refuses the switch turned on over an empty form, field by field, and sends nothing', async () => {
		const save = vi.spyOn(api.serverBackup, 'saveOffsite');
		mountPanel(empty);
		switchOf().click();
		flushSync();
		expect(pending.count).toBe(1);
		await expect(pending.save()).rejects.toThrow();
		await settle();
		expect(save).not.toHaveBeenCalled();
		for (const id of [
			'offsite-endpoint',
			'offsite-bucket',
			'offsite-access-key',
			'offsite-secret-key'
		]) {
			expect(invalid(id)).toBe('true');
		}
		expect(pending.count).toBe(1);
	});

	it('refuses an empty prefix and a keep out of range', async () => {
		const save = vi.spyOn(api.serverBackup, 'saveOffsite');
		mountPanel(empty);
		switchOf().click();
		flushSync();
		type('offsite-endpoint', 'https://s3.example.org');
		type('offsite-bucket', 'alex-copies');
		type('offsite-access-key', 'AKIA');
		type('offsite-secret-key', 'secret');
		type('offsite-prefix', '');
		type('offsite-keep', '0');
		await expect(pending.save()).rejects.toThrow();
		await settle();
		expect(save).not.toHaveBeenCalled();
		expect(invalid('offsite-prefix')).toBe('true');
		expect(invalid('offsite-keep')).toBe('true');
	});

	it('sends a complete form once, with the keys, and gives the saved state to the page', async () => {
		const onstate = vi.fn();
		const save = vi
			.spyOn(api.serverBackup, 'saveOffsite')
			.mockImplementation(async () => backupWith(savedOn()));
		mountPanel(empty, onstate);
		switchOf().click();
		flushSync();
		type('offsite-endpoint', 'https://s3.example.org');
		type('offsite-bucket', 'alex-copies');
		type('offsite-access-key', 'AKIA');
		type('offsite-secret-key', 'secret');
		await pending.save();
		await settle();
		expect(save).toHaveBeenCalledOnce();
		expect(save.mock.calls[0][0]).toMatchObject({
			enabled: true,
			keep: 14,
			s3: {
				endpoint: 'https://s3.example.org',
				bucket: 'alex-copies',
				accessKey: 'AKIA',
				secretKey: 'secret'
			}
		});
		expect(onstate).toHaveBeenCalledOnce();
	});

	it('shows the lines of the probe when the server refuses a setting that cannot work', async () => {
		vi.spyOn(api.serverBackup, 'saveOffsite').mockRejectedValue(
			new ApiError(422, 'storage_test_failed', 'x', {
				findings: [{ id: 's3.reach', status: 'problem' }]
			} as never)
		);
		mountPanel(savedOn());
		type('offsite-bucket', 'another-bucket');
		type('offsite-access-key', 'AKIA');
		type('offsite-secret-key', 'secret');
		await expect(pending.save()).rejects.toThrow();
		await settle();
		expect(section().querySelector('[data-offsite-note]')!.textContent).toContain(
			m.offsite_err_test_failed()
		);
		expect(section().querySelectorAll('[data-offsite-probe] li').length).toBe(1);
		expect(pending.count).toBeGreaterThan(0);
	});

	it('says in words that the keys may not list the bucket, and what to allow', async () => {
		vi.spyOn(api.serverBackup, 'saveOffsite').mockRejectedValue(
			new ApiError(422, 'storage_test_failed', 'x', {
				findings: [
					{ id: 's3.reach', status: 'ok' },
					{ id: 's3.bucket', status: 'problem', reason: 'list_denied' }
				]
			} as never)
		);
		mountPanel(savedOn());
		type('offsite-bucket', 'another-bucket');
		type('offsite-access-key', 'AKIA');
		type('offsite-secret-key', 'secret');
		await expect(pending.save()).rejects.toThrow();
		await settle();
		const line = section().querySelector('[data-offsite-probe] [data-check="s3.bucket"]')!;
		expect(line.getAttribute('data-status')).toBe('problem');
		expect(line.textContent).toContain(m.checkup_s3_bucket_list_denied());
		expect(line.textContent).toContain(m.checkup_s3_bucket_list_denied_todo());
		expect(line.textContent).not.toContain(m.checkup_unknown({ reason: 'list_denied' }));
	});
});

describe('the states of the section', () => {
	it('off: only the switch, nothing to fill, no bucket, a calm "no copy yet"', () => {
		mountPanel(empty);
		expect(switchOf().getAttribute('aria-checked')).toBe('false');
		expect(section().querySelector('[data-offsite-fields]')).toBeNull();
		expect(section().querySelector('[data-offsite-bucket]')).toBeNull();
		expect(text()).toContain(m.offsite_last_none());
		expect(runButton().disabled).toBe(true);
		expect(text()).toContain(m.offsite_run_needs_on());
	});

	it('on: the fields with the saved keys marked "saved", and the loss warning', () => {
		mountPanel(savedOn());
		expect(switchOf().getAttribute('aria-checked')).toBe('true');
		expect(section().querySelector('[data-offsite-fields]')).not.toBeNull();
		expect((document.getElementById('offsite-bucket') as HTMLInputElement).value).toBe(
			'alex-copies'
		);
		// The keys are never shown: the field is empty and says so.
		expect((document.getElementById('offsite-access-key') as HTMLInputElement).value).toBe('');
		expect(document.getElementById('offsite-access-key')!.getAttribute('placeholder')).toBe(
			m.field_s3_key_saved_placeholder()
		);
		expect(text()).toContain(m.offsite_lost_warning());
		expect(runButton().disabled).toBe(false);
	});

	it('warns when the copy goes to the same bucket as the files', () => {
		mountPanel(savedOn({ same_bucket_as_storage: true }));
		expect(section().querySelector('[data-offsite-same-bucket]')!.textContent).toContain(
			m.offsite_same_bucket()
		);
	});

	it('running: the progress, the name being sent, and no "Copy now"', () => {
		mountPanel(
			savedOn({
				running: {
					started_at: '2026-12-05T03:00:00Z',
					trigger: 'now',
					name: 'orrby-backup-20261205T030000Z.orrby',
					bytes_done: 50,
					bytes_total: 100,
					sent: 0,
					removed: 0
				}
			})
		);
		const box = section().querySelector('[data-offsite-running]')!;
		expect(box.textContent).toContain('orrby-backup-20261205T030000Z.orrby');
		expect(box.querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe('50');
		expect(runButton().disabled).toBe(true);
		expect(text()).toContain(m.offsite_run_running());
	});

	it('done: "ok", and no error line', () => {
		mountPanel(savedOn({ last: last() }));
		expect(section().querySelector('[data-offsite-last-state="ok"]')).not.toBeNull();
		expect(section().querySelector('[data-offsite-last-error]')).toBeNull();
		expect(section().querySelector('[data-offsite-retry]')).toBeNull();
	});

	it('failed: the words of the error code, and the next try', () => {
		mountPanel(
			savedOn({
				last: last({
					ok: false,
					sent: [],
					error: { code: 'offsite_unreachable', message: 'x' }
				}),
				next_retry_at: '2026-12-05T04:10:00Z'
			})
		);
		expect(section().querySelector('[data-offsite-last-state="failed"]')).not.toBeNull();
		expect(
			section().querySelector('[data-offsite-last-error="offsite_unreachable"]')
		).not.toBeNull();
		expect(section().querySelector('[data-offsite-retry]')).not.toBeNull();
	});

	it('warnings: a copy that worked but could not delete lists the names', () => {
		mountPanel(
			savedOn({
				last: last({
					warnings: [
						{
							name: 'orrby-backup-20261101T030000Z.orrby',
							code: 'offsite_remove_refused'
						}
					]
				})
			})
		);
		const warnings = section().querySelector('[data-offsite-warnings]')!;
		expect(warnings.textContent).toContain('orrby-backup-20261101T030000Z.orrby');
		expect(section().querySelector('[data-offsite-last-state="ok"]')).not.toBeNull();
	});

	it('offsite_stopped: said as a stop, not as a failure', () => {
		mountPanel(
			savedOn({
				last: last({
					ok: false,
					sent: [],
					error: { code: 'offsite_stopped', message: 'x' }
				})
			})
		);
		expect(section().querySelector('[data-offsite-last-state="stopped"]')).not.toBeNull();
		expect(section().querySelector('[data-offsite-last-state="failed"]')).toBeNull();
		expect(section().querySelector('[data-offsite-last-error]')).toBeNull();
		expect(text()).toContain(m.offsite_last_stopped());
	});

	it('lists the archives of the bucket in the order the server gave them', () => {
		mountPanel(
			savedOn({
				bucket: {
					seen_at: '2026-12-05T03:10:00Z',
					archives: [
						{
							name: 'orrby-backup-20261205T030000Z.orrby',
							size: 2048,
							created_at: '2026-12-05T03:00:00Z'
						},
						{
							name: 'orrby-backup-20261204T030000Z.orrby',
							size: 1024,
							created_at: '2026-12-04T03:00:00Z'
						}
					]
				}
			})
		);
		const names = [...section().querySelectorAll('[data-offsite-bucket] li p.font-mono')].map(
			(p) => p.textContent
		);
		expect(names).toEqual([
			'orrby-backup-20261205T030000Z.orrby',
			'orrby-backup-20261204T030000Z.orrby'
		]);
	});

	it('"Copy now" asks the server once and gives the new state to the page', async () => {
		const onstate = vi.fn();
		const run = vi
			.spyOn(api.serverBackup, 'runOffsite')
			.mockResolvedValue(backupWith(savedOn({ last: last() })));
		mountPanel(savedOn(), onstate);
		runButton().click();
		await settle();
		expect(run).toHaveBeenCalledOnce();
		expect(onstate).toHaveBeenCalledOnce();
	});
});

describe('one "Save" for the two forms of the page', () => {
	function server(offsiteOn = false) {
		let state = backupWith(savedOn({ enabled: offsiteOn }));
		vi.spyOn(api.serverBackup, 'state').mockImplementation(async () => structuredClone(state));
		const schedule = vi
			.spyOn(api.serverBackup, 'saveSchedule')
			.mockImplementation(async (request) => {
				state = {
					...state,
					schedule: { ...state.schedule, ...request, passphrase_set: true }
				};
				return structuredClone(state);
			});
		const offsite = vi
			.spyOn(api.serverBackup, 'saveOffsite')
			.mockImplementation(async (request) => {
				state = { ...state, offsite: savedOn({ keep: request.keep }) };
				return structuredClone(state);
			});
		return { schedule, offsite };
	}
	const autoSwitch = () =>
		document.querySelector<HTMLButtonElement>('[data-backup-auto] [role="switch"]')!;
	const offsiteSwitch = () =>
		document.querySelector<HTMLButtonElement>('[data-backup-offsite] [role="switch"]')!;

	it('counts the changes of both, and one save sends each form that changed', async () => {
		const calls = server();
		instance = mount(BackupPage, { target: document.body });
		await settle();
		expect(pending.count).toBe(0);
		offsiteSwitch().click();
		flushSync();
		expect(pending.count).toBe(1);
		autoSwitch().click();
		flushSync();
		type('backup-auto-passphrase', 'a quiet river at dawn');
		type('backup-auto-keep', '2');
		const withAuto = pending.count;
		expect(withAuto).toBeGreaterThan(1);
		await pending.save();
		await settle();
		expect(calls.schedule).toHaveBeenCalledTimes(1);
		expect(calls.offsite).toHaveBeenCalledTimes(1);
		expect(pending.count).toBe(0);
	});

	it('sends only the form that changed', async () => {
		const calls = server();
		instance = mount(BackupPage, { target: document.body });
		await settle();
		offsiteSwitch().click();
		flushSync();
		await pending.save();
		await settle();
		expect(calls.offsite).toHaveBeenCalledTimes(1);
		expect(calls.schedule).not.toHaveBeenCalled();
	});

	it('gives the second form its turn when the first is refused, and keeps both pending', async () => {
		const calls = server(true);
		instance = mount(BackupPage, { target: document.body });
		await settle();
		// The automatic backup turned on with no passphrase: refused in the browser.
		autoSwitch().click();
		flushSync();
		// The off-site form changed legitimately (its keep): it still gets its turn.
		type('offsite-keep', '5');
		expect(pending.count).toBe(2);
		await expect(pending.save()).rejects.toThrow();
		await settle();
		expect(calls.schedule).not.toHaveBeenCalled();
		expect(calls.offsite).toHaveBeenCalledTimes(1);
		expect(pending.count).toBe(1);
	});

	it('leaving without saving puts both forms back', async () => {
		server();
		instance = mount(BackupPage, { target: document.body });
		await settle();
		offsiteSwitch().click();
		autoSwitch().click();
		flushSync();
		expect(pending.count).toBe(2);
		pending.discard();
		flushSync();
		expect(pending.count).toBe(0);
		expect(offsiteSwitch().getAttribute('aria-checked')).toBe('false');
		expect(autoSwitch().getAttribute('aria-checked')).toBe('false');
	});
});

describe('the counts of a copy in French', () => {
	// French reads 0 as "one": a text that wrote "1" in that variant said "1 archive
	// envoyée" for a copy that sent nothing (a failed copy, seen on a real server).
	it('say 0, not 1, when nothing was sent or removed', () => {
		const fr = { locale: 'fr' as const };
		expect(m.offsite_last_sent({ count: 0 }, fr)).toBe('0 archive envoyée');
		expect(m.offsite_last_removed({ count: 0 }, fr)).toBe('0 archive effacée du compartiment');
		expect(m.offsite_last_sent({ count: 1 }, fr)).toBe('1 archive envoyée');
		expect(m.offsite_last_sent({ count: 2 }, fr)).toBe('2 archives envoyées');
	});
});
