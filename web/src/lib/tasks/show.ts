import type { Space, TaskNode } from '#lib/api/types.ts';
import { placeHref } from '#lib/files/nav.ts';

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
