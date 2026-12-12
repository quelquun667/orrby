import type { CopyReport, Space, Task, TaskNode } from '#lib/api/types.ts';
import { placeHref } from '#lib/files/nav.ts';
import { copyRootSpace } from './model.ts';

/**
 * The folder of a task's result, with the result selected: "My files" at
 * `/files`, another space at its own address, a folder at `/files/<id>`.
 * A space not in the list (not loaded yet) is taken as a plain space.
 */
export function resultHref(node: TaskNode, spaces: readonly Pick<Space, 'id' | 'kind'>[]): string {
	const space = spaces.find((candidate) => candidate.id === node.spaceId) ?? {
		id: node.spaceId,
		kind: 'mounted' as const
	};
	return `${placeHref(space, node.parentId)}?select=${encodeURIComponent(node.id)}`;
}

/**
 * Where "Show" of a task goes. A conversion shows its result in the folder it
 * is in; a copy (`files.copy`, #98) has the folder it was copied to as its
 * output, and shows that folder with the first item copied selected.
 */
export function taskResultHref(
	task: Pick<Task, 'kind' | 'output' | 'result'>,
	spaces: readonly Pick<Space, 'id' | 'kind'>[]
): string | null {
	const out = task.output;
	if (out && task.kind !== 'files.copy') return resultHref(out, spaces);
	// A copy to a space root has no output: its result names the space.
	const spaceId = out ? out.spaceId : copyRootSpace(task);
	if (spaceId === null) return null;
	const space = spaces.find((candidate) => candidate.id === spaceId) ?? {
		id: spaceId,
		kind: 'mounted' as const
	};
	const first = (task.result as Partial<CopyReport> | undefined)?.items?.[0];
	const folder = placeHref(space, out ? out.id : null);
	return first ? `${folder}?select=${encodeURIComponent(first.id)}` : folder;
}
