import { readFileSync, readdirSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';

/*
 * The Reminders screens are their own chunk, fetched when `/a/reminders` opens:
 * nothing outside this folder may import them statically, or they would
 * join the first screen's JavaScript (see "The JavaScript budget" in
 * CONTRIBUTING.md). The only way in is the `import()` of `frontends.ts`.
 */
const SRC = fileURLToPath(new URL('../../../', import.meta.url));
const REMINDERS = join(SRC, 'lib/addons/reminders');

function sources(dir: string): string[] {
	return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
		const path = join(dir, entry.name);
		if (entry.isDirectory()) return sources(path);
		return /\.(ts|svelte)$/.test(entry.name) ? [path] : [];
	});
}

describe('the Reminders chunk', () => {
	const outside = sources(SRC).filter((file) => !file.startsWith(REMINDERS));

	it('is imported statically by no file outside its folder', () => {
		const offenders = outside.filter((file) => {
			if (/\.test\.ts$/.test(file) || /\.test-host\.svelte$/.test(file)) return false;
			const text = readFileSync(file, 'utf8');
			return /^\s*(import|export)\b[^;]*from\s+['"][^'"]*addons\/reminders\//m.test(text);
		});
		expect(offenders.map((file) => relative(SRC, file))).toEqual([]);
	});

	it('is reached by a dynamic import in the front end list', () => {
		const text = readFileSync(join(SRC, 'lib/addons/frontends.ts'), 'utf8');
		expect(text).toMatch(/import\(\s*['"]\.\/reminders\/RemindersScreen\.svelte['"]\s*\)/);
		expect(text).not.toMatch(/^import .*RemindersScreen/m);
	});
});
