import type { AdminStorage, FieldErrors } from '#lib/api/types.ts';

/*
 * The pending change of Administration > Storage, as pure functions: the S3
 * keys the person typed and has not saved. Nothing here calls the API; the
 * page turns the draft into one `saveS3Keys` call on "Save". Both keys go
 * together, and they live in memory only.
 */

export interface KeysDraft {
	/** "Replace" was pressed (keys already stored). */
	open: boolean;
	accessKey: string;
	secretKey: string;
}

export const emptyDraft = (): KeysDraft => ({ open: false, accessKey: '', secretKey: '' });

/** The keys can be entered: S3 storage, and a vault that can store them. */
export function canEnterKeys(storage: AdminStorage): boolean {
	return storage.backend === 's3' && !storage.vault.locked;
}

/** S3 is chosen but a key is not stored: the entry form opens by itself. */
export function keysMissing(storage: AdminStorage): boolean {
	return (
		storage.backend === 's3' &&
		storage.s3 !== undefined &&
		!(storage.s3.accessKeySet && storage.s3.secretKeySet)
	);
}

/** The keys form is showing. */
export function isEditingKeys(storage: AdminStorage, draft: KeysDraft): boolean {
	return canEnterKeys(storage) && (draft.open || keysMissing(storage));
}

/** One change when something was typed: an empty form is nothing to save. */
export function countKeyChanges(storage: AdminStorage, draft: KeysDraft): number {
	if (!isEditingKeys(storage, draft)) return 0;
	return draft.accessKey.trim() !== '' || draft.secretKey !== '' ? 1 : 0;
}

/** What stops the save: both keys are needed, so a half-filled form is not sent. */
export function validateKeys(draft: KeysDraft): FieldErrors {
	const errors: FieldErrors = {};
	if (draft.accessKey.trim() === '') errors.accessKey = 'required';
	if (draft.secretKey === '') errors.secretKey = 'required';
	return errors;
}
