import { untrack } from 'svelte';
import type { PendingSource } from '#lib/forms/pending.svelte.ts';

/*
 * The save bar takes one source of pending changes (forms/pending.svelte.ts).
 * The Backup page has two forms, the automatic backup and the off-site copy,
 * under the same "Save": a group is the one source the page registers, and
 * each form registers in the group. The count is the sum; "Save" saves each
 * form that has changes, one after the other, and every form gets its turn
 * even when an earlier one is refused (its errors stay on its own fields);
 * the first refusal is then thrown, so what failed stays pending.
 */
export interface PendingGroup {
	/** What the page gives to `pending.register`. */
	readonly source: PendingSource;
	/** A form joins the group; the returned function takes it out again. */
	register(source: PendingSource): () => void;
}

export function createPendingGroup(): PendingGroup {
	let sources = $state.raw<PendingSource[]>([]);
	const source: PendingSource = {
		get count() {
			return sources.reduce((sum, item) => sum + item.count, 0);
		},
		async save(): Promise<boolean> {
			let first: unknown;
			let failed = false;
			let refused = false;
			for (const item of [...sources]) {
				if (item.count <= 0) continue;
				try {
					if ((await item.save()) === false) refused = true;
				} catch (error) {
					if (!failed) first = error;
					failed = true;
				}
			}
			if (failed) throw first;
			return !refused;
		},
		discard() {
			for (const item of sources) item.discard();
		}
	};
	return {
		source,
		register(item) {
			// Called from an effect of the form: reading the list there would make the effect depend on it.
			untrack(() => (sources = [...sources, item]));
			return () => untrack(() => (sources = sources.filter((other) => other !== item)));
		}
	};
}
