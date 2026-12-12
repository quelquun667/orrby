import { untrack } from 'svelte';
import type { PendingSource } from './pending.svelte.ts';

/*
 * A page with several panels that each hold pending changes (Administration >
 * Security: the password rules and Orrby's address). The save bar knows one
 * source at a time, so the page registers the group as that source and each
 * panel adds its own part to the group.
 */
export class PendingGroup implements PendingSource {
	#parts = $state.raw<PendingSource[]>([]);

	/** Adds a part; the returned function takes it away again. */
	add(part: PendingSource): () => void {
		// Called from an effect: reading the list there must not make the effect depend on it.
		untrack(() => (this.#parts = [...this.#parts, part]));
		return () => untrack(() => (this.#parts = this.#parts.filter((p) => p !== part)));
	}

	/** The changes of all the parts add up. */
	get count(): number {
		return this.#parts.reduce((sum, part) => sum + part.count, 0);
	}

	/** "Save" saves each part that has changes, and fails when one of them failed. */
	async save(): Promise<void> {
		// Every part with changes is tried, even when an earlier one fails: what failed stays pending.
		let failed = false;
		let failure: unknown;
		for (const part of this.#parts) {
			if (part.count <= 0) continue;
			try {
				await part.save();
			} catch (error) {
				if (!failed) {
					failed = true;
					failure = error;
				}
			}
		}
		if (failed) throw failure;
	}

	/** "Cancel" drops the changes of every part. */
	discard(): void {
		for (const part of this.#parts) part.discard();
	}
}
