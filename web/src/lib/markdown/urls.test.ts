import { describe, expect, it } from 'vitest';
import { imageSource, linkHref } from './urls.ts';

describe('linkHref', () => {
	it('keeps http, https and mailto, normalised', () => {
		expect(linkHref('https://example.com/a b')).toBe('https://example.com/a%20b');
		expect(linkHref('http://example.com')).toBe('http://example.com/');
		expect(linkHref('  HTTPS://Example.com/x  ')).toBe('https://example.com/x');
		expect(linkHref('mailto:alex@example.com')).toBe('mailto:alex@example.com');
	});

	it('refuses every other protocol', () => {
		for (const href of [
			'javascript:alert(1)',
			'JaVaScRiPt:alert(1)',
			'java\tscript:alert(1)',
			'\u0001javascript:alert(1)',
			'data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==',
			'vbscript:msgbox(1)',
			'file:///etc/passwd',
			'blob:https://example.com/1',
			'ftp://example.com',
			'tel:+33100000000'
		]) {
			expect(linkHref(href), href).toBeNull();
		}
	});

	it('refuses addresses relative to the app, and ones that do not parse', () => {
		for (const href of ['', '#top', 'notes.md', '../secret', '/api/v1/me', '//evil.example/']) {
			expect(linkHref(href), href).toBeNull();
		}
		expect(linkHref('https://')).toBeNull();
	});
});

describe('imageSource', () => {
	it('sends an image of another server to a link', () => {
		expect(imageSource('https://evil.example/a.png')).toEqual({
			kind: 'remote',
			href: 'https://evil.example/a.png'
		});
		expect(imageSource('http://evil.example/a.png?x=1')).toEqual({
			kind: 'remote',
			href: 'http://evil.example/a.png?x=1'
		});
		expect(imageSource('//evil.example/a.png')).toEqual({
			kind: 'remote',
			href: 'https://evil.example/a.png'
		});
		expect(imageSource('\\\\evil.example\\a.png')).toEqual({
			kind: 'remote',
			href: 'https://evil.example/a.png'
		});
	});

	it('names a file of the same folder', () => {
		expect(imageSource('photo.png')).toEqual({ kind: 'sibling', name: 'photo.png' });
		expect(imageSource('./photo.png')).toEqual({ kind: 'sibling', name: 'photo.png' });
		expect(imageSource('my%20photo.png')).toEqual({ kind: 'sibling', name: 'my photo.png' });
		expect(imageSource('photo.png?raw=1#x')).toEqual({ kind: 'sibling', name: 'photo.png' });
	});

	it('shows nothing of any other source', () => {
		for (const src of [
			'',
			'data:image/png;base64,iVBORw0KGgo=',
			'data:image/svg+xml,<svg onload=alert(1)>',
			'javascript:alert(1)',
			'blob:https://example.com/1',
			'file:///etc/passwd',
			'ftp://example.com/a.png',
			'../photo.png',
			'pictures/photo.png',
			'/photo.png',
			'/api/v1/me',
			'%2e%2e',
			'a%2Fb.png',
			'a%5Cb.png',
			'%E0%A4%A.png'
		]) {
			expect(imageSource(src), src).toEqual({ kind: 'none' });
		}
	});
});
