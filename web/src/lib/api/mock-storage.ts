/*
 * The storage part of the mock API: the S3 test, the checkup, the vault and
 * the keys of Administration > Storage. Pure functions on a plain state, so
 * the mock keeps it in sessionStorage with the rest and tests can read it.
 * It follows the contract of PR #90 (types.ts); the real server replaces it.
 */
import { encryptionOf, type MockCrypt } from './mock-crypt.ts';
import type {
	AdminStorage,
	CheckFinding,
	CheckId,
	CheckupReport,
	OldStorage,
	S3Config,
	StorageBackend,
	StorageMove,
	StorageMoveCheck,
	StorageMoveProblem,
	StorageMoveRefusal,
	StorageMoveTarget,
	StorageSide,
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
	/** 1.10.0: the last move of the storage and the old storage it keeps (see "A storage move" below). */
	moving?: MockMove;
	/** 1.12.0: the encryption of the files (mock-crypt.ts); read as off when absent. */
	crypt?: MockCrypt;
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
		move: storage.moving?.move ?? null,
		old: storage.moving?.old ?? null,
		encryption: encryptionOf(storage.backend, storage.crypt),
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

/* ---- A storage move (1.10.0) ---- */

const MB = 1024 ** 2;
const MOVE_OBJECTS = 48_213;
const MOVE_BYTES = 112 * GB;
/** A move started from the page takes this long, then switches by itself. */
const MOVE_RUN_MS = 20_000;

/** `?mockMove=`: the state the demo opens in (npm run dev:mock). */
export type MoveDemo =
	| 'none'
	| 'copying'
	| 'paused_outage'
	| 'awaiting_approval'
	| 'failed'
	| 'switched'
	| 'remind'
	| 'old_deleting';

/** The move, the old storage it keeps and what the mock needs to run it. */
export interface MockMove {
	move: StorageMove | null;
	old: OldStorage | null;
	problems: StorageMoveProblem[];
	/** Epoch ms of a move started from the page: its progress follows the clock. */
	startedMs?: number;
}

const LOCAL_SIDE: StorageSide = { backend: 'local' };
const S3_SIDE: StorageSide = {
	backend: 's3',
	s3: {
		endpoint: 'https://s3.example.org',
		region: 'eu-west-3',
		bucket: 'orrby-files',
		prefix: 'orrby/',
		pathStyle: false
	}
};

const iso = (ms: number) => new Date(ms).toISOString();

function mockProblems(count: number): StorageMoveProblem[] {
	const names = ['Scan facture 2024.pdf', 'IMG_2231.jpg', 'Backup compta.zip'];
	return Array.from({ length: count }, (_, i) => ({
		kind: i === 1 ? ('source_mismatch' as const) : ('source_missing' as const),
		what: i === 2 ? ('version' as const) : ('file' as const),
		name: names[i % names.length]
	}));
}

function baseMove(
	state: StorageMove['state'],
	from: StorageSide,
	to: StorageSide,
	nowMs: number,
	done: number
): StorageMove {
	return {
		id: 1,
		state,
		source: from,
		target: to,
		startedAt: iso(nowMs - 20 * 60_000),
		totalObjects: MOVE_OBJECTS,
		totalBytes: MOVE_BYTES,
		doneObjects: Math.round(MOVE_OBJECTS * done),
		doneBytes: Math.round(MOVE_BYTES * done),
		reason: '',
		problems: 0,
		problemsAccepted: 0
	};
}

function oldOf(side: StorageSide, nowMs: number, days: number, erased = 0): OldStorage {
	return {
		side,
		objects: MOVE_OBJECTS,
		bytes: MOVE_BYTES,
		keptSince: iso(nowMs - days * 86_400_000),
		remind: days >= 30,
		erasedObjects: erased
	};
}

/** The storage after a move switched: the target is now the one in use. */
function adopt(storage: MockStorage, target: StorageSide): void {
	storage.backend = target.backend;
	if (target.backend === 's3' && target.s3) {
		storage.s3 = { ...target.s3 };
		storage.accessKeySet = true;
		storage.secretKeySet = true;
		storage.secrets = [
			{ name: SECRET_ACCESS, updatedAt: iso(0) },
			{ name: SECRET_SECRET, updatedAt: iso(0) }
		];
	} else {
		delete storage.s3;
		storage.accessKeySet = false;
		storage.secretKeySet = false;
		storage.secrets = [];
	}
}

/** An old S3 storage kept after a move (the `&mockCrypt=old_*` demos); the move itself is gone. */
export function seedOldS3(storage: MockStorage, nowMs: number, encrypted = false): void {
	const side: StorageSide = {
		backend: 's3',
		s3: { ...S3_SIDE.s3!, bucket: 'orrby-old' }
	};
	storage.moving = { move: null, old: { ...oldOf(side, nowMs, 3), encrypted }, problems: [] };
}

/** Puts the move of a demo (`none`: no move at all). From S3 the target is the local disk. */
export function seedMove(storage: MockStorage, demo: MoveDemo, nowMs: number): void {
	const fromS3 = storage.backend === 's3';
	const from = fromS3 ? S3_SIDE : LOCAL_SIDE;
	const to = fromS3 ? LOCAL_SIDE : S3_SIDE;
	const moving: MockMove = { move: null, old: null, problems: [] };
	switch (demo) {
		case 'copying':
			moving.move = {
				...baseMove('copying', from, to, nowMs, 0.26),
				bytesPerSec: 77 * MB,
				secondsLeft: 1080
			};
			break;
		case 'paused_outage':
			moving.move = {
				...baseMove('paused', from, to, nowMs, 0.26),
				reason: 'outage'
			};
			break;
		case 'awaiting_approval':
			moving.move = { ...baseMove('awaiting_approval', from, to, nowMs, 1), problems: 3 };
			moving.problems = mockProblems(3);
			break;
		case 'failed':
			moving.move = {
				...baseMove('failed', from, to, nowMs, 0.4),
				reason: 'target_refused',
				reasonName: 'Vacances 2025.mov'
			};
			break;
		case 'switched':
		case 'remind':
		case 'old_deleting': {
			const days = demo === 'remind' ? 31 : 0;
			moving.move = {
				...baseMove(
					demo === 'old_deleting' ? 'old_deleting' : 'switched',
					from,
					to,
					nowMs,
					1
				),
				switchedAt: iso(nowMs - 60_000)
			};
			moving.old = oldOf(from, nowMs, days, demo === 'old_deleting' ? 14_700 : 0);
			adopt(storage, to);
			break;
		}
		default:
			break;
	}
	storage.moving = moving;
}

/** The refusal of a target, in the server's order (the cases a demo can show). */
function refusalOf(
	storage: MockStorage,
	target: StorageMoveTarget['target']
): StorageMoveRefusal | '' {
	if (storageUnavailable(storage)) return 'storage_unavailable';
	if (storage.moving?.old) return 'old_storage_kept';
	// 1.12.0: no move during a pass, and no way back to the disk while the files are encrypted.
	const crypt = storage.crypt?.encryption.state;
	if (crypt === 'encrypting' || crypt === 'decrypting') return 'files_crypt_running';
	if (crypt === 'on' && target.backend === 'local') return 'files_encrypted';
	if (target.backend === storage.backend && target.backend === 'local') return 'same_storage';
	const s3 = target.s3;
	if (target.backend === 's3' && s3 && storage.s3) {
		const same =
			s3.endpoint.trim() === storage.s3.endpoint &&
			s3.bucket.trim() === storage.s3.bucket &&
			normalizePrefix(s3.prefix ?? '') === storage.s3.prefix;
		if (same) return 'same_storage';
		if (s3.bucket.trim() === 'full') return 'target_not_empty';
		if (s3.bucket.trim() === 'gone') return 'target_unreachable';
	}
	return '';
}

/** The test of a target: what the checks find, the size and time of the move, the cap of old versions. */
export function moveCheck(
	storage: MockStorage,
	request: StorageMoveTarget,
	nowMs: number
): StorageMoveCheck {
	const target = request.target;
	const findings = target.backend === 's3' && target.s3 ? testS3(target.s3).findings : [];
	const refusal = refusalOf(storage, target);
	const toLocal = target.backend === 'local';
	return {
		refusal,
		findings,
		estimate: toLocal
			? {
					objects: MOVE_OBJECTS,
					bytes: MOVE_BYTES,
					freeBytes: 340 * GB,
					needBytes: MOVE_BYTES
				}
			: { objects: MOVE_OBJECTS, bytes: MOVE_BYTES, bytesPerSec: 77 * MB, seconds: 1500 },
		...(storage.backend === 's3' && toLocal
			? { historyCap: { from: 5 * GB, to: 50 * GB, prunedBytes: 0 } }
			: storage.backend === 'local' && !toLocal
				? { historyCap: { from: 50 * GB, to: 5 * GB, prunedBytes: 3.2 * GB } }
				: {}),
		lastBackupAt: iso(nowMs - 3 * 86_400_000)
	};
}

/** A move started from the page: it copies for 20 seconds, then switches. */
export function startMove(
	storage: MockStorage,
	request: StorageMoveTarget,
	nowMs: number
): StorageMove {
	const from: StorageSide =
		storage.backend === 's3' && storage.s3
			? { backend: 's3', s3: { ...storage.s3 } }
			: LOCAL_SIDE;
	const t = request.target;
	const to: StorageSide =
		t.backend === 's3' && t.s3
			? {
					backend: 's3',
					s3: {
						endpoint: t.s3.endpoint.trim(),
						region: t.s3.region.trim() || 'us-east-1',
						bucket: t.s3.bucket.trim(),
						prefix: normalizePrefix(t.s3.prefix ?? ''),
						pathStyle: t.s3.pathStyle
					}
				}
			: LOCAL_SIDE;
	const move = { ...baseMove('copying', from, to, nowMs, 0), startedAt: iso(nowMs) };
	storage.moving = { move, old: null, problems: [], startedMs: nowMs };
	return move;
}

/** Moves a started move along the clock: copies, then switches and keeps the old storage. */
export function advanceMove(storage: MockStorage, nowMs: number): boolean {
	const moving = storage.moving;
	const move = moving?.move;
	if (!moving || !move || moving.startedMs === undefined) return false;
	if (move.state !== 'copying' && move.state !== 'catching_up') return false;
	const part = Math.min(1, (nowMs - moving.startedMs) / MOVE_RUN_MS);
	move.doneObjects = Math.round(MOVE_OBJECTS * part);
	move.doneBytes = Math.round(MOVE_BYTES * part);
	move.bytesPerSec = 77 * MB;
	move.secondsLeft = Math.round((1 - part) * 1500);
	if (part < 1) return true;
	move.state = 'switched';
	move.switchedAt = iso(nowMs);
	moving.old = oldOf(move.source, nowMs, 0);
	moving.startedMs = undefined;
	adopt(storage, move.target);
	return true;
}

/** An action on the move: its new state, or null when the move is not in a state that allows it. */
export function moveAction(
	storage: MockStorage,
	action: 'pause' | 'resume' | 'retry' | 'cancel' | 'approve' | 'erase' | 'forget',
	nowMs: number
): boolean {
	const moving = storage.moving;
	const move = moving?.move;
	if (!moving || !move) return false;
	const state = move.state;
	switch (action) {
		case 'pause':
			if (state !== 'copying' && state !== 'catching_up') return false;
			move.state = 'paused';
			move.reason = 'admin';
			if (moving.startedMs !== undefined) moving.startedMs = undefined;
			return true;
		case 'resume':
		case 'retry':
			if (state !== (action === 'resume' ? 'paused' : 'failed')) return false;
			move.state = 'copying';
			move.reason = '';
			delete move.reasonName;
			// The demo copy goes on from where it stands.
			moving.startedMs = nowMs - Math.round((move.doneBytes / MOVE_BYTES) * MOVE_RUN_MS);
			return true;
		case 'cancel':
			if (state === 'switched' || state === 'old_deleting' || state === 'cancelled')
				return false;
			if (state === 'freezing' || state === 'cancelling') return false;
			move.state = 'cancelled';
			moving.startedMs = undefined;
			return true;
		case 'approve':
			if (state !== 'awaiting_approval') return false;
			move.problemsAccepted = move.problems;
			move.state = 'switched';
			move.switchedAt = iso(nowMs);
			moving.old = oldOf(move.source, nowMs, 0);
			adopt(storage, move.target);
			return true;
		case 'erase':
			if (state !== 'switched' || !moving.old) return false;
			move.state = 'old_deleting';
			moving.old.erasedObjects = 0;
			moving.startedMs = nowMs;
			return true;
		case 'forget':
			if (state !== 'switched' || !moving.old) return false;
			move.state = 'old_forgotten';
			moving.old = null;
			return true;
	}
}

/** An erase started from the page runs 10 seconds, then the old storage is gone. */
export function advanceErase(storage: MockStorage, nowMs: number): boolean {
	const moving = storage.moving;
	if (!moving?.old || moving.move?.state !== 'old_deleting' || moving.startedMs === undefined) {
		return false;
	}
	const part = Math.min(1, (nowMs - moving.startedMs) / 10_000);
	moving.old.erasedObjects = Math.round(moving.old.objects * part);
	if (part < 1) return true;
	moving.move.state = 'old_deleted';
	moving.old = null;
	moving.startedMs = undefined;
	return true;
}
