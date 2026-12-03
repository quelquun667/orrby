import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useFrontends, type AddonFrontend } from '#lib/addons/registry.ts';
import { ApiError } from '#lib/api/client.ts';
import type { AddedAddon, NodeLinksResponse } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import * as m from '#lib/paraglide/messages.js';
import DetailsBody from './DetailsBody.svelte';
import FileItem from './FileItem.svelte';
import Viewer from '#lib/components/preview/Viewer.svelte';
import { viewer } from '#lib/preview/viewer.svelte.ts';
import Host from './LinkedItemsHost.test-host.svelte';

/*
 * The "Linked" section of the details panel and the badge on rows and tiles
 * (#124): nothing is asked while no added component links, one group per
 * component, a slow component does not hide the others, and a row the caller
 * linked says so.
 */
let mounted: object[] = [];
let restore: (() => void) | null = null;

const screen = async () => ({ default: (() => {}) as never });

function frontend(id: string, label: string, extra: Partial<AddonFrontend> = {}): AddonFrontend {
	return { id, screen, menuLabels: {}, linkGroupLabel: () => label, ...extra };
}

function added(id: string, state: AddedAddon['state'] = 'added'): AddedAddon {
	return { id, state, menu: [] };
}

function entry(id = 'f1', extra: Partial<FileEntry> = {}): FileEntry {
	return {
		id,
		spaceId: 1,
		parentId: null,
		mime: 'application/pdf',
		thumbnail: 'none',
		kind: 'pdf',
		name: `${id}.pdf`,
		bytes: 10,
		format: 'PDF',
		modifiedAt: new Date(0),
		createdAt: new Date(0),
		...extra
	};
}

function notes(...titles: string[]): NodeLinksResponse['groups'][number] {
	return {
		addon: 'notes',
		items: titles.map((title, i) => ({ id: String(i + 1), title, path: `/a/notes/${i + 1}` }))
	};
}

function answer(response: NodeLinksResponse) {
	return vi.spyOn(explorer.api, 'nodeLinks').mockResolvedValue(response);
}

async function settle(): Promise<void> {
	await vi.waitFor(() => {
		flushSync();
		expect(document.querySelector('[data-testid="linked-loading"]')).toBeNull();
	});
}

function render(file: FileEntry, sheet = false) {
	mounted.push(
		mount(DetailsBody, { target: document.body, props: { entry: file, headingId: 'h', sheet } })
	);
	flushSync();
}

beforeEach(() => {
	restore = useFrontends([frontend('notes', 'Notes'), frontend('events', 'Events')]);
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.addons = [];
	restore?.();
	vi.restoreAllMocks();
});

describe('what the panel asks', () => {
	it('asks nothing and draws nothing when no added component links', () => {
		const spy = answer({ groups: [], unavailable: [] });
		session.addons = [];
		render(entry());
		expect(spy).not.toHaveBeenCalled();
		expect(document.querySelector('section')).toBeNull();
	});

	it('asks nothing for a component that is in error or that has no linking front end', () => {
		restore?.();
		restore = useFrontends([
			frontend('notes', 'Notes'),
			{ id: 'plain', screen, menuLabels: {} } // no linkGroupLabel
		]);
		const spy = answer({ groups: [], unavailable: [] });
		session.addons = [added('notes', 'error'), added('plain')];
		render(entry());
		expect(spy).not.toHaveBeenCalled();
		expect(document.querySelector('section')).toBeNull();
	});

	it('asks once after opening, and shows a skeleton until the answer', async () => {
		let release: (r: NodeLinksResponse) => void = () => {};
		const spy = vi.spyOn(explorer.api, 'nodeLinks').mockReturnValue(
			new Promise((resolve) => {
				release = resolve;
			})
		);
		session.addons = [added('notes')];
		render(entry('f1'));
		expect(spy).toHaveBeenCalledTimes(1);
		expect(spy).toHaveBeenCalledWith('f1');
		const loading = document.querySelector('[data-testid="linked-loading"]');
		expect(loading?.getAttribute('aria-label')).toBe(m.details_linked_loading());
		release({ groups: [notes('Plan')], unavailable: [] });
		await settle();
		expect(document.querySelector('[data-testid="linked-loading"]')).toBeNull();
		expect(spy).toHaveBeenCalledTimes(1);
	});
});

describe('the groups', () => {
	it('shows one group per component with its count, each item linking to its page', async () => {
		answer({
			groups: [notes('Plan', 'Minutes'), { addon: 'events', items: [] }],
			unavailable: []
		});
		session.addons = [added('notes'), added('events')];
		render(entry());
		await settle();
		const groups = [...document.querySelectorAll('[data-testid="linked-group"]')];
		expect(groups).toHaveLength(1);
		expect(groups[0].querySelector('h4')?.textContent?.trim()).toBe('Notes (2)');
		const links = [...groups[0].querySelectorAll('a')];
		expect(links.map((a) => a.textContent?.trim())).toEqual(['Plan', 'Minutes']);
		expect(links.map((a) => a.getAttribute('href'))).toEqual(['/a/notes/1', '/a/notes/2']);
		expect(document.querySelector('[data-testid="linked-empty"]')).toBeNull();
	});

	it('also in the phone sheet', async () => {
		answer({ groups: [notes('Plan')], unavailable: [] });
		session.addons = [added('notes')];
		render(entry(), true);
		await settle();
		expect(document.querySelector('[data-testid="linked-group"] a')?.getAttribute('href')).toBe(
			'/a/notes/1'
		);
	});

	it('keeps an address from the server under the component’s own pages', async () => {
		answer({
			groups: [
				{
					addon: 'notes',
					items: [{ id: '1', title: 'Sneaky', path: '/a/notes/../../admin' }]
				}
			],
			unavailable: []
		});
		session.addons = [added('notes')];
		render(entry());
		await settle();
		expect(document.querySelector('[data-testid="linked-group"] a')?.getAttribute('href')).toBe(
			'/a/notes'
		);
	});

	it('leaves out a group of a component this web app does not know', async () => {
		answer({
			groups: [{ addon: 'ghost', items: [{ id: '1', title: 'Boo', path: '/a/ghost/1' }] }],
			unavailable: ['ghost']
		});
		session.addons = [added('notes'), added('ghost')];
		render(entry());
		await settle();
		expect(document.body.textContent).not.toContain('Boo');
		expect(document.querySelector('[data-testid="linked-unavailable"]')).toBeNull();
		expect(document.querySelector('[data-testid="linked-empty"]')).not.toBeNull();
	});
});

describe('the states', () => {
	it('an unavailable component does not hide the others', async () => {
		answer({ groups: [notes('Plan')], unavailable: ['events'] });
		session.addons = [added('notes'), added('events')];
		render(entry());
		await settle();
		expect(document.querySelectorAll('[data-testid="linked-group"]')).toHaveLength(1);
		const slow = document.querySelector('[data-testid="linked-unavailable"]');
		expect(slow?.textContent?.trim()).toBe(m.details_linked_unavailable({ name: 'Events' }));
		expect(document.querySelector('[data-testid="linked-empty"]')).toBeNull();
	});

	it('only unavailable components: says so, not that nothing is linked', async () => {
		answer({ groups: [], unavailable: ['notes'] });
		session.addons = [added('notes')];
		render(entry());
		await settle();
		expect(document.querySelector('[data-testid="linked-unavailable"]')).not.toBeNull();
		expect(document.querySelector('[data-testid="linked-empty"]')).toBeNull();
	});

	it('says nothing is linked when every group is empty', async () => {
		answer({ groups: [{ addon: 'notes', items: [] }], unavailable: [] });
		session.addons = [added('notes')];
		render(entry());
		await settle();
		const empty = document.querySelector('[data-testid="linked-empty"]');
		expect(empty?.textContent?.trim()).toBe(m.details_linked_empty());
		expect(document.querySelector('[data-testid="linked-group"]')).toBeNull();
	});

	it('a failed request says so and the retry button asks again', async () => {
		const spy = vi
			.spyOn(explorer.api, 'nodeLinks')
			.mockRejectedValueOnce(new ApiError(500, 'internal', 'boom'))
			.mockResolvedValue({ groups: [notes('Plan')], unavailable: [] });
		session.addons = [added('notes')];
		render(entry());
		await settle();
		const failed = document.querySelector('[data-testid="linked-failed"]');
		expect(failed?.textContent).toContain(m.details_linked_failed());
		failed?.querySelector('button')?.click();
		await vi.waitFor(() => {
			flushSync();
			expect(document.querySelector('[data-testid="linked-group"]')).not.toBeNull();
		});
		expect(spy).toHaveBeenCalledTimes(2);
	});

	it('an answer for the file that was left does not show on the next one', async () => {
		const pending: Record<string, (r: NodeLinksResponse) => void> = {};
		vi.spyOn(explorer.api, 'nodeLinks').mockImplementation(
			(id: string) =>
				new Promise((resolve) => {
					pending[id] = resolve;
				})
		);
		session.addons = [added('notes')];
		const host = mount(Host, {
			target: document.body,
			props: { first: entry('a'), second: entry('b') }
		});
		mounted.push(host);
		flushSync();
		host.swap();
		flushSync();
		pending['b']({ groups: [notes('For b')], unavailable: [] });
		await settle();
		pending['a']({ groups: [notes('For a')], unavailable: [] });
		await new Promise((resolve) => setTimeout(resolve, 20));
		flushSync();
		expect(document.body.textContent).toContain('For b');
		expect(document.body.textContent).not.toContain('For a');
	});
});

describe('the "Link" menu', () => {
	it('has no button while no component brings an action', async () => {
		answer({ groups: [], unavailable: [] });
		session.addons = [added('notes')];
		render(entry());
		await settle();
		expect(document.querySelector(`[aria-label="${m.details_linked_add_label()}"]`)).toBeNull();
	});

	it('lists the actions of the added components, and an action gets the file', async () => {
		const run = vi.fn();
		restore?.();
		restore = useFrontends([
			frontend('notes', 'Notes', {
				linkActions: [{ id: 'new', label: () => 'New note', run }]
			})
		]);
		const spy = answer({ groups: [], unavailable: [] });
		session.addons = [added('notes')];
		render(entry('f9'));
		await settle();
		const trigger = document.querySelector<HTMLElement>(
			`[aria-label="${m.details_linked_add_label()}"]`
		)!;
		expect(trigger).not.toBeNull();
		trigger.dispatchEvent(
			new MouseEvent('pointerdown', { bubbles: true, cancelable: true, button: 0 })
		);
		flushSync();
		const item = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((i) =>
			i.textContent?.includes('New note')
		);
		expect(item).toBeDefined();
		item!.click();
		await vi.waitFor(() => expect(run).toHaveBeenCalledWith({ nodeId: 'f9', name: 'f9.pdf' }));
		// The section is refreshed after the action.
		await vi.waitFor(() => expect(spy).toHaveBeenCalledTimes(2));
	});
});

describe('the badge on rows and tiles', () => {
	function row(file: FileEntry, layout: 'rows' | 'tiles') {
		const target = document.createElement('ul');
		document.body.append(target);
		mounted.push(mount(FileItem, { target, props: { entry: file, layout } }));
		flushSync();
	}

	it.each(['rows', 'tiles'] as const)('a linked file shows a named badge (%s)', (layout) => {
		row(entry('a', { linkedByMe: true }), layout);
		const badges = document.querySelectorAll('[data-testid="linked-badge"]');
		expect(badges).toHaveLength(1);
		expect(badges[0].getAttribute('aria-label')).toBe(m.flag_linked());
		expect(badges[0].getAttribute('role')).toBe('img');
	});

	it.each(['rows', 'tiles'] as const)('a file that was not linked shows none (%s)', (layout) => {
		row(entry('b'), layout);
		expect(document.querySelector('[data-testid="linked-badge"]')).toBeNull();
	});
});

describe('the Information panel of the viewer', () => {
	it('has the same "Linked" section and "+ Link" as the explorer', async () => {
		const file = entry('f1');
		files.setEntries([file]);
		const spy = answer({ groups: [notes('Plan')], unavailable: [] });
		session.addons = [added('notes')];
		restore?.();
		restore = useFrontends([
			frontend('notes', 'Notes', {
				linkActions: [{ id: 'link-note', label: () => 'Link a note', run: vi.fn() }]
			})
		]);
		viewer.openId = 'f1';
		viewer.detailsOpen = true;
		mounted.push(mount(Viewer, { target: document.body }));
		flushSync();
		await vi.waitFor(() => {
			flushSync();
			expect(document.body.textContent).toContain('Plan');
		});
		expect(spy).toHaveBeenCalledWith('f1');
		expect(document.body.textContent).toContain(m.details_linked_heading());
		expect(
			document.querySelector(`[aria-label="${m.details_linked_add_label()}"]`)
		).not.toBeNull();
		viewer.openId = null;
		viewer.detailsOpen = false;
	});
});
