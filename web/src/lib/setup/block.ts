import type { CheckFinding } from '#lib/api/types.ts';
import { s3Problem } from '#lib/storage/checkup.ts';

/*
 * Whether "Create my space" may be pressed. S3 cannot be changed after
 * setup, so an S3 choice whose test fails (or was not run) blocks it; every
 * other problem of the checkup stays a warning.
 */

export type CreateBlock =
	/** Nothing in the way. */
	| 'none'
	/** S3 is chosen and its checkup has not arrived yet (or is out of date). */
	| 'checking'
	/** S3 is chosen and the checkup could not be made: S3 is not verified. */
	| 'unverified'
	/** S3 is chosen and a line of its checkup is a problem. */
	| 's3';

export interface CheckupState {
	status: 'idle' | 'loading' | 'ready' | 'error';
	findings: readonly CheckFinding[];
	/** The storage choice the findings are about. */
	key: string;
}

/** `currentKey` is the key of the storage choice now; a checkup of another choice does not count. */
export function createBlock(
	s3Chosen: boolean,
	checkup: CheckupState,
	currentKey: string
): CreateBlock {
	if (!s3Chosen) return 'none';
	if (checkup.key !== currentKey || checkup.status === 'idle' || checkup.status === 'loading') {
		return 'checking';
	}
	if (checkup.status === 'error') return 'unverified';
	return s3Problem(checkup.findings) ? 's3' : 'none';
}
