import { describe, expect, it } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import type { UploadSummary } from '#lib/upload/summary.ts';
import type { TaskSummary } from './model.ts';
import { panelSummaryText } from './summary-text.ts';

const idle: UploadSummary = {
	total: 0,
	active: 0,
	paused: 0,
	failed: 0,
	done: 0,
	percent: 100
} as unknown as UploadSummary;
const tasks = (over: Partial<TaskSummary>): TaskSummary => ({
	active: 0,
	failed: 0,
	done: 0,
	percent: 100,
	...over
});

describe('the panel headline', () => {
	it('shows the exact percent of a running task, and announces the quarter', () => {
		const running = tasks({ active: 1, percent: 43 });
		expect(panelSummaryText(idle, 100, running)).toBe(
			m.activity_summary_running({ count: 1, percent: 43 })
		);
		expect(panelSummaryText(idle, 100, running, true)).toBe(
			m.activity_summary_running({ count: 1, percent: 25 })
		);
	});

	it('says the same words for 43, 44 and 45 %, so the live region speaks once', () => {
		const heard = [43, 44, 45].map((percent) =>
			panelSummaryText(idle, 100, tasks({ active: 2, percent }), true)
		);
		expect(new Set(heard).size).toBe(1);
		expect(panelSummaryText(idle, 100, tasks({ active: 2, percent: 50 }), true)).not.toBe(
			heard[0]
		);
	});
});
