import { goto } from '$app/navigation';
import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError, type AdminSettings, type AdminStorage } from '#lib/api/index.ts';
import StoragePage from '../../routes/(app)/admin/storage/+page.svelte';
import { pending } from './pending.svelte.ts';

/*
 * Administration > Storage, the "show the server's free space to accounts
 * with a quota" switch: it is a pending change like the others (nothing
 * applied before "Save"), and it cannot be flipped while a save runs, which
 * would lose the second decision when the answer lands.
 */
const local: AdminStorage = {
	backend: 'local',
	mode: 'managed',
	state: 'ready',
	dataDir: '/var/lib/orrby',
	mounts: [],
	availableMounts: [],
	move: null,
	old: null,
	vault: {
		locked: false,
		reason: '',
		keyPath: '/var/lib/orrby/secret.key',
		secrets: [],
		fingerprint: 'fp-0-0'
	}
};

let instance: object | null = null;

/** Quotas are set from v0.6: the switch is only shown once an account has one. */
const person = (id: number, quotaBytes: number | null) =>
	({
		id,
		username: `user${id}`,
		isAdmin: false,
		source: 'local',
		disabled: false,
		quotaBytes,
		usedBytes: 0,
		createdAt: '2026-11-16T00:00:00Z',
		lastLoginAt: null
	}) as never;
/**
 * The switch of this page's setting, named by its label: the "Change storage"
 * card brings another one (the S3 path style), so "the first switch" is not it.
 */
const diskSwitch = () =>
	document.querySelector<HTMLButtonElement>('[role="switch"][aria-labelledby="home-disk-label"]');
const withQuota = { users: [person(1, null), person(2, 50 * 1024 ** 3)] };

async function open(): Promise<HTMLButtonElement> {
	instance = mount(StoragePage, { target: document.body });
	flushSync();
	let found: HTMLButtonElement | null = null;
	await vi.waitFor(() => {
		found = diskSwitch();
		expect(found).not.toBeNull();
	});
	return found as unknown as HTMLButtonElement;
}

function flip(button: HTMLButtonElement) {
	button.click();
	flushSync();
}

beforeEach(() => {
	vi.spyOn(api, 'adminStorage').mockResolvedValue(local);
	vi.spyOn(api, 'adminCheckup').mockResolvedValue({
		findings: [],
		checkedAt: '2026-11-16T00:00:00Z'
	} as never);
	vi.spyOn(api, 'listUsers').mockResolvedValue(withQuota as never);
	vi.spyOn(api, 'adminSettings').mockResolvedValue({ homeDiskForQuotaUsers: false });
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the home disk setting', () => {
	it('is pending until saved, and Cancel puts it back', async () => {
		const update = vi.spyOn(api, 'updateAdminSettings');
		const toggle = await open();
		expect(toggle.getAttribute('aria-checked')).toBe('false');
		flip(toggle);
		expect(toggle.getAttribute('aria-checked')).toBe('true');
		expect(pending.count).toBe(1);
		expect(update).not.toHaveBeenCalled();

		pending.discard();
		flushSync();
		expect(pending.count).toBe(0);
		expect(toggle.getAttribute('aria-checked')).toBe('false');
	});

	it('sends the one field on Save, and cannot be flipped while it is sent', async () => {
		let answer: (value: AdminSettings) => void = () => {};
		const update = vi
			.spyOn(api, 'updateAdminSettings')
			.mockImplementation(() => new Promise((resolve) => (answer = resolve)));
		const toggle = await open();
		flip(toggle);
		const saving = pending.save();
		flushSync();
		expect(update).toHaveBeenCalledWith({ homeDiskForQuotaUsers: true });
		expect(toggle.disabled).toBe(true);

		answer({ homeDiskForQuotaUsers: true });
		expect(await saving).toBe(true);
		flushSync();
		expect(pending.count).toBe(0);
		expect(toggle.disabled).toBe(false);
		expect(toggle.getAttribute('aria-checked')).toBe('true');
	});

	it('stays pending when the save fails', async () => {
		vi.spyOn(api, 'updateAdminSettings').mockRejectedValue(
			new ApiError(500, 'internal', 'boom')
		);
		const toggle = await open();
		flip(toggle);
		expect(await pending.save()).toBe(false);
		flushSync();
		expect(pending.count).toBe(1);
		expect(toggle.getAttribute('aria-checked')).toBe('true');
	});
});

describe('the home page section', () => {
	const heading = () => document.getElementById('home-settings-title');
	const loaded = async () => {
		instance = mount(StoragePage, { target: document.body });
		flushSync();
		await vi.waitFor(() => expect(api.listUsers).toHaveBeenCalled());
		// The users and the settings have answered once their promises settled.
		await new Promise((done) => setTimeout(done, 20));
		flushSync();
	};

	it('is not shown while no account has a quota', async () => {
		vi.spyOn(api, 'listUsers').mockResolvedValue({
			users: [person(1, null), person(2, null)]
		} as never);
		await loaded();
		expect(heading()).toBeNull();
		expect(diskSwitch()).toBeNull();
		expect(pending.count).toBe(0);
	});

	it('is not shown when the users cannot be loaded', async () => {
		vi.spyOn(api, 'listUsers').mockRejectedValue(new ApiError(500, 'internal', 'boom'));
		await loaded();
		expect(heading()).toBeNull();
	});

	it('is shown, switch included, once an account has a quota', async () => {
		await loaded();
		expect(heading()).not.toBeNull();
		expect(diskSwitch()).not.toBeNull();
	});
});

describe('a session that ends while the page talks to the server', () => {
	it('goes to the sign-in page once, however many calls find out', async () => {
		const gone = new ApiError(401, 'unauthenticated', 'expired');
		vi.mocked(goto).mockClear();
		vi.mocked(goto).mockResolvedValue(undefined);
		vi.spyOn(api, 'adminCheckup').mockRejectedValue(gone);
		vi.spyOn(api, 'listUsers').mockRejectedValue(gone);
		vi.spyOn(api, 'adminSettings').mockRejectedValue(gone);
		instance = mount(StoragePage, { target: document.body });
		flushSync();
		await vi.waitFor(() => expect(goto).toHaveBeenCalled());
		await new Promise((done) => setTimeout(done, 20));
		expect(goto).toHaveBeenCalledTimes(1);
		expect(goto).toHaveBeenCalledWith('/login');
	});
});
