import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import TrashPage from '#lib/components/app/TrashPage.svelte';
import { session } from '#lib/auth/session.svelte.ts';
import { explorer } from '#lib/files/explorer.svelte.ts';
import { trashStore } from '#lib/files/trash.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import type { TrashItem } from '#lib/api/types.ts';
// TrashPage loads this module on demand when the question opens. Loaded here
// first, so that its first import (a transform, slow under load) is not
// raced by the fixed ticks of settle().
import '#lib/history/delete-note.ts';

/*
 * "Delete forever" and "Empty trash" with the History component added: the
 * question says the old versions go too, with their number and size (owner's
 * decision, 2026-11-19). Without it, the question is as it always was.
 */
const item = (id: string, name: string, over: Partial<TrashItem> = {}): TrashItem =>
	({
		id,
		spaceId: 1,
		parentId: null,
		name,
		isDir: false,
		size: 10,
		mime: 'text/plain',
		createdAt: '2026-11-01T10:00:00Z',
		modifiedAt: '2026-11-01T10:00:00Z',
		thumbnail: 'none',
		deletedAt: '2026-11-18T10:00:00Z',
		path: [],
		spaceKind: 'personal',
		spaceName: 'Alex',
		...over
	}) as TrashItem;

let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.addons = [];
	vi.restoreAllMocks();
});

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function open(
	options: { history: boolean; count?: { versions: number; bytes: number } | Error },
	ask: 'item' | 'all'
) {
	session.addons = options.history ? [{ id: 'history', state: 'added', menu: [] }] : [];
	vi.spyOn(trashStore, 'load').mockResolvedValue();
	trashStore.items = [item('a', 'report.pdf'), item('b', 'photo.png')];
	trashStore.status = 'ready';
	const answer = async () => {
		if (options.count instanceof Error) throw options.count;
		return options.count ?? { versions: 0, bytes: 0 };
	};
	const count = vi.spyOn(explorer.api, 'historyCount').mockImplementation(answer);
	const countTrash = vi.spyOn(explorer.api, 'historyCountTrash').mockImplementation(answer);
	mounted.push(mount(TrashPage, { target: document.body }));
	await settle();
	const button =
		ask === 'all'
			? [...document.querySelectorAll('button')].find((b) =>
					b.textContent?.includes(m.action_empty_trash())
				)!
			: document.querySelector<HTMLButtonElement>(
					`button[aria-label="${m.trash_delete_label({ name: 'report.pdf' })}"]`
				)!;
	button.click();
	if (options.history) {
		// The count is asked once the module above is imported: wait for the
		// call itself rather than for a number of ticks, which a loaded
		// machine can outrun.
		const asked = ask === 'all' ? countTrash : count;
		await vi.waitFor(() => expect(asked).toHaveBeenCalled(), { timeout: 5000 });
	}
	await settle();
	return {
		count,
		countTrash,
		dialog: document.querySelector<HTMLElement>('[role="alertdialog"], [role="dialog"]')!,
		extra: () => document.querySelector('[data-testid="confirm-extra"]')?.textContent ?? null
	};
}

describe('the question before deleting for good', () => {
	it('gives the number and size of the old versions that go too', async () => {
		const { extra, count } = await open(
			{ history: true, count: { versions: 3, bytes: 3 * 1024 * 1024 } },
			'item'
		);
		expect(count).toHaveBeenCalledWith(['a']);
		expect(extra()).toContain('3');
		expect(extra()).toMatch(/MB|Mo/);
	});

	it('counts the whole trash for "Empty trash"', async () => {
		const { extra, count, countTrash } = await open(
			{ history: true, count: { versions: 1, bytes: 2048 } },
			'all'
		);
		// The whole trash is counted on the server (it may hold more than the page loaded), not the ids on screen.
		expect(countTrash).toHaveBeenCalledTimes(1);
		expect(count).not.toHaveBeenCalled();
		// The size is written with a no-break space.
		expect(extra()?.replace(/\s/g, ' ')).toBe(
			m
				.addon_history_delete_versions_count({ items: 2, count: 1, size: '2 KB' })
				.replace(/\s/g, ' ')
		);
	});

	it('says only that the old versions go too when the count cannot be had', async () => {
		const { extra } = await open({ history: true, count: new Error('down') }, 'item');
		expect(extra()).toBe(m.addon_history_delete_versions({ items: 1 }));
	});

	it('shows the sentence as soon as the count arrives, after the generic one that waited for it', async () => {
		let release: (count: { versions: number; bytes: number }) => void = () => {};
		const slow = new Promise<{ versions: number; bytes: number }>(
			(resolve) => (release = resolve)
		);
		session.addons = [{ id: 'history', state: 'added', menu: [] }];
		vi.spyOn(trashStore, 'load').mockResolvedValue();
		trashStore.items = [item('a', 'report.pdf')];
		trashStore.status = 'ready';
		vi.spyOn(explorer.api, 'historyCountTrash').mockImplementation(() => slow);
		mounted.push(mount(TrashPage, { target: document.body }));
		await settle();
		[...document.querySelectorAll('button')]
			.find((b) => b.textContent?.includes(m.action_empty_trash()))!
			.click();
		const extra = () =>
			document.querySelector('[data-testid="confirm-extra"]')?.textContent ?? null;
		// The count is not there yet: the dialog already says the old versions go too.
		await vi.waitFor(
			() => {
				flushSync();
				expect(extra()).toBe(m.addon_history_delete_versions({ items: 1 }));
			},
			{ timeout: 5000 }
		);
		release({ versions: 2, bytes: 4096 });
		await vi.waitFor(() => {
			flushSync();
			expect(extra()?.replace(/\s/g, ' ')).toBe(
				m
					.addon_history_delete_versions_count({ items: 1, count: 2, size: '4 KB' })
					.replace(/\s/g, ' ')
			);
		});
	});

	it('adds nothing when there is no old version to erase', async () => {
		const { extra } = await open({ history: true, count: { versions: 0, bytes: 0 } }, 'item');
		expect(extra()).toBeNull();
	});

	it('is the question it always was without the component, and asks nothing', async () => {
		const { extra, count, dialog } = await open({ history: false }, 'item');
		expect(count).not.toHaveBeenCalled();
		expect(extra()).toBeNull();
		expect(dialog.textContent).toContain(m.confirm_delete_forever_text());
	});
});
