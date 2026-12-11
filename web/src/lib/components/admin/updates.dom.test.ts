import { goto } from '$app/navigation';
import { createRawSnippet, flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { RECHECK_EVERY_MS, RECHECK_MAX_READS } from '#lib/admin/updates.ts';
import { api, ApiError } from '#lib/api/index.ts';
import type { AdminUpdates, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import SidebarHost from '#lib/components/app/SidebarHost.test-host.svelte';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import AdminLayout from '../../../routes/(app)/admin/+layout.svelte';
import UpdateBanner from './UpdateBanner.svelte';
import UpdatesSection from './UpdatesSection.svelte';

/*
 * The check for a new version in the web app: the banner of the
 * administration and the dot of its menu entry (administrators only), and
 * Administration > About, "Updates": the state, the switch saved with
 * "Save", the steps of the installation detected, and the reads again
 * after the switch is turned back on, bounded.
 */
let mounted: object[] = [];

const available: AdminUpdates = {
	enabled: true,
	checking: false,
	state: 'available',
	current: '1.1.0',
	latest: '1.2.0',
	releaseUrl: 'https://github.com/quelquun667/orrby/releases/tag/v1.2.0',
	checkedAt: '2026-12-04T08:00:00Z',
	attemptAt: '2026-12-04T08:00:00Z',
	error: '',
	errorStatus: 0,
	install: 'docker',
	arch: 'amd64'
};

const off: AdminUpdates = {
	...available,
	enabled: false,
	state: 'off',
	latest: '',
	releaseUrl: '',
	checkedAt: null,
	attemptAt: null
};

const admin = { id: 1, username: 'alex', isAdmin: true } as unknown as User;

function section(updates: AdminUpdates, onexpired = vi.fn()) {
	mounted.push(mount(UpdatesSection, { target: document.body, props: { updates, onexpired } }));
	flushSync();
}

const radio = (kind: string) =>
	document.querySelector<HTMLButtonElement>(`[role="radio"][data-install="${kind}"]`)!;
const stateBox = () => document.querySelector('[data-updates-state]')!;
const commands = (kind: string) =>
	[...document.querySelectorAll(`[data-steps="${kind}"] pre`)].map((pre) => pre.textContent);

beforeEach(() => {
	Object.defineProperty(navigator, 'clipboard', {
		value: { writeText: vi.fn().mockResolvedValue(undefined) },
		configurable: true
	});
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.user = null;
	session.update = null;
	localStorage.clear();
	vi.useRealTimers();
	vi.restoreAllMocks();
});

describe('the banner and the menu dot', () => {
	it('tell an administrator, with a link to About', () => {
		session.user = admin;
		session.update = { current: '1.1.0', latest: '1.2.0' };
		mounted.push(mount(UpdateBanner, { target: document.body }));
		mounted.push(mount(SidebarHost, { target: document.body, props: {} }));
		flushSync();
		const banner = document.querySelector('[data-update-banner]')!;
		expect(banner.textContent).toContain(
			m.admin_update_banner({ latest: '1.2.0', current: '1.1.0' })
		);
		const link = banner.querySelector('a')!;
		expect(link.getAttribute('href')).toBe('/(app)/admin/about');
		expect(link.textContent?.trim()).toBe(m.admin_update_banner_link());
		const entry = document.querySelector('a[href="/(app)/admin/users"]')!;
		expect(entry.querySelector('[data-slot="nav-dot"]')).not.toBeNull();
		expect(entry.textContent).toContain(m.nav_admin_update());
	});

	it('show nothing without a new version', () => {
		session.user = admin;
		mounted.push(mount(UpdateBanner, { target: document.body }));
		mounted.push(mount(SidebarHost, { target: document.body, props: { drawer: true } }));
		flushSync();
		expect(document.querySelector('[data-update-banner]')).toBeNull();
		expect(document.querySelector('[data-slot="nav-dot"]')).toBeNull();
	});

	it('show nothing to someone who is not an administrator', () => {
		session.user = { ...admin, isAdmin: false };
		session.update = { current: '1.1.0', latest: '1.2.0' };
		mounted.push(mount(UpdateBanner, { target: document.body }));
		flushSync();
		expect(document.querySelector('[data-update-banner]')).toBeNull();
	});
});

describe('About, Updates', () => {
	it('gives the Docker steps first for a Docker installation, the binary ones not shown', async () => {
		section(available);
		expect(stateBox().getAttribute('data-updates-state')).toBe('available');
		expect(stateBox().textContent).toContain(
			m.admin_update_banner({ latest: '1.2.0', current: '1.1.0' })
		);
		const notes = [...document.querySelectorAll('a')].find(
			(a) => a.textContent?.trim() === m.updates_release_notes()
		)!;
		expect(notes.getAttribute('href')).toBe(available.releaseUrl);
		expect(commands('docker')).toEqual([
			'export ORRBY_IMAGE_TAG=1.2.0',
			'docker compose pull\ndocker compose up -d',
			"docker logs orrby | grep 'database ready'"
		]);
		expect(document.querySelector('details')).toBeNull();
		expect(document.querySelector('[data-steps="binary"]')).toBeNull();
		expect(radio('docker').getAttribute('aria-checked')).toBe('true');
		// The documentation at the tag of the new version.
		const docs = [...document.querySelectorAll('a[href*="/docs/"]')].map((a) =>
			a.getAttribute('href')
		);
		expect(docs).toContain(
			'https://github.com/quelquun667/orrby/blob/v1.2.0/docs/backup-restore.md'
		);
		expect(docs).toContain(
			'https://github.com/quelquun667/orrby/blob/v1.2.0/docs/upgrade.md#upgrade'
		);
		// Copy.
		const copy = document.querySelector<HTMLButtonElement>(
			'[data-command="docker-pull"] button'
		)!;
		expect(copy.getAttribute('type')).toBe('button');
		copy.click();
		await vi.waitFor(() =>
			expect(navigator.clipboard.writeText).toHaveBeenCalledWith(
				'docker compose pull\ndocker compose up -d'
			)
		);
		expect(session.update).toEqual({ current: '1.1.0', latest: '1.2.0' });
	});

	it('gives the binary steps for the processor detected, Docker not shown', () => {
		section({ ...available, install: 'binary', arch: 'arm64' });
		const [download, install] = commands('binary');
		expect(download).toContain('VERSION=1.2.0\nARCH=arm64\n');
		expect(download).toContain('sha256sum --ignore-missing -c checksums.txt');
		expect(install).toContain('sudo systemctl stop orrby');
		expect(install).toContain('sudo systemctl start orrby');
		expect(document.querySelector('[data-steps="docker"]')).toBeNull();
		expect(radio('binary').getAttribute('aria-checked')).toBe('true');
		expect(
			[...document.querySelectorAll('a[href*="backup-restore.md"]')][0].getAttribute('href')
		).toBe(
			'https://github.com/quelquun667/orrby/blob/v1.2.0/docs/backup-restore.md#without-docker-binary-and-systemd'
		);
	});

	it('says the check is off, with no steps, and clears the notice', () => {
		session.update = { current: '1.1.0', latest: '1.2.0' };
		section(off);
		expect(stateBox().textContent).toContain(m.updates_state_off());
		expect(document.querySelector('[data-update-how]')).toBeNull();
		expect(document.querySelector('[role="switch"]')!.getAttribute('aria-checked')).toBe(
			'false'
		);
		expect(session.update).toBeNull();
	});

	it('says the last try failed, and why, keeping the last release', () => {
		section({
			...available,
			error: 'status',
			errorStatus: 503,
			attemptAt: '2026-12-04T09:30:00Z'
		});
		const error = document.querySelector('[data-updates-error]')!;
		expect(error.textContent).toContain(m.updates_error_status({ status: '503' }));
		expect(stateBox().textContent).toContain(
			m.admin_update_banner({ latest: '1.2.0', current: '1.1.0' })
		);
	});

	it('saves the switch with Save, then reads again until the check is done', async () => {
		vi.useFakeTimers();
		const save = vi
			.spyOn(api, 'updateAdminSettings')
			.mockResolvedValue({ homeDiskForQuotaUsers: false, updateCheck: true });
		const read = vi
			.spyOn(api, 'adminAbout')
			.mockResolvedValueOnce({
				version: '1.1.0',
				dataDir: '/data',
				schemaVersion: 37,
				updates: {
					...available,
					checking: true,
					latest: '',
					state: 'pending',
					releaseUrl: ''
				}
			})
			.mockResolvedValueOnce({
				version: '1.1.0',
				dataDir: '/data',
				schemaVersion: 37,
				updates: {
					...available,
					checking: true,
					latest: '',
					state: 'pending',
					releaseUrl: ''
				}
			})
			.mockResolvedValue({
				version: '1.1.0',
				dataDir: '/data',
				schemaVersion: 37,
				updates: available
			});
		section(off);
		(document.querySelector('[role="switch"]') as HTMLButtonElement).click();
		flushSync();
		expect(pending.count).toBe(1);
		const saving = pending.save();
		await vi.advanceTimersByTimeAsync(0);
		await saving;
		flushSync();
		expect(save).toHaveBeenCalledWith({ updateCheck: true });
		expect(stateBox().getAttribute('data-updates-state')).toBe('checking');
		expect(stateBox().textContent).toContain(m.updates_state_checking());
		expect(pending.count).toBe(0);
		await vi.advanceTimersByTimeAsync(RECHECK_EVERY_MS);
		flushSync();
		expect(stateBox().getAttribute('data-updates-state')).toBe('checking');
		await vi.advanceTimersByTimeAsync(RECHECK_EVERY_MS);
		flushSync();
		expect(stateBox().getAttribute('data-updates-state')).toBe('available');
		expect(read).toHaveBeenCalledTimes(3);
		expect(session.update).toEqual({ current: '1.1.0', latest: '1.2.0' });
		// Done: no read more.
		await vi.advanceTimersByTimeAsync(RECHECK_EVERY_MS * 5);
		expect(read).toHaveBeenCalledTimes(3);
	});

	it('stops reading again after a bounded number of reads', async () => {
		vi.useFakeTimers();
		vi.spyOn(api, 'updateAdminSettings').mockResolvedValue({
			homeDiskForQuotaUsers: false,
			updateCheck: true
		});
		const read = vi.spyOn(api, 'adminAbout').mockResolvedValue({
			version: '1.1.0',
			dataDir: '/data',
			schemaVersion: 37,
			updates: { ...off, enabled: true, state: 'pending', checking: true }
		});
		section(off);
		(document.querySelector('[role="switch"]') as HTMLButtonElement).click();
		flushSync();
		const saving = pending.save();
		await vi.advanceTimersByTimeAsync(0);
		await saving;
		await vi.advanceTimersByTimeAsync(RECHECK_EVERY_MS * (RECHECK_MAX_READS + 10));
		flushSync();
		expect(read).toHaveBeenCalledTimes(1 + RECHECK_MAX_READS);
		expect(document.body.textContent).toContain(m.updates_check_slow());
	});

	it('keeps the saved switch when reading again fails', async () => {
		vi.spyOn(api, 'updateAdminSettings').mockResolvedValue({
			homeDiskForQuotaUsers: false,
			updateCheck: true
		});
		const read = vi
			.spyOn(api, 'adminAbout')
			.mockRejectedValue(new TypeError('Failed to fetch'));
		section(off);
		const toggle = () => document.querySelector('[role="switch"]') as HTMLButtonElement;
		toggle().click();
		flushSync();
		expect(pending.count).toBe(1);
		await pending.save();
		flushSync();
		expect(read).toHaveBeenCalledTimes(1);
		expect(toggle().getAttribute('aria-checked')).toBe('true');
		expect(pending.count).toBe(0);
		expect(stateBox().getAttribute('data-updates-state')).not.toBe('off');
	});
});

describe('the administration layout', () => {
	function openLayout() {
		const children = createRawSnippet(() => ({ render: () => '<p>page</p>' }));
		mounted.push(mount(AdminLayout, { target: document.body, props: { children } }));
		flushSync();
	}

	it('leads to the sign-in page when reading the notice finds the session gone (401)', async () => {
		vi.mocked(goto).mockClear();
		vi.mocked(goto).mockResolvedValue(undefined);
		vi.spyOn(api, 'me').mockRejectedValue(new ApiError(401, 'unauthenticated', 'no'));
		openLayout();
		await vi.waitFor(() => expect(goto).toHaveBeenCalledWith('/login'));
	});

	it('stays on the page when the session is there', async () => {
		vi.mocked(goto).mockClear();
		const me = vi.spyOn(api, 'me').mockResolvedValue({
			user: admin,
			addons: [],
			update: { current: '1.1.0', latest: '1.2.0' }
		} as unknown as Awaited<ReturnType<typeof api.me>>);
		openLayout();
		await vi.waitFor(() =>
			expect(session.update).toEqual({ current: '1.1.0', latest: '1.2.0' })
		);
		expect(me).toHaveBeenCalledTimes(1);
		expect(goto).not.toHaveBeenCalled();
	});
});

describe('About, Updates: commands and texts', () => {
	it('gives each scrolling command a keyboard stop, a region role and a name', () => {
		section({ ...available, install: 'binary' });
		const pres = [...document.querySelectorAll<HTMLElement>('pre')];
		// The 2 commands of the binary installation chosen: the Docker ones are not shown.
		expect(pres).toHaveLength(2);
		for (const pre of pres) {
			expect(pre.getAttribute('tabindex')).toBe('0');
			expect(pre.getAttribute('role')).toBe('region');
			expect(pre.getAttribute('aria-label')).toMatch(/^Command of step \d$/);
		}
		const first = document.querySelector('[data-steps="binary"] pre')!;
		expect(first.getAttribute('aria-label')).toBe(m.updates_command_label({ n: '2' }));
	});

	it('writes the technical names in code font, in the sentences', () => {
		section(available);
		const names = (n: number) =>
			[...document.querySelectorAll(`[data-steps="docker"] li:nth-child(${n}) p code`)].map(
				(c) => c.textContent
			);
		// Step 2: the pinned version, the .env file, the default.
		expect(names(2)).toEqual(['ORRBY_IMAGE_TAG', '.env', 'docker-compose.yml', 'latest']);
		expect(names(3)).toEqual(['docker-compose.yml']);
		expect(names(4)).toEqual(['database ready']);
		const tag = document.querySelector('[data-steps="docker"] li:nth-child(2) p')!;
		expect(tag.textContent).toContain(m.updates_step_tag());
	});

	it('reads no more once unmounted while a read is waiting', async () => {
		vi.useFakeTimers();
		let answer: (about: Awaited<ReturnType<typeof api.adminAbout>>) => void = () => {};
		const read = vi.spyOn(api, 'adminAbout').mockImplementation(
			() =>
				new Promise((resolve) => {
					answer = resolve;
				})
		);
		// Opened while a request is running: it reads again after 3 s.
		section({ ...off, enabled: true, state: 'pending', checking: true });
		const instance = mounted.pop()!;
		await vi.advanceTimersByTimeAsync(RECHECK_EVERY_MS);
		expect(read).toHaveBeenCalledTimes(1);
		// The page is left while that read is waiting; its answer is "still checking".
		void unmount(instance);
		answer({
			version: '1.1.0',
			dataDir: '/data',
			schemaVersion: 37,
			updates: { ...off, enabled: true, state: 'pending', checking: true }
		});
		await vi.advanceTimersByTimeAsync(RECHECK_EVERY_MS * 5);
		expect(read).toHaveBeenCalledTimes(1);
		expect(vi.getTimerCount()).toBe(0);
	});

	it('leaves no timer of the Copy mark behind once unmounted', async () => {
		vi.useFakeTimers();
		section(available);
		const timers = vi.getTimerCount();
		document.querySelector<HTMLButtonElement>('[data-command="docker-pull"] button')!.click();
		await vi.waitFor(() => expect(vi.getTimerCount()).toBeGreaterThan(timers));
		void unmount(mounted.pop()!);
		expect(vi.getTimerCount()).toBe(timers);
	});
});
