import { describe, expect, it } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import { taskErrorText } from '#lib/tasks/error-text.ts';
import { ConvertError } from './client.ts';
import { refusalText } from './errors.ts';

/** Every code of the Convert routes and tasks (PR #238). */
const TASK_CODES = [
	'tools_missing',
	'forbidden',
	'not_found',
	'unsupported',
	'too_large',
	'too_long',
	'quota',
	'disk_full',
	'bad_option',
	'unreadable',
	'timeout',
	'internal',
	'cleanup',
	'unavailable'
];

describe('why a task failed', () => {
	it('says something specific for each code, never the generic failure', () => {
		const seen = new Set<string>();
		for (const code of TASK_CODES) {
			const text = taskErrorText(code);
			expect(text, code).not.toBe('');
			expect(text, code).not.toBe(m.activity_error_failed());
			seen.add(text);
		}
		expect(seen.size).toBe(TASK_CODES.length);
	});

	it('falls back to the generic failure for a word it does not know, or none', () => {
		expect(taskErrorText('failed')).toBe(m.activity_error_failed());
		expect(taskErrorText('brand_new')).toBe(m.activity_error_failed());
		expect(taskErrorText(null)).toBe(m.activity_error_failed());
		// A word of Object.prototype is not a code.
		expect(taskErrorText('constructor')).toBe(m.activity_error_failed());
	});
});

describe('why a request was refused', () => {
	const names = new Map([
		['a', 'photo.jpg'],
		['b', 'clip.mp4']
	]);

	it('uses the words of the task codes', () => {
		const error = new ConvertError(413, 'quota', 'x');
		expect(refusalText(error, names)).toBe(m.activity_error_quota());
	});

	it('says the codes only a route answers', () => {
		expect(refusalText(new ConvertError(422, 'mixed', 'x'), names)).toBe(
			m.activity_error_mixed()
		);
		expect(refusalText(new ConvertError(400, 'bad_request', 'x'), names)).toBe(
			m.activity_error_bad_request()
		);
		expect(refusalText(new ConvertError(429, 'too_many_tasks', 'x'), names)).toBe(
			m.activity_too_many()
		);
		expect(refusalText(new ConvertError(0, 'network', 'x'), names)).toBe(m.err_network());
	});

	it('names the file of a selection, but not when there is only one', () => {
		const error = new ConvertError(413, 'too_large', 'x', 'b');
		expect(refusalText(error, names)).toBe(
			m.convert_failed_for({ name: 'clip.mp4', reason: m.activity_error_too_large() })
		);
		expect(refusalText(error, new Map([['b', 'clip.mp4']]))).toBe(m.activity_error_too_large());
	});

	it('does not let an unknown failure out in English', () => {
		expect(refusalText(new Error('boom'), names)).toBe(m.activity_error_internal());
		expect(refusalText(new ConvertError(500, 'unknown', 'x'), names)).toBe(
			m.activity_error_internal()
		);
	});
});
