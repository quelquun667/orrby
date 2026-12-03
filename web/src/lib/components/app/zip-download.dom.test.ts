import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import SelectionBar from '#lib/components/app/SelectionBar.svelte';
import { Toaster } from '#lib/components/ui/sonner/index.ts';
import { ApiError } from '#lib/api/client.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import * as m from '#lib/paraglide/messages.js';
import { MAX_ZIP_ITEMS } from '#lib/files/actions.ts';
import { fileErrorMessage } from '#lib/files/errors.ts';

/*
 * Download on a selection of several rows (issue #230): the server plans
 * the zip first (POST, the ids in the body), then the browser follows the
 * link of that plan's token; a refusal is said in a toast and no link is
 * followed. Over 1,000 items nothing is asked.
 */

function entry(id: string): FileEntry {
	return {
		id,
		spaceId: 1,
		parentId: null,
		mime: 'text/plain',
		thumbnail: 'none',
		kind: 'doc',
		name: `${id}.txt`,
		bytes: 1,
		format: 'TXT',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	toast.dismiss();
	files.setEntries([]);
	vi.restoreAllMocks();
});

async function settle() {
	await new Promise((resolve) => setTimeout(resolve, 50));
	flushSync();
}

function pick(ids: string[], all = ['a', 'b', 'c']) {
	files.setEntries(all.map(entry));
	for (const id of ids) files.toggleChecked(id);
	mounted.push(mount(Toaster, { target: document.body }));
	mounted.push(mount(SelectionBar, { target: document.body }));
	flushSync();
	const button = [...document.querySelectorAll('button')].find(
		(b) => b.textContent?.trim() === m.action_download()
	);
	expect(button).toBeDefined();
	return button!;
}

describe('downloading a selection as one zip', () => {
	it('asks the server, then follows the zip link of the picked rows', async () => {
		const check = vi.spyOn(explorer.api, 'prepareZip').mockResolvedValue({
			name: 'Orrby-2026-11-20.zip',
			files: 2,
			folders: 0,
			bytes: 2,
			token: 'T0KEN'
		});
		const followed: string[] = [];
		vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
			this: HTMLAnchorElement
		) {
			followed.push(this.href);
		});
		pick(['a', 'c']).click();
		await settle();
		expect(check).toHaveBeenCalledWith(['a', 'c']);
		expect(followed).toHaveLength(1);
		expect(followed[0]).toMatch(/\/zip\/T0KEN$/);
		expect(followed[0]).not.toContain('id=');
	});

	it('says why in a toast when the zip is refused, and follows no link', async () => {
		vi.spyOn(explorer.api, 'prepareZip').mockRejectedValue(
			new ApiError(422, 'zip_too_large', 'too large')
		);
		const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
		pick(['a', 'b']).click();
		await settle();
		expect(click).not.toHaveBeenCalled();
		expect(document.body.textContent).toContain(m.err_zip_too_large());
	});

	it('refuses more than 1,000 items without asking the server', async () => {
		const all = Array.from({ length: MAX_ZIP_ITEMS + 1 }, (_, i) => `n${i}`);
		const ask = vi.spyOn(explorer.api, 'prepareZip');
		const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
		pick(all, all).click();
		await settle();
		expect(ask).not.toHaveBeenCalled();
		expect(click).not.toHaveBeenCalled();
		expect(document.body.textContent).toContain(m.err_zip_too_many());
	});

	it('says the server refused too many items in the same words', () => {
		const error = new ApiError(422, 'validation', 'Choose between 1 and 1000 items.', {
			fields: { ids: 'invalid' }
		});
		expect(fileErrorMessage(error)).toBe(m.err_zip_too_many());
	});
});
