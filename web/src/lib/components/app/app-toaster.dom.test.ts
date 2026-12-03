import { flushSync, mount, unmount } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, describe, expect, it } from 'vitest';
import AppToaster from './AppToaster.svelte';

/*
 * The toast stack is loaded after the first paint (Deferred, see
 * app-toaster-opening.test.ts): a toast raised before it is mounted waits in
 * svelte-sonner's store and shows when it arrives.
 */
let mounted: object | undefined;

afterEach(() => {
	if (mounted) void unmount(mounted);
	mounted = undefined;
	toast.dismiss();
});

describe('the toast stack loaded after the first paint', () => {
	it('shows a toast raised before it was mounted', async () => {
		toast.error('The upload failed');
		mounted = mount(AppToaster, { target: document.body });
		for (let i = 0; i < 6; i++) {
			await Promise.resolve();
			flushSync();
			await new Promise((resolve) => setTimeout(resolve, 10));
		}
		expect(document.body.textContent).toContain('The upload failed');
	});
});
