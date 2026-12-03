import type { Api, FileVersion } from './contract.ts';
import { undoInstant } from './restore.ts';

export type VersionsApi = Pick<Api, 'historyVersions' | 'restoreVersion' | 'restoreToDate'>;

/**
 * Makes an old version the content of the file again. Returns the versions as
 * they are now and the instant to restore the file to for an undo: the one
 * just before the change the server made (null when nothing changed, or when
 * there is nothing before it).
 */
export async function restoreVersionOf(
	api: VersionsApi,
	nodeId: string,
	version: FileVersion
): Promise<{ versions: FileVersion[]; undoAt: number | null }> {
	const done = await api.restoreVersion(nodeId, version.id);
	const after = (await api.historyVersions(nodeId)).versions;
	return { versions: after, undoAt: undoInstant(done.at) };
}
