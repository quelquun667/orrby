import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { CRYPT_DEMOS, checkCrypt, seedCrypt } from './mock-crypt.ts';

/*
 * The JSON of the encryption of the files (1.12.0): the fields of
 * `types.ts` against internal/api/testdata/files-crypt-fields.txt, which the
 * Go test TestFilesCryptJSONMatchesWeb keeps in step with what the server
 * writes. A field in one and not the other fails here; the mock's answers
 * may only use fields of the list.
 */
const FIELDS = readFileSync(
	new URL('../../../../internal/api/testdata/files-crypt-fields.txt', import.meta.url),
	'utf8'
);
const TYPES = readFileSync(new URL('./types.ts', import.meta.url), 'utf8');

/** "Type a b? c": the fields of each interface, optional ones with their `?`. */
function listed(): { interfaces: Map<string, string[]>; unions: Map<string, string[]> } {
	const interfaces = new Map<string, string[]>();
	const unions = new Map<string, string[]>();
	for (const line of FIELDS.split('\n')) {
		if (line.trim() === '' || line.startsWith('#')) continue;
		if (line.startsWith('= ')) {
			const [, name, ...values] = line.split(' ');
			unions.set(name, values);
		} else {
			const [name, ...fields] = line.split(' ');
			interfaces.set(name, fields);
		}
	}
	return { interfaces, unions };
}

/** The fields of `export interface <name> { ... }` in types.ts, with `?` for the optional ones. */
function declared(name: string): string[] {
	const start = TYPES.indexOf(`export interface ${name} {`);
	expect(start, `${name} is declared`).toBeGreaterThan(-1);
	const end = TYPES.indexOf('\n}', start);
	const body = TYPES.slice(start, end).split('\n').slice(1);
	const fields: string[] = [];
	for (const line of body) {
		if (!line.startsWith('\t') || line.startsWith('\t\t') || /^\t(\/\*|\*)/.test(line))
			continue;
		// One line can hold several fields ("key: string; kind: X;").
		for (const match of line.matchAll(/(?:^|;\s*|\t)(\w+)(\??):/g)) {
			fields.push(match[1] + match[2]);
		}
	}
	return fields;
}

/** The string members of `export type <name> = | 'a' | 'b';`. */
function members(name: string): string[] {
	const start = TYPES.indexOf(`export type ${name} =`);
	expect(start, `${name} is declared`).toBeGreaterThan(-1);
	const end = TYPES.indexOf(';', start);
	return [...TYPES.slice(start, end).matchAll(/'([a-z_]+)'/g)].map((m) => m[1]);
}

const { interfaces, unions } = listed();

describe('the fields of the encryption JSON', () => {
	it.each([
		'FilesEncryption',
		'FilesEncryptionCheck',
		'RecoveryKeyFile',
		'FilesEncryptionStart',
		'FilesCryptProblem'
	])('%s has the fields of the server, and only them', (name) => {
		expect(interfaces.has(name)).toBe(true);
		expect([...declared(name)].sort()).toEqual([...interfaces.get(name)!].sort());
	});

	it('lists the rate of FilesEncryption', () => {
		// The mutation "rate removed from FilesEncryption" must be seen.
		expect(declared('FilesEncryption')).toContain('rate?');
	});

	it.each([...unions.keys()])('%s has the values of the server', (name) => {
		expect([...members(name)].sort()).toEqual([...unions.get(name)!].sort());
	});

	it('only uses listed fields in what the mock answers', () => {
		const allowed = new Set(interfaces.get('FilesEncryption')!.map((f) => f.replace('?', '')));
		for (const demo of CRYPT_DEMOS) {
			const crypt = seedCrypt(Date.UTC(2026, 11, 17), demo);
			for (const key of Object.keys(crypt.encryption)) expect(allowed.has(key)).toBe(true);
			const check = checkCrypt('s3', crypt);
			const allowedCheck = new Set(
				interfaces.get('FilesEncryptionCheck')!.map((f) => f.replace('?', ''))
			);
			for (const key of Object.keys(check)) expect(allowedCheck.has(key)).toBe(true);
			for (const problem of crypt.problemList) {
				const allowedProblem = new Set(
					interfaces.get('FilesCryptProblem')!.map((f) => f.replace('?', ''))
				);
				for (const key of Object.keys(problem)) expect(allowedProblem.has(key)).toBe(true);
			}
		}
	});

	it('gives every required field in each demo state', () => {
		const required = interfaces.get('FilesEncryption')!.filter((f) => !f.endsWith('?'));
		for (const demo of CRYPT_DEMOS) {
			const enc = seedCrypt(Date.UTC(2026, 11, 17), demo).encryption;
			for (const key of required) expect(enc).toHaveProperty(key);
		}
	});
});
