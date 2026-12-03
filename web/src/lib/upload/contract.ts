import type { Failure } from './failure.ts';

/*
 * The meeting point of the explorer and the upload queue: the explorer hands
 * files over and learns when they have arrived; the queue (tus uploads,
 * progress, pause and resume) lives in this folder and implements it.
 */

/** Where files go: a folder of a space, or its root (`parentId: null`). */
export interface UploadTarget {
	spaceId: number;
	parentId: string | null;
}

/**
 * One file to upload. `relativePath` is its path inside a dropped folder
 * ("Holidays/2026/beach.jpg"), or just its name for a single file: the queue
 * creates the folders it names (POST /nodes, `onConflict: 'rename'` for the
 * top one) before uploading into them.
 */
export interface UploadItem {
	file: File;
	relativePath: string;
	/**
	 * The file of the same name this one replaces in place ("Replace" when
	 * the space keeps old versions): the server gives that file the new
	 * content instead of making a new one. Only for a file at the top of the drop.
	 */
	replaceId?: string;
}

export interface UploadQueue {
	/**
	 * Queues the items for the target folder; uploads start at once.
	 * `folders` are paths of dropped folders that hold no file ("Holidays/Empty"):
	 * they are created too, the same way as the folders of the files.
	 * Returns the ids of the file tasks it made, in the order of `items`.
	 */
	enqueue(items: UploadItem[], target: UploadTarget, folders?: string[]): string[];
	/**
	 * Calls listener when a folder asked for without any file in it could not
	 * be created (there is no file row to show the failure on). Returns the
	 * function that stops it.
	 */
	onFolderFailed(listener: (failure: Failure) => void): () => void;
	/**
	 * Calls listener each time something new appears in a folder (a file
	 * finished, or a folder created for a dropped folder), so the explorer
	 * reloads it if it is on screen. Returns the function that stops it.
	 */
	onChanged(listener: (target: UploadTarget) => void): () => void;
}
