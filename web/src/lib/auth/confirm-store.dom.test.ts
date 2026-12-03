import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { confirmation } from '#lib/auth/confirm.svelte.ts';
import type { UrlParts } from '#lib/auth/confirm.ts';
import * as m from '#lib/paraglide/messages.js';
import ConfirmReturnHost from '#lib/test/ConfirmReturnHost.svelte';

/*
 * The back from the provider (`?confirm=`, read in the app layout) and the
 * focus the confirmation window gives back (#329).
 */

let instance: object | null = null;
afterEach(() => {
	confirmation.settle(false);
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
});

async function later() {
	for (let i = 0; i < 5; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

function url(search: string, pathname = '/account', hash = ''): UrlParts {
	return { pathname, search, hash };
}

/** Mounts the host on an address; `stuck` makes the navigation leave the address as it was. */
async function arrive(search: string, stuck = false) {
	const navigate = vi.fn();
	const show = vi.fn();
	const host = mount(ConfirmReturnHost, {
		target: document.body,
		props: { initial: url(search), stuck, navigate, show }
	});
	instance = host;
	await later();
	return { host, navigate, show };
}

describe('back from the provider', () => {
	it('says it once, takes the parameter off the address with one navigation', async () => {
		const { navigate, show, host } = await arrive('?mock=ready&confirm=ok');
		await vi.waitFor(() => expect(show).toHaveBeenCalled());
		expect(show).toHaveBeenCalledExactlyOnceWith(true, m.confirm_back_ok());
		expect(navigate).toHaveBeenCalledExactlyOnceWith('/account?mock=ready');
		expect(host.address().search).toBe('?mock=ready');
	});

	it('says a failure as a failure, with its own text', async () => {
		const { navigate, show } = await arrive('?confirm=identity');
		await vi.waitFor(() => expect(show).toHaveBeenCalled());
		expect(show).toHaveBeenCalledExactlyOnceWith(false, m.confirm_back_identity());
		expect(navigate).toHaveBeenCalledTimes(1);
	});

	it('reads a value the server does not send as a failure', async () => {
		const { show } = await arrive('?confirm=whatever');
		await vi.waitFor(() => expect(show).toHaveBeenCalled());
		expect(show).toHaveBeenCalledExactlyOnceWith(false, m.confirm_back_failed());
	});

	it('does nothing without the parameter', async () => {
		const { navigate, show } = await arrive('?mock=ready');
		expect(show).not.toHaveBeenCalled();
		expect(navigate).not.toHaveBeenCalled();
	});

	it('does not say it twice when the address does not change after the navigation', async () => {
		const { navigate, show, host } = await arrive('?confirm=ok', true);
		// Something else touches the page state: the address is read again, as page.url is.
		await vi.waitFor(() => expect(show).toHaveBeenCalled());
		host.touch();
		await later();
		expect(navigate).toHaveBeenCalledTimes(1);
		expect(show).toHaveBeenCalledTimes(1);
	});
});

describe('the control the window gives the focus back to', () => {
	function button(): HTMLButtonElement {
		const control = document.createElement('button');
		document.body.append(control);
		return control;
	}

	it('is the focused control when the window opens', () => {
		const control = button();
		control.focus();
		void confirmation.ask({ method: 'password', needsCode: false });
		expect(confirmation.opener).toBe(control);
	});

	it('is the last one that had the focus when the button disabled itself (the active element is body)', () => {
		const control = button();
		control.focus();
		control.disabled = true;
		(document.activeElement as HTMLElement | null)?.blur();
		expect(document.activeElement).toBe(document.body);
		void confirmation.ask({ method: 'password', needsCode: false });
		expect(confirmation.opener).toBe(control);
	});
});
