import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import RestoreHost from '#lib/test/RestoreHost.svelte';
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { fakeApi } from './fake-api.ts';
import type { RestoreOutcome } from './restore.ts';

/*
 * "Restore to this date": the rehearsal first, with its counts, then the real
 * request only when the person confirms; errors have their own words.
 */
let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function openDialog(api: object, ondone?: (r: RestoreOutcome) => void) {
	mounted.push(
		mount(RestoreHost, { target: document.body, props: { api: api as never, ondone } })
	);
	document.getElementById('opener')!.click();
	await settle();
	return document.querySelector<HTMLElement>('[role="dialog"]')!;
}

const buttons = (dialog: HTMLElement) => [
	...dialog.querySelectorAll<HTMLButtonElement>('[data-slot="dialog-footer"] button')
];

describe('the restore dialog', () => {
	it('rehearses first and shows the counts, with what is skipped', async () => {
		const { api, restoreRequests } = fakeApi();
		const dialog = await openDialog(api);
		expect(restoreRequests).toEqual([{ nodeId: 'n1', at: 1_700_000_000, dryRun: true }]);
		const text = dialog.querySelector('[data-testid="restore-plan"]')!.textContent!;
		expect(text).toContain(m.history_plan_restored({ count: 2 }));
		expect(text).toContain(m.history_plan_changed({ count: 1 }));
		expect(text).toContain(m.history_plan_trashed({ count: 3 }));
		expect(text).toContain(m.history_plan_skipped({ count: 1 }));
		expect(text).toContain('old.png');
		expect(text).toContain(m.history_skip_content_gone());
		expect(text).not.toContain(m.history_plan_moved({ count: 0 }));
	});

	it('changes nothing until it is confirmed, then sends the same request for real', async () => {
		const { api, restoreRequests } = fakeApi();
		let done: RestoreOutcome | null = null;
		const dialog = await openDialog(api, (result) => (done = result));
		expect(restoreRequests).toHaveLength(1);
		const [, confirm] = buttons(dialog);
		expect(confirm.textContent).toContain(m.action_restore());
		confirm.click();
		await settle();
		expect(restoreRequests).toEqual([
			{ nodeId: 'n1', at: 1_700_000_000, dryRun: true },
			{ nodeId: 'n1', at: 1_700_000_000, dryRun: false, expect: 'fp-1' }
		]);
		// The answer names the instant of the change: Undo goes to the one before.
		expect(done).toEqual({
			undoAt: 1_700_000_000 + 5 * 86_400 - 1,
			undoTarget: { nodeId: 'n1' },
			remaining: 0
		});
		expect(document.querySelector('[role="dialog"]')).toBeNull();
	});

	it('says the folder changed on a 409 plan_changed, and checks again for a new plan', async () => {
		const { api, restoreRequests } = fakeApi(undefined, { planChangedOnce: true });
		let done = false;
		const dialog = await openDialog(api, () => (done = true));
		buttons(dialog)[1].click();
		await settle();
		expect(done).toBe(false);
		expect(dialog.querySelector('[data-testid="plan-changed"]')!.textContent).toBe(
			m.history_err_plan_changed()
		);
		// A new rehearsal, whose plan is the one a second confirmation sends back.
		expect(restoreRequests.map((r) => (r as { dryRun: boolean }).dryRun)).toEqual([
			true,
			false,
			true
		]);
		buttons(dialog)[1].click();
		await settle();
		expect(restoreRequests[3]).toMatchObject({ dryRun: false, expect: 'fp-2' });
		expect(done).toBe(true);
	});

	it('cannot be confirmed when there is nothing to change', async () => {
		const { api } = fakeApi({ restored: 0, changed: 0, trashed: 0, skipped: [] });
		const dialog = await openDialog(api);
		expect(dialog.textContent).toContain(m.history_plan_nothing());
		expect(buttons(dialog)[1].disabled).toBe(true);
	});

	it('tells a restore that is too big in its own words and changes nothing', async () => {
		const api = {
			restoreToDate: async () => {
				throw new ApiError(413, 'restore_too_large', 'too big');
			}
		};
		const dialog = await openDialog(api);
		expect(dialog.querySelector('[role="alert"]')!.textContent).toContain('20');
		expect(buttons(dialog)[1].disabled).toBe(true);
	});
});
