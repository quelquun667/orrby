import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import type { AdminAddon } from '#lib/api/types.ts';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import AddonCard from './AddonCard.svelte';

/*
 * The idle cost on a card: the memory is stated only when the component
 * declares a measured figure. A component with none says nothing of its
 * memory, never "about 0 B" (found on the LDAP card, 26/11/2026).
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
	instance = mount(AddonCard, {
		target: document.body,
		props: {
			addon,
			status: 'running',
			onadd: () => {},
			onremove: () => {},
			onundo: () => {},
			onerase: () => {}
		}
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

describe('the idle cost of a component card', () => {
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
