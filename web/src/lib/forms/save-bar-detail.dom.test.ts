import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SettingsChange } from '#lib/addons/model.ts';
import EntraForm from '#lib/components/admin/EntraSettingsForm.svelte';
import {
	buttonNamed,
	SAVED,
	settle,
	spyClient,
	type as typeInto
} from '#lib/directory/entra-testkit.ts';
import { barOf, detailOf } from '#lib/forms/changed-fields.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import { pending, type PendingSource } from './pending.svelte.ts';
import SaveBar from './SaveBar.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/*
 * 1.13.0: a page that names its changes ("2 changes: Sync every (minutes),
 * Client secret") gives the bar a `detail`; one that does not is unchanged.
 * The detail is names only: no value of a secret, nothing a field held before.
 */
let bar: object | null = null;
let form: object | null = null;
let release: (() => void) | null = null;

beforeEach(() => overwriteGetLocale(() => 'fr'));
afterEach(() => {
	if (form) void unmount(form);
	if (bar) void unmount(bar);
	form = bar = null;
	release?.();
	release = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

function showBar(source: Partial<PendingSource> & { count: number }) {
	release = pending.register({ save: async () => {}, discard: () => {}, ...source });
	bar = mount(SaveBar, { target: document.body });
	flushSync();
}
const status = () => document.querySelector('[data-slot="save-bar"] [role="status"]')!;

describe('the save bar with a detail', () => {
	it('names the changes after their count', () => {
		showBar({ count: 2, detail: 'Synchroniser toutes les (minutes), Cloud' });
		expect(status().textContent?.trim()).toBe(
			m.addon_form_savebar_detail({
				count: 2,
				detail: 'Synchroniser toutes les (minutes), Cloud'
			})
		);
		expect(status().textContent).toContain('2 modifications non enregistrées');
		expect(status().textContent).toContain('Synchroniser toutes les (minutes), Cloud');
	});

	it('says "1 modification" for one', () => {
		showBar({ count: 1, detail: 'Cloud' });
		expect(status().textContent).toContain('1 modification non enregistrée');
		expect(status().textContent).not.toContain('modifications');
	});

	it('without a detail, the bar is what it was: the title and the count', () => {
		showBar({ count: 3 });
		expect(status().textContent).toContain(m.pending_title());
		expect(status().textContent).toContain(m.pending_count({ count: 3 }));
		expect(document.querySelector('[data-save-bar-detail]')).toBeNull();
	});

	it('an empty detail is no detail', () => {
		showBar({ count: 1, detail: '  ' });
		expect(status().textContent).toContain(m.pending_title());
		expect(document.querySelector('[data-save-bar-detail]')).toBeNull();
	});
});

describe('what the detail holds', () => {
	it('keeps the labels once each, in order, and nothing a field held before', () => {
		const change = (...labels: [string, string | null][]): SettingsChange => ({
			body: {},
			errors: {},
			changed: labels.map(([label, before]) => ({ label, before }))
		});
		expect(
			detailOf([
				change(['Cloud', 'Mondial'], ['Secret client', null]),
				null,
				change(['Cloud', 'Chine'], ['Intervalle', '60']),
				{ body: {}, errors: {} }
			])
		).toBe('Cloud, Secret client, Intervalle');
		expect(detailOf([])).toBe('');
	});

	it('counts the names it shows, and shows none while an add or a removal waits', () => {
		const change: SettingsChange = {
			body: {},
			errors: {},
			changed: [
				{ label: 'Cloud', before: 'Mondial' },
				{ label: 'Intervalle', before: '60' }
			]
		};
		expect(barOf(5, change, { choices: 0, list: null })).toEqual({
			count: 2,
			detail: 'Cloud, Intervalle'
		});
		expect(barOf(5, change, { choices: 0, list: 'Qui peut l’utiliser' })).toEqual({
			count: 3,
			detail: 'Cloud, Intervalle, Qui peut l’utiliser'
		});
		// An add or a removal has no name of its own: the bar falls back to the editor's count.
		expect(barOf(3, change, { choices: 1, list: null })).toEqual({ count: 3, detail: '' });
		expect(barOf(4, null, { choices: 0, list: 'Qui peut l’utiliser' })).toEqual({
			count: 4,
			detail: ''
		});
	});

	it('never carries the value of a secret, nor what a field held, from a real form to the bar', async () => {
		const changes: (SettingsChange | null)[] = [];
		spyClient(SAVED as never, {});
		form = mount(EntraForm, {
			target: document.body,
			props: { addonId: 'entra', onchange: (c: SettingsChange | null) => changes.push(c) }
		});
		await settle();
		buttonNamed(m.addon_directory_secret_replace())!.click();
		flushSync();
		typeInto('entra-secret', 'secret-value-that-must-stay-private');
		typeInto('entra-intervalMinutes', '45');
		const change = changes.at(-1)!;
		const detail = detailOf([change]);
		expect(detail).toBe(`${m.addon_entra_secret_label()}, ${m.addon_entra_interval_label()}`);
		showBar({ count: 2, detail });
		const barText = document.querySelector('[data-slot="save-bar"]')!.textContent!;
		expect(barText).toContain(m.addon_entra_secret_label());
		expect(barText).not.toContain('secret-value-that-must-stay-private');
		expect(barText).not.toContain('60');
		// The secret has no `before`, and its value is nowhere in what the form reports.
		const secret = change.changed!.find((f) => f.label === m.addon_entra_secret_label())!;
		expect(secret.before).toBeNull();
		expect(JSON.stringify(change.changed)).not.toContain('secret-value-that-must-stay-private');
		// What the form shows under the fields does not carry it either.
		expect(document.body.textContent).not.toContain('secret-value-that-must-stay-private');
	});
});
