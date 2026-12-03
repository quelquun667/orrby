import type { Api, EntryLevel, FileNode, PassageNode, PathItem, Space } from '#lib/api/types.ts';
import { loadFailure, type LoadFailure } from './errors.ts';
import type { MoveTarget } from './model.ts';

/**
 * The folder browser of the "Move to..." dialog: one folder at a time, its
 * subfolders listed, the path above it for going back up. `hiddenId` is the
 * node being moved, which is never offered as a destination (none for the
 * picker of a link, which also lists the files of the folder).
 */
export class FolderPicker {
	status = $state<'loading' | 'ready' | 'error'>('loading');
	failure = $state<LoadFailure>('other');
	spaceId = $state(0);
	/** The folder shown, null for the space root. */
	currentId = $state<string | null>(null);
	path = $state.raw<PathItem[]>([]);
	/** Passages included (#321): they lead somewhere, but nothing goes into them. */
	folders = $state.raw<(FileNode | PassageNode)[]>([]);
	/** The files of the folder shown; only a link picker offers them. */
	files = $state.raw<FileNode[]>([]);
	/** The space being browsed (its name, for the root of the path). */
	space = $state.raw<Space | null>(null);
	/** The person's level in the folder shown: `none` at a closed root or in a passage (#321). */
	access = $state<EntryLevel>('read');

	readonly #api: Api;
	readonly #hiddenId: string | null;
	#token = 0;

	constructor(api: Api, hiddenId: string | null = null) {
		this.#api = api;
		this.#hiddenId = hiddenId;
	}

	/** The place that "Move here" would send the node to. */
	target = $derived<MoveTarget>({
		id: this.currentId,
		spaceId: this.spaceId,
		path: this.path,
		...(this.access === 'none' ? { closed: true } : {})
	});

	/** Shows a folder, or the root of a space when `folderId` is null. */
	async go(spaceId: number, folderId: string | null): Promise<void> {
		const token = ++this.#token;
		this.status = 'loading';
		try {
			const response =
				folderId === null
					? await this.#api.listRoot(spaceId)
					: await this.#api.listFolder(folderId);
			if (token !== this.#token) return;
			this.spaceId = response.space.id;
			this.currentId = response.folder?.id ?? null;
			this.path = response.path;
			this.space = response.space;
			this.access = response.access;
			this.folders = response.children.filter((n) => n.isDir && n.id !== this.#hiddenId);
			this.files = response.children.filter((n): n is FileNode => !n.isDir);
			this.status = 'ready';
		} catch (error) {
			if (token !== this.#token) return;
			this.failure = loadFailure(error);
			this.status = 'error';
		}
	}
}
