import { readdirSync, readFileSync, statSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';

/*
 * The Save bar guard (#298). A component that calls `pending.register`
 * hands its changes to the Save bar, and the bar only shows if the page
 * renders `<SaveBar />`. Administration > Security registered the password
 * rules and did not render the bar: a typed length never saved. This reads
 * the sources: for each page under src/routes, follow its imports, and if
 * anything in there registers pending changes then something in there must
 * render the bar.
 */
const SRC = resolve(dirname(fileURLToPath(import.meta.url)), '../..');

function sources(dir: string, out: string[] = []): string[] {
	for (const name of readdirSync(dir)) {
		const path = join(dir, name);
		if (statSync(path).isDirectory()) sources(path, out);
		else if (name.endsWith('.svelte')) out.push(path);
	}
	return out;
}

const text = new Map<string, string>();
const read = (path: string) => {
	let content = text.get(path);
	if (content === undefined) {
		content = readFileSync(path, 'utf8');
		text.set(path, content);
	}
	return content;
};

/** The .svelte files a file imports, statically or with `import()`. */
function imported(path: string): string[] {
	const found: string[] = [];
	const pattern = /(?:from|import\()\s*['"]([^'"]+\.svelte)['"]/g;
	for (const match of read(path).matchAll(pattern)) {
		const target = match[1];
		if (target.startsWith('#lib/')) found.push(join(SRC, 'lib', target.slice(5)));
		else if (target.startsWith('.')) found.push(resolve(dirname(path), target));
	}
	return found;
}

function closure(page: string): string[] {
	const seen = new Set<string>();
	const todo = [page];
	while (todo.length > 0) {
		const path = todo.pop()!;
		if (seen.has(path)) continue;
		seen.add(path);
		todo.push(...imported(path));
	}
	return [...seen];
}

/** A mention in a comment (`<!-- <SaveBar /> -->`, `// pending.register(`) is not a use. */
const code = (source: string) =>
	source
		.replace(/<!--[\s\S]*?-->/g, '')
		.replace(/\/\*[\s\S]*?\*\//g, '')
		.replace(/^\s*\/\/.*$/gm, '');
const registers = (path: string) => /\bpending\.register\(/.test(code(read(path)));
const rendersBar = (path: string) => /<SaveBar\b/.test(code(read(path)));

/** Pages (and layouts) under src/routes that end up registering pending changes. */
function registeringPages(): string[] {
	const routes = sources(join(SRC, 'routes')).filter((p) => /\/\+(page|layout)\.svelte$/.test(p));
	return routes.filter((page) => closure(page).some(registers));
}

describe('the Save bar guard', () => {
	it('does not take a comment for a use', () => {
		expect(code('<!-- <SaveBar /> -->\n<p></p>')).not.toMatch(/<SaveBar/);
		expect(code('// pending.register(x)\n/* pending.register(y) */')).not.toMatch(/register/);
		expect(code('<SaveBar />')).toMatch(/<SaveBar/);
	});

	it('finds the pages that register changes (the guard looks at something)', () => {
		const names = registeringPages().map((p) => p.slice(SRC.length + 1));
		expect(names).toContain('routes/(app)/admin/security/+page.svelte');
		expect(names).toContain('routes/(app)/admin/quotas/+page.svelte');
		expect(names.length).toBeGreaterThanOrEqual(8);
	});

	it('renders the Save bar in every page that registers pending changes', () => {
		const without = registeringPages()
			.filter((page) => !closure(page).some(rendersBar))
			.map((p) => p.slice(SRC.length + 1));
		expect(without).toEqual([]);
	});
});
