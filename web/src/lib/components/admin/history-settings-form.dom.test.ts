import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { SettingsChange } from '#lib/addons/model.ts';
import type { AddonSettingsResponse } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import Form from './HistorySettingsForm.svelte';

/*
 * The settings form of the version history, mounted for real over a spy on
 * the read: what it loads, what it tells the page (`onchange`: the whole
 * body to send, or the fields not valid), what the page tells it back (a
 * refusal under the field it names), and its focus list. It has no button
 * and sends nothing: the page's "Save" does (page tests: components-settings).
 */
let instance: object | null = null;

const response = (settings: Record<string, unknown>): AddonSettingsResponse => ({
	id: 'history',
	settings
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

const changes: (SettingsChange | null)[] = [];
const last = () => changes[changes.length - 1];

async function open(stored: Record<string, unknown> = {}, extra: Record<string, unknown> = {}) {
	changes.length = 0;
	const load = vi.spyOn(api, 'addonSettings').mockResolvedValue(response(stored));
	instance = mount(Form, {
		target: document.body,
		props: {
			addonId: 'history',
			onchange: (c: SettingsChange | null) => changes.push(c),
			...extra
		}
	});
	await settle();
	return load;
}

const retention = () => document.querySelector<HTMLInputElement>('#history-retention')!;
const cap = () => document.querySelector<HTMLInputElement>('#history-cap');
const defaultSwitch = () => document.querySelector<HTMLElement>('[data-slot="switch"]')!;

function typeInto(input: HTMLInputElement, value: string) {
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the settings form of the version history', () => {
	it('loads the stored settings, the defaults while never set, and reports no change', async () => {
		const load = await open();
		expect(load).toHaveBeenCalledWith('history');
		expect(retention().value).toBe('30');
		expect(cap()).toBeNull();
		expect(defaultSwitch().getAttribute('aria-checked')).toBe('true');
		expect(changes.every((c) => c === null)).toBe(true);
	});

	it('has no Save button of its own: the page saves', async () => {
		await open();
		const labels = [...document.querySelectorAll('button')].map((b) => b.textContent?.trim());
		expect(labels).not.toContain(m.action_save());
		// Pressing Enter in a field sends nothing and leaves the page where it is.
		const save = vi.spyOn(api, 'saveAddonSettings');
		typeInto(retention(), '45');
		retention().form!.requestSubmit?.();
		await settle();
		expect(save).not.toHaveBeenCalled();
	});

	it('has the focus list: the duration, the switch, then the cap when it shows', async () => {
		await open();
		const focusable = () =>
			[
				...document.querySelectorAll<HTMLElement>(
					'[data-settings="history"] input, [data-settings="history"] button'
				)
			].map((e) => e.getAttribute('aria-labelledby') ?? e.id);
		expect(focusable()).toEqual(['history-retention', 'history-cap-default']);
		defaultSwitch().click();
		await settle();
		expect(focusable()).toEqual(['history-retention', 'history-cap-default', 'history-cap']);
	});

	it('shows a stored cap in GB', async () => {
		await open({ retentionDays: 7, unquotedMaxBytes: 50_000_000_000 });
		expect(retention().value).toBe('7');
		expect(cap()!.value).toBe('50');
		expect(defaultSwitch().getAttribute('aria-checked')).toBe('false');
	});

	it('offers a retry when the settings cannot be loaded', async () => {
		const load = vi
			.spyOn(api, 'addonSettings')
			.mockRejectedValue(new ApiError(500, 'unknown', 'x'));
		instance = mount(Form, { target: document.body, props: { addonId: 'history' } });
		await settle();
		expect(document.body.textContent).toContain(m.addon_history_settings_load_error());
		load.mockResolvedValue(response({}));
		[...document.querySelectorAll('button')]
			.find((b) => b.textContent?.trim() === m.action_retry())!
			.click();
		await settle();
		expect(retention().value).toBe('30');
	});

	it('reports the whole object to send, the cap in bytes', async () => {
		await open();
		typeInto(retention(), '90');
		expect(last()).toEqual({
			body: { retentionDays: 90, unquotedMaxBytes: null },
			errors: {},
			changed: [{ label: m.addon_history_settings_retention_label(), before: '30' }]
		});
		defaultSwitch().click();
		await settle();
		typeInto(cap()!, '120');
		expect(last()).toEqual({
			body: { retentionDays: 90, unquotedMaxBytes: 120_000_000_000 },
			errors: {},
			changed: [
				{ label: m.addon_history_settings_retention_label(), before: '30' },
				{
					label: m.addon_history_settings_cap_title(),
					before: m.addon_history_settings_cap_default()
				}
			]
		});
	});

	it('reports a null cap for the default, and no change once the draft is back to what is stored', async () => {
		await open({ retentionDays: 30, unquotedMaxBytes: 5_000_000_000 });
		defaultSwitch().click();
		await settle();
		expect(last()).toEqual({
			body: { retentionDays: 30, unquotedMaxBytes: null },
			errors: {},
			changed: [{ label: m.addon_history_settings_cap_title(), before: '5' }]
		});
		defaultSwitch().click();
		await settle();
		typeInto(cap()!, '5');
		expect(last()).toBeNull();
	});

	it('reports a draft that is not valid with its fields, and no body', async () => {
		await open();
		typeInto(retention(), '0');
		expect(last()).toEqual({
			body: null,
			errors: { retentionDays: 'addon_history_settings_retention_range' },
			changed: [{ label: m.addon_history_settings_retention_label(), before: '30' }]
		});
		// Nothing is shown before the page asks for it (its Save); typing keeps it quiet.
		expect(document.body.textContent).not.toContain(m.addon_history_settings_retention_range());
	});

	it('shows the refusal the page hands it under the field, and clears it when the field is typed', async () => {
		await open(
			{},
			{
				refusal: {
					fields: { retentionDays: 'addon_history_settings_retention_range' },
					note: 'Not saved.'
				}
			}
		);
		const error = document.querySelector('#history-retention-error');
		expect(error?.textContent).toContain(m.addon_history_settings_retention_range());
		expect(retention().getAttribute('aria-invalid')).toBe('true');
		expect(document.body.textContent).toContain('Not saved.');
		typeInto(retention(), '10');
		expect(document.body.textContent).not.toContain(m.addon_history_settings_retention_range());
		expect(document.body.textContent).not.toContain('Not saved.');
	});

	it('cannot be edited while the page saves', async () => {
		await open({}, { disabled: true });
		expect(retention().matches(':disabled')).toBe(true);
		expect(defaultSwitch().matches(':disabled')).toBe(true);
	});
});
