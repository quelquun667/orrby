import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import { conflictPrompt } from '#lib/files/conflict.svelte.ts';
import type { Conflict } from '#lib/files/conflicts.ts';
import * as m from '#lib/paraglide/messages.js';
import ConflictDialog from './ConflictDialog.svelte';

/*
 * The conflict dialog says what "Replace" does: a new version kept by the
 * history, or the old item to the trash. The three answers stay the same.
 */

let component: object | null = null;

afterEach(() => {
	if (component) void unmount(component);
	component = null;
	conflictPrompt.current = null;
	document.body.innerHTML = '';
});

async function open(conflict: Conflict, remaining = 0): Promise<HTMLElement> {
	component = mount(ConflictDialog, { target: document.body });
	void conflictPrompt.ask(conflict, remaining);
	for (let i = 0; i < 4; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
	const dialog = document.querySelector<HTMLElement>('[role="dialog"]');
	if (!dialog) throw new Error('no dialog');
	return dialog;
}

const file = (inPlace?: boolean): Conflict => ({
	incoming: { name: 'a.txt', isDir: false, size: 1 },
	existing: { id: 'x', name: 'a.txt', isDir: false, size: 2 },
	inPlace
});

const buttons = (dialog: HTMLElement) =>
	[...dialog.querySelectorAll('[data-slot="dialog-footer"] button')].map((b) =>
		b.textContent?.trim()
	);

describe('ConflictDialog hint', () => {
	it('tells the old version stays in the history when Replace keeps the file', async () => {
		const dialog = await open(file(true), 2);
		expect(dialog.textContent).toContain(m.conflict_replace_hint_version());
		expect(dialog.textContent).not.toContain(m.conflict_replace_hint());
		expect(buttons(dialog)).toEqual([
			m.conflict_replace(),
			m.conflict_keep(),
			m.conflict_skip()
		]);
		expect(dialog.textContent).toContain(m.conflict_all({ count: 2 }));
	});

	it('tells the old item goes to the trash otherwise', async () => {
		for (const inPlace of [false, undefined]) {
			const dialog = await open(file(inPlace));
			expect(dialog.textContent).toContain(m.conflict_replace_hint());
			expect(dialog.textContent).not.toContain(m.conflict_replace_hint_version());
			expect(buttons(dialog)).toEqual([
				m.conflict_replace(),
				m.conflict_keep(),
				m.conflict_skip()
			]);
			void unmount(component!);
			component = null;
			conflictPrompt.current = null;
			document.body.innerHTML = '';
		}
	});
});
