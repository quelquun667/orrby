import { flushSync, mount, unmount } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { ShareLink } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import SharedHost from './SharedPage.test-host.svelte';

/*
 * The Shared page on a page served over plain HTTP: the Copy button of a row
 * copies the address and says so; a refused copy says the failure that asks
 * for a copy by hand; a failing API call keeps its own message.
 */
vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { success: vi.fn(), error: vi.fn() })
}));

const link = {
	id: 5,
	kind: 'share',
	state: 'active',
	item: {
		id: 'n5',
		spaceId: 1,
		parentId: null,
		name: 'file-5.txt',
		isDir: false,
		size: 10,
		mime: 'text/plain'
	},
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

let component: object | undefined;
let copied: string[];

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

beforeEach(async () => {
	copied = [];
	vi.mocked(toast).mockClear();
	vi.mocked(toast.error).mockClear();
	Element.prototype.scrollIntoView = vi.fn();
	vi.spyOn(api, 'listLinks').mockResolvedValue({ links: [link], cursor: null });
	Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true });
	Object.defineProperty(document, 'execCommand', {
		value: vi.fn(() => {
			copied.push((document.activeElement as HTMLTextAreaElement).value);
			return true;
		}),
		configurable: true
	});
	component = mount(SharedHost, { target: document.body });
	await settle();
});

afterEach(() => {
	if (component) void unmount(component);
	document.body.innerHTML = '';
	Reflect.deleteProperty(document, 'execCommand');
	vi.restoreAllMocks();
});

const copyButton = () =>
	document.querySelector<HTMLButtonElement>(
		`button[aria-label="${m.shared_copy_label({ name: 'file-5.txt' })}"]`
	)!;

describe('Copy a link on the Shared page on plain HTTP', () => {
	it('copies the address and shows the success, not the failure', async () => {
		vi.spyOn(api, 'linkUrl').mockResolvedValue({ url: 'http://192.168.0.5:8080/s/abc' });
		copyButton().click();
		await vi.waitFor(() => expect(toast).toHaveBeenCalledWith(m.share_copied()));
		expect(copied).toEqual(['http://192.168.0.5:8080/s/abc']);
		expect(toast.error).not.toHaveBeenCalled();
	});

	it('shows the failure, never the success, when nothing can copy', async () => {
		vi.spyOn(api, 'linkUrl').mockResolvedValue({ url: 'http://192.168.0.5:8080/s/abc' });
		vi.mocked(document.execCommand).mockReturnValue(false);
		copyButton().click();
		await vi.waitFor(() => expect(toast.error).toHaveBeenCalledWith(m.share_copy_failed()));
		expect(toast).not.toHaveBeenCalledWith(m.share_copied());
	});

	it('keeps its own message when the address cannot be fetched', async () => {
		vi.spyOn(api, 'linkUrl').mockRejectedValue(new Error('network'));
		copyButton().click();
		await vi.waitFor(() => expect(toast.error).toHaveBeenCalled());
		expect(toast.error).not.toHaveBeenCalledWith(m.share_copy_failed());
		expect(toast).not.toHaveBeenCalledWith(m.share_copied());
		expect(document.execCommand).not.toHaveBeenCalled();
	});
});
