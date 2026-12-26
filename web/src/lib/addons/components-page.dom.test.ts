import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api, ApplyAddonsRequest } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { TOOLS_COMMAND } from './model.ts';
import Host from './ComponentsHost.test-host.svelte';
// The window of the leave guard, which the guard fetches when it first needs it: loaded here at once, as the removal dialog
// (once on this page) used to load the same parts, so the first test to open it does not wait for a cold import.
import '#lib/forms/LeaveDialog.svelte';

/*
 * Administration > Components (the catalogue), mounted for real over the
 * in-memory API: what it shows from an empty state, that nothing is sent
 * before "Save", and what each outcome (state, 409, 500) looks like. Removing
 * and erasing live on the page of each component (component-page-remove).
 */
let instance: object | null = null;
let mock: Api;
let apply: ReturnType<typeof vi.fn>;

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

/**
 * The page's erase of Notes chosen now on its card in state `from` (`removed`:
 * its data kept, #173), with the addedAt the list shows now.
 */
async function eraseNotes(
	from: 'added' | 'removed',
	id: 'notes' | 'history' = 'notes'
): Promise<ApplyAddonsRequest> {
	const notes = (await mock.adminAddons()).addons.find((a) => a.id === id)!;
	return {
		changes: [
			{
				id,
				action: 'remove',
				data: 'erase',
				confirmName: id,
				from,
				...(notes.addedAt === null ? {} : { addedAt: notes.addedAt })
			}
		]
	};
}

/** The mock behind the page; with `empty`, nothing is added (Notes and History are erased first). */
async function setup(options: { demo?: 'error' | 'busy' | 'fail'; empty?: boolean } = {}) {
	mock = createMockApi({
		latencyMs: 0,
		preset: 'ready',
		demoAddons: options.demo,
		storage: memoryStorage()
	});
	if (options.empty) {
		// The demo state has Notes and History added: both are erased.
		const erase = async () => {
			const request = await eraseNotes('added');
			request.changes.push(...(await eraseNotes('added', 'history')).changes);
			return request;
		};
		// A `busy` demo refuses the first apply it sees: the second one goes through.
		try {
			await mock.applyAddons(await erase());
		} catch {
			await mock.applyAddons(await erase());
		}
	}
	apply = vi.fn((request: ApplyAddonsRequest) => mock.applyAddons(request));
	vi.spyOn(api, 'adminAddons').mockImplementation(() => mock.adminAddons());
	vi.spyOn(api, 'addonImpact').mockImplementation((id) => mock.addonImpact(id));
	vi.spyOn(api, 'applyAddons').mockImplementation(apply as never);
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
const cardButton = (id: string) => card(id)!.querySelector<HTMLButtonElement>('button')!;
const saveBar = () => document.querySelector<HTMLElement>('[data-slot="save-bar"]');
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');
const alert = () => document.querySelector<HTMLElement>('[data-failure]');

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

describe('from an empty state (nothing added)', () => {
	it('lists every component under Available, none under Added, and no save bar', async () => {
		await setup({ empty: true });
		await open();
		expect(document.body.textContent).toContain(m.addons_added_empty());
		expect(card('notes')!.dataset.status).toBe('available');
		expect(card('videopreviews')!.dataset.status).toBe('available');
		expect(saveBar()).toBeNull();
		expect(apply).not.toHaveBeenCalled();
	});

	it('adds only on Save: the click marks it, the bar counts it, nothing is sent', async () => {
		await setup({ empty: true });
		await open();
		await click(cardButton('notes'));
		expect(card('notes')!.dataset.status).toBe('will_add');
		expect(saveBar()!.textContent).toContain(m.pending_count({ count: 1 }));
		expect(apply).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);

		await save();
		expect(apply).toHaveBeenCalledTimes(1);
		expect(apply).toHaveBeenCalledWith({ changes: [{ id: 'notes', action: 'add' }] });
		expect(card('notes')!.dataset.status).toBe('running');
		expect(saveBar()).toBeNull();
	});

	it('undoes a pending add: the bar goes away and nothing was sent', async () => {
		await setup({ empty: true });
		await open();
		await click(cardButton('notes'));
		expect(saveBar()).not.toBeNull();
		await click(cardButton('notes'));
		expect(card('notes')!.dataset.status).toBe('available');
		expect(saveBar()).toBeNull();
		expect(apply).not.toHaveBeenCalled();
	});

	it('Cancel in the bar drops every pending choice', async () => {
		await setup({ empty: true });
		await open();
		await click(cardButton('notes'));
		await click(cardButton('videopreviews'));
		expect(pending.count).toBe(2);
		const cancel = [...saveBar()!.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.action_cancel()
		);
		await click(cancel);
		expect(pending.count).toBe(0);
		expect(apply).not.toHaveBeenCalled();
	});

	it('sends several changes in a single call', async () => {
		await setup({ empty: true });
		await open();
		await click(cardButton('videopreviews'));
		await click(cardButton('notes'));
		await save();
		expect(apply).toHaveBeenCalledTimes(1);
		expect(apply.mock.calls[0][0]).toEqual({
			changes: [
				{ id: 'notes', action: 'add' },
				{ id: 'videopreviews', action: 'add' }
			]
		});
	});
});

describe('the states of a component', () => {
	it('waiting for Tools: shows the command with a copy button that copies it', async () => {
		await setup({ empty: true });
		const writeText = vi.fn().mockResolvedValue(undefined);
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
		await open();
		await click(cardButton('videopreviews'));
		await save();
		const waiting = card('videopreviews')!;
		expect(waiting.dataset.status).toBe('waiting_tools');
		expect(waiting.textContent).toContain(TOOLS_COMMAND);
		const copy = [...waiting.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.addons_tools_copy()
		);
		await click(copy);
		expect(writeText).toHaveBeenCalledWith('docker compose --profile outils up -d');
	});

	it('in error: shows the reason the server gave', async () => {
		await setup({ demo: 'error', empty: true });
		await open();
		await click(cardButton('videopreviews'));
		await save();
		const failing = card('videopreviews')!;
		expect(failing.dataset.status).toBe('error');
		expect(failing.querySelector('[role="alert"]')!.textContent).toContain(
			'The worker stopped after 3 failures'
		);
	});
});

describe('when the save does not go through', () => {
	it('409 addon_busy: says so clearly, loses nothing, and the next save goes through', async () => {
		await setup({ demo: 'busy' });
		await open();
		await click(cardButton('videopreviews'));
		await save();
		expect(alert()!.dataset.failure).toBe('busy');
		expect(alert()!.textContent).toContain(m.addons_save_busy());
		expect(pending.count).toBe(1);
		expect(card('videopreviews')!.dataset.status).toBe('will_add');
		await save();
		expect(alert()).toBeNull();
		expect(card('videopreviews')!.dataset.status).toBe('waiting_tools');
	});

	it('500: shows the server message as it is, keeps what is still to do, shows what was done', async () => {
		await setup({ demo: 'fail', empty: true });
		await open();
		await click(cardButton('notes'));
		await click(cardButton('videopreviews'));
		await save();
		const failure = alert()!;
		expect(failure.dataset.failure).toBe('server');
		expect(failure.textContent).toContain('The change stopped at "add videopreviews"');
		expect(failure.textContent).toContain('Done before it: added notes.');
		// Notes was added before the failure; the add of videopreviews is still pending.
		expect(card('notes')!.dataset.status).toBe('running');
		expect(card('videopreviews')!.dataset.status).toBe('will_add');
		expect(pending.count).toBe(1);
	});

	it('shows a state in error from the answer without hiding the other cards', async () => {
		await setup({ demo: 'error', empty: true });
		await open();
		await click(cardButton('notes'));
		await click(cardButton('videopreviews'));
		await save();
		expect(card('notes')!.dataset.status).toBe('running');
		expect(card('videopreviews')!.dataset.status).toBe('error');
	});
});

describe('leaving with changes', () => {
	it('opens the dialog with three buttons, and Stay keeps them', async () => {
		await setup({ empty: true });
		await open();
		await click(cardButton('notes'));
		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		await settle();
		const labels = [...dialog()!.querySelectorAll('button')].map((b) => b.textContent?.trim());
		expect(labels).toEqual([m.leave_stay(), m.leave_discard(), m.leave_save()]);
		await click(dialog()!.querySelector('button'));
		expect(leave).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
	});

	it('does not ask when nothing is pending', async () => {
		await setup({ empty: true });
		await open();
		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		await settle();
		expect(dialog()).toBeNull();
		expect(leave).toHaveBeenCalled();
	});
});

describe('review of #120: what is sent is what the page shows', () => {
	it('the server message of a 500 is text: its markup is shown, never run', async () => {
		await setup();
		await open();
		await click(cardButton('videopreviews'));
		const message = '<img src=x onerror="globalThis.hacked=1">‮exe.txt ' + 'x'.repeat(5000);
		apply.mockRejectedValueOnce(new ApiError(500, 'internal', message));
		await save();
		const failure = alert()!;
		expect(failure.dataset.failure).toBe('server');
		expect(failure.querySelector('img')).toBeNull();
		expect(failure.textContent).toContain('<img src=x');
		expect((globalThis as { hacked?: number }).hacked).toBeUndefined();
	});
});

describe('a 500 of apply: a translated sentence first, then the server message', () => {
	it('shows the sentence of the interface language before the English text of the server', async () => {
		await setup({ demo: 'fail', empty: true });
		await open();
		await click(cardButton('notes'));
		await click(cardButton('videopreviews'));
		await save();
		const text = alert()!.textContent!;
		expect(text).toContain(m.addons_save_server());
		expect(text.indexOf(m.addons_save_server())).toBeLessThan(
			text.indexOf('The change stopped at')
		);
		expect(m.addons_save_server({}, { locale: 'fr' })).toBe(
			'L’enregistrement s’est arrêté en route. Détail du serveur :'
		);
		expect(m.addons_save_server({}, { locale: 'en' })).toBe(
			'The save stopped on the way. Server detail:'
		);
	});
});
