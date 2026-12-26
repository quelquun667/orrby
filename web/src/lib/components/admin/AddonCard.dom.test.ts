import ArrowLeftRightIcon from '@lucide/svelte/icons/arrow-left-right';
import FolderLockIcon from '@lucide/svelte/icons/folder-lock';
import HistoryIcon from '@lucide/svelte/icons/history';
import ListChecksIcon from '@lucide/svelte/icons/list-checks';
import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import type { AdminAddon } from '#lib/api/types.ts';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import { CATEGORY, iconOf, ICONS } from '#lib/addons/catalog.ts';
import AddonCard from './AddonCard.svelte';
import AddonHeader from './AddonHeader.svelte';

/*
 * The idle cost of a component, in the header of its page (1.13.0: it left
 * the compact card): the memory is stated only when the component declares
 * a measured figure. A component with none says nothing of its memory,
 * never "about 0 B" (found on the LDAP card, 26/11/2026).
 */
let instance: object | null = null;

function card(memoryBytes: number, tasks: number): AdminAddon {
	return {
		id: 'ldap',
		nameKey: 'addon_ldap_name',
		descriptionKey: 'addon_ldap_description',
		version: '0.1.0',
		state: 'added',
		lastError: null,
		idleCost: { memoryBytes, tasks },
		needsTools: false,
		addedAt: '2026-11-26T10:00:00Z',
		audience: 'server',
		access: null
	};
}

function costLine(addon: AdminAddon): string {
	instance = mount(AddonHeader, {
		target: document.body,
		props: { addon, status: 'running' }
	});
	flushSync();
	const lines = [...document.querySelectorAll('p')].map((p) =>
		p.textContent!.replace(/\s+/g, ' ')
	);
	return lines.find((t) => /Au repos|When idle/.test(t)) ?? '';
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	overwriteGetLocale(() => 'en');
});

describe('the idle cost in the header of a component page', () => {
	it('states the measured memory', () => {
		overwriteGetLocale(() => 'fr');
		const line = costLine(card(3 * 1024 * 1024, 1));
		expect(line).toContain('environ 3');
		expect(line).toContain('de mémoire');
	});

	it('says nothing of the memory when none is measured, never "0 B"', () => {
		overwriteGetLocale(() => 'fr');
		const line = costLine(card(0, 1));
		expect(line).not.toContain('mémoire');
		expect(line).not.toMatch(/\b0 o\b/);
		expect(line).toContain('Au repos');
		expect(line.toLowerCase()).toContain('tâche');
	});

	it('does the same in English', () => {
		const line = costLine(card(0, 0));
		expect(line).not.toContain('memory');
		expect(line).toContain('When idle: no background task');
	});
});

describe('the icon of a component: one table, read by the card and by the header', () => {
	const sample = (id: string): AdminAddon => ({ ...card(0, 0), id, nameKey: `addon_${id}_name` });
	const drawing = (root: Element | null): string => root?.querySelector('svg')?.innerHTML ?? '';

	it('has an icon for every component of the catalogue', () => {
		expect(Object.keys(ICONS).sort()).toEqual(Object.keys(CATEGORY).sort());
		expect(iconOf('nothing-like-it')).not.toBe(ICONS.notes);
	});

	it.each(Object.keys(CATEGORY))('%s: the card and the header draw the same icon', (id) => {
		const addon = sample(id);
		const row = mount(AddonCard, {
			target: document.body,
			props: { addon, status: 'running', onadd: () => {}, onundo: () => {} }
		});
		flushSync();
		const onCard = drawing(document.querySelector(`[data-addon="${id}"] span[aria-hidden]`));
		void unmount(row);
		document.body.innerHTML = '';
		instance = mount(AddonHeader, {
			target: document.body,
			props: { addon, status: 'running' }
		});
		flushSync();
		const onHeader = drawing(document.querySelector('[data-addon-header] span[aria-hidden]'));
		expect(onCard).not.toBe('');
		expect(onCard).toBe(onHeader);
	});

	it('takes the mockup icons for the four that the card and the header disagreed on', () => {
		// Reminders: list-checks; History: the clock with an arrow; Windows rights: folder with a lock; Convert: two arrows.
		expect(ICONS.reminders).toBe(ListChecksIcon);
		expect(ICONS.history).toBe(HistoryIcon);
		expect(ICONS.ntfsimport).toBe(FolderLockIcon);
		expect(ICONS.convert).toBe(ArrowLeftRightIcon);
	});
});

describe('the title of a component page, focused on arrival (like the other pages)', () => {
	it('can take the focus without showing a frame: tabindex -1 and no outline', () => {
		overwriteGetLocale(() => 'fr');
		instance = mount(AddonHeader, {
			target: document.body,
			props: { addon: card(0, 0), status: 'running' }
		});
		flushSync();
		const title = document.getElementById('addon-page-title')!;
		expect(title.tagName).toBe('H2');
		expect(title.getAttribute('tabindex')).toBe('-1');
		expect(title.className).toContain('outline-none');
	});
});
