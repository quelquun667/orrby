import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { createHttpApi } from '#lib/api/client.ts';
import { createMockApi, MOCK_SETUP_CODE } from '#lib/api/mock.ts';
import { demoContent } from '#lib/api/mock-previews.ts';
import { contentPath } from '#lib/api/types.ts';
import { GRAMMAR_OF, highlightLines } from './highlight.ts';
import {
	PDF_DOCUMENT_OPTIONS,
	PDF_MAX_CANVAS_PIXELS,
	canvasScale,
	pdfDocumentParams
} from './pdf.ts';

describe('SVG as a picture (?as=svg)', () => {
	it('builds the link of the picture, and the plain one without it', () => {
		const api = createHttpApi(async () => new Response('{}'), '/api/v1');
		expect(api.contentUrl('n1', 'svg')).toBe('/api/v1/nodes/n1/content?as=svg');
		expect(api.contentUrl('a b/c', 'svg')).toBe('/api/v1/nodes/a%20b%2Fc/content?as=svg');
		expect(api.contentUrl('n1')).toBe('/api/v1/nodes/n1/content');
		expect(contentPath('n1', 'svg')).toBe('/api/v1/nodes/n1/content?as=svg');
		expect(contentPath('n1')).toBe('/api/v1/nodes/n1/content');
	});

	it('writes the rule of the route in the contract', () => {
		const types = readFileSync(new URL('../api/types.ts', import.meta.url), 'utf8');
		expect(types).toContain('`?as=svg`');
		expect(types).toContain('image/svg+xml');
		expect(types).toContain('422 `validation` (`as`)');
	});

	it('has the mock answer the picture as image/svg+xml', async () => {
		expect(demoContent('logo.svg', 'image/svg+xml', 'svg').type).toBe('image/svg+xml');
		// Without ?as=svg an SVG stays text, as the server serves it.
		expect(demoContent('logo.svg', 'image/svg+xml').type).toBe('text/plain; charset=utf-8');
		const kept = new Map<string, string>();
		const mock = createMockApi({
			storage: {
				getItem: (key) => kept.get(key) ?? null,
				setItem: (key, value) => void kept.set(key, value)
			},
			latencyMs: 0
		});
		await mock.setup(MOCK_SETUP_CODE, {
			admin: { username: 'alex', password: 'correct-horse-9' },
			audience: 'personal',
			storage: { mode: 'managed', backend: 'local', mounts: [] }
		});
		expect(typeof mock.contentUrl('missing', 'svg')).toBe('string');
	});
});

describe('pdf.js', () => {
	it('opens a document with eval and XFA off, written out', () => {
		expect(PDF_DOCUMENT_OPTIONS).toEqual({ isEvalSupported: false, enableXfa: false });
		expect(pdfDocumentParams('/api/v1/nodes/n1/content')).toEqual({
			url: '/api/v1/nodes/n1/content',
			isEvalSupported: false,
			enableXfa: false
		});
	});

	it('keeps a canvas under 2^25 pixels, with its proportions', () => {
		expect(PDF_MAX_CANVAS_PIXELS).toBe(33_554_432);
		expect(canvasScale(1200, 1600)).toBe(1);
		expect(canvasScale(8192, 4096)).toBe(1);
		for (const [w, h] of [
			[200, 200_000],
			[20_000, 20_000],
			[100_000, 500],
			[7000, 7000]
		]) {
			const k = canvasScale(w, h);
			expect(k).toBeLessThan(1);
			expect(Math.floor(w * k) * Math.floor(h * k)).toBeLessThanOrEqual(
				PDF_MAX_CANVAS_PIXELS
			);
		}
		expect(canvasScale(Number.NaN, 10)).toBe(1);
	});
});

describe('code colouring', () => {
	it('colours HTML with the light XML grammar, not the 300 KB HTML one', async () => {
		expect(GRAMMAR_OF.html).toBe('xml');
		const lines = await highlightLines('<p class="a">Hi &amp; bye</p>\n<!-- c -->', 'html');
		expect(lines).toHaveLength(2);
		expect(lines[0].map((token) => token.content).join('')).toBe(
			'<p class="a">Hi &amp; bye</p>'
		);
		expect(lines[0].length).toBeGreaterThan(3);
	});

	it('keeps a tab as a tab', async () => {
		const lines = await highlightLines('\tfmt.Println()', 'go');
		expect(lines[0].map((token) => token.content).join('')).toBe('\tfmt.Println()');
	});
});
