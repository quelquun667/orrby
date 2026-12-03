/*
 * The storage part of the mock API: the S3 test, the checkup, the vault and
 * the keys of Administration > Storage. Pure functions on a plain state, so
 * the mock keeps it in sessionStorage with the rest and tests can read it.
 * It follows the contract of PR #90 (types.ts); the real server replaces it.
 */
import type {
	AdminStorage,
	CheckFinding,
	CheckId,
	CheckupReport,
	S3Config,
	StorageBackend,
	StorageState,
	TestStorageResponse,
	VaultEntry,
	VaultLockReason
} from './types.ts';

const GB = 1024 ** 3;

export const MOCK_DATA_DIR = '/var/lib/orrby';
export const MOCK_KEY_PATH = '/var/lib/orrby/secret.key';
export const SECRET_ACCESS = 's3.default.access_key';
export const SECRET_SECRET = 's3.default.secret_key';

/** What the mock remembers about the storage chosen at setup. */
export interface MockStorage {
	backend: StorageBackend;
	s3?: { endpoint: string; region: string; bucket: string; prefix: string; pathStyle: boolean };
	accessKeySet: boolean;
	secretKeySet: boolean;
	/** Why the secrets store is locked, or empty. */
	locked: VaultLockReason | '';
	secrets: VaultEntry[];
	/** The S3 service does not answer (MinIO stopped): the checkup fails and files are unavailable. */
	down?: boolean;
}

export const emptyStorage = (): MockStorage => ({
	backend: 'local',
	accessKeySet: false,
	secretKeySet: false,
	locked: '',
	secrets: []
});

/** The storage a setup request chooses (the keys go in the vault). */
export function storageFromSetup(
	backend: StorageBackend,
	s3: S3Config | undefined,
	iso: string
): MockStorage {
	if (backend !== 's3' || !s3) return emptyStorage();
	return {
		backend,
		s3: {
			endpoint: s3.endpoint.trim(),
			region: s3.region.trim() || 'us-east-1',
			bucket: s3.bucket.trim(),
			prefix: normalizePrefix(s3.prefix ?? ''),
			pathStyle: s3.pathStyle
		},
		accessKeySet: true,
		secretKeySet: true,
		locked: '',
		secrets: [
			{ name: SECRET_ACCESS, updatedAt: iso },
			{ name: SECRET_SECRET, updatedAt: iso }
		]
	};
}

/** `""` or `a/b/`, like the server. */
export function normalizePrefix(prefix: string): string {
	const trimmed = prefix.trim().replace(/^\/+|\/+$/g, '');
	return trimmed === '' ? '' : `${trimmed}/`;
}

/** Identifies the secrets stored: the reset is only valid for the list the admin read. */
export function fingerprintOf(secrets: readonly VaultEntry[]): string {
	const text = secrets
		.map((secret) => `${secret.name}@${secret.updatedAt}`)
		.sort()
		.join('|');
	let hash = 0;
	for (const char of text) hash = (Math.imul(hash, 31) + char.codePointAt(0)!) >>> 0;
	return `fp-${secrets.length}-${hash.toString(16)}`;
}

/**
 * Like the server: the storage cannot serve file routes when the vault is
 * locked, the keys are missing or the S3 service is down (503
 * `storage_unavailable`).
 */
export function storageUnavailable(storage: MockStorage): boolean {
	return storage.backend === 's3' && (stateOf(storage) !== 'ready' || storage.down === true);
}

/**
 * What the server refuses in an S3 address before any test: not a URL, not
 * http(s), or a cloud metadata address (169.254.x.x and a few others). The
 * local network is accepted.
 */
export function endpointInvalid(endpoint: string): boolean {
	let url: URL;
	try {
		url = new URL(endpoint.trim());
	} catch {
		return true;
	}
	if (url.protocol !== 'http:' && url.protocol !== 'https:') return true;
	const host = url.hostname.toLowerCase();
	return (
		host === '' ||
		host.startsWith('169.254.') ||
		host === 'metadata.google.internal' ||
		host === '[fd00:ec2::254]'
	);
}

export function stateOf(storage: MockStorage): StorageState {
	if (storage.backend !== 's3') return 'ready';
	if (storage.locked) return 'vault_locked';
	return storage.accessKeySet && storage.secretKeySet ? 'ready' : 'keys_missing';
}

export function adminStorage(storage: MockStorage): AdminStorage {
	return {
		backend: storage.backend,
		mode: 'managed',
		state: stateOf(storage),
		dataDir: MOCK_DATA_DIR,
		...(storage.backend === 's3' && storage.s3
			? {
					s3: {
						...storage.s3,
						// A locked vault cannot be read: the server then says no key is set,
						// and `vault.secrets` is the only place that still lists them.
						accessKeySet: storage.accessKeySet && storage.locked === '',
						secretKeySet: storage.secretKeySet && storage.locked === ''
					}
				}
			: {}),
		mounts: [],
		availableMounts: [],
		vault: {
			locked: storage.locked !== '',
			reason: storage.locked,
			keyPath: MOCK_KEY_PATH,
			secrets: storage.secrets.map((secret) => ({ ...secret })),
			fingerprint: fingerprintOf(storage.secrets)
		}
	};
}

export const MOCK_S3_STEPS = [
	's3.reach',
	's3.clock',
	's3.credentials',
	's3.bucket',
	's3.write',
	's3.read',
	's3.delete'
] as const satisfies readonly CheckId[];

/** A storage test that fails at `fail` (later steps skipped), or passes. */
export function s3Findings(fail?: { id: CheckId; reason: string }): TestStorageResponse {
	let failed = false;
	const findings = MOCK_S3_STEPS.map((id): CheckFinding => {
		if (failed) return { id, status: 'unchecked', reason: 'skipped' };
		if (id === fail?.id) {
			failed = true;
			return { id, status: 'problem', reason: fail.reason };
		}
		return id === 's3.clock'
			? { id, status: 'ok', params: { skewSeconds: 0 } }
			: { id, status: 'ok' };
	});
	return { ok: !failed, findings };
}

/** What the S3 test finds for these values: the demo's rules (see the setup page). */
export function testS3(s3: S3Config): TestStorageResponse {
	if (s3.secretKey === 'wrong') return s3Findings({ id: 's3.credentials', reason: 'signature' });
	if (s3.bucket === 'missing') return s3Findings({ id: 's3.bucket', reason: 'no_bucket' });
	return s3Findings();
}

/** The local checks. The demo's disk is filling up, to show a warning. */
function localFindings(backend: StorageBackend): CheckFinding[] {
	const free: CheckFinding = {
		id: 'disk.free',
		status: 'warning',
		reason: 'low',
		params: { freeBytes: 8.4 * GB, totalBytes: 120 * GB, freePercent: 7, path: MOCK_DATA_DIR }
	};
	const size: CheckFinding[] =
		backend === 'local'
			? [
					{
						id: 'disk.size',
						status: 'ok',
						params: { totalBytes: 120 * GB, path: MOCK_DATA_DIR }
					}
				]
			: [];
	return [
		free,
		...size,
		{ id: 'data.writable', status: 'ok' },
		{ id: 'data.owner', status: 'ok' }
	];
}

function tail(secretsStored: boolean, locked: boolean): CheckFinding[] {
	const secret: CheckFinding = locked
		? {
				id: 'secrets.key',
				status: 'problem',
				reason: 'locked',
				params: { path: MOCK_KEY_PATH }
			}
		: {
				id: 'secrets.key',
				status: 'ok',
				reason: 'saved',
				params: { path: MOCK_KEY_PATH, ...(secretsStored ? { remind: 'backup' } : {}) }
			};
	return [
		secret,
		// The demo has no ORRBY_BASE_URL: the server cannot know its public address.
		{ id: 'https.certificate', status: 'unchecked', reason: 'no_base_url' },
		{ id: 'proxy.trusted', status: 'ok', reason: 'direct' }
	];
}

/** The checkup of the choice the wizard is about to save (nothing is stored yet). */
export function setupReport(
	backend: StorageBackend,
	s3: S3Config | undefined,
	iso: string
): CheckupReport {
	const s3Lines = backend === 's3' && s3 ? testS3(s3).findings : [];
	return {
		checkedAt: iso,
		findings: [...localFindings(backend), ...s3Lines, ...tail(false, false)]
	};
}

/** The checkup of what is installed. */
export function adminReport(storage: MockStorage, iso: string): CheckupReport {
	const state = stateOf(storage);
	let s3Lines: CheckFinding[] = [];
	if (storage.backend === 's3') {
		// Unreadable keys: the server sends the `s3.keys` line alone, and tests nothing.
		if (state !== 'ready') s3Lines = [{ id: 's3.keys', status: 'problem', reason: state }];
		else if (storage.down) {
			s3Lines = [
				...s3Findings({ id: 's3.reach', reason: 'refused' }).findings,
				{ id: 's3.keys', status: 'ok' }
			];
		} else s3Lines = [...s3Findings().findings, { id: 's3.keys', status: 'ok' }];
	}
	return {
		checkedAt: iso,
		findings: [
			...localFindings(storage.backend),
			...s3Lines,
			...tail(storage.secrets.length > 0, storage.locked !== '')
		]
	};
}

/** Enters new keys with the saved settings: refused (not saved) when the test fails. */
export function applyKeys(
	storage: MockStorage,
	keys: { accessKey: string; secretKey: string },
	iso: string
): { saved: boolean; findings: CheckFinding[] } {
	const test = testS3({
		...storage.s3!,
		accessKey: keys.accessKey,
		secretKey: keys.secretKey
	});
	if (!test.ok) return { saved: false, findings: test.findings };
	storage.accessKeySet = true;
	storage.secretKeySet = true;
	storage.secrets = [
		{ name: SECRET_ACCESS, updatedAt: iso },
		{ name: SECRET_SECRET, updatedAt: iso }
	];
	return { saved: true, findings: test.findings };
}

/** Erases every secret and unlocks the store; the S3 keys have to be entered again. */
export function resetVault(storage: MockStorage): void {
	storage.secrets = [];
	storage.locked = '';
	storage.accessKeySet = false;
	storage.secretKeySet = false;
}
