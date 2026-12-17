import type {
	Audience,
	FieldErrors,
	MountChoice,
	S3Config,
	SetupRequest,
	StorageBackend,
	StorageMode
} from '#lib/api/types.ts';
import { validateAccountPassword, validateUsername } from '#lib/auth/rules.ts';

/** The four steps of the first-run wizard, in order. */
export const STEPS = ['account', 'audience', 'storage', 'summary'] as const;
export type StepId = (typeof STEPS)[number];

/** Everything the wizard collects, kept while the person goes back and forth. */
export interface SetupForm {
	username: string;
	password: string;
	audience: Audience;
	mode: StorageMode;
	backend: StorageBackend;
	s3: S3Config;
	/** The ticked existing folders. */
	mounts: MountChoice[];
	/** 1.12.0, S3 only: encrypt the files in the bucket (ticked by default; the key is made at the end). */
	encrypt: boolean;
}

export function defaultForm(): SetupForm {
	return {
		username: '',
		password: '',
		audience: 'personal',
		mode: 'managed',
		backend: 'local',
		s3: {
			endpoint: '',
			region: '',
			bucket: '',
			prefix: '',
			accessKey: '',
			secretKey: '',
			// Self-hosted S3 (MinIO, Garage) almost always needs path-style.
			pathStyle: true
		},
		mounts: [],
		encrypt: true
	};
}

/** Orrby stores files itself (managed or both). */
export const usesManaged = (form: SetupForm): boolean => form.mode !== 'mounted';
/** Existing folders are used (mounted or both). */
export const usesMounts = (form: SetupForm): boolean => form.mode !== 'managed';
/** The managed space lives in an S3 bucket. */
export const usesS3 = (form: SetupForm): boolean => usesManaged(form) && form.backend === 's3';

/** An http(s) address with a host and no path, as the S3 endpoint is. */
export function isEndpointUrl(value: string): boolean {
	try {
		const { protocol, hostname, pathname, search, hash } = new URL(value);
		return (
			(protocol === 'http:' || protocol === 'https:') &&
			hostname !== '' &&
			pathname === '/' &&
			search === '' &&
			hash === ''
		);
	} catch {
		return false;
	}
}

/** 3 to 63 characters: lowercase letters, digits, dots and dashes; starts and ends with a letter or digit. */
export const isBucketName = (value: string): boolean =>
	/^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$/.test(value);

/** Letters, digits and - _ . / (no `..`, 200 characters at most); empty is fine. */
export const isPrefix = (value: string): boolean =>
	value === '' ||
	(value.length <= 200 && /^[A-Za-z0-9._/-]+$/.test(value) && !value.includes('..'));

/**
 * The errors of one step, keyed by the API's field names so they merge with
 * the errors of a 422 answer.
 */
export function validateStep(step: StepId, form: SetupForm): FieldErrors {
	const errors: FieldErrors = {};
	if (step === 'account') {
		const username = validateUsername(form.username);
		if (username) errors['admin.username'] = username;
		const password = validateAccountPassword(form.password, form.username);
		if (password) errors['admin.password'] = password;
	}
	if (step === 'storage') {
		if (usesS3(form)) {
			for (const key of ['endpoint', 'bucket', 'accessKey', 'secretKey'] as const) {
				if (!form.s3[key].trim()) errors[`storage.s3.${key}`] = 'required';
			}
			const { endpoint } = form.s3;
			if (endpoint.trim() && !isEndpointUrl(endpoint.trim())) {
				errors['storage.s3.endpoint'] = 'invalid';
			}
		}
		if (usesMounts(form) && form.mounts.length === 0) errors['storage.mounts'] = 'required';
	}
	return errors;
}

/**
 * The format rules of the S3 fields the server enforces (bucket 3 to 63
 * characters, prefix characters), on top of the missing-field rules of
 * validateStep.
 */
export function s3FormatErrors(form: SetupForm): FieldErrors {
	const errors: FieldErrors = {};
	if (!usesS3(form)) return errors;
	const { bucket, prefix } = form.s3;
	if (bucket.trim() && !isBucketName(bucket.trim())) errors['storage.s3.bucket'] = 'invalid';
	if (!isPrefix((prefix ?? '').trim())) errors['storage.s3.prefix'] = 'invalid';
	return errors;
}

/** What the wizard checks in the browser for a step: validateStep plus the S3 formats. */
export function checkStep(step: StepId, form: SetupForm): FieldErrors {
	return { ...validateStep(step, form), ...(step === 'storage' ? s3FormatErrors(form) : {}) };
}

export function validateAll(form: SetupForm): FieldErrors {
	return Object.assign({}, ...STEPS.map((step) => checkStep(step, form)));
}

/** The step that shows a field: `admin.*` is the account, `storage.*` the storage. */
export function stepOfField(field: string): StepId {
	if (field.startsWith('admin.')) return 'account';
	if (field === 'audience') return 'audience';
	if (field.startsWith('storage.')) return 'storage';
	return 'summary';
}

/** The earliest step that has an error, as an index into STEPS, or null. */
export function firstStepWithErrors(errors: FieldErrors): number | null {
	const indexes = Object.keys(errors).map((field) => STEPS.indexOf(stepOfField(field)));
	return indexes.length > 0 ? Math.min(...indexes) : null;
}

/** The body of POST /setup, with only what the chosen storage needs. */
export function buildRequest(form: SetupForm): SetupRequest {
	const { prefix, ...s3Fields } = form.s3;
	const s3 = usesS3(form)
		? {
				...s3Fields,
				endpoint: form.s3.endpoint.trim(),
				region: form.s3.region.trim() || 'us-east-1',
				bucket: form.s3.bucket.trim(),
				accessKey: form.s3.accessKey.trim(),
				...(prefix?.trim() ? { prefix: prefix.trim() } : {})
			}
		: undefined;
	return {
		admin: { username: form.username, password: form.password },
		audience: form.audience,
		storage: {
			mode: form.mode,
			backend: usesManaged(form) ? form.backend : 'local',
			...(s3 ? { s3, encrypt: form.encrypt } : {}),
			mounts: usesMounts(form)
				? form.mounts.map(({ path, readOnly }) => ({ path, readOnly }))
				: []
		}
	};
}

/** Ticks or unticks a folder. A newly ticked folder starts read-only: the safe default. */
/**
 * The folder the detected mounts live in, shown to the person: the parent of
 * the first path ("/mnt" for "/mnt/photos"), or "/mnt" (the Docker default)
 * when there is none.
 */
export function mountsFolder(paths: readonly string[]): string {
	const first = paths[0];
	if (!first) return '/mnt';
	const parent = first.replace(/\/+$/, '').replace(/\/[^/]*$/, '');
	return parent === '' ? '/' : parent;
}

export function toggleMount(mounts: MountChoice[], path: string, on: boolean): MountChoice[] {
	const without = mounts.filter((mount) => mount.path !== path);
	return on ? [...without, { path, readOnly: true }] : without;
}

export function setMountReadOnly(
	mounts: MountChoice[],
	path: string,
	readOnly: boolean
): MountChoice[] {
	return mounts.map((mount) => (mount.path === path ? { ...mount, readOnly } : mount));
}
