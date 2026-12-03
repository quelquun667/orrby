import { describe, expect, it } from 'vitest';
import type { CheckFinding } from '#lib/api/types.ts';
import { createBlock, type CheckupState } from './block.ts';

const ok: CheckFinding = { id: 's3.reach', status: 'ok' };
const state = (
	status: CheckupState['status'],
	findings: CheckFinding[],
	key = 'k'
): CheckupState => ({ status, findings, key });

describe('createBlock', () => {
	it('never blocks a local storage, whatever the checkup finds', () => {
		const bad: CheckFinding = { id: 'disk.free', status: 'problem', reason: 'very_low' };
		expect(createBlock(false, state('ready', [bad]), 'k')).toBe('none');
		expect(createBlock(false, state('idle', []), 'k')).toBe('none');
	});

	it('blocks while the S3 checkup has not arrived, or is about another choice', () => {
		expect(createBlock(true, state('idle', []), 'k')).toBe('checking');
		expect(createBlock(true, state('loading', []), 'k')).toBe('checking');
		expect(createBlock(true, state('ready', [ok], 'old'), 'k')).toBe('checking');
	});

	it('blocks when the checkup could not be made', () => {
		expect(createBlock(true, state('error', []), 'k')).toBe('unverified');
	});

	it('blocks on a problem on any s3 line', () => {
		for (const id of ['s3.reach', 's3.credentials', 's3.bucket', 's3.keys'] as const) {
			const problem: CheckFinding = { id, status: 'problem', reason: 'other' };
			expect(createBlock(true, state('ready', [ok, problem]), 'k'), id).toBe('s3');
		}
	});

	it('lets the other problems and the S3 warnings through', () => {
		const findings: CheckFinding[] = [
			ok,
			{ id: 's3.clock', status: 'warning', reason: 'skewed' },
			{ id: 'disk.free', status: 'problem', reason: 'very_low' },
			{ id: 'data.writable', status: 'problem', reason: 'not_writable' },
			{ id: 'https.certificate', status: 'unchecked', reason: 'no_base_url' }
		];
		expect(createBlock(true, state('ready', findings), 'k')).toBe('none');
	});
});
