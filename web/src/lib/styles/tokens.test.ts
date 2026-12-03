import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { contrastRatio } from '#lib/theme/contrast.ts';

const css = readFileSync(new URL('./tokens.css', import.meta.url), 'utf8');

function block(selector: string): Record<string, string> {
	const start = css.indexOf(`${selector} {`);
	if (start < 0) throw new Error(`no ${selector} block in tokens.css`);
	const body = css.slice(start, css.indexOf('\n}', start));
	const tokens: Record<string, string> = {};
	for (const [, name, value] of body.matchAll(/--([\w-]+):\s*([^;]+);/g)) {
		tokens[name] = value.trim();
	}
	return tokens;
}

const light = block(':root');
const themes = { light, dark: { ...light, ...block('.dark') } };

// [text or icon, background]
const TEXT_PAIRS: [string, string][] = [
	['foreground', 'background'],
	['foreground', 'card'],
	['foreground', 'accent'],
	['card-foreground', 'card'],
	['popover-foreground', 'popover'],
	['muted-foreground', 'background'],
	['muted-foreground', 'card'],
	['muted-foreground', 'accent'],
	['muted-foreground', 'popover'],
	['primary-foreground', 'primary'],
	['primary-ink', 'card'],
	['primary-ink', 'primary-soft'],
	['secondary-foreground', 'secondary'],
	['accent-foreground', 'accent'],
	['destructive', 'card'],
	['destructive', 'destructive-soft'],
	['destructive-foreground', 'destructive'],
	['success', 'card'],
	['success', 'success-soft'],
	['warning', 'card'],
	['warning', 'warning-soft'],
	['sidebar-foreground', 'sidebar'],
	['sidebar-foreground', 'sidebar-accent'],
	['sidebar-accent-foreground', 'sidebar-accent'],
	['sidebar-primary-foreground', 'sidebar-primary']
];

const FILE_TYPES = ['pdf', 'doc', 'image', 'video', 'code', 'sheet', 'archive'];

// Focus rings, field borders and file icons: 3:1 (WCAG 1.4.11).
const GRAPHIC_PAIRS: [string, string][] = [
	['ring', 'background'],
	['ring', 'card'],
	['input', 'background'],
	['input', 'card'],
	...FILE_TYPES.flatMap((t): [string, string][] => [
		[`file-${t}`, `file-${t}-soft`],
		[`file-${t}`, 'card']
	])
];

for (const [name, tokens] of Object.entries(themes)) {
	describe(`${name} theme contrast`, () => {
		const color = (token: string) => {
			const value = tokens[token];
			if (!value) throw new Error(`missing --${token}`);
			return value;
		};

		it.each(TEXT_PAIRS)('%s on %s is at least 4.5:1', (fg, bg) => {
			expect(contrastRatio(color(fg), color(bg))).toBeGreaterThanOrEqual(4.5);
		});

		it.each(GRAPHIC_PAIRS)('%s on %s is at least 3:1', (fg, bg) => {
			expect(contrastRatio(color(fg), color(bg))).toBeGreaterThanOrEqual(3);
		});
	});
}

describe('tokens.css', () => {
	it('defines in .dark every colour token of :root', () => {
		const dark = block('.dark');
		const colours = Object.entries(light)
			.filter(([, value]) => /^(#|rgb)/.test(value))
			.map(([name]) => name);
		expect(colours.filter((name) => !(name in dark))).toEqual([]);
	});
});
