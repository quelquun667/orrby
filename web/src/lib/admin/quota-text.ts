import type { EffectiveQuota, QuotaState } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * The two sentences of the Home gauge about a quota. A file of its own so the
 * opening does not carry the rest of `quotas.ts`, the forms of the Quotas page
 * (scripts/js-budget.mjs).
 */

/** Where an effective quota comes from, in words. */
export function sourceText(q: EffectiveQuota): string {
	switch (q.source) {
		case 'own':
			return m.quotas_source_own();
		case 'group':
			return m.quotas_source_group();
		case 'server':
			return m.quotas_source_server();
		default:
			return m.quotas_source_none();
	}
}

/** What a state past the alert threshold tells; empty when all is well. */
export function stateText(state: QuotaState): string {
	switch (state) {
		case 'alert':
			return m.quotas_state_alert();
		case 'full':
			return m.quotas_state_full();
		case 'over':
			return m.quotas_state_over();
		default:
			return '';
	}
}
