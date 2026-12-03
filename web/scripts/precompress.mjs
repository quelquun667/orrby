// Writes a gzip copy (name.gz) next to each text file of the build, which
// the Go server sends to browsers that accept gzip (internal/api/frontend.go):
// the binary embeds both, and nothing is compressed per request. Source maps
// are left out (never sent to users), and so is a file gzip does not make at
// least a tenth smaller.
//
// With --drop, the original is removed once its gzip copy is written, so the
// binary embeds each file once (the Docker image has a size cap): the server
// decompresses on the fly for the rare browser without gzip. HTML pages keep
// their original: the server reads the app shell at start (for the hash of
// its inline script) and the Makefile watches web/build/200.html.
//
// Run by `npm run build`, after `vite build`:
//   node scripts/precompress.mjs build --drop
import { readdir, readFile, rm, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { gzipSync, constants } from 'node:zlib';

const compressible = /\.(?:js|mjs|css|html|svg|json|webmanifest)$/;

async function* files(dir) {
	for (const e of await readdir(dir, { withFileTypes: true })) {
		const p = join(dir, e.name);
		if (e.isDirectory()) yield* files(p);
		else if (compressible.test(e.name)) yield p;
	}
}

const args = process.argv.slice(2);
const drop = args.includes('--drop');
const root = args.find((a) => !a.startsWith('--')) ?? 'build';
let before = 0;
let after = 0;
for await (const p of files(root)) {
	const raw = await readFile(p);
	const gz = gzipSync(raw, { level: constants.Z_BEST_COMPRESSION });
	if (gz.length > raw.length * 0.9) continue;
	await writeFile(p + '.gz', gz);
	if (drop && !p.endsWith('.html')) await rm(p);
	before += raw.length;
	after += gz.length;
}
console.log(
	`precompress: ${Math.round(before / 1024)} KiB -> ${Math.round(after / 1024)} KiB of gzip`
);
