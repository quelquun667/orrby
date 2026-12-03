import { describe, expect, it, vi } from 'vitest';
import {
	IMAGE_TEXT_CLASS,
	REMOTE_IMAGE_CLASS,
	markdownHtml,
	renderMarkdown,
	sanitizeHtml,
	type RenderOptions
} from './render.ts';

/** The folder of the Markdown file holds one image, "photo.png". */
function options(): RenderOptions & { resolveImage: ReturnType<typeof vi.fn> } {
	return {
		resolveImage: vi.fn((name: string) =>
			name === 'photo.png' ? '/api/v1/files/n_photo/content' : null
		),
		imageLabel: (alt) => `Image: ${alt}`,
		remoteImageTitle: 'Image from another site, not loaded.'
	};
}

function html(fragment: DocumentFragment): HTMLDivElement {
	const box = document.createElement('div');
	box.append(fragment);
	return box;
}

function render(source: string, opts = options()): HTMLDivElement {
	return html(renderMarkdown(source, opts));
}

const ALLOWED_TAGS = new Set(
	'a blockquote br code del em h1 h2 h3 h4 h5 h6 hr img input li ol p pre span strong table tbody td th thead tr ul'.split(
		' '
	)
);
const ALLOWED_ATTRIBUTES = new Set([
	'href',
	'title',
	'rel',
	'target',
	'class',
	'src',
	'alt',
	'loading',
	'type',
	'checked',
	'disabled',
	'start',
	'align'
]);

/** Fails when anything in `box` could run a script, load a resource or leave the page unasked. */
function expectInert(box: HTMLElement, label: string) {
	for (const element of box.querySelectorAll('*')) {
		expect(ALLOWED_TAGS.has(element.localName), `${label}: <${element.localName}>`).toBe(true);
		expect(element.namespaceURI, label).toBe('http://www.w3.org/1999/xhtml');
		for (const name of element.getAttributeNames()) {
			expect(ALLOWED_ATTRIBUTES.has(name), `${label}: ${name}=`).toBe(true);
		}
	}
	for (const link of box.querySelectorAll('a')) {
		expect(link.getAttribute('href'), label).toMatch(/^(https?:\/\/|mailto:)/);
		expect(link.getAttribute('rel'), label).toBe('noopener noreferrer');
		expect(link.getAttribute('target'), label).toBe('_blank');
	}
	for (const image of box.querySelectorAll('img')) {
		// Only an address handed out by `resolveImage` (same origin, same folder).
		expect(image.getAttribute('src'), label).toBe('/api/v1/files/n_photo/content');
	}
	for (const input of box.querySelectorAll('input')) {
		expect(input.getAttribute('type'), label).toBe('checkbox');
		expect(input.hasAttribute('disabled'), label).toBe(true);
	}
}

/** Markdown and raw HTML that try to run a script, load something or reach a bad address. */
const PAYLOADS = [
	'<script>alert(1)</script>',
	'<SCRIPT SRC=https://evil.example/x.js></SCRIPT>',
	'<img src=x onerror=alert(1)>',
	'<img src="https://evil.example/pixel.png">',
	'<svg onload=alert(1)><script>alert(1)</script></svg>',
	'<svg><a href="javascript:alert(1)"><text>x</text></a></svg>',
	'<math><mi xlink:href="javascript:alert(1)">x</mi></math>',
	'<iframe src="javascript:alert(1)"></iframe>',
	'<object data="https://evil.example/x.swf"></object><embed src="https://evil.example/x">',
	'<div onclick="alert(1)" style="background:url(https://evil.example/x)">x</div>',
	'<style>@import url(https://evil.example/x.css); body{display:none}</style>',
	'<link rel="stylesheet" href="https://evil.example/x.css">',
	'<meta http-equiv="refresh" content="0;url=https://evil.example">',
	'<base href="https://evil.example/">',
	'<form action="https://evil.example"><input type="password" name="p"><button>Go</button></form>',
	'<a href="javascript:alert(1)">x</a>',
	'<details open ontoggle=alert(1)>x</details>',
	'<!-- --><img src=x onerror=alert(1)>',
	'<template><img src=x onerror=alert(1)></template>',
	'<noscript><img src=x onerror=alert(1)></noscript>',
	'[x](javascript:alert(1))',
	'[x](JaVaScRiPt:alert(1))',
	'[x](java&#x09;script:alert(1))',
	'[x](&#106;avascript:alert(1))',
	'[x](data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==)',
	'[x](vbscript:msgbox(1))',
	'[x](file:///etc/passwd)',
	'[x][1]\n\n[1]: javascript:alert(1)',
	'<javascript:alert(1)>',
	'<https://example.com" onmouseover="alert(1)>',
	'[x](https://example.com "t\\" onmouseover=\\"alert(1)")',
	'![x](javascript:alert(1))',
	'![x](data:image/svg+xml;base64,PHN2ZyBvbmxvYWQ9YWxlcnQoMSk+)',
	'![x" onerror="alert(1)](https://evil.example/a.png)',
	'![x](https://evil.example/a.png)',
	'![x](//evil.example/a.png)',
	'![x](../secret.png)',
	'[![badge](https://evil.example/badge.svg)](https://example.com)',
	'- [x] <input type="checkbox" onfocus=alert(1) autofocus>'
];

describe('renderMarkdown', () => {
	it('renders every payload of the corpus inert', () => {
		for (const payload of PAYLOADS) expectInert(render(payload), payload);
	});

	it('shows raw HTML as the text it is', () => {
		const box = render('A <b>bold</b> word and <img src=x onerror=alert(1)>.');
		expect(box.querySelector('b')).toBeNull();
		expect(box.textContent).toBe('A <b>bold</b> word and <img src=x onerror=alert(1)>.');
	});

	it('renders headings, lists, tables, task lists, code and strikethrough', () => {
		const box = render(
			[
				'# Title',
				'## Part',
				'',
				'- one',
				'- two',
				'',
				'3. three',
				'',
				'| Name | Size |',
				'| :--- | ---: |',
				'| a.txt | 2 KB |',
				'',
				'- [x] done',
				'- [ ] to do',
				'',
				'```go',
				'fmt.Println("<hi>")',
				'```',
				'',
				'~~old~~ `x < y` *it* **bold**',
				'',
				'> quoted'
			].join('\n')
		);
		expect(box.querySelector('h1')?.textContent).toBe('Title');
		expect(box.querySelector('h2')?.textContent).toBe('Part');
		expect(
			[...box.querySelectorAll('ul > li')].slice(0, 2).map((li) => li.textContent)
		).toEqual(['one', 'two']);
		expect(box.querySelector('ol')?.getAttribute('start')).toBe('3');
		expect([...box.querySelectorAll('th')].map((th) => th.textContent)).toEqual([
			'Name',
			'Size'
		]);
		expect(box.querySelector('td[align="right"]')?.textContent).toBe('2 KB');
		const boxes = [...box.querySelectorAll('input')];
		expect(boxes.map((input) => input.checked)).toEqual([true, false]);
		expect(boxes.every((input) => input.disabled)).toBe(true);
		expect(box.querySelector('pre code')?.textContent).toBe('fmt.Println("<hi>")\n');
		expect(box.querySelector('del')?.textContent).toBe('old');
		expect(box.querySelector('p code')?.textContent).toBe('x < y');
		expect(box.querySelector('em')?.textContent).toBe('it');
		expect(box.querySelector('strong')?.textContent).toBe('bold');
		expect(box.querySelector('blockquote')?.textContent?.trim()).toBe('quoted');
		expectInert(box, 'features');
	});

	it('opens allowed links in a new tab, without opener or referrer', () => {
		const box = render(
			'[site](https://example.com/a) <mailto:alex@example.com> www.example.org [mail](mailto:sam@example.com)'
		);
		expect([...box.querySelectorAll('a')].map((a) => a.getAttribute('href'))).toEqual([
			'https://example.com/a',
			'mailto:alex@example.com',
			'http://www.example.org/',
			'mailto:sam@example.com'
		]);
		expectInert(box, 'links');
	});

	it('keeps the text of a link it does not follow', () => {
		const box = render('[the **notes**](notes.md) and [run](javascript:alert(1))');
		expect(box.querySelector('a')).toBeNull();
		expect(box.querySelector('strong')?.textContent).toBe('notes');
		expect(box.textContent).toBe('the notes and run');
	});

	it('never loads a remote image: it becomes a link with its alt text', () => {
		const opts = options();
		const box = render('![The team](https://evil.example/team.png "Team")', opts);
		expect(box.querySelector('img')).toBeNull();
		const link = box.querySelector(`a.${REMOTE_IMAGE_CLASS}`);
		expect(link?.getAttribute('href')).toBe('https://evil.example/team.png');
		expect(link?.textContent).toBe('Image: The team');
		expect(link?.getAttribute('title')).toBe('Image from another site, not loaded.');
		expect(opts.resolveImage).not.toHaveBeenCalled();
	});

	it('names a remote image without alt text by its address', () => {
		const box = render('![](https://evil.example/team.png)');
		expect(box.querySelector('a')?.textContent).toBe('Image: https://evil.example/team.png');
	});

	it('shows an image of the same folder, through the address it is given', () => {
		const opts = options();
		const box = render('![A photo](./photo.png)', opts);
		expect(opts.resolveImage).toHaveBeenCalledWith('photo.png');
		const image = box.querySelector('img');
		expect(image?.getAttribute('src')).toBe('/api/v1/files/n_photo/content');
		expect(image?.getAttribute('alt')).toBe('A photo');
	});

	it('shows the alt text of an image it cannot show', () => {
		const opts = options();
		const box = render('![Missing](missing.png) ![Up](../photo.png) ![](gone.png)', opts);
		expect(box.querySelector('img')).toBeNull();
		expect([...box.querySelectorAll(`.${IMAGE_TEXT_CLASS}`)].map((s) => s.textContent)).toEqual(
			['Image: Missing', 'Image: Up']
		);
		expect(opts.resolveImage.mock.calls).toEqual([['missing.png'], ['gone.png']]);
	});
});

describe('markdownHtml (the first lock)', () => {
	it('writes no raw HTML and no dangerous address', () => {
		for (const payload of PAYLOADS) {
			const out = markdownHtml(payload);
			expect(out, payload).not.toMatch(
				/<(script|svg|math|iframe|object|embed|style|link|meta|base|form|div|details|template|noscript|b)\b/i
			);
			expect(out, payload).not.toMatch(/(href|src)="(javascript|data|vbscript|file):/i);
		}
	});
});

describe('sanitizeHtml (the second lock)', () => {
	it('makes raw HTML inert on its own', () => {
		for (const payload of PAYLOADS)
			expectInert(html(sanitizeHtml(payload, options())), payload);
	});

	it('turns elements it does not know into their text', () => {
		const box = html(sanitizeHtml('<p>a <b>b</b> <script>c()</script></p>', options()));
		expect(box.innerHTML).toBe('<p>a b c()</p>');
	});

	it('refuses SVG with the links in it, and the keys of the Object prototype', () => {
		const box = html(
			sanitizeHtml(
				'<svg><a href="https://example.com">x</a></svg><constructor>y</constructor>',
				options()
			)
		);
		expect(box.innerHTML).toBe('xy');
	});
});
