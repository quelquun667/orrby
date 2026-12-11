import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

/*
 * What the style sheets promise about motion, read as text (jsdom plays no
 * animation): a surface that scales or slides has a reduced-motion branch that
 * only fades, and the keyframes stay inside the short durations of the tokens.
 */
const read = (name: string) => readFileSync(new URL(`./${name}`, import.meta.url), 'utf8');
const components = read('components.css');
const shell = read('shell.css');
const theme = read('theme.css');

/** The body of the `@media (prefers-reduced-motion: reduce)` blocks that follow `selector {`. */
function reducedBlocks(css: string, selector: string): string {
	const start = css.indexOf(`${selector} {`);
	expect(start, `${selector} exists`).toBeGreaterThan(-1);
	const rest = css.slice(start);
	const end = rest.search(/\n}\n/);
	const block = rest.slice(0, end);
	const at = block.indexOf('@media (prefers-reduced-motion: reduce)');
	expect(at, `${selector} has a reduced-motion branch`).toBeGreaterThan(-1);
	return block.slice(at);
}

describe('reduced motion in the style sheets', () => {
	it.each([
		[components, '.ui-pop'],
		[shell, '.ui-sheet'],
		[shell, '.ui-enter']
	])('%#: %s only fades', (css, selector) => {
		const reduced = reducedBlocks(css, selector);
		expect(reduced).toContain('ui-fade-');
		expect(reduced).not.toMatch(/ui-(pop|sheet|enter)/);
	});

	it('scales a surface only a little, from 0.96', () => {
		expect(components).toMatch(/@keyframes ui-pop-in \{[^}]*\{[^}]*scale\(0\.96\)/);
	});

	it('keeps the page change on the short token and the menu where it is', () => {
		expect(theme).toMatch(/html\[data-vt='page'\]::view-transition-old\(\*\)/);
		expect(theme).toContain('animation-duration: var(--duration-fast)');
		expect(theme).toContain('view-transition-name: sidebar');
	});
});
