import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import { api, ApiError } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api, ApplyAddonsRequest, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import Host from './ComponentsHost.test-host.svelte';

/*
 * Leaving Administration > Components while its "Save" runs (#156), on the
 * real page over the in-memory API, the apply held by a gate the test opens:
 * the window says "Saving" with "Stay" alone, the way out goes on by itself
 * after a save that worked, and a refusal keeps the person on the page with
 * its message under the focus.
 */
let instance: object | null = null;
let mock: Api;
let open: (answer?: () => Promise<unknown>) => void = () => {};

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

const dialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');
const saveBar = () => document.querySelector<HTMLElement>('[data-slot="save-bar"]');
const buttonOf = (root: ParentNode, label: string) =>
	[...root.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);

function navigate(type: string, path: string) {
	const callback = vi.mocked(beforeNavigate).mock.calls.at(-1)?.[0];
	if (!callback) throw new Error('the guard did not register');
	const cancel = vi.fn();
	callback({
		type,
		from: { url: new URL('http://localhost/admin/components') },
		to: { url: new URL(`http://localhost${path}`) },
		willUnload: false,
		cancel
	} as unknown as Parameters<typeof callback>[0]);
	return cancel;
}

/** The page with a component chosen and "Save" pressed: the apply waits at the gate. */
async function savingPage() {
	mock = createMockApi({ latencyMs: 0, preset: 'ready', storage: memoryStorage() });
	let gate!: (answer?: () => Promise<unknown>) => void;
	const opened = new Promise<(() => Promise<unknown>) | undefined>((resolve) => (gate = resolve));
	open = gate;
	vi.spyOn(api, 'adminAddons').mockImplementation(() => mock.adminAddons());
	vi.spyOn(api, 'addonImpact').mockImplementation((id) => mock.addonImpact(id));
	vi.spyOn(api, 'me').mockImplementation(() => mock.me());
	const apply = vi
		.spyOn(api, 'applyAddons')
		.mockImplementation(async (request: ApplyAddonsRequest) => {
			const answer = await opened;
			if (answer) await answer();
			return mock.applyAddons(request);
		});
	instance = mount(Host, { target: document.body });
	await settle();
	document
		.querySelector<HTMLElement>('[data-addon="videopreviews"]')!
		.querySelector('button')!
		.click();
	await settle();
	buttonOf(saveBar()!, m.action_save())!.click();
	await settle();
	expect(apply).toHaveBeenCalledTimes(1);
	expect(pending.saving).toBe(true);
}

beforeAll(async () => {
	await import('#lib/forms/LeaveDialog.svelte');
});

beforeEach(() => {
	session.addons = [];
	session.user = { id: 1, username: 'sam', isAdmin: true } as unknown as User;
	vi.mocked(goto).mockClear();
	vi.mocked(beforeNavigate).mockClear();
});

afterEach(() => {
	open();
	if (instance) void unmount(instance);
	instance = null;
	pending.settleWaiting(false);
	document.body.innerHTML = '';
	session.user = null;
	vi.restoreAllMocks();
});

describe('leaving Components while its Save runs', () => {
	it('waits for the save, then goes on to the page asked for', async () => {
		await savingPage();
		const cancel = navigate('link', '/files');
		await settle();
		expect(cancel).toHaveBeenCalledOnce();
		expect(dialog()!.textContent).toContain(m.leave_saving_title());
		expect([...dialog()!.querySelectorAll('button')].map((b) => b.textContent?.trim())).toEqual(
			[m.leave_stay()]
		);
		expect(goto).not.toHaveBeenCalled();
		open();
		await settle();
		expect(goto).toHaveBeenCalledExactlyOnceWith(new URL('http://localhost/files'));
		expect(dialog()).toBeNull();
	});

	it('stays on the page when the server refuses: the window closes and the focus is on the message', async () => {
		await savingPage();
		navigate('link', '/files');
		await settle();
		open(async () => {
			throw new ApiError(500, 'internal', 'The change stopped');
		});
		await settle();
		expect(goto).not.toHaveBeenCalled();
		expect(dialog()).toBeNull();
		const failure = document.querySelector<HTMLElement>('[data-failure]')!;
		expect(failure.textContent).toContain('The change stopped');
		expect(document.activeElement).toBe(failure);
		expect(pending.count).toBeGreaterThan(0);
	});

	it('"Stay" lets the save end on the page, with its result shown there as usual', async () => {
		await savingPage();
		navigate('link', '/files');
		await settle();
		buttonOf(dialog()!, m.leave_stay())!.click();
		await settle();
		expect(dialog()).toBeNull();
		open();
		await settle();
		expect(goto).not.toHaveBeenCalled();
		expect(
			document.querySelector<HTMLElement>('[data-addon="videopreviews"]')!.dataset.status
		).not.toBe('will_add');
	});
});
