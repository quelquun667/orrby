import type { Api, HomeBlockId, HomeLayout, HomeTemplate } from '#lib/api/types.ts';
import {
	countLayoutChanges,
	layoutRequest,
	moveBlock,
	setHidden,
	templateLayout,
	withBlocksKept,
	type MoveAmong
} from './customize.ts';
import { withoutBlocks } from './layout.ts';

/*
 * The layout being customized, against the one the server holds. Every
 * change waits for "Save" (one PUT /home/layout); "Cancel" goes back to the
 * saved one. A failed save keeps the changes, so nothing is lost.
 */
export class LayoutDraft {
	saved = $state.raw<HomeLayout>({ template: 'personal', blocks: [] });
	layout = $state.raw<HomeLayout>({ template: 'personal', blocks: [] });
	/** The last save failed: the changes are still pending. */
	failed = $state(false);
	/** What a screen reader hears after a change (a polite live region). */
	announcement = $state('');

	readonly #api: Pick<Api, 'saveHomeLayout'>;
	/** The blocks of a component that is not added: out of the draft, kept as the server has them. */
	readonly #unavailable: ReadonlySet<HomeBlockId>;
	#whole: HomeLayout;
	/** The layout the blocks that are not drawn are kept from: the stored one, or the template just chosen. */
	#kept: HomeLayout;

	constructor(
		saved: HomeLayout,
		source: Pick<Api, 'saveHomeLayout'>,
		// Never changed after this: no reactivity to keep.
		// eslint-disable-next-line svelte/prefer-svelte-reactivity
		unavailable: ReadonlySet<HomeBlockId> = new Set()
	) {
		this.#unavailable = unavailable;
		this.#whole = saved;
		this.#kept = saved;
		this.saved = withoutBlocks(saved, unavailable);
		this.layout = this.saved;
		this.#api = source;
	}

	move(id: HomeBlockId, delta: -1 | 1, among: MoveAmong = 'shown'): void {
		this.layout = moveBlock(this.layout, id, delta, among);
	}

	setHidden(id: HomeBlockId, hidden: boolean): void {
		this.layout = setHidden(this.layout, id, hidden);
	}

	/** "Reset to Personal / Team template": every block as the template has it. */
	useTemplate(template: HomeTemplate): void {
		this.#kept = templateLayout(template);
		this.layout = withoutBlocks(this.#kept, this.#unavailable);
	}

	get count(): number {
		return countLayoutChanges(this.saved, this.layout);
	}

	/** Sends the layout. Returns the layout as stored, or null when it failed. */
	async save(): Promise<HomeLayout | null> {
		if (this.count === 0) return this.saved;
		const sent = this.layout;
		try {
			const stored = await this.#api.saveHomeLayout(
				layoutRequest(withBlocksKept(sent, this.#kept))
			);
			this.failed = false;
			this.#whole = stored;
			this.#kept = stored;
			const shown = withoutBlocks(stored, this.#unavailable);
			this.saved = shown;
			// A change made while the request ran stays pending.
			if (this.layout === sent) this.layout = shown;
			return stored;
		} catch {
			this.failed = true;
			return null;
		}
	}

	discard(): void {
		this.failed = false;
		this.#kept = this.#whole;
		this.layout = this.saved;
	}
}
