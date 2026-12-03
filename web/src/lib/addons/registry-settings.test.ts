import { describe, expect, it } from 'vitest';
import { pageFor, settingsFormFor } from './registry.ts';
import { countText } from './text.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * The registry with the real list of front ends: the version history has a
 * settings form and no page, Notes and video previews have no form.
 */
describe('the settings form of an addon', () => {
	it('is there for the version history only', () => {
		expect(settingsFormFor('history')).toBeTypeOf('function');
		expect(settingsFormFor('notes')).toBeUndefined();
		expect(settingsFormFor('videopreviews')).toBeUndefined();
		expect(settingsFormFor('unknown')).toBeUndefined();
	});

	it('gives the history no /a/history page, even when it is added', () => {
		expect(pageFor([{ id: 'history', state: 'added', menu: [] }], 'history')).toBe('missing');
		expect(pageFor([{ id: 'notes', state: 'added', menu: [] }], 'notes')).not.toBe('missing');
	});
});

describe('the counts of the removal dialog', () => {
	it('shows a count in bytes as a size', () => {
		expect(countText('addon_history_impact_bytes', 38 * 1024 * 1024)).toBe(
			m.addon_history_impact_bytes({ size: formatBytes(38 * 1024 * 1024, getLocale()) })
		);
		expect(countText('addon_history_impact_bytes', 2048)).toContain('2');
	});

	it('keeps the plain count for the others', () => {
		expect(countText('addon_history_impact_versions', 3)).toBe(
			m.addon_history_impact_versions({ count: 3 })
		);
	});
});
