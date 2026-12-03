import type { HomeBlockId, HomeTemplate } from '#lib/api/types.ts';
import type { LayoutDraft } from '#lib/home/customize.svelte.ts';
import type { MoveAmong } from '#lib/home/customize.ts';
import { shownBlocks } from '#lib/home/layout.ts';
import * as m from '#lib/paraglide/messages.js';
import { BLOCK_TEXT, HIDDEN_TOGGLE, controlId, focusFirst } from './blocks.ts';
import { glide } from './glide.ts';

/*
 * The changes Customize makes, with what a screen reader hears and where
 * the focus goes: it never falls back to the top of the page. The blocks
 * of the page glide to their new place (glide.ts).
 */

/**
 * Moves a block. The focus stays on the control that was used (`from`, the
 * button or the block's toolbar); when that button is now disabled (the
 * block reached the top or the bottom), on the other direction's.
 */
export function moveAndFocus(
	draft: LayoutDraft,
	id: HomeBlockId,
	delta: -1 | 1,
	among: MoveAmong,
	from: string
): void {
	void glide(() => draft.move(id, delta, among));
	const ids = draft.layout.blocks.filter((b) => among === 'all' || !b.hidden).map((b) => b.id);
	draft.announcement = m.home_customize_moved({
		name: BLOCK_TEXT[id].name(),
		position: ids.indexOf(id) + 1,
		total: ids.length
	});
	void focusFirst(from, controlId(id, delta < 0 ? 'down' : 'up'), controlId(id, 'hide'));
}

/**
 * Hides a block of the page. The focus goes to the "Hide" button of the
 * block that took its place, else of the one before, else to "Available
 * blocks" (no block left).
 */
export function hideAndFocus(draft: LayoutDraft, id: HomeBlockId): void {
	const shown = shownBlocks(draft.layout);
	const at = shown.indexOf(id);
	void glide(() => draft.setHidden(id, true));
	draft.announcement = m.home_customize_hid({ name: BLOCK_TEXT[id].name() });
	const next = shown[at + 1] ?? shown[at - 1];
	void focusFirst(...(next ? [controlId(next, 'hide')] : []), HIDDEN_TOGGLE);
}

/** Shows a hidden block again; the focus goes to its "Hide" button, on the page. */
export function showAndFocus(draft: LayoutDraft, id: HomeBlockId): void {
	void glide(() => draft.setHidden(id, false));
	draft.announcement = m.home_customize_shown({ name: BLOCK_TEXT[id].name() });
	void focusFirst(controlId(id, 'hide'), HIDDEN_TOGGLE);
}

/** "Reset to Personal / Team template"; the focus stays on the button. */
export function applyTemplate(draft: LayoutDraft, template: HomeTemplate): void {
	void glide(() => draft.useTemplate(template));
	draft.announcement = m.home_customize_template_set({
		name: template === 'team' ? m.home_template_team() : m.home_template_personal()
	});
}

/** Alt + Up or Down on a block's controls moves it, as the buttons do. */
export function moveKey(
	event: KeyboardEvent,
	draft: LayoutDraft,
	id: HomeBlockId,
	among: MoveAmong
): void {
	if (!event.altKey || (event.key !== 'ArrowUp' && event.key !== 'ArrowDown')) return;
	event.preventDefault();
	const from = event.target instanceof HTMLElement ? event.target.id : '';
	moveAndFocus(draft, id, event.key === 'ArrowUp' ? -1 : 1, among, from);
}
