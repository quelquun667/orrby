import { flushSync, mount, unmount, type Component } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { ShareLink } from '#lib/api/types.ts';
import { explorer } from '#lib/files/explorer.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { sharing } from '#lib/sharing/state.svelte.ts';
import OpenerHost from '#lib/test/OpenerHost.svelte';
import ShareDialog from './ShareDialog.svelte';

/*
 * The Share dialog on a page served over plain HTTP (no navigator.clipboard):
 * the Copy button works inside the dialog, where the focus is trapped, and
 * says so. The textarea has to be inside the dialog for the copy to happen.
 */
vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { success: vi.fn(), error: vi.fn() })
}));

const link = {
	id: 9,
	kind: 'share',
	state: 'active',
	item: null,
	createdBy: { id: 1, username: 'alex' },
	createdAt: '2026-11-22T10:00:00Z',
	expiresAt: null,
	disabledAt: null,
	hasPassword: false,
	maxDownloads: null,
	downloads: 0,
	maxFiles: null,
	maxFileBytes: null,
	filesReceived: 0,
	lastReceivedAt: null,
	optionsLocked: false
} as ShareLink;

let mounted: object[] = [];
let copied: { value: string; inDialog: boolean }[];

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

beforeEach(() => {
	copied = [];
	vi.mocked(toast).mockClear();
	vi.mocked(toast.error).mockClear();
	vi.spyOn(explorer, 'reload').mockResolvedValue();
	vi.spyOn(api, 'createLink').mockResolvedValue({ link, url: 'http://192.168.0.5:8080/s/abc' });
	Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true });
	Object.defineProperty(document, 'execCommand', {
		value: vi.fn(() => {
			const area = document.activeElement;
			// A real focus trap keeps the focus out of a field that is not in the dialog.
			if (!(area instanceof HTMLTextAreaElement) || !area.closest('[role="dialog"]'))
				return false;
			copied.push({ value: area.value, inDialog: true });
			return true;
		}),
		configurable: true
	});
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	sharing.dialog = null;
	document.body.innerHTML = '';
	Reflect.deleteProperty(document, 'execCommand');
	vi.restoreAllMocks();
});

describe('Copy in the Share dialog on plain HTTP', () => {
	it('copies the address and shows the success, not the failure', async () => {
		mounted.push(
			mount(ShareDialog, { target: document.body }),
			mount(OpenerHost as Component<{ onopen: () => void }>, {
				target: document.body,
				props: {
					onopen: () =>
						(sharing.dialog = {
							mode: 'create',
							item: { id: 'e1', name: 'report.pdf', isDir: false }
						})
				}
			})
		);
		const opener = document.getElementById('opener') as HTMLButtonElement;
		opener.focus();
		opener.click();
		await settle();
		document
			.querySelector('form')!
			.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
		await settle();
		const copy = [...document.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.action_copy()
		)!;
		copy.focus();
		copy.click();
		await settle();
		expect(copied).toEqual([{ value: 'http://192.168.0.5:8080/s/abc', inDialog: true }]);
		expect(toast).toHaveBeenCalledWith(m.share_copied());
		expect(toast.error).not.toHaveBeenCalled();
	});
});
