import { describe, expect, it } from 'vitest';
import { viewerReaderFor } from './reader.ts';

describe('viewerReaderFor', () => {
	it('renders a text file written in Markdown, by its extension or its type', () => {
		expect(viewerReaderFor('notes.md', 'text/markdown; charset=utf-8')).toBe('markdown');
		expect(viewerReaderFor('README.md', 'text/plain; charset=utf-8')).toBe('markdown');
		expect(viewerReaderFor('Guide.MARKDOWN', 'application/octet-stream')).toBe('markdown');
		expect(viewerReaderFor('notes.md', '')).toBe('markdown');
		expect(viewerReaderFor('README', 'text/x-markdown')).toBe('markdown');
	});

	it('leaves every other file to readerFor', () => {
		expect(viewerReaderFor('README', 'text/plain')).toBe('text');
		expect(viewerReaderFor('main.go', 'text/x-go')).toBe('text');
		expect(viewerReaderFor('page.html', 'text/html')).toBe('text');
		expect(viewerReaderFor('photo.jpg', 'image/jpeg')).toBe('image');
		expect(viewerReaderFor('a.pdf', 'application/pdf')).toBe('pdf');
	});

	it('does not render a file that is not text because of its name', () => {
		// A ZIP named .md is listed as an archive (#130), never rendered as Markdown.
		expect(viewerReaderFor('archive.md', 'application/zip')).toBe('archive');
		expect(viewerReaderFor('photo.md', 'image/png')).toBe('image');
	});
});
