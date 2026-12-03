import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

/*
 * What the home page leaves out of the JavaScript of the opening (PLAN 9.2:
 * 200 KiB gzip, measured by `npm run budget`), because the first screen does
 * not need it: Customize and the glide of its blocks (loaded when the person
 * presses "Customize"), and the Favorites block (loaded with its own list).
 * A static import of any of them puts it back before the first screen.
 */
const page = readFileSync(new URL('./HomePage.svelte', import.meta.url), 'utf8');
const script = page.slice(page.indexOf('<script'), page.indexOf('</script>'));
const staticImports = [...script.matchAll(/^\s*import\s[^;]*?from\s+'([^']+)'/gms)].map(
	(found) => found[1]
);

describe('the home page at the opening of the app', () => {
	it('finds the imports it checks', () => {
		expect(staticImports).toContain('./RecentFiles.svelte');
	});

	it('does not import Customize, the Favorites block or Svelte animations', () => {
		for (const source of staticImports) {
			expect(source).not.toMatch(/customize|FavoritesBlock|^svelte\/(animate|transition)$/);
		}
	});

	it('draws no block with an animate: or transition: directive', () => {
		expect(page).not.toMatch(/\s(animate|transition|in|out):[a-zA-Z]/);
	});

	it('fetches the Customize code when idle once drawn, so pressing the button finds it', () => {
		expect(page).toMatch(/whenIdle\([\s\S]*?import\('\.\/customize\/index\.ts'\)/s);
	});

	it('loads Customize and the Favorites block with import()', () => {
		expect(page).toContain("import('./customize/index.ts')");
		expect(page).toContain("import('./FavoritesBlock.svelte')");
	});
});
