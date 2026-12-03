import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

/*
 * The palette's code is fetched when the browser is idle after the first
 * render (never in the JavaScript of the opening: it stays an import()).
 */
const host = readFileSync(new URL('./PaletteHost.svelte', import.meta.url), 'utf8');
const script = host.slice(host.indexOf('<script'), host.indexOf('</script>'));

describe('PaletteHost', () => {
	it('keeps the palette out of the static imports', () => {
		expect(script).not.toMatch(/^\s*import\s[^;]*from\s+'\.\/CommandPalette\.svelte'/m);
	});

	it('fetches the palette when idle, and again, with a report, when opened', () => {
		expect(script).toMatch(/whenIdle\([\s\S]*?import\('\.\/CommandPalette\.svelte'\)/s);
		expect(script).toMatch(/shell\.paletteOpen[\s\S]*import\('\.\/CommandPalette\.svelte'\)/);
	});
});
