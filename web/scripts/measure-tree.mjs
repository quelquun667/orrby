// Makes the tree that measure-interactions.mjs works on, in an empty folder:
//
//   node scripts/measure-tree.mjs <folder>
//
// then mount <folder> as a writable space named "bench" (setup assistant, or
// Administration > Storage) and wait for its first scan to finish.
//
//   folder-000 .. folder-099  100 text files each
//   flat                      10,000 text files in one folder
//   ops                       6 PNG images (640x480), alpha/bravo/charlie.txt,
//                             and the empty folder aaa-target
import { mkdirSync, readdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { deflateSync, crc32 } from 'node:zlib';

const root = process.argv[2];
if (!root) {
	console.error('usage: node scripts/measure-tree.mjs <empty folder>');
	process.exit(2);
}
mkdirSync(root, { recursive: true });
if (readdirSync(root).length > 0) {
	console.error(`${root} is not empty`);
	process.exit(1);
}

for (let d = 0; d < 100; d++) {
	const dir = join(root, `folder-${String(d).padStart(3, '0')}`);
	mkdirSync(dir);
	for (let f = 0; f < 100; f++) {
		writeFileSync(
			join(dir, `file-${String(f).padStart(4, '0')}.txt`),
			`folder ${d} file ${f}\n`
		);
	}
}

mkdirSync(join(root, 'flat'));
for (let f = 0; f < 10000; f++) {
	writeFileSync(join(root, 'flat', `item-${String(f).padStart(5, '0')}.txt`), `flat ${f}\n`);
}

mkdirSync(join(root, 'ops', 'aaa-target'), { recursive: true });
for (const name of ['alpha', 'bravo', 'charlie']) {
	writeFileSync(join(root, 'ops', `${name}.txt`), `${name}\n`);
}

/** A PNG of a colour gradient, so that the viewer has real pixels to decode. */
function png(width, height, seed) {
	const rows = [];
	for (let y = 0; y < height; y++) {
		const row = Buffer.alloc(1 + width * 3);
		for (let x = 0; x < width; x++) {
			row[1 + x * 3] = (x + seed * 40) % 256;
			row[2 + x * 3] = (y + seed * 17) % 256;
			row[3 + x * 3] = ((x + y) >> 1) % 256;
		}
		rows.push(row);
	}
	const chunk = (type, data) => {
		const head = Buffer.alloc(8);
		head.writeUInt32BE(data.length, 0);
		head.write(type, 4, 'ascii');
		const crc = Buffer.alloc(4);
		crc.writeUInt32BE(crc32(Buffer.concat([head.subarray(4), data])), 0);
		return Buffer.concat([head, data, crc]);
	};
	const ihdr = Buffer.alloc(13);
	ihdr.writeUInt32BE(width, 0);
	ihdr.writeUInt32BE(height, 4);
	ihdr[8] = 8;
	ihdr[9] = 2;
	return Buffer.concat([
		Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
		chunk('IHDR', ihdr),
		chunk('IDAT', deflateSync(Buffer.concat(rows))),
		chunk('IEND', Buffer.alloc(0))
	]);
}
for (let i = 0; i < 6; i++) writeFileSync(join(root, 'ops', `photo-${i}.png`), png(640, 480, i));

console.log(`tree made in ${root}: 100 folders of 100 files, flat (10,000 files), ops`);
