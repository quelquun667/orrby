import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { ShareLink } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { sharing } from '#lib/sharing/state.svelte.ts';
import SharedHost from './SharedPage.test-host.svelte';

/*
 * The Shared page and the links whose creator lost the right to share them
 * (#329): the row says that its options no longer change while turning it off
 * stays open, each row has the anchor that Account leads to, and the dialog of
 * a locked link asks this page to turn it off.
 */

const link = (id: number, over: Partial<ShareLink> = {}): ShareLink => ({
	id,
	kind: 'share',
	state: 'active',
	item: {
		id: `n${id}`,
		spaceId: 1,
		parentId: null,
		name: `file-${id}.txt`,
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
	optionsLocked: false,
	...over
});

let mounted: object[] = [];
const scrollIntoView = vi.fn();

beforeEach(() => {
	Element.prototype.scrollIntoView = scrollIntoView;
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	sharing.disableRequest = null;
	sharing.dialog = null;
	location.hash = '';
	scrollIntoView.mockReset();
	vi.restoreAllMocks();
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function show(links: ShareLink[]) {
	vi.spyOn(api, 'listLinks').mockResolvedValue({ links, cursor: null });
	mounted.push(mount(SharedHost, { target: document.body }));
	await settle();
}

const row = (id: number) => document.getElementById(`link-${id}`);
const button = (label: string) =>
	[...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);

describe('a locked link on the Shared page', () => {
	it('says its options no longer change, and keeps Disable usable', async () => {
		await show([link(5, { optionsLocked: true }), link(6)]);
		const locked = row(5)!;
		expect(locked.querySelector('[data-testid="locked-hint"]')?.textContent?.trim()).toBe(
			m.shared_hint_locked()
		);
		const turnOff = locked.querySelector<HTMLButtonElement>(
			`button[aria-label="${m.shared_disable_label({ name: 'file-5.txt' })}"]`
		);
		expect(turnOff?.disabled).toBe(false);
		expect(row(6)!.querySelector('[data-testid="locked-hint"]')).toBeNull();
	});

	it('does not repeat the hint on a link that is already off', async () => {
		await show([link(5, { optionsLocked: true, state: 'disabled' })]);
		expect(row(5)!.querySelector('[data-testid="locked-hint"]')).toBeNull();
	});
});

describe('the anchors Account leads to', () => {
	it('gives each row its #link-<id> and brings the one in the address into view', async () => {
		location.hash = '#link-6';
		await show([link(5), link(6)]);
		expect(row(5)?.getAttribute('data-link-id')).toBe('5');
		expect(row(6)?.getAttribute('data-link-id')).toBe('6');
		expect(scrollIntoView).toHaveBeenCalledTimes(1);
		expect(scrollIntoView.mock.contexts[0]).toBe(row(6));
	});

	it('scrolls nowhere without an address anchor', async () => {
		await show([link(5)]);
		expect(scrollIntoView).not.toHaveBeenCalled();
	});
});

describe('Disable asked by the dialog of a locked link', () => {
	it('asks the same question as the row, then turns the link off', async () => {
		const off = vi.spyOn(api, 'disableLink').mockResolvedValue();
		await show([link(5, { optionsLocked: true })]);
		sharing.disableRequest = link(5, { optionsLocked: true });
		await settle();
		expect(sharing.disableRequest).toBeNull();
		expect(document.body.textContent).toContain(m.shared_disable_title({ name: 'file-5.txt' }));
		expect(off).not.toHaveBeenCalled();
		button(m.shared_disable_confirm())!.click();
		await settle();
		expect(off).toHaveBeenCalledWith(5);
	});
});
