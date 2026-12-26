import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { TOOLS_IMAGE_COMMAND, TOOLS_STOP_COMMAND } from './model.ts';
import Host from './ComponentsHost.test-host.svelte';

/*
 * Administration > Components when the Tools container answers: the page says
 * that it is no longer needed once no added component needs it, with the
 * command that stops and removes only that container and the one that deletes
 * its image, each with a copy button. Orrby never stops it (owner's decision,
 * 2026-12-03).
 */
let instance: object | null = null;
let mock: Api;

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

async function setup(demo?: 'unneeded' | 'checking') {
	mock = createMockApi({
		latencyMs: 0,
		preset: 'ready',
		demoAddons: demo,
		storage: memoryStorage()
	});
	vi.spyOn(api, 'adminAddons').mockImplementation(() => mock.adminAddons());
	vi.spyOn(api, 'addonImpact').mockImplementation((id) => mock.addonImpact(id));
	vi.spyOn(api, 'applyAddons').mockImplementation((request) => mock.applyAddons(request));
	vi.spyOn(api, 'me').mockImplementation(() => mock.me());
}

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function open() {
	instance = mount(Host, { target: document.body });
	await settle();
}

const card = (id: string) => document.querySelector<HTMLElement>(`[data-addon="${id}"]`);
const notice = () => document.querySelector<HTMLElement>('[data-tools-unneeded]');
const saveBar = () => document.querySelector<HTMLElement>('[data-slot="save-bar"]');

async function click(button: HTMLElement | null | undefined) {
	expect(button).toBeTruthy();
	button!.click();
	await settle();
}

async function save() {
	const button = [...saveBar()!.querySelectorAll('button')].find(
		(b) => b.textContent?.trim() === m.action_save()
	);
	await click(button);
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.settleWaiting(false);
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

beforeEach(() => {
	session.addons = [];
});

describe('the Tools container is no longer needed', () => {
	it('shows the notice with the two commands when no added component needs Tools', async () => {
		await setup('unneeded');
		await open();
		const box = notice();
		expect(box).toBeTruthy();
		// It appears after a save: a screen reader announces it.
		expect(box!.getAttribute('role')).toBe('status');
		expect(box!.textContent).toContain(m.addons_tools_unneeded_title());
		expect(box!.querySelector('[data-command="stop"]')!.textContent).toContain(
			TOOLS_STOP_COMMAND
		);
		expect(box!.querySelector('[data-command="image"]')!.textContent).toContain(
			TOOLS_IMAGE_COMMAND
		);
	});

	it('names only the Tools container in the stop command', () => {
		expect(TOOLS_STOP_COMMAND).toBe('docker compose --profile outils rm -sf orrby-tools');
		expect(TOOLS_STOP_COMMAND).not.toMatch(/\bdown\b/);
		expect(TOOLS_IMAGE_COMMAND).toContain('grep orrby-tools');
	});

	it('each copy button copies its own command', async () => {
		await setup('unneeded');
		const writeText = vi.fn().mockResolvedValue(undefined);
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
		await open();
		for (const [id, command] of [
			['stop', TOOLS_STOP_COMMAND],
			['image', TOOLS_IMAGE_COMMAND]
		] as const) {
			const button = notice()!.querySelector<HTMLButtonElement>(
				`[data-command="${id}"] button`
			);
			expect(button!.textContent?.trim()).toBe(m.addons_tools_copy());
			await click(button);
			expect(writeText).toHaveBeenLastCalledWith(command);
		}
		expect(writeText).toHaveBeenCalledTimes(2);
	});

	it('is not shown while Tools does not answer, or a component that needs it is added', async () => {
		await setup();
		await open();
		expect(notice()).toBeNull();
		void unmount(instance!);
		document.body.innerHTML = '';
		await setup('checking');
		await open();
		expect(notice()).toBeNull();
	});

	it('appears once the last component that needs Tools is removed and saved, not before', async () => {
		await setup('unneeded');
		// Add video previews: the container is needed again, the notice goes.
		await open();
		await click(card('videopreviews')!.querySelector('button'));
		await save();
		expect(card('videopreviews')!.dataset.status).toBe('running');
		expect(notice()).toBeNull();
		// Its removal is made on its own page: here it is saved straight on the server, and the list read again shows the notice.
		await mock.applyAddons({
			changes: [{ id: 'videopreviews', action: 'remove', data: 'keep' }]
		});
		expect(notice()).toBeNull();
		void unmount(instance!);
		document.body.innerHTML = '';
		await open();
		expect(notice()).toBeTruthy();
	});
});
