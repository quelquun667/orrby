import type { QuotaState, Space } from '#lib/api/types.ts';

/**
 * What a team space says about its quota above its list (#298): nothing
 * while it is fine, a warning near the threshold, and a notice at 100 %
 * that differs by mode: `full` refuses new files (mode block), `over` goes on
 * (mode warn, owner's decision, 2026-11-25). Personal spaces say nothing
 * here (the quota gauge of the Home does). The figures come only to who
 * reaches the whole space (the server keeps them from anyone else, as they
 * would tell the size of what they do not see): without them, the notice
 * says where the space stands in words. Pure: what the server sent in,
 * what to say out.
 */
export interface SpaceQuotaNotice {
	state: Exclude<QuotaState, 'ok'>;
	/** Both null when the caller does not reach the whole space. */
	figures: { used: number; limit: number } | null;
}

export function spaceQuotaNotice(
	space: Pick<Space, 'kind' | 'quotaState' | 'quotaBytes' | 'quotaUsedBytes'> | null
): SpaceQuotaNotice | null {
	if (!space || space.kind !== 'shared') return null;
	const { quotaState: state, quotaBytes: limit, quotaUsedBytes: used } = space;
	if (!state || state === 'ok') return null;
	return { state, figures: limit != null && used != null ? { used, limit } : null };
}
