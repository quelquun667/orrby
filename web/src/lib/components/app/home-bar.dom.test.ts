import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Space } from '#lib/api/types.ts';
import { pickFilesTo } from '#lib/files/actions-gate.ts';
import { personalRoot, spaces } from '#lib/files/spaces.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { shell } from '#lib/shell/shell.svelte.ts';
import DesktopTopBar from './DesktopTopBar.svelte';
import PhoneTopBar from './PhoneTopBar.svelte';
import TooltipHost from './TooltipHost.test-host.svelte';

/*
 * The home page's top bar: the explorer's bars with the home variant. What it
 * holds (search, theme, Send), what it leaves out (view switch, New), where
 * "Upload" puts the files, and where the search leads.
 */
vi.mock('#lib/files/actions-gate.ts', async (importOriginal) => ({
	...(await importOriginal<typeof import('#lib/files/actions-gate.ts')>()),
	pickFilesTo: vi.fn()
}));

let mounted: object[] = [];
const render = <P extends Record<string, unknown>>(component: Component<P>, props?: P) => {
	const instance = mount(component, { target: document.body, props: props as P });
	mounted.push(instance);
	flushSync();
	return instance;
};

const personal = { id: 7, kind: 'personal', name: 'Alex' } as unknown as Space;
const team = { id: 9, kind: 'shared', name: 'Team' } as unknown as Space;

beforeEach(() => {
	spaces.list = [team, personal];
});

afterEach(() => {
	shell.paletteOpen = false;
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.clearAllMocks();
});

const button = (label: string) =>
	[...document.querySelectorAll('button')].find(
		(b) => b.getAttribute('aria-label') === label || b.textContent?.trim() === label
	);

describe('personalRoot', () => {
	it('is the root of the personal space, even when it is not the first space', () => {
		expect(personalRoot([team, personal])).toEqual({ spaceId: 7, parentId: null });
	});

	it('is null while the spaces are not known', () => {
		expect(personalRoot([])).toBeNull();
		expect(personalRoot([team])).toBeNull();
	});
});

describe('desktop', () => {
	it('holds the search, the theme switch and Send; no view switch, no New, no breadcrumb', () => {
		render(DesktopTopBar, { home: true });
		expect(button(m.search_label())?.textContent).toContain(m.search_placeholder_home());
		expect(button(m.theme_switch_to_dark()) ?? button(m.theme_switch_to_light())).toBeDefined();
		expect(button(m.action_send())).toBeDefined();
		expect(button(m.action_new())).toBeUndefined();
		expect(document.querySelector('[role="group"]')).toBeNull();
		expect(document.querySelector('input')).toBeNull();
		expect(document.querySelector('nav')).toBeNull();
	});

	it('sends to the root of "My files", not to the folder on screen', () => {
		render(DesktopTopBar, { home: true });
		button(m.action_send())!.click();
		expect(pickFilesTo).toHaveBeenCalledWith({ spaceId: 7, parentId: null });
	});

	it('cannot send before the personal space is known', () => {
		spaces.list = [];
		render(DesktopTopBar, { home: true });
		expect((button(m.action_send()) as HTMLButtonElement).disabled).toBe(true);
	});

	it('a click on the search opens the palette', () => {
		render(DesktopTopBar, { home: true });
		button(m.search_label())!.click();
		expect(shell.paletteOpen).toBe(true);
	});

	it('the explorer keeps its own bar: view switch, New and a real search field', () => {
		render(TooltipHost);
		expect(document.querySelector('input[type="search"]')).not.toBeNull();
		expect(document.querySelector('[role="group"]')).not.toBeNull();
		expect(button(m.action_new())).toBeDefined();
	});
});

describe('phone', () => {
	it('holds the name, the theme switch, Upload and the search; no view switch', () => {
		render(PhoneTopBar, { home: true });
		expect(document.body.textContent).toContain('Orrby');
		expect(button(m.theme_switch_to_dark()) ?? button(m.theme_switch_to_light())).toBeDefined();
		expect(button(m.action_send())).toBeDefined();
		expect(button(m.search_label())).toBeDefined();
		expect(button(m.view_grid())).toBeUndefined();
		expect(button(m.view_list())).toBeUndefined();
	});

	it('sends to the root of "My files"', () => {
		render(PhoneTopBar, { home: true });
		button(m.action_send())!.click();
		expect(pickFilesTo).toHaveBeenCalledWith({ spaceId: 7, parentId: null });
	});
});
