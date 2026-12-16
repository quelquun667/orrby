import { afterEach, describe, expect, it, vi } from 'vitest';
import { loadMtlColours, MTL_MAX_WAIT_MS, mtlName, paintOf, parseMtl } from './mtl.ts';
import { DEFAULT_MESH_LIMITS } from './mesh.ts';
import { readMesh } from './read.ts';

/*
 * The colours of an OBJ (#56): the `mtllib` and `usemtl` lines the reader keeps,
 * the `Kd` of the `.mtl`, and what is read from next to the model. Anything that
 * goes wrong gives no colour, never an error.
 */

const enc = (text: string) => new TextEncoder().encode(text);
const objOf = (text: string) => {
	const answer = readMesh({
		format: 'obj',
		bytes: enc(text).slice().buffer,
		limits: DEFAULT_MESH_LIMITS
	});
	if ('error' in answer) throw new Error(answer.error);
	return answer;
};

const TWO = `mtllib cube.mtl
v 0 0 0
v 1 0 0
v 0 1 0
v 1 1 0
usemtl red
f 1 2 3
usemtl blue
f 2 4 3
f 1 4 3
`;

describe('what the reader keeps of an OBJ', () => {
	it('the mtllib name, and the triangles of each usemtl, two materials', () => {
		const answer = objOf(TWO);
		expect(answer.mtllib).toBe('cube.mtl');
		expect(answer.materials).toEqual([
			{ name: 'red', start: 0, count: 3 },
			{ name: 'blue', start: 3, count: 6 }
		]);
		expect(answer.indices.length).toBe(9);
	});

	it('an OBJ without mtllib has no file to read, and its mesh is the same', () => {
		const answer = objOf(TWO.replace('mtllib cube.mtl\n', ''));
		expect(answer.mtllib).toBeNull();
		expect(answer.indices.length).toBe(9);
	});

	it('the triangles before the first usemtl are in no range (they stay neutral)', () => {
		const answer = objOf(TWO.replace('usemtl red\n', 'usemtl red\nf 1 2 4\nusemtl blue\n'));
		expect(answer.materials?.[0]).toEqual({ name: 'red', start: 0, count: 3 });
		const plain = objOf('v 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\nusemtl a\nf 1 2 3\n');
		expect(plain.materials).toEqual([{ name: 'a', start: 3, count: 3 }]);
	});

	it('a name with a space and a UTF-8 name are read whole', () => {
		const answer = objOf(
			'mtllib mon modèle.mtl\nv 0 0 0\nv 1 0 0\nv 0 1 0\nusemtl rouge vif\nf 1 2 3\n'
		);
		expect(answer.mtllib).toBe('mon modèle.mtl');
		expect(answer.materials?.[0].name).toBe('rouge vif');
	});

	it('too many material changes: no colours, the mesh is still shown', () => {
		let text = 'v 0 0 0\nv 1 0 0\nv 0 1 0\n';
		for (let i = 0; i < 600; i++) text += `usemtl m${i}\nf 1 2 3\n`;
		const answer = objOf(text);
		expect(answer.materials).toBeUndefined();
		expect(answer.indices.length).toBe(600 * 3);
	});
});

describe('mtlName: only a file of the same folder', () => {
	it('accepts a plain name', () => {
		expect(mtlName('cube.mtl')).toBe('cube.mtl');
		expect(mtlName('my model.mtl')).toBe('my model.mtl');
		expect(mtlName('..mtl')).toBe('..mtl');
	});
	it('ends in .mtl, in any case: the rule of the server', () => {
		expect(mtlName('CUBE.MTL')).toBe('CUBE.MTL');
		expect(mtlName('cube.txt')).toBeNull();
		expect(mtlName('secret.pdf')).toBeNull();
		expect(mtlName('cube.mtl.bak')).toBeNull();
	});
	it('reads the first file of a line that names several', () => {
		expect(mtlName('a.mtl b.mtl')).toBe('a.mtl');
		expect(mtlName('a.mtl\tb.mtl')).toBe('a.mtl');
		expect(mtlName('my model.mtl other.mtl')).toBe('my model.mtl');
		// The first that passes the rule: a path or another kind of file is skipped.
		expect(mtlName('sub/a.mtl b.mtl')).toBe('b.mtl');
		expect(mtlName('../a.mtl C:b.mtl c.mtl')).toBe('c.mtl');
		expect(mtlName('sub/a.mtl ../b.mtl')).toBeNull();
	});
	it.each([
		null,
		'',
		'.',
		'..',
		'../cube.mtl',
		'a/cube.mtl',
		'/etc/cube.mtl',
		'a\\cube.mtl',
		'C:cube.mtl',
		'a\0.mtl',
		'http://x/a.mtl'
	])('refuses %j', (name) => expect(mtlName(name)).toBeNull());
});

describe('parseMtl: Kd and nothing else', () => {
	it('reads the diffuse colour of each material', () => {
		const colours = parseMtl(
			'# a comment\nnewmtl red\nKa 0 0 0\nKd 1.0 0 0\nKs 1 1 1\nmap_Kd wood.png\n\nnewmtl blue \r\nKd 0 0 .5\r\n'
		);
		expect(colours.get('red')).toEqual([1, 0, 0]);
		expect(colours.get('blue')).toEqual([0, 0, 0.5]);
		expect(colours.size).toBe(2);
	});
	it('a Kd with one value is the grey of that value (Kd r r r)', () => {
		const colours = parseMtl(
			'newmtl a\nKd 0.5\nnewmtl b\nKd 1\r\nnewmtl c\nKd 2\nnewmtl d\nKd x\nnewmtl e\nKd 0.2 0.4\n'
		);
		expect(colours.get('a')).toEqual([0.5, 0.5, 0.5]);
		expect(colours.get('b')).toEqual([1, 1, 1]);
		expect([...colours.keys()]).toEqual(['a', 'b']);
	});
	it('skips what is not well formed', () => {
		const colours = parseMtl(
			'Kd 1 0 0\nnewmtl a\nKd 1 0\nnewmtl b\nKd x y z\nnewmtl c\nKd 2 0 0\nnewmtl d\nKd NaN 0 0\nnewmtl e\nKd 0x1 0 0\nnewmtl f\nKd 0.2 0.4 0.6\n'
		);
		expect([...colours.keys()]).toEqual(['f']);
	});
	it('a binary or empty file gives nothing', () => {
		expect(parseMtl('').size).toBe(0);
		expect(parseMtl('\u0000\u0001\u0002�\n\n').size).toBe(0);
	});
});

describe('paintOf', () => {
	it('gives each range its colour, or null where the .mtl has none', () => {
		const ranges = [
			{ name: 'red', start: 0, count: 3 },
			{ name: 'ghost', start: 3, count: 3 }
		];
		expect(paintOf(ranges, new Map([['red', [1, 0, 0]]]))).toEqual([
			{ start: 0, count: 3, rgb: [1, 0, 0] },
			{ start: 3, count: 3, rgb: null }
		]);
	});
});

describe('loadMtlColours: the file next to the model', () => {
	const signal = new AbortController().signal;
	const related = vi.fn((path: string) => `/related?path=${encodeURIComponent(path)}`);
	afterEach(() => {
		vi.unstubAllGlobals();
		related.mockClear();
	});
	const answer = (body: BodyInit | null, init: ResponseInit = {}) =>
		vi.fn(async () => new Response(body, { status: 200, ...init }));

	it('reads the colours through the route of the related files', async () => {
		const fetcher = answer('newmtl red\nKd 1 0 0\n');
		vi.stubGlobal('fetch', fetcher);
		const colours = await loadMtlColours('cube.mtl', related, signal);
		expect(colours.get('red')).toEqual([1, 0, 0]);
		expect(related).toHaveBeenCalledExactlyOnceWith('cube.mtl');
		expect(fetcher).toHaveBeenCalledOnce();
	});

	it.each(['../cube.mtl', 'a/b.mtl', '', null])(
		'asks for nothing when the name is %j',
		async (name) => {
			const fetcher = answer('newmtl a\nKd 1 1 1\n');
			vi.stubGlobal('fetch', fetcher);
			expect((await loadMtlColours(name, related, signal)).size).toBe(0);
			expect(fetcher).not.toHaveBeenCalled();
		}
	);

	it('asks for nothing where there is no route (a link that does not cover the folder)', async () => {
		const fetcher = answer('newmtl a\nKd 1 1 1\n');
		vi.stubGlobal('fetch', fetcher);
		expect((await loadMtlColours('cube.mtl', null, signal)).size).toBe(0);
		expect(fetcher).not.toHaveBeenCalled();
	});

	it('a file that is missing, a refusal, a network error: no colour, no error', async () => {
		vi.stubGlobal('fetch', answer('{}', { status: 404 }));
		expect((await loadMtlColours('cube.mtl', related, signal)).size).toBe(0);
		vi.stubGlobal(
			'fetch',
			vi.fn(async () => Promise.reject(new TypeError('offline')))
		);
		expect((await loadMtlColours('cube.mtl', related, signal)).size).toBe(0);
	});

	it('a file that is too big is not read, by its announced size or by its bytes', async () => {
		vi.stubGlobal(
			'fetch',
			answer('newmtl a\nKd 1 1 1\n', { headers: { 'content-length': '2000000' } })
		);
		expect((await loadMtlColours('cube.mtl', related, signal)).size).toBe(0);
		const big = 'newmtl a\nKd 1 1 1\n' + '#'.repeat(1024 * 1024);
		vi.stubGlobal('fetch', answer(big));
		expect((await loadMtlColours('cube.mtl', related, signal)).size).toBe(0);
	});

	it('does not wait for a file that never comes: after 5 s, no colour', async () => {
		vi.useFakeTimers();
		try {
			// A fetch that never answers, and ignores its signal.
			const fetcher = vi.fn(() => new Promise<Response>(() => {}));
			vi.stubGlobal('fetch', fetcher);
			let colours: Map<string, unknown> | null = null;
			void loadMtlColours('cube.mtl', related, signal).then((c) => (colours = c));
			await vi.advanceTimersByTimeAsync(MTL_MAX_WAIT_MS - 1);
			expect(colours).toBeNull();
			await vi.advanceTimersByTimeAsync(1);
			expect(colours).toEqual(new Map());
			expect(fetcher).toHaveBeenCalledOnce();
		} finally {
			vi.useRealTimers();
		}
	});

	it('cancels the request at the end of the wait', async () => {
		vi.useFakeTimers();
		try {
			let sent: AbortSignal | undefined;
			vi.stubGlobal(
				'fetch',
				vi.fn((_url: string, init: RequestInit) => {
					sent = init.signal as AbortSignal;
					return new Promise<Response>(() => {});
				})
			);
			void loadMtlColours('cube.mtl', related, signal);
			await vi.advanceTimersByTimeAsync(MTL_MAX_WAIT_MS);
			expect(sent?.aborted).toBe(true);
		} finally {
			vi.useRealTimers();
		}
	});

	it('a file that comes in time keeps its timer from running on', async () => {
		vi.useFakeTimers();
		try {
			vi.stubGlobal('fetch', answer('newmtl red\nKd 1 0 0\n'));
			const colours = await loadMtlColours('cube.mtl', related, signal);
			expect(colours.get('red')).toEqual([1, 0, 0]);
			expect(vi.getTimerCount()).toBe(0);
		} finally {
			vi.useRealTimers();
		}
	});

	it('a badly formed file gives no colour', async () => {
		vi.stubGlobal('fetch', answer('newmtl a\nKd red green blue\n\u0000\u0001'));
		expect((await loadMtlColours('cube.mtl', related, signal)).size).toBe(0);
	});
});
