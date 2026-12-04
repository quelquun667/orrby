import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import ExportButton from './ExportButton.svelte';
import ExportHelp from './ExportHelp.svelte';

/*
 * The "Export" button of Notes, Calendar and Reminders (1.3): a direct link
 * to the component's export route, shown only while the server allows the
 * exports (`session.canExport`), with a short help that points to My account.
 */
let instance: object | null = null;

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	session.canExport = false;
	document.body.innerHTML = '';
});

describe('the Export button', () => {
	it.each(['notes', 'calendar', 'reminders'] as const)(
		'links straight to the %s export when exports are on',
		(addon) => {
			session.canExport = true;
			instance = mount(ExportButton, { target: document.body, props: { addon } });
			flushSync();
			const link = document.querySelector<HTMLAnchorElement>('a[data-export]');
			expect(link?.getAttribute('href')).toBe(`/api/v1/addons/${addon}/export`);
			expect(link?.hasAttribute('download')).toBe(true);
			expect(link?.textContent?.trim()).toBe(m.addon_export_button());
		}
	);

	it('keeps its name for screen readers when it shows only the icon', () => {
		session.canExport = true;
		instance = mount(ExportButton, {
			target: document.body,
			props: { addon: 'notes', iconOnly: true }
		});
		flushSync();
		const link = document.querySelector('a[data-export]');
		expect(link?.getAttribute('aria-label')).toBe(m.addon_export_button());
		expect(link?.textContent?.trim()).toBe('');
	});

	it('is hidden when the exports are off', () => {
		session.canExport = false;
		instance = mount(ExportButton, { target: document.body, props: { addon: 'notes' } });
		flushSync();
		expect(document.querySelector('a')).toBeNull();
		expect(document.querySelector('button')).toBeNull();
	});
});

describe('the Export help', () => {
	it('says the import is in My account and links to it', () => {
		session.canExport = true;
		instance = mount(ExportHelp, { target: document.body, props: { id: 'help' } });
		flushSync();
		const help = document.getElementById('help');
		expect(help?.textContent).toContain(m.addon_export_help_link());
		expect(help?.querySelector('a')?.getAttribute('href')).toMatch(/\/account$/);
	});

	it('is hidden when the exports are off', () => {
		instance = mount(ExportHelp, { target: document.body, props: { id: 'help' } });
		flushSync();
		expect(document.getElementById('help')).toBeNull();
	});
});
