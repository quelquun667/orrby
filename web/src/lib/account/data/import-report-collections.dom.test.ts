import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import ImportReportView from './ImportReportView.svelte';
import { readReport } from './rules.ts';

/*
 * The calendars and lists in the summary of an import (1.9.0): those a replace
 * deleted, and those of the archive that were not imported, with why.
 */
let mounted: ReturnType<typeof mount>[] = [];
afterEach(() => {
	for (const c of mounted) unmount(c);
	mounted = [];
	document.body.innerHTML = '';
});

describe('the calendars and lists of an import summary', () => {
	it('reads removed and failed, and shows them', () => {
		const report = readReport({
			mode: 'replace',
			cancelled: false,
			interrupted: false,
			unknown: false,
			files: { state: 'done', added: 0 },
			addons: [
				{
					id: 'calendar',
					state: 'imported',
					added: 3,
					removed: 2,
					failed: [
						{ name: 'Club', reason: 'calendar_too_many_calendars' },
						{ name: 'Lost', reason: 'not_exported' },
						{ name: 'Odd', reason: 'http_500' },
						{ bogus: true }
					]
				},
				{ id: 'reminders', state: 'imported', added: 1 }
			]
		})!;
		const cal = report.addons[0];
		expect(cal.removed).toBe(2);
		expect(cal.failed).toEqual([
			{ name: 'Club', reason: 'calendar_too_many_calendars' },
			{ name: 'Lost', reason: 'not_exported' },
			{ name: 'Odd', reason: 'http_500' },
			{ name: '', reason: '' }
		]);
		expect(report.addons[1].removed).toBe(0);
		expect(report.addons[1].failed).toEqual([]);

		mounted.push(mount(ImportReportView, { target: document.body, props: { report } }));
		flushSync();
		expect(document.querySelector('[data-removed="calendar"]')?.textContent?.trim()).toBe(
			m.my_data_report_removed({ n: 2 })
		);
		const items = [...document.querySelectorAll('[data-failed="calendar"] li')].map((li) =>
			li.textContent?.trim()
		);
		expect(items.slice(0, 3)).toEqual([
			m.my_data_report_failed({ name: 'Club', why: m.my_data_report_failed_limit() }),
			m.my_data_report_failed({ name: 'Lost', why: m.my_data_report_failed_unread() }),
			m.my_data_report_failed({ name: 'Odd', why: m.my_data_report_failed_other() })
		]);
		expect(document.querySelector('[data-removed="reminders"]')).toBeNull();
		expect(document.querySelector('[data-failed="reminders"]')).toBeNull();
	});
});
