import { describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { Api, FileNode, TrashItem } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import type { SpacesStore } from './spaces.svelte.ts';
import { restoreErrorMessage } from './errors.ts';
import { TrashStore } from './trash.svelte.ts';

const node = { id: 'folder', name: 'Factures' } as FileNode;
const item = (id: string) => ({ id, name: id, path: [] }) as unknown as TrashItem;

function setup(restored: { node: FileNode; keptInTrash?: number }) {
	const listTrash = vi.fn(async () => ({ items: [item('tool.exe')] }));
	const restoreNode = vi.fn(async () => restored);
	const api = { listTrash, restoreNode } as unknown as Api;
	const spaces = { changed: vi.fn() } as unknown as SpacesStore;
	const store = new TrashStore(api, spaces);
	store.items = [item('folder'), item('other')];
	return { store, listTrash, restoreNode, spaces };
}

describe('TrashStore.restore and the files kept in the trash (#359)', () => {
	it('returns how many files stayed, and reads the list again', async () => {
		const { store, listTrash, spaces } = setup({ node, keptInTrash: 2 });
		expect(await store.restore('folder')).toBe(2);
		expect(listTrash).toHaveBeenCalledTimes(1);
		expect(store.items.map((i) => i.id)).toEqual(['tool.exe']);
		expect(spaces.changed).toHaveBeenCalled();
	});

	it('reads nothing again when everything came back', async () => {
		const { store, listTrash } = setup({ node });
		expect(await store.restore('folder')).toBe(0);
		expect(listTrash).not.toHaveBeenCalled();
		expect(store.items.map((i) => i.id)).toEqual(['other']);
	});

	it('keeps the restore when the list cannot be read again', async () => {
		const { store, listTrash } = setup({ node, keptInTrash: 1 });
		listTrash.mockRejectedValueOnce(new Error('offline'));
		expect(await store.restore('folder')).toBe(1);
		expect(store.items.map((i) => i.id)).toEqual(['other']);
	});

	it('lets a refused file type reach the caller', async () => {
		const { store, restoreNode } = setup({ node });
		restoreNode.mockRejectedValueOnce(new ApiError(415, 'file_type_blocked', 'blocked'));
		await expect(store.restore('folder')).rejects.toMatchObject({ code: 'file_type_blocked' });
		expect(store.items.map((i) => i.id)).toEqual(['folder', 'other']);
	});

	it('words the message in French and English, with the singular for one', () => {
		const say = (count: number, locale: 'fr' | 'en') =>
			m.toast_restored_kept_in_trash({ count }, { locale });
		expect(say(1, 'fr')).toBe(
			'Restauré. Un fichier d’un type refusé ici reste dans la corbeille.'
		);
		expect(say(3, 'fr')).toBe(
			'Restauré. 3 fichiers d’un type refusé ici restent dans la corbeille.'
		);
		expect(say(1, 'en')).toBe(
			'Restored. One file of a type not allowed here stays in the trash.'
		);
		expect(say(3, 'en')).toBe(
			'Restored. 3 files of a type not allowed here stay in the trash.'
		);
	});
});

describe('restoreErrorMessage (#359)', () => {
	const blocked = new ApiError(415, 'file_type_blocked', 'blocked');
	it('names the file inside a folder that stays whole in the trash', () => {
		expect(restoreErrorMessage(blocked, true)).toBe(m.err_restore_folder_type_blocked());
		expect(m.err_restore_folder_type_blocked({}, { locale: 'fr' })).toBe(
			'Ce dossier contient un fichier d’un type refusé ici : il reste dans la corbeille.'
		);
		expect(m.err_restore_folder_type_blocked({}, { locale: 'en' })).toBe(
			'This folder holds a file of a type not allowed here: it stays in the trash.'
		);
	});
	it('keeps the plain message for a single file', () => {
		expect(restoreErrorMessage(blocked, false)).toBe(m.err_file_type_blocked());
		expect(restoreErrorMessage(blocked, false)).not.toBe(m.err_restore_folder_type_blocked());
	});
});
