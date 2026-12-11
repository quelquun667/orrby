import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import {
	archiveArch,
	binarySteps,
	docUrl,
	dockerSteps,
	isRelease,
	noticeOf,
	shownCommand,
	textParts,
	withoutSudo
} from './updates.ts';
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

	it('cut a text around the technical names', () => {
		expect(textParts('Dans docker-compose.yml, latest par défaut')).toEqual([
			{ text: 'Dans ', code: false },
			{ text: 'docker-compose.yml', code: true },
			{ text: ', ', code: false },
			{ text: 'latest', code: true },
			{ text: ' par défaut', code: false }
		]);
		expect(textParts('database ready')).toEqual([{ text: 'database ready', code: true }]);
		expect(textParts('Nothing to cut')).toEqual([{ text: 'Nothing to cut', code: false }]);
	});

	it('say, in both languages, that the version step is only for who pinned one', () => {
		const read = (lang: string) =>
			JSON.parse(
				readFileSync(new URL(`../../../messages/${lang}.json`, import.meta.url), 'utf8')
			);
		const fr = read('fr').updates_step_tag as string;
		const en = read('en').updates_step_tag as string;
		for (const text of [fr, en]) {
			for (const name of ['ORRBY_IMAGE_TAG', '.env', 'docker-compose.yml', 'latest']) {
				expect(text, name).toContain(name);
				expect(
					textParts(text).some((part) => part.code && part.text === name),
					name
				).toBe(true);
			}
		}
		expect(fr).toContain('Si vous avez fixé une version avec ORRBY_IMAGE_TAG');
		expect(fr).toContain('sinon, passez à l’étape suivante');
		expect(en).toContain('otherwise, go on to the next step');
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

describe('the commands without sudo', () => {
	it('take sudo from the start of a line and after |, &&, || and ;', () => {
		expect(withoutSudo('sudo systemctl stop orrby')).toBe('systemctl stop orrby');
		expect(withoutSudo('echo a | sudo tee /x')).toBe('echo a | tee /x');
		expect(withoutSudo('cd /x && sudo make install')).toBe('cd /x && make install');
		expect(withoutSudo('a || sudo b; sudo c')).toBe('a || b; c');
		expect(withoutSudo('a\n\tsudo b\nsudo c')).toBe('a\n\tb\nc');
	});

	it('leave the other words alone', () => {
		for (const text of [
			'pseudo -x',
			'echo sudo',
			'sudoedit /etc/x',
			'docker compose pull',
			'journalctl -u orrby'
		]) {
			expect(withoutSudo(text), text).toBe(text);
		}
	});

	it('change none of the update steps when sudo is shown, and only sudo when it is not', () => {
		const steps = [...dockerSteps('1.2.0'), ...binarySteps('1.2.0', 'amd64')];
		for (const step of steps) {
			if (!step.command) continue;
			expect(shownCommand(step.command, true)).toBe(step.command);
			const plain = shownCommand(step.command, false);
			expect(plain).not.toContain('sudo');
			expect(plain).toBe(step.command.replaceAll('sudo ', ''));
		}
		expect(binarySteps('1.2.0', 'amd64').some((s) => s.command?.includes('sudo '))).toBe(true);
		const install = binarySteps('1.2.0', 'amd64')[2].command!;
		expect(shownCommand(install, false)).toBe(install.replaceAll('sudo ', ''));
	});
});
