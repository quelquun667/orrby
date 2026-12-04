import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { archiveArch, binarySteps, docUrl, dockerSteps, isRelease, noticeOf } from './updates.ts';
import type { AdminUpdates } from '#lib/api/types.ts';

/*
 * The steps Administration > About gives repeat the documentation word for
 * word: each command line is in docs/upgrade.md or docs/installation.md.
 */
const docs = ['upgrade.md', 'installation.md']
	.map((page) => readFileSync(new URL(`../../../../docs/${page}`, import.meta.url), 'utf8'))
	.join('\n');

describe('the update steps', () => {
	it('repeat the documentation, line by line', () => {
		const steps = [...dockerSteps('1.2.0'), ...binarySteps('1.2.0', 'amd64')];
		const lines = steps
			.flatMap((step) => step.command?.split('\n') ?? [])
			// The values filled in: the doc writes the version and the processor as examples.
			.map((line) =>
				line
					.replace(/^export ORRBY_IMAGE_TAG=1\.2\.0$/, 'export ORRBY_IMAGE_TAG=')
					.replace(/^VERSION=1\.2\.0$/, 'VERSION=')
					.replace(/^ARCH=amd64$/, 'ARCH=amd64')
			);
		for (const line of lines) expect(docs, line).toContain(line);
	});

	it('only take a release number', () => {
		expect(isRelease('1.2.0')).toBe(true);
		for (const bad of ['v1.2.0', 'dev', '1.2', '1.2.0-rc.1', '01.2.0', '1.2.0/../x']) {
			expect(isRelease(bad), bad).toBe(false);
		}
		expect(docUrl('1.2.0', 'upgrade.md', 'upgrade')).toBe(
			'https://github.com/quelquun667/orrby/blob/v1.2.0/docs/upgrade.md#upgrade'
		);
		expect(docUrl('dev', 'upgrade.md')).toBe(
			'https://github.com/quelquun667/orrby/blob/main/docs/upgrade.md'
		);
		expect(archiveArch('arm64')).toBe('arm64');
		expect(archiveArch('amd64')).toBe('amd64');
		expect(archiveArch('riscv64')).toBe('amd64');
	});

	it('tell only when a newer release is out', () => {
		const base = { current: '1.1.0', latest: '1.2.0' } as AdminUpdates;
		expect(noticeOf({ ...base, state: 'available' })).toEqual({
			current: '1.1.0',
			latest: '1.2.0'
		});
		for (const state of ['off', 'pending', 'up_to_date', 'unreleased_build'] as const) {
			expect(noticeOf({ ...base, state })).toBeNull();
		}
		expect(noticeOf(undefined)).toBeNull();
	});
});
