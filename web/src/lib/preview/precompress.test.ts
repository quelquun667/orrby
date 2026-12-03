import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { randomBytes } from 'node:crypto';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { gunzipSync } from 'node:zlib';
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

describe('web/scripts/precompress.mjs', () => {
	it('writes a gzip copy of the text files that shrink, and of nothing else', () => {
		const dir = mkdtempSync(join(tmpdir(), 'orrby-precompress-'));
		try {
			mkdirSync(join(dir, '_app'));
			const text = 'export const a = 1;\n'.repeat(500);
			writeFileSync(join(dir, '_app', 'app.js'), text);
			writeFileSync(join(dir, '_app', 'app.js.map'), text); // source maps are never sent
			writeFileSync(join(dir, 'font.woff2'), text); // not a text type
			writeFileSync(join(dir, 'random.js'), randomBytes(4096)); // gzip makes it no smaller
			execFileSync(process.execPath, ['scripts/precompress.mjs', dir], { stdio: 'pipe' });
			expect(gunzipSync(readFileSync(join(dir, '_app', 'app.js.gz'))).toString()).toBe(text);
			expect(existsSync(join(dir, '_app', 'app.js.map.gz'))).toBe(false);
			expect(existsSync(join(dir, 'font.woff2.gz'))).toBe(false);
			expect(existsSync(join(dir, 'random.js.gz'))).toBe(false);
		} finally {
			rmSync(dir, { recursive: true, force: true });
		}
	});

	it('with --drop, keeps only the gzip copy, except of HTML pages and files gzip does not shrink', () => {
		const dir = mkdtempSync(join(tmpdir(), 'orrby-precompress-'));
		try {
			const text = 'export const a = 1;\n'.repeat(500);
			const page = '<!doctype html><title>shell</title>'.repeat(200);
			writeFileSync(join(dir, 'app.js'), text);
			writeFileSync(join(dir, '200.html'), page);
			writeFileSync(join(dir, 'random.js'), randomBytes(4096));
			writeFileSync(join(dir, 'app.js.map'), text);
			execFileSync(process.execPath, ['scripts/precompress.mjs', dir, '--drop'], {
				stdio: 'pipe'
			});
			expect(existsSync(join(dir, 'app.js'))).toBe(false);
			expect(gunzipSync(readFileSync(join(dir, 'app.js.gz'))).toString()).toBe(text);
			expect(readFileSync(join(dir, '200.html')).toString()).toBe(page);
			expect(existsSync(join(dir, '200.html.gz'))).toBe(true);
			expect(existsSync(join(dir, 'random.js'))).toBe(true);
			expect(existsSync(join(dir, 'app.js.map'))).toBe(true);
		} finally {
			rmSync(dir, { recursive: true, force: true });
		}
	});
});
