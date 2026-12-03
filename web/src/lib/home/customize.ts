import { HOME_TEMPLATES } from '#lib/api/types.ts';
import type { HomeBlockId, HomeLayout, HomeLayoutRequest, HomeTemplate } from '#lib/api/types.ts';

/*
 * "Customize" on the home page (#138), as pure functions: each one returns
 * a new layout and never changes the one it is given. Nothing here calls the
 * API; the draft sends `layoutRequest` on "Save".
 */

/** A template's layout, as a copy: "Reset to Personal / Team template". */
export function templateLayout(template: HomeTemplate): HomeLayout {
	return { template, blocks: HOME_TEMPLATES[template].map((b) => ({ ...b })) };
}

/**
 * Which blocks a move counts: on the page, only the shown ones (a hidden
 * block is skipped and keeps its place); in the phone's list, which shows
 * every block, all of them.
 */
export type MoveAmong = 'shown' | 'all';

/**
 * Moves a block up (-1) or down (+1) past the next block it counts. At the
 * top or the bottom, or for a hidden block on the page, nothing changes.
 */
export function moveBlock(
	layout: HomeLayout,
	id: HomeBlockId,
	delta: -1 | 1,
	among: MoveAmong = 'shown'
): HomeLayout {
	const blocks = layout.blocks.map((b) => ({ ...b }));
	const skip = (at: number) => among === 'shown' && blocks[at]?.hidden === true;
	const from = blocks.findIndex((b) => b.id === id);
	if (from < 0 || skip(from)) return { ...layout, blocks };
	let to = from + delta;
	while (to >= 0 && to < blocks.length && skip(to)) to += delta;
	if (to < 0 || to >= blocks.length) return { ...layout, blocks };
	const [moved] = blocks.splice(from, 1);
	if (moved) blocks.splice(to, 0, moved);
	return { ...layout, blocks };
}

/** Whether a block can go up (-1) or down (+1) among the blocks a move counts. */
export function canMove(
	layout: HomeLayout,
	id: HomeBlockId,
	delta: -1 | 1,
	among: MoveAmong = 'shown'
): boolean {
	const ids = layout.blocks.filter((b) => among === 'all' || !b.hidden).map((b) => b.id);
	const at = ids.indexOf(id);
	return at >= 0 && at + delta >= 0 && at + delta < ids.length;
}

/** Hides or shows a block; it keeps its place among the others. */
export function setHidden(layout: HomeLayout, id: HomeBlockId, hidden: boolean): HomeLayout {
	return {
		...layout,
		blocks: layout.blocks.map((b) => (b.id === id ? { ...b, hidden } : { ...b }))
	};
}

/**
 * `layout` with the blocks it lacks (those of a component that is not added)
 * put back from `whole`, each right after the block that precedes it in
 * `whole` (first when none does): the order and the hidden flag the person
 * left them with are what the server keeps.
 */
export function withBlocksKept(layout: HomeLayout, whole: HomeLayout): HomeLayout {
	const blocks = layout.blocks.map((b) => ({ ...b }));
	whole.blocks.forEach((kept, i) => {
		if (blocks.some((b) => b.id === kept.id)) return;
		let at = 0;
		for (let j = i - 1; j >= 0; j--) {
			const k = blocks.findIndex((b) => b.id === whole.blocks[j]?.id);
			if (k >= 0) {
				at = k + 1;
				break;
			}
		}
		blocks.splice(at, 0, { ...kept });
	});
	return { ...layout, blocks };
}

/** What PUT /home/layout gets: every block, hidden ones included, in order. */
export function layoutRequest(layout: HomeLayout): HomeLayoutRequest {
	return {
		template: layout.template,
		blocks: layout.blocks.map((b) => ({ id: b.id, hidden: b.hidden }))
	};
}

/**
 * How many changes the "Save" bar counts: one per block shown or hidden,
 * one for the order of the shown blocks, one for the template. Undoing a
 * change brings it back to 0.
 */
export function countLayoutChanges(saved: HomeLayout, draft: HomeLayout): number {
	let count = saved.template === draft.template ? 0 : 1;
	for (const b of draft.blocks) {
		const was = saved.blocks.find((s) => s.id === b.id);
		if (!was || was.hidden !== b.hidden) count++;
	}
	// The order counts among the blocks shown on both sides, so showing a
	// block is one change, not two.
	const shown = (l: HomeLayout) => new Set(l.blocks.filter((b) => !b.hidden).map((b) => b.id));
	const before = shown(saved);
	const after = shown(draft);
	const order = (l: HomeLayout) =>
		l.blocks
			.filter((b) => before.has(b.id) && after.has(b.id))
			.map((b) => b.id)
			.join(' ');
	if (order(saved) !== order(draft)) count++;
	return count;
}

/** One step of Customize, as the shared test cases write it. */
export type CustomizeOp =
	['up' | 'down' | 'hide' | 'show', HomeBlockId] | ['template', HomeTemplate];

/** Applies one step of Customize, as the page does it. */
export function applyOp(layout: HomeLayout, op: CustomizeOp): HomeLayout {
	switch (op[0]) {
		case 'up':
			return moveBlock(layout, op[1], -1);
		case 'down':
			return moveBlock(layout, op[1], 1);
		case 'hide':
			return setHidden(layout, op[1], true);
		case 'show':
			return setHidden(layout, op[1], false);
		case 'template':
			return templateLayout(op[1]);
	}
}
