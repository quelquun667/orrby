import { describe, expect, it } from 'vitest';
import { ApiError } from './client.ts';
import {
	applyCopy,
	copyIsSmall,
	emptyFiles,
	planCopy,
	type FilesState,
	type MockNode
} from './mock-files.ts';

/*
 * The mock of POST /nodes/copy (#98): the checks in the server's order, the
 * names taken, a copy in the folder of its source, and the size that makes
 * a copy a task. It is what `npm run dev:mock` and the pages' tests rely on.
 */

const NOW = '2026-12-11T10:00:00.000Z';

function tree(): FilesState {
	const files = emptyFiles();
	const add = (id: string, parentId: string | null, name: string, isDir: boolean, size = 0) => {
		files.nodes.push({
			id,
			spaceId: 1,
			parentId,
			name,
			isDir,
			size,
			mime: isDir ? '' : 'text/plain',
			createdAt: NOW,
			modifiedAt: NOW,
			trashedAt: null,
			trashRootId: null
		} as MockNode);
	};
	add('src', null, 'Sources', true);
	add('dst', null, 'Projets', true);
	add('sub', 'src', 'Dossier', true);
	add('a', 'src', 'a.txt', false, 10);
	add('b', 'sub', 'b.txt', false, 20);
	add('there', 'dst', 'a.txt', false, 5);
	return files;
}

const request = (ids: string[], parentId: string | null, onConflict?: Record<string, never>) => ({
	ids,
	spaceId: 1,
	parentId,
	...(onConflict ? { onConflict } : {})
});

function refusal(run: () => unknown): ApiError {
	try {
		run();
	} catch (error) {
		return error as ApiError;
	}
	throw new Error('no refusal');
}

describe('planCopy', () => {
	it('refuses 0, 81 and repeated ids with 400', () => {
		const files = tree();
		expect(refusal(() => planCopy(files, request([], 'dst'))).status).toBe(400);
		const many = Array.from({ length: 81 }, (_, i) => `n${i}`);
		expect(refusal(() => planCopy(files, request(many, 'dst'))).status).toBe(400);
		expect(refusal(() => planCopy(files, request(['b', 'b'], 'dst'))).status).toBe(400);
	});

	it('names every source whose name is taken, with the item there', () => {
		const error = refusal(() => planCopy(tree(), request(['a', 'sub'], 'dst')));
		expect(error.status).toBe(422);
		expect(error.fields).toEqual({ name: 'taken' });
		expect(error.conflicts).toEqual([
			{ sourceId: 'a', conflict: { id: 'there', name: 'a.txt', isDir: false, size: 5 } }
		]);
	});

	it('refuses a target inside a source, whatever the place of that source in the list', () => {
		const error = refusal(() => planCopy(tree(), request(['b', 'a', 'src'], 'sub')));
		expect(error.fields).toEqual({ parentId: 'inside_source' });
		expect(refusal(() => planCopy(tree(), request(['sub'], 'sub'))).fields).toEqual({
			parentId: 'inside_source'
		});
	});

	it('refuses a target that is not a folder, and a source that is gone, in that order', () => {
		expect(refusal(() => planCopy(tree(), request(['gone'], 'a'))).fields).toEqual({
			parentId: 'invalid'
		});
		expect(refusal(() => planCopy(tree(), request(['gone'], 'dst'))).status).toBe(404);
	});

	it('a choice for an id that is not in the request is refused', () => {
		const error = refusal(() =>
			planCopy(tree(), request(['a'], 'dst', { other: 'keep_both' } as never))
		);
		expect(error.fields).toEqual({ onConflict: 'invalid' });
	});

	it('a copy in the folder of its source is "name (2)" without a question', () => {
		const files = tree();
		const plan = planCopy(files, request(['a'], 'src'));
		const [copy] = applyCopy(files, plan, NOW);
		expect(copy.name).toBe('a (2).txt');
		const again = applyCopy(files, planCopy(files, request(['a'], 'src')), NOW);
		expect(again[0].name).toBe('a (3).txt');
	});

	it('copies a folder with all it holds; the source stays', () => {
		const files = tree();
		const [copy] = applyCopy(files, planCopy(files, request(['sub'], 'dst')), NOW);
		const inside = files.nodes.filter((n) => n.parentId === copy.id);
		expect(inside.map((n) => n.name)).toEqual(['b.txt']);
		expect(files.nodes.find((n) => n.id === 'b')?.parentId).toBe('sub');
	});

	it('"Replace" puts the item there in the trash; "Keep both" numbers the copy', () => {
		const replaced = tree();
		applyCopy(
			replaced,
			planCopy(replaced, request(['a'], 'dst', { a: 'replace' } as never)),
			NOW
		);
		expect(replaced.nodes.find((n) => n.id === 'there')?.trashedAt).toBe(NOW);
		const kept = tree();
		const [copy] = applyCopy(
			kept,
			planCopy(kept, request(['a'], 'dst', { a: 'keep_both' } as never)),
			NOW
		);
		expect(copy.name).toBe('a (2).txt');
		expect(kept.nodes.find((n) => n.id === 'there')?.trashedAt).toBeNull();
	});

	it('is small up to 100 files and 128 MiB, a task above', () => {
		expect(copyIsSmall({ files: 100, bytes: 128 * 1024 * 1024 })).toBe(true);
		expect(copyIsSmall({ files: 101, bytes: 1 })).toBe(false);
		expect(copyIsSmall({ files: 1, bytes: 128 * 1024 * 1024 + 1 })).toBe(false);
	});
});
