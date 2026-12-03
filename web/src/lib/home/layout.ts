import { HOME_BLOCKS, HOME_TEMPLATES } from '#lib/api/types.ts';
import type {
	AddedAddon,
	HomeBlock,
	HomeBlockId,
	HomeLayout,
	HomeResponse
} from '#lib/api/types.ts';

/*
 * How the home page reads its layout (#138), as pure functions: which
 * blocks it draws, in which order, and how wide each one is on a wide
 * screen. Changing the layout is in customize.ts, loaded with "Customize".
 */

function isKnown(id: string): id is HomeBlockId {
	return (HOME_BLOCKS as readonly string[]).includes(id);
}

/** The blocks that belong to a component, by the component's id. */
const COMPONENT_BLOCKS: ReadonlyMap<HomeBlockId, string> = new Map([['devices', 'devices']]);

/**
 * The blocks the page leaves out for now because their component is not
 * added: not drawn, not offered in Customize. The server keeps them in the
 * layout, where the person left them, so adding the component later brings
 * the block back in its place.
 */
export function unavailableBlocks(added: readonly AddedAddon[]): ReadonlySet<HomeBlockId> {
	const off = new Set<HomeBlockId>();
	for (const [block, addon] of COMPONENT_BLOCKS) {
		if (!added.some((a) => a.id === addon && a.state === 'added')) off.add(block);
	}
	return off;
}

/** A layout without the blocks of `unavailable`. */
export function withoutBlocks(
	layout: HomeLayout,
	unavailable: ReadonlySet<HomeBlockId>
): HomeLayout {
	if (unavailable.size === 0) return layout;
	return { ...layout, blocks: layout.blocks.filter((b) => !unavailable.has(b.id)) };
}

/**
 * The layout to draw: the server's, without the ids this version does not
 * know (a later server may send more) and the blocks of a component that is
 * not added (`unavailable`), or the audience's template when the answer has
 * none.
 */
export function layoutOf(
	data: Pick<HomeResponse, 'audience' | 'layout'>,
	unavailable: ReadonlySet<HomeBlockId> = new Set()
): HomeLayout {
	const layout = data.layout ?? {
		template: data.audience,
		blocks: HOME_TEMPLATES[data.audience]
	};
	const blocks: HomeBlock[] = [];
	for (const b of layout.blocks) {
		if (isKnown(b.id) && !unavailable.has(b.id) && !blocks.some((k) => k.id === b.id))
			blocks.push({ ...b });
	}
	return { template: layout.template, blocks };
}

/** The blocks drawn, in order. */
export function shownBlocks(layout: HomeLayout): HomeBlockId[] {
	return layout.blocks.filter((b) => !b.hidden).map((b) => b.id);
}

/** A block that holds a short list or one gauge: it shares its row. */
const NARROW: ReadonlySet<HomeBlockId> = new Set(['favorites', 'quota', 'devices']);

/** Columns of the wide-screen grid a block takes, out of 6. */
export type BlockSpan = 2 | 3 | 4 | 6;

/**
 * The width of each block on a wide screen, where the grid has 6 columns
 * and a row holds one or two blocks, in their order: a wide block and a
 * narrow one share a row (4 + 2, or 2 + 4), two narrow ones too (3 + 3);
 * two wide blocks never do, and a block left alone takes the row. Below
 * that width every block takes the row.
 */
export function blockSpans(ids: readonly HomeBlockId[]): Map<HomeBlockId, BlockSpan> {
	const spans = new Map<HomeBlockId, BlockSpan>();
	for (let i = 0; i < ids.length; i++) {
		const a = ids[i] as HomeBlockId;
		const b = ids[i + 1];
		if (b === undefined || (!NARROW.has(a) && !NARROW.has(b))) {
			spans.set(a, 6);
			continue;
		}
		if (NARROW.has(a) && NARROW.has(b)) {
			spans.set(a, 3).set(b, 3);
		} else {
			spans.set(a, NARROW.has(a) ? 2 : 4).set(b, NARROW.has(b) ? 2 : 4);
		}
		i++;
	}
	return spans;
}
